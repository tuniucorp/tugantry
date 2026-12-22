package litellm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestProvisioningFailureReportsMissingRequiredModels(t *testing.T) {
	store := &memoryStore{credential: Credential{UserID: "tugantry-resource", Key: "sk-private", Ready: true}}
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/user/info":
			_ = json.NewEncoder(w).Encode(map[string]any{"user_id": "tugantry-resource", "models": []string{"gateway-extra"}})
		case "/user/update":
			w.WriteHeader(http.StatusOK)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
	})
	err := client.EnsureUser(context.Background(), store, Principal{ResourceKey: "resource"})
	code, message := ProvisioningFailure(fmt.Errorf("initialize: %w", err))
	if code != "model_permission_missing" || !strings.Contains(message, "model-a") || strings.Contains(message, "gateway-extra") || strings.Contains(message, "sk-private") {
		t.Fatalf("code=%s message=%s", code, message)
	}
}

func TestProvisioningFailureDoesNotExposeRawErrors(t *testing.T) {
	for _, tc := range []struct{ err, errorCode string }{
		{"employee LiteLLM key is blocked", "model_credential_blocked"},
		{"pending employee LiteLLM key is expired", "model_credential_expired"},
		{"LiteLLM key owner mismatch", "model_identity_mismatch"},
		{"upstream response Bearer sk-private https://private.invalid", "model_provisioning_unavailable"},
	} {
		code, message := ProvisioningFailure(errors.New(tc.err))
		if code != tc.errorCode || strings.Contains(message, "sk-private") || strings.Contains(message, "private.invalid") {
			t.Fatalf("%s %s", code, message)
		}
	}
}
