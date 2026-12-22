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
	"tugantry/backend/internal/modelproxy"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func TestInternalModelProxyLifecycleAndK8sTokenValidation(t *testing.T) {
	var seenAuth, seenUser, seenPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenUser = r.Header.Get("X-TuGantry-User")
		seenPath = r.URL.Path
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"response\":{\"usage\":{\"total_tokens\":42}}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer upstream.Close()

	store, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cfg := config.Config{
		Environment:              "test",
		PublicURL:                "https://tugantry.example.test",
		FrontendURL:              "https://tugantry.example.test",
		AllowedOrigins:           []string{"https://tugantry.example.test"},
		AuthMode:                 "dev",
		RuntimeMode:              "kubernetes",
		SessionSecret:            strings.Repeat("s", 32),
		SessionIdle:              time.Hour,
		SessionAbsolute:          8 * time.Hour,
		RuntimeBridgeToken:       strings.Repeat("b", 32),
		RuntimeModelProxy:        true,
		ModelProxyMaxUserTurns:   1,
		ModelProxyDailyBudget:    100,
		AllowPrivateLLMEndpoints: true,
		LLMProvider:              "deepseek",
		LiteLLMBaseURL:           upstream.URL + "/v1",
		LiteLLMModels:            []string{workspace.DefaultModelID},
		CompanyDefaultModel:      workspace.DefaultModelID,
		DeepSeekAPIKey:           "sk-backend-only-deepseek-secret",
		LiteLLMUserPrefix:        "tugantry",
	}

	echo, err := runtime.NewEcho(t.TempDir(), "http://127.0.0.1:8081")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, nil, echo, store)

	// Rebinding session store after New (matching main.go) must still resolve sessions.
	reboundSessions := auth.NewStore(time.Hour, 8*time.Hour)
	srv.UseSessionStore(reboundSessions)

	alice := localDevPrincipalForConfig(cfg, "alice")
	aliceSID := reboundSessions.Create(alice)
	bob := localDevPrincipalForConfig(cfg, "bob")
	reboundSessions.Create(bob)

	// /api/v1/me exposes modelProxyEnabled=true without exposing any API key.
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	meReq.AddCookie(&http.Cookie{Name: "tugantry_session", Value: aliceSID})
	meRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/v1/me, got %d: %s", meRec.Code, meRec.Body.String())
	}
	var meBody map[string]any
	if err := json.Unmarshal(meRec.Body.Bytes(), &meBody); err != nil {
		t.Fatal(err)
	}
	if meBody["modelProxyEnabled"] != true {
		t.Fatalf("expected modelProxyEnabled=true in /api/v1/me, got %v", meBody["modelProxyEnabled"])
	}

	aliceToken := runtime.EmployeeBridgeToken(cfg.RuntimeBridgeToken, alice.ResourceKey)
	bobToken := runtime.EmployeeBridgeToken(cfg.RuntimeBridgeToken, bob.ResourceKey)

	// Raw root bridge token must NOT work in kubernetes derived-token mode, and Bob's token cannot impersonate Alice.
	for _, tc := range []struct {
		name  string
		token string
	}{
		{"raw_root_token", cfg.RuntimeBridgeToken},
		{"cross_user_token", bobToken},
	} {
		req := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/chat/completions", strings.NewReader(`{"model":"`+workspace.DefaultModelID+`"}`))
		req.Header.Set(modelproxy.HeaderRuntimeToken, tc.token)
		req.Header.Set(modelproxy.HeaderPrincipal, alice.ResourceKey)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: expected 401, got %d: %s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// Valid derived token + active session proxies and injects backend API key.
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/chat/completions", strings.NewReader(`{"model":"`+workspace.DefaultModelID+`"}`))
	req.Header.Set(modelproxy.HeaderRuntimeToken, aliceToken)
	req.Header.Set(modelproxy.HeaderPrincipal, alice.ResourceKey)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid proxy request, got %d: %s", rec.Code, rec.Body.String())
	}
	if seenAuth != "Bearer sk-backend-only-deepseek-secret" || seenUser != "tugantry-"+alice.ResourceKey || seenPath != "/v1/chat/completions" {
		t.Fatalf("unexpected upstream request: auth=%q user=%q path=%q", seenAuth, seenUser, seenPath)
	}
	if strings.Contains(rec.Body.String(), "sk-backend-only") {
		t.Fatalf("upstream key leaked into proxy response")
	}

	// Dynamic model settings persisted to DB take effect on subsequent requests.
	saved, err := store.SaveSystemLLMConfig(context.Background(), srv.llmCodec, workspace.SystemLLMConfig{
		Provider:  "openai-compatible",
		BaseURL:   upstream.URL + "/v1",
		ModelID:   "deepseek-chat",
		Models:    []string{"deepseek-chat"},
		APIKey:    "sk-updated-db-secret-key",
		UpdatedBy: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.applySystemLLM(saved, "database"); err != nil {
		t.Fatal(err)
	}

	reqUpdated := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/responses", strings.NewReader(`{"model":"deepseek-chat"}`))
	reqUpdated.Header.Set(modelproxy.HeaderRuntimeToken, aliceToken)
	reqUpdated.Header.Set(modelproxy.HeaderPrincipal, alice.ResourceKey)
	recUpdated := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recUpdated, reqUpdated)
	if recUpdated.Code != http.StatusOK || seenAuth != "Bearer sk-updated-db-secret-key" || seenPath != "/v1/responses" {
		t.Fatalf("expected updated DB key/model to take effect, code=%d auth=%q path=%q body=%s", recUpdated.Code, seenAuth, seenPath, recUpdated.Body.String())
	}

	// PreprovisionedBridgeSecret=true accepts shared pre-provisioned bridge token.
	preStore, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = preStore.Close() })
	preCfg := cfg
	preCfg.PreprovisionedBridgeSecret = true
	preSrv := New(preCfg, nil, echo, preStore)
	preSrv.UseSessionStore(reboundSessions)
	preReq := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/chat/completions", strings.NewReader(`{"model":"`+workspace.DefaultModelID+`"}`))
	preReq.Header.Set(modelproxy.HeaderRuntimeToken, preCfg.RuntimeBridgeToken)
	preReq.Header.Set(modelproxy.HeaderPrincipal, alice.ResourceKey)
	preRec := httptest.NewRecorder()
	preSrv.Handler().ServeHTTP(preRec, preReq)
	if preRec.Code != http.StatusOK {
		t.Fatalf("expected preprovisioned bridge secret to authorize proxy request, got %d: %s", preRec.Code, preRec.Body.String())
	}
}
