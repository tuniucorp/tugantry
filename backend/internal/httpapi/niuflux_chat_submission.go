package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	"tugantry/backend/internal/workspace"
)

func (s *Server) runFluxSubmissions(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		batch, err := s.workspace.DueFluxSubmissions(ctx)
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "niuflux_chat_runtime", "reason", "submission_store_unavailable")
		}
		for _, item := range batch {
			if ctx.Err() != nil {
				return
			}
			if err := s.dispatchFluxSubmission(ctx, item, time.Now()); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "niuflux_chat_runtime", "operation_id", item.OperationID, "reason", "submission_store_unavailable")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Server) dispatchFluxSubmission(ctx context.Context, item workspace.FluxSubmission, now time.Time) error {
	name := "niuflux-chat/" + item.OperationID
	claim, cancelClaim := context.WithTimeout(ctx, 2*time.Second)
	holder, acquired, err := s.workspace.TryAcquireControlLease(claim, name, 2*time.Minute)
	cancelClaim()
	if err != nil {
		return err
	}
	if !acquired {
		return nil
	}
	defer s.workspace.ReleaseControlLease(ctx, name, holder)
	op, err := s.workspace.IntegrationOperation(ctx, item.Owner, item.TaskID, item.OperationID)
	if err != nil {
		return err
	}
	if op.Status != "executing" {
		return nil
	}
	due, open, err := s.workspace.FluxSubmissionSchedule(ctx, op, now)
	if err != nil {
		return err
	}
	if !due {
		return nil
	}
	var p fluxChatPayload
	if json.Unmarshal([]byte(op.PayloadJSON), &p) != nil || op.InputDigest != fluxHash([]byte(op.PayloadJSON)) {
		return s.workspace.UpdateIntegrationOperation(ctx, op, "failed", "", "", "invalid_payload")
	}
	if !open {
		return s.finishFluxSubmission(ctx, op, p, "unknown", "recovery_window_elapsed")
	}

	// Leave time to persist a deferral or a receipt after an upstream timeout.
	sendCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	token, err := s.fluxEmployeeToken(sendCtx, op.Owner)
	if err != nil {
		return s.finishFluxSubmission(ctx, op, p, "executing", "employee_authorization_required")
	}
	req, err := http.NewRequestWithContext(sendCtx, http.MethodPost, s.fluxEndpoint()+"jobs", bytes.NewReader(p.wireBody()))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", workspace.FluxChatKey(op.ID))
	attempt, err := s.workspace.StartFluxSubmissionAttempt(ctx, op)
	if err != nil {
		return err
	}
	if attempt > 1 {
		// A shorter upstream retention policy makes replay of a lost receipt unsafe.
		if _, err = fluxChatCapabilities(sendCtx, s.fluxEndpoint(), token, p.Kind); err != nil {
			return s.finishFluxSubmission(ctx, op, p, "executing", "recovery_capabilities_unavailable")
		}
	}
	res, err := fluxRequests.Do(req)
	if err != nil {
		return s.finishFluxSubmission(ctx, op, p, "executing", "submission_unconfirmed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted && res.StatusCode != http.StatusOK {
		status, code := fluxSubmissionFailure(res)
		if attempt > 1 && status == "failed" {
			status = "unknown"
		}
		return s.finishFluxSubmission(ctx, op, p, status, code)
	}
	job, err := readFluxReceipt(res, op.Owner)
	var snap fluxSnapshot
	if err != nil || json.Unmarshal(job.Snapshot, &snap) != nil || snap.Kind != p.Kind || !fluxStates[snap.State] {
		return s.finishFluxSubmission(ctx, op, p, "executing", "receipt_unconfirmed")
	}
	final, err := s.workspace.AcceptFluxChat(ctx, op, job)
	if err != nil {
		return err
	}
	slog.InfoContext(ctx, "niuflux_chat_submission", "request_id", p.RequestID, "revision", p.Revision, "operation_id", op.ID, "job_id", job.ID, "outcome", "accepted")
	logFluxChatDelivery(ctx, job.ID, final)
	return nil
}

var fluxStates = map[string]bool{
	"queued": true, "submitting": true, "running": true, "submission_unknown": true, "cancelling": true,
	"ready": true, "delivered": true, "expired": true, "failed": true, "cancelled": true,
}

func fluxSubmissionFailure(res *http.Response) (string, string) {
	switch res.StatusCode {
	case 401, 403:
		return "failed", "authorization_denied"
	case 429:
		return "failed", "queue_full"
	case 507:
		return "failed", "scratch_full"
	case 400, 413, 422:
		return "failed", "request_rejected"
	case 409:
		return "unknown", "idempotency_conflict"
	case 503:
		var response struct{ Error struct{ Message string } }
		if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&response) == nil && response.Error.Message == "engine_not_configured" {
			return "failed", "engine_not_configured"
		}
	}
	return "executing", "submission_unconfirmed"
}

func (s *Server) finishFluxSubmission(ctx context.Context, op workspace.IntegrationOperation, p fluxChatPayload, status, code string) error {
	var err error
	if status == "executing" {
		err = s.workspace.DeferFluxSubmission(ctx, op, code)
	} else {
		err = s.workspace.UpdateIntegrationOperation(ctx, op, status, "", "", code)
	}
	if err == nil && (status != "executing" || op.ErrorCode != code) {
		slog.WarnContext(ctx, "niuflux_chat_submission", "request_id", p.RequestID, "revision", p.Revision, "operation_id", op.ID, "outcome", status, "reason", code)
	}
	return err
}

func (s *Server) recordFluxDelivery(ctx context.Context, j workspace.FluxJob) error {
	final, err := s.workspace.UpdateFlux(ctx, j)
	if err == nil {
		logFluxChatDelivery(ctx, j.ID, final)
	}
	return err
}

func logFluxChatDelivery(ctx context.Context, jobID string, event workspace.FluxChatDelivery) {
	if event.RequestID != "" {
		slog.InfoContext(ctx, "niuflux_chat_delivery", "request_id", event.RequestID, "revision", event.Revision, "job_id", jobID, "outcome", event.Outcome)
	}
}
