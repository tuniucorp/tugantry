package modelproxy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
)

type mapSessionLookup map[string]auth.Principal

func (m mapSessionLookup) FindResource(resource string) (auth.Principal, bool) {
	p, ok := m[resource]
	return p, ok
}

func TestProxyStreamsSSEInjectsKeyAndEnforcesDailyBudgetAndConcurrency(t *testing.T) {
	var seenAuth, seenUser, seenPath string
	var seenTokenHeader, seenPrincipalHeader string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenUser = r.Header.Get("X-TuGantry-User")
		seenTokenHeader = r.Header.Get(HeaderRuntimeToken)
		seenPrincipalHeader = r.Header.Get(HeaderPrincipal)
		seenPath = r.URL.Path

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: {\"response\":{\"usage\":{\"total_tokens\":60}}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	sessions := mapSessionLookup{
		"rk-alice": {Subject: "sub-alice", ResourceKey: "rk-alice", Username: "alice"},
	}
	proxy, err := New(Config{
		UpstreamBaseURL:      upstream.URL + "/v1",
		RuntimeBridgeToken:   strings.Repeat("t", 32),
		StaticAPIKey:         "sk-real-upstream-secret",
		AllowedModels:        []string{"deepseek-flash"},
		UserPrefix:           "tugantry",
		MaxConcurrentPerUser: 1,
		DailyTokenBudget:     100,
		Sessions:             sessions,
		Now:                  func() time.Time { return time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	// 1. Disallowed model is rejected before hitting upstream.
	badModelReq := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/responses", strings.NewReader(`{"model":"gpt-4o"}`))
	badModelReq.Header.Set(HeaderRuntimeToken, strings.Repeat("t", 32))
	badModelReq.Header.Set(HeaderPrincipal, "rk-alice")
	badModelRec := httptest.NewRecorder()
	proxy.ServeHTTP(badModelRec, badModelReq)
	if badModelRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed model, got %d", badModelRec.Code)
	}

	// 2. Disallowed path is rejected.
	badPathReq := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/key/generate", strings.NewReader(`{"model":"deepseek-flash"}`))
	badPathReq.Header.Set(HeaderRuntimeToken, strings.Repeat("t", 32))
	badPathReq.Header.Set(HeaderPrincipal, "rk-alice")
	badPathRec := httptest.NewRecorder()
	proxy.ServeHTTP(badPathRec, badPathReq)
	if badPathRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for admin path, got %d", badPathRec.Code)
	}

	// 3. Valid request strips caller credentials, injects real key, deduplicates /v1, and records 60 tokens.
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/v1/responses", strings.NewReader(`{"model":"deepseek-flash"}`))
	req.Header.Set(HeaderRuntimeToken, strings.Repeat("t", 32))
	req.Header.Set(HeaderPrincipal, "rk-alice")
	req.Header.Set("Authorization", "Bearer fake-runtime-key")
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if seenAuth != "Bearer sk-real-upstream-secret" || seenUser != "tugantry-rk-alice" || seenPath != "/v1/responses" {
		t.Fatalf("unexpected upstream call: auth=%q user=%q path=%q", seenAuth, seenUser, seenPath)
	}
	if seenTokenHeader != "" || seenPrincipalHeader != "" {
		t.Fatalf("internal headers leaked upstream: token=%q principal=%q", seenTokenHeader, seenPrincipalHeader)
	}

	// 4. Second request brings budget over limit (60 + 60 = 120 >= 100); third request must fail 429.
	req2 := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/responses", strings.NewReader(`{"model":"deepseek-flash"}`))
	req2.Header.Set(HeaderRuntimeToken, strings.Repeat("t", 32))
	req2.Header.Set(HeaderPrincipal, "rk-alice")
	rec2 := httptest.NewRecorder()
	proxy.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("expected second request to pass while under budget, got %d", rec2.Code)
	}

	req3 := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/responses", strings.NewReader(`{"model":"deepseek-flash"}`))
	req3.Header.Set(HeaderRuntimeToken, strings.Repeat("t", 32))
	req3.Header.Set(HeaderPrincipal, "rk-alice")
	rec3 := httptest.NewRecorder()
	proxy.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 daily budget exceeded, got %d: %s", rec3.Code, rec3.Body.String())
	}

	// 5. Inactive session fails closed with 401.
	badSessReq := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/responses", strings.NewReader(`{"model":"deepseek-flash"}`))
	badSessReq.Header.Set(HeaderRuntimeToken, strings.Repeat("t", 32))
	badSessReq.Header.Set(HeaderPrincipal, "rk-logged-out")
	badSessRec := httptest.NewRecorder()
	proxy.ServeHTTP(badSessRec, badSessReq)
	if badSessRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for inactive session, got %d", badSessRec.Code)
	}
}

