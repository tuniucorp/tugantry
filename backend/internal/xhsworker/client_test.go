package xhsworker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/observability"
)

func TestStartAuthPropagatesOnlyTheBackendCorrelationContract(t *testing.T) {
	const traceID = "0123456789abcdef0123456789abcdef"
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/start" || r.Header.Get(observability.TraceHeader) != traceID || r.Header.Get(observability.DomainUsernameHeader) != "offline-user" {
			t.Error("initial correlation not propagated")
		}
		_, _ = w.Write([]byte(`{"state":"starting"}`))
	}))
	defer worker.Close()
	client := NewClient(worker.URL, "01234567890123456789012345678901", time.Second)
	ctx := observability.WithCorrelation(context.Background(), observability.Correlation{TraceID: traceID, Username: "offline-user"})
	if _, err := client.StartAuth(ctx, "employee"); err != nil {
		t.Fatal(err)
	}
}

func TestOptionalDiagnosticsAreValidatedWithoutChangingAuthState(t *testing.T) {
	for _, metadata := range []string{
		``,
		`,"diagnostics":{"endpoint":"qrcode_status","httpStatus":400,"upstreamCode":300015,"exceptionType":"XhsApiError","body":"private-body"}`,
		`,"diagnostics":{"endpoint":"private-url","httpStatus":"private-status","upstreamCode":"private-code","exceptionType":"private-class"}`,
		`,"diagnostics":{"httpStatus":999,"upstreamCode":1000000000}`,
		`,"diagnostics":{"upstreamCode":null}`,
		`,"diagnostics":["private-body"]`,
		`,"diagnostics":"private-body"`,
	} {
		worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"state":"failed","error":"signature_verification_failed"` + metadata + `}`))
		}))
		client := NewClient(worker.URL, "01234567890123456789012345678901", time.Second)
		status, err := client.AuthStatus(context.Background(), "employee", "")
		worker.Close()
		if err != nil || status.State != "failed" || status.Error != "signature_verification_failed" {
			t.Fatalf("optional diagnostic changed authorization: %v", err)
		}
		safe, err := json.Marshal(status.Diagnostics)
		if err != nil || strings.Contains(string(safe), "private") {
			t.Fatal("unvalidated diagnostic escaped")
		}
		if strings.Contains(metadata, `"httpStatus":400`) {
			if status.Diagnostics == nil || status.Diagnostics.HTTPStatus == nil || *status.Diagnostics.HTTPStatus != 400 || status.Diagnostics.UpstreamCode == nil || *status.Diagnostics.UpstreamCode != 300015 {
				t.Fatal("safe numeric metadata lost")
			}
		} else if status.Diagnostics != nil && status.Diagnostics.UpstreamCode != nil {
			t.Fatal("invalid code retained")
		}
	}
}

func TestClientPreservesAuthorizationFailures(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{name: "busy", status: http.StatusTooManyRequests, body: `{"error":"worker_busy"}`, want: ErrBusy},
		{name: "missing", status: http.StatusUnauthorized, body: `{"error":"not_authorized"}`, want: ErrNotAuthorized},
		{name: "invalid", status: http.StatusBadRequest, body: `{"error":"invalid_bundle"}`, want: ErrInvalidAuthorization},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			}))
			defer worker.Close()

			client := NewClient(worker.URL, "01234567890123456789012345678901", time.Second)
			_, err := client.Execute(context.Background(), ExecuteRequest{Principal: "employee-a", Argv: []string{"status"}})
			if !errors.Is(err, test.want) {
				t.Fatalf("err=%v want=%v", err, test.want)
			}
		})
	}
}

func TestAcknowledgementCarriesOnlyTheExactAttempt(t *testing.T) {
	const attempt = "12345678-1234-4234-8234-123456789012"
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var input map[string]any
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
		}
		if r.URL.Path != "/v1/auth/ack" || input["attemptId"] != attempt || input["principal"] != "employee-a" || input["retainBundle"] != false || len(input) != 3 {
			t.Error("unexpected acknowledgement contract")
		}
		_, _ = w.Write([]byte(`{"state":"authorized"}`))
	}))
	defer worker.Close()
	client := NewClient(worker.URL, "01234567890123456789012345678901", time.Second)
	if _, err := client.AckAuth(context.Background(), "employee-a", "", false); err == nil {
		t.Fatal("missing attempt must fail before sending")
	}
	status, err := client.AckAuth(context.Background(), "employee-a", attempt, false)
	if err != nil || status.State != "authorized" {
		t.Fatalf("status=%s err=%v", status.State, err)
	}
}

func TestClientDoesNotMisclassifyWorkerAuthenticationFailure(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer worker.Close()

	client := NewClient(worker.URL, "01234567890123456789012345678901", time.Second)
	_, err := client.Execute(context.Background(), ExecuteRequest{Principal: "employee-a", Argv: []string{"status"}})
	if err == nil || errors.Is(err, ErrNotAuthorized) || errors.Is(err, ErrInvalidAuthorization) {
		t.Fatalf("worker token failure must remain an infrastructure error: %v", err)
	}
}
