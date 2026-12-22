package httpapi

import (
	"context"
	"errors"
	"testing"

	"tugantry/backend/internal/observability"
)

func TestModelProvisioningFailureIncludesSafeReasonAndTrace(t *testing.T) {
	ctx := observability.WithCorrelation(context.Background(), observability.Correlation{TraceID: "1234567890abcdef1234567890abcdef"})
	body := modelProvisioningFailure(ctx, "runtime_model_provisioning_unavailable", errors.New("employee LiteLLM key is blocked"))
	if body["reason"] != "model_credential_blocked" || body["traceId"] != "1234567890abcdef1234567890abcdef" || body["message"] == "" || body["error"] != "runtime_model_provisioning_unavailable" {
		t.Fatalf("unexpected failure: %v", body)
	}
}