func TestAcquireReleaseUserSlotConcurrency(t *testing.T) {
	p, err := New(Config{
		UpstreamBaseURL:      "https://litellm.example.test/v1",
		RuntimeBridgeToken:   strings.Repeat("t", 32),
		StaticAPIKey:         "sk-key",
		MaxConcurrentPerUser: 1,
		Sessions:             mapSessionLookup{"rk": {ResourceKey: "rk"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !p.acquireUserSlot("rk") {
		t.Fatal("first slot acquisition should succeed")
	}
	if p.acquireUserSlot("rk") {
		t.Fatal("concurrent acquisition exceeding limit should fail")
	}
	p.releaseUserSlot("rk")
	if !p.acquireUserSlot("rk") {
		t.Fatal("slot acquisition after release should succeed")
	}
	_, err = p.budget.DailyModelProxyTokens(context.Background(), "user", "rk", "2026-12-22")
	if err != nil {
		t.Fatal(err)
	}
}

func TestProxyValidateTokenDynamicModelsAndAnthropicHeader(t *testing.T) {
	var seenAPIKey, seenBearer, seenPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAPIKey = r.Header.Get("x-api-key")
		seenBearer = r.Header.Get("Authorization")
		seenPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{"id":"msg_1","usage":{"input_tokens":12,"output_tokens":8}}`)
	}))
	defer upstream.Close()

	activeModels := []string{"claude-sonnet-4"}
	p, err := New(Config{
		RuntimeBridgeToken:   strings.Repeat("b", 32),
		DynamicAllowedModels: func() []string { return activeModels },
		Sessions:             mapSessionLookup{"rk-alice": {ResourceKey: "rk-alice", Username: "alice"}},
		ValidateToken: func(resourceKey, presented string) bool {
			return resourceKey == "rk-alice" && presented == "derived-alice-token"
		},
		ResolveTarget: func(_ context.Context, _ string, _ string) (TargetResolution, int, string) {
			u, _ := http.NewRequest(http.MethodPost, upstream.URL, nil)
			return TargetResolution{UpstreamBaseURL: u.URL, APIKey: "sk-ant-real", UseXAPIKey: true}, 0, ""
		},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4"}`))
	req.Header.Set(HeaderRuntimeToken, "derived-alice-token")
	req.Header.Set(HeaderPrincipal, "rk-alice")
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if seenAPIKey != "sk-ant-real" || seenBearer != "" || seenPath != "/v1/messages" {
		t.Fatalf("unexpected Anthropic forward: x-api-key=%q bearer=%q path=%q", seenAPIKey, seenBearer, seenPath)
	}

	// Dynamic model list updates take effect immediately without recreating the proxy.
	activeModels = []string{"deepseek-chat"}
	reqDisallowed := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4"}`))
	reqDisallowed.Header.Set(HeaderRuntimeToken, "derived-alice-token")
	reqDisallowed.Header.Set(HeaderPrincipal, "rk-alice")
	recDisallowed := httptest.NewRecorder()
	p.ServeHTTP(recDisallowed, reqDisallowed)
	if recDisallowed.Code != http.StatusForbidden {
		t.Fatalf("expected dynamically removed model to be forbidden, got %d", recDisallowed.Code)
	}

	// Wrong derived token fails 401.
	badToken := httptest.NewRequest(http.MethodPost, "/internal/v1/model-proxy/responses", strings.NewReader(`{"model":"deepseek-chat"}`))
	badToken.Header.Set(HeaderRuntimeToken, "wrong-token")
	badToken.Header.Set(HeaderPrincipal, "rk-alice")
	badRec := httptest.NewRecorder()
	p.ServeHTTP(badRec, badToken)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong derived token, got %d", badRec.Code)
	}
}
