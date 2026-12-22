package xhsworker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestXiaohongshuSMSOnlyAcceptsBoundedInputAndBoundReceipts(t *testing.T) {
	input := SMSSubmissionRequest{AuthorizationID: "00000000-0000-4000-8000-000000000001", ChallengeID: "00000000-0000-4000-8000-000000000002", SubmissionID: "00000000-0000-4000-8000-000000000003", Code: "000123"}
	for _, scenario := range []string{"valid", "foreign-id", "false-success"} {
		t.Run(scenario, func(t *testing.T) {
			var calls atomic.Int32
			worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var payload map[string]string
				if json.NewDecoder(r.Body).Decode(&payload) != nil || len(payload) != 5 || payload["principal"] != "owner" || payload["code"] != input.Code || r.URL.Path != "/v1/auth/sms" {
					t.Error("incorrect fixed SMS contract")
				}
				result := SMSSubmission{AuthorizationID: input.AuthorizationID, ChallengeID: input.ChallengeID, SubmissionID: input.SubmissionID, State: "pending"}
				if scenario == "foreign-id" {
					result.SubmissionID = input.ChallengeID
				}
				if scenario == "false-success" {
					result.State = "authorized"
				}
				_ = json.NewEncoder(w).Encode(result)
			}))
			defer worker.Close()
			client := NewClient(worker.URL, "01234567890123456789012345678901", time.Second)
			for _, code := range []string{"12345", "1234567", "abcdef", "123 56"} {
				bad := input
				bad.Code = code
				if _, err := client.SubmitSMS(context.Background(), "owner", bad); err == nil {
					t.Fatal("invalid SMS input accepted")
				}
			}
			if calls.Load() != 0 {
				t.Fatal("invalid input reached worker")
			}
			result, err := client.SubmitSMS(context.Background(), "owner", input)
			if scenario == "valid" {
				if err != nil || result.State != "pending" {
					t.Fatal("valid SMS receipt rejected")
				}
			} else if err == nil {
				t.Fatal("unbound or success-like input receipt accepted")
			}
		})
	}
}

func TestXiaohongshuSMSDoesNotForwardInputOnRedirect(t *testing.T) {
	var forwarded atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { forwarded.Store(true) }))
	defer target.Close()
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer worker.Close()
	client := NewClient(worker.URL, "01234567890123456789012345678901", time.Second)
	_, err := client.SubmitSMS(context.Background(), "owner", SMSSubmissionRequest{AuthorizationID: "00000000-0000-4000-8000-000000000001", ChallengeID: "00000000-0000-4000-8000-000000000002", SubmissionID: "00000000-0000-4000-8000-000000000003", Code: "000123"})
	if err == nil || forwarded.Load() {
		t.Fatal("SMS redirect forwarded input")
	}
}
