package httpapi

import (
	"context"
	"errors"
	"strings"

	"tugantry/backend/internal/workspace"
)

// runtimeToolActor binds a Runtime-originated tool request to the active Turn
// that Backend already authorized. Runtime credentials prove which employee
// owns the Pod; the active-run record proves which employee is executing the
// exact task (including shared collaborators). Browser sessions are not an
// execution capability and may legitimately expire while an accepted Turn,
// automation request, or scheduled occurrence is still running.
func (s *Server) runtimeToolActor(ctx context.Context, ownerResource, taskID, runID string) (workspace.DirectoryUser, error) {
	owner, err := s.workspace.DirectoryUserByResourceKey(ctx, strings.TrimSpace(ownerResource))
	if strings.TrimSpace(taskID) == "" || err != nil {
		return workspace.DirectoryUser{}, errors.New("runtime tool owner or task unavailable")
	}
	activeRun, err := s.workspace.ActiveTaskRun(ctx, taskID)
	if err != nil || activeRun.ActorSubject == "" || (runID != "" && activeRun.RunID != runID) {
		return workspace.DirectoryUser{}, errors.New("runtime tool active run mismatch")
	}
	// Pi supplies the exact per-Turn run ID. Codex 0.144.4 only supports a
	// thread-scoped shell environment, so it cannot safely rotate that value on
	// every Turn. A missing run ID is therefore accepted only for an owner Turn;
	// collaborator Turns must always prove the exact active run. This prevents
	// a stale/background owner process from borrowing a collaborator's identity.
	if runID == "" && activeRun.ActorSubject != owner.Subject {
		return workspace.DirectoryUser{}, errors.New("runtime tool collaborator run ID is required")
	}
	actor, err := s.workspace.DirectoryUserBySubject(ctx, activeRun.ActorSubject)
	if err != nil || actor.ResourceKey == "" {
		return workspace.DirectoryUser{}, errors.New("runtime tool actor unavailable")
	}
	// Runtime/PVC navigation remains authoritative for restored legacy tasks, so
	// the shared control database may not contain a tasks row for an otherwise
	// valid active Turn. Prefer the indexed owner check when available, but do
	// not reject an owner Turn solely because that projection is absent.
	if _, taskErr := s.workspace.ResolveTask(ctx, owner.ResourceKey, taskID); taskErr != nil {
		// If the actor has a live shared membership, the registry still tells us
		// which employee Runtime owns the task. Never allow a collaborator's
		// Runtime token to substitute for that owner Runtime.
		if shared, sharedErr := s.workspace.ResolveSharedTask(ctx, actor.Subject, taskID); sharedErr == nil && shared.OwnerResourceKey != owner.ResourceKey {
			return workspace.DirectoryUser{}, errors.New("runtime tool task does not belong to runtime owner")
		}
	}
	if actor.Subject != owner.Subject {
		shared, sharedErr := s.workspace.ResolveSharedTask(ctx, actor.Subject, taskID)
		if sharedErr != nil || shared.OwnerResourceKey != owner.ResourceKey {
			return workspace.DirectoryUser{}, errors.New("runtime tool actor no longer has task access")
		}
	}
	return actor, nil
}
