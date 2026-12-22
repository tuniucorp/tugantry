package httpapi

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/workspace"
)

func TestWeComFileRequiresAnExplicitSuccessReceipt(t *testing.T) {
	for _, stdout := range []string{"", "{}", "null", `{"success":false}`, `{"success":true} garbage`} {
		status, code, _ := weComFileExecutionOutcome(toolworker.Result{Stdout: stdout}, nil)
		if status != "unknown" || code != "wecom_file_result_unknown" {
			t.Fatalf("stdout=%q status=%s code=%s", stdout, status, code)
		}
	}
	status, _, code := weComFileExecutionOutcome(toolworker.Result{Stdout: `{"success":true}`}, nil)
	if status != "success" || code != 200 {
		t.Fatal(status, code)
	}
}

func TestWeComResultPersistenceSurvivesCallerCancellationButIsBounded(t *testing.T) {
	for _, fails := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		calls := 0
		update := func(ctx context.Context, op workspace.IntegrationOperation, status, handle, result, code string) error {
			calls++
			deadline, ok := ctx.Deadline()
			if ctx.Err() != nil || !ok || time.Until(deadline) > 2*time.Second {
				t.Fatal("invalid persistence context")
			}
			if status != "success" || handle != "" {
				t.Fatal("unexpected persisted outcome")
			}
			if fails {
				return errors.New("synthetic DB failure")
			}
			return nil
		}
		status, code, response := persistWeComFileOutcome(ctx, update, workspace.IntegrationOperation{}, "success", `{}`, "", http.StatusOK)
		if calls != 1 {
			t.Fatal(calls)
		}
		if fails && (status != "unknown" || code != "wecom_file_result_unknown" || response != 502) {
			t.Fatal(status, code, response)
		}
		if !fails && (status != "success" || response != 200) {
			t.Fatal(status, response)
		}
	}
}

func TestWeComResultPersistenceStopsAfterTwoSeconds(t *testing.T) {
	update := func(ctx context.Context, _ workspace.IntegrationOperation, _, _, _, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}
	started := time.Now()
	status, _, _ := persistWeComFileOutcome(context.Background(), update, workspace.IntegrationOperation{}, "success", `{}`, "", 200)
	if elapsed := time.Since(started); elapsed > 3*time.Second || status != "unknown" {
		t.Fatalf("status=%s elapsed=%s", status, elapsed)
	}
}
