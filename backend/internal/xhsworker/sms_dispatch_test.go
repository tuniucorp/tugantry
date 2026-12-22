package xhsworker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSMSDispatchPublicBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, payload, state, reason, message string
	}{
		{"accepted", `{"phase":"send","state":"accepted"}`, "accepted", "", ""},
		{"quota", `{"phase":"send","state":"rejected","reason":"daily_limit","upstreamCode":40012,"message":"Exceeded today's SMS limit."}`, "rejected", "daily_limit", "Exceeded today's SMS limit."},
		{"other-message", `{"phase":"init","state":"rejected","reason":"daily_limit","upstreamCode":40012,"message":"Another rejection"}`, "rejected", "upstream_rejected", "Another rejection"},
		{"other-code", `{"phase":"send","state":"rejected","reason":"daily_limit","upstreamCode":12345,"message":"Exceeded today's SMS limit."}`, "rejected", "upstream_rejected", "Exceeded today's SMS limit."},
		{"unsafe", `{"phase":"send","state":"rejected","reason":"upstream_rejected","upstreamCode":12,"message":"token fixturesecret"}`, "rejected", "upstream_rejected", ""},
		{"html", `{"phase":"send","state":"rejected","reason":"upstream_rejected","upstreamCode":12,"message":"<img onerror=evil>"}`, "rejected", "upstream_rejected", ""},
		{"network", `{"phase":"send","state":"unknown","reason":"network_error"}`, "unknown", "network_error", ""},
		{"invalid-type", `{"phase":"send","state":"rejected","reason":"upstream_rejected","upstreamCode":true}`, "", "", ""},
		{"init-not-accepted", `{"phase":"init","state":"accepted"}`, "", "", ""},
		{"oversized-code", `{"phase":"send","state":"rejected","reason":"upstream_rejected","upstreamCode":2147483648}`, "", "", ""},
		{"invalid-state", `{"phase":"send","state":"authorized"}`, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d SMSDispatch
			if err := json.Unmarshal([]byte(tc.payload), &d); err != nil {
				t.Fatal(err)
			}
			value := d.Public()
			if tc.state == "" {
				if value != nil {
					t.Fatal("invalid optional metadata accepted", value)
				}
				return
			}
			if value == nil || value.State != tc.state || value.Reason != tc.reason || value.Message != tc.message {
				t.Fatalf("unexpected safe summary: %#v", value)
			}
		})
	}
}

func TestSMSDispatchSurvivesMissingPictureWithoutReturningPrivateFields(t *testing.T) {
	const locator = "00000000-0000-4000-8000-000000000001"
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"authorizationId":"` + locator + `","available":false,"readOnly":true,"image":"private-picture","smsDispatch":{"phase":"send","state":"rejected","reason":"upstream_rejected","upstreamCode":12345,"message":"Fixture rejected","upstreamMessage":"private-record","code":"000123"}}`))
	}))
	defer worker.Close()
	value, err := NewClient(worker.URL, strings.Repeat("x", 32), time.Second).AuthObservation(context.Background(), "owner", locator)
	if err != nil || value.SMSDispatch == nil || value.SMSDispatch.Message != "Fixture rejected" || value.Available || value.Image != "" || value.SMSChallenge != nil {
		t.Fatal("missing picture lost the safe failure reason", err, value)
	}
	encoded, _ := json.Marshal(value)
	if strings.Contains(string(encoded), "private-") || strings.Contains(string(encoded), "000123") {
		t.Fatal("private fields entered browser response")
	}
}
