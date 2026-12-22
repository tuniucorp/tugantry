package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/runtime"
)

func attachmentQueryReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "attachment_policy_timeout"
	case errors.Is(err, runtime.ErrAttachmentRuntimeNotReady):
		return "runtime_not_ready"
	default:
		return "attachment_policy_unavailable"
	}
}

func (s *Server) policyRuntimeRequest(ctx context.Context, owner string) (context.Context, func(), error) {
	var status runtime.RuntimeStatus
	var done func()
	var err error
	if gate, ok := s.agent.(runtime.RuntimeRequestGate); ok {
		status, done, err = gate.BeginRuntimeRequest(ctx, owner)
	} else if initializer, ok := s.agent.(runtime.RuntimeInitializer); ok {
		status, err = initializer.RuntimeStatus(ctx, owner)
	} else {
		return ctx, nil, nil
	}
	if err != nil {
		return ctx, done, err
	}
	if status.State != "ready" {
		return ctx, done, runtime.ErrAttachmentRuntimeNotReady
	}
	return runtime.MarkRuntimeReady(ctx, owner), done, nil
}

func (s *Server) getTaskAttachmentPolicy(w http.ResponseWriter, r *http.Request) {
	ctx, query := runtime.NewAttachmentQuery(r.Context())
	defer query.Close()
	ctx, finished := observability.StartStage(ctx, "attachment_policy_request")
	started, status, reason := time.Now(), http.StatusOK, "ok"
	var outcome error
	defer func() {
		finished(outcome)
		slog.InfoContext(ctx, "attachment policy request finished", "status", status, "reason", reason, "duration_ms", time.Since(started).Milliseconds())
	}()
	w.Header().Set("Cache-Control", "no-store")
	respond := func(code int, body any) { status = code; query.Finish(); writeJSON(w, code, body) }
	fail := func(err error, authorized bool) {
		outcome, reason = err, attachmentQueryReason(err)
		if authorized {
			policy := runtime.LegacyAttachmentPolicy("unconfirmed")
			policy.Reason = reason
			respond(http.StatusOK, policy)
		} else {
			respond(http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable", "reason": reason})
		}
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	id := r.PathValue("taskID")
	if !attachmentIDPattern.MatchString(id) {
		reason = "task_not_found"
		respond(http.StatusNotFound, map[string]string{"error": reason})
		return
	}
	ctx, accessFinished := observability.StartStage(ctx, "task_access")
	shared, err := s.workspace.ResolveSharedTask(ctx, p.Subject, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		accessFinished(err)
		fail(err, false)
		return
	}
	sharedAccess := err == nil
	access := taskAccess{OwnerSubject: p.Subject, OwnerResource: p.ResourceKey, OwnerUsername: p.Username, OwnerName: p.DisplayName}
	if sharedAccess {
		access = taskAccess{Task: shared.Task, OwnerSubject: shared.OwnerSubject, OwnerResource: shared.OwnerResourceKey, OwnerUsername: shared.OwnerUsername, OwnerName: shared.OwnerDisplayName, ProjectName: shared.ProjectName, Shared: true, MembershipID: shared.MembershipID}
	}
	gateCtx, gateFinished := observability.StartStage(ctx, "runtime_status")
	gateCtx, done, err := s.policyRuntimeRequest(gateCtx, access.OwnerResource)
	if done != nil {
		defer func() { query.Finish(); done() }()
	}
	gateFinished(err)
	if err != nil {
		accessFinished(err)
		fail(err, sharedAccess)
		return
	}
	ctx = runtime.MarkRuntimeReady(ctx, access.OwnerResource)
	task, err := s.resolveTask(ctx, access.OwnerResource, id)
	accessFinished(err)
	if errors.Is(err, sql.ErrNoRows) {
		if !sharedAccess && !s.navigationSeedReady(access.OwnerResource) {
			reason = "navigation_not_ready"
			outcome = runtime.ErrRuntimeUnavailable
			respond(http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable", "reason": reason})
		} else {
			reason = "task_not_found"
			respond(http.StatusNotFound, map[string]string{"error": reason})
		}
		return
	}
	if err != nil {
		fail(err, sharedAccess)
		return
	}
	if _, ok := s.agent.(runtime.TaskAttachmentStore); !ok {
		reason = "attachments_unavailable"
		outcome = runtime.ErrRuntimeUnavailable
		respond(http.StatusServiceUnavailable, map[string]string{"error": reason})
		return
	}
	ref := runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, OwnerUsername: access.OwnerUsername}
	policy := runtime.LegacyAttachmentPolicy("legacy")
	if reader, ok := s.agent.(runtime.AttachmentPolicyReader); ok {
		probeCtx, probed := observability.StartStage(ctx, "attachment_policy")
		policy, err = reader.TaskAttachmentPolicy(probeCtx, access.OwnerResource, ref)
		probed(err)
		if errors.Is(err, runtime.ErrRuntimeEngineMismatch) {
			outcome, reason = err, "runtime_engine_mismatch"
			respond(http.StatusConflict, map[string]string{"error": reason})
			return
		}
		if err != nil {
			fail(err, true)
			return
		}
	}
	if policy.State == "unconfirmed" && policy.Reason == "" {
		policy.Reason = "attachment_policy_unavailable"
	}
	if policy.Reason != "" {
		reason = policy.Reason
	}
	respond(http.StatusOK, policy)
}
