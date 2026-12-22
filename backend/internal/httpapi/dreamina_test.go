package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/workspace"
)

func TestDreaminaReadRequestUsesAuthenticatedRuntimeAndAdapter(t *testing.T) {
	adapter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer adapter-token-01234567890123456789" {
			t.Fatal("missing adapter authentication")
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]int{"credit": 100}})
	}))
	defer adapter.Close()
	store, _ := workspace.Open(":memory:")
	defer store.Close()
	cfg := config.Config{Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test", AuthMode: "dev", DevPrincipal: "employee", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Second, RuntimeBridgeToken: "test-runtime-bridge-token-123456", DreaminaAdapterURL: adapter.URL, DreaminaAdapterToken: "adapter-token-01234567890123456789", DreaminaDailyLimit: 20}
	s := New(cfg, nil, &fakeAgent{}, store)
	owner := auth.ResourceKey("dev", "employee")
	req := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/dreamina/execute", strings.NewReader(`{"principal":"`+owner+`","argv":["user_credit"],"idempotencyKey":"read-request-0001"}`))
	req.Header.Set("Authorization", "Bearer runtime-dreamina-token")
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, req)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"credit":100`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestDreaminaPaidRequestUsesConversationalConfirmation(t *testing.T) {
	adapterCalled := make(chan struct{}, 1)
	adapter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		adapterCalled <- struct{}{}
		w.Write([]byte(`{"ok":true,"result":{"submit_id":"submit123","gen_status":"querying"}}`))
	}))
	defer adapter.Close()
	store, _ := workspace.Open(":memory:")
	defer store.Close()
	cfg := config.Config{Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test", AuthMode: "dev", DevPrincipal: "employee", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Second, RuntimeBridgeToken: "test-runtime-bridge-token-123456", DreaminaAdapterURL: adapter.URL, DreaminaAdapterToken: "adapter-token-01234567890123456789", DreaminaDailyLimit: 20}
	s := New(cfg, nil, &fakeAgent{}, store)
	owner := auth.ResourceKey("dev", "employee")
	project, err := s.workspace.CreateProject(context.Background(), owner, "即梦项目")
	if err != nil {
		t.Fatal(err)
	}
	requestBody := `{"principal":"` + owner + `","argv":["text2image","--prompt=cat"],"idempotencyKey":"paid-request-0001"}`
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/dreamina/execute", strings.NewReader(requestBody))
	request.Header.Set("Authorization", "Bearer runtime-dreamina-token")
	prepared := httptest.NewRecorder()
	s.Handler().ServeHTTP(prepared, request)
	var pending struct {
		Status          string `json:"status"`
		ConfirmationKey string `json:"confirmationKey"`
		Preview         string `json:"preview"`
	}
	if prepared.Code != http.StatusOK || json.Unmarshal(prepared.Body.Bytes(), &pending) != nil || pending.Status != "needs_confirmation" || pending.ConfirmationKey == "" || pending.Preview == "" {
		t.Fatalf("unexpected prepare status=%d body=%s", prepared.Code, prepared.Body.String())
	}
	select {
	case <-adapterCalled:
		t.Fatal("adapter called before confirmation")
	default:
	}
	confirmBody := `{"principal":"` + owner + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("a", 32) + `","action":"integration_confirmation_decide","decision":"confirm","confirmationKey":"` + pending.ConfirmationKey + `"}`
	confirm := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(confirmBody))
	confirm.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	confirmResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(confirmResponse, confirm)
	if confirmResponse.Code != 200 {
		t.Fatalf("confirm status=%d body=%s", confirmResponse.Code, confirmResponse.Body.String())
	}
	replay := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/dreamina/execute", strings.NewReader(requestBody))
	replay.Header.Set("Authorization", "Bearer runtime-dreamina-token")
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, replay)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "submit123") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	select {
	case <-adapterCalled:
	default:
		t.Fatal("adapter was not called after confirmation")
	}
}
