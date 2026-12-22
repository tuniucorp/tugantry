package runtime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestNavigationModelMismatchRequiresModelSpecificEvidence(t *testing.T) {
	for _, tc := range []struct {
		reason   string
		mismatch bool
	}{
		{"invalid_model_id", true}, {"request_failed", false},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			probes := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				if r.URL.Path == "/v1/skills" {
					probes++
					if r.Method != "GET" || r.URL.Query().Get("modelId") != "gpt-6.2-astra" {
						t.Error("incorrect probe")
					}
					_, _ = w.Write([]byte(`{"error":"` + tc.reason + `"}`))
				}
			}))
			defer server.Close()
			b := NewBridge(server.URL, "test", time.Second)
			b.ConfigurePersonalModelResolver(func(context.Context, string) (string, string, error) { return "gpt-6.2-astra", "medium", nil })
			_, err := b.List(context.Background(), "owner")
			if err == nil || probes != 1 || errors.Is(err, ErrPersonalModelUnsupported) != tc.mismatch {
				t.Fatalf("probes=%d err=%v", probes, err)
			}
		})
	}
}
