package httpapi

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestFluxSubmissionFailureKeepsUnexpectedResultsUnconfirmed(t *testing.T) {
	for _, tc := range []struct {
		http   int
		reason string
		status string
		code   string
	}{
		{401, "", "failed", "authorization_denied"}, {403, "", "failed", "authorization_denied"},
		{429, "", "failed", "queue_full"}, {507, "", "failed", "scratch_full"},
		{400, "", "failed", "request_rejected"}, {409, "", "unknown", "idempotency_conflict"},
		{503, "engine_not_configured", "failed", "engine_not_configured"},
		{503, "private upstream text", "executing", "submission_unconfirmed"},
		{302, "", "executing", "submission_unconfirmed"}, {504, "", "executing", "submission_unconfirmed"},
	} {
		res := &http.Response{StatusCode: tc.http, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"` + tc.reason + `"}}`))}
		state, code := fluxSubmissionFailure(res)
		if state != tc.status || code != tc.code {
			t.Errorf("HTTP %d returned %s/%s", tc.http, state, code)
		}
	}
}
