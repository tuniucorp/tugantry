package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/config"
	"tugantry/backend/internal/workspace"
)

func builtinServer(t *testing.T, llmURL string) *Server {
	t.Helper()
	store, err := workspace.Open(filepath.Join(t.TempDir(), "builtin-http.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return New(config.Config{
		Environment:              "local",
		PublicURL:                "http://tugantry.test",
		FrontendURL:              "http://tugantry.test",
		AuthMode:                 "builtin",
		AdminUsername:            "admin",
		SessionIdle:              time.Hour,
		SessionAbsolute:          8 * time.Hour,
		RuntimeMode:              "echo",
		LiteLLMBaseURL:           llmURL,
		LiteLLMAPIKey:            "sk-direct-test-key",
		LiteLLMModels:            []string{"deepseek-chat", "qwen2.5:72b"},
		AllowPrivateLLMEndpoints: true,
		CompanyDefaultModel:      "deepseek-chat",
		GoalEvaluationModel:      "deepseek-chat",
	}, nil, &fakeAgent{}, store)
}

func jsonRequest(t *testing.T, s *Server, method, path string, body any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, "http://tugantry.test"+path, &buf)
	req.Header.Set("Origin", "http://tugantry.test")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestBuiltinAuthSetupLoginAdminCRUDAndCustomModels(t *testing.T) {
	s := builtinServer(t, "http://ollama.local:11434/v1")

	// Before setup, needsSetup is true.
	modeRec := jsonRequest(t, s, http.MethodGet, "/api/v1/auth/mode", nil)
	if modeRec.Code != http.StatusOK || !strings.Contains(modeRec.Body.String(), `"needsSetup":true`) {
		t.Fatalf("mode before setup: status=%d body=%s", modeRec.Code, modeRec.Body.String())
	}

	// Setup first admin user.
	setupRec := jsonRequest(t, s, http.MethodPost, "/api/v1/auth/setup", map[string]string{
		"username":    "admin",
		"password":    "admin-pass-123",
		"displayName": "Site Admin",
		"email":       "admin@example.test",
	})
	if setupRec.Code != http.StatusOK {
		t.Fatalf("setup admin: status=%d body=%s", setupRec.Code, setupRec.Body.String())
	}
	var adminCookie *http.Cookie
	for _, c := range setupRec.Result().Cookies() {
		if c.Name == "tugantry_session" {
			adminCookie = c
		}
	}
	if adminCookie == nil {
		t.Fatal("missing session cookie on setup")
	}

	// Repeating setup fails closed with 409 Conflict.
	repeatSetup := jsonRequest(t, s, http.MethodPost, "/api/v1/auth/setup", map[string]string{
		"username": "attacker",
		"password": "attacker-pass-123",
	})
	if repeatSetup.Code != http.StatusConflict {
		t.Fatalf("expected 409 on repeat setup, got %d", repeatSetup.Code)
	}

	// needsSetup flips to false.
	modeAfter := jsonRequest(t, s, http.MethodGet, "/api/v1/auth/mode", nil)
	if !strings.Contains(modeAfter.Body.String(), `"needsSetup":false`) {
		t.Fatalf("mode after setup: %s", modeAfter.Body.String())
	}

	// Verify /api/v1/me reports isAdmin=true and authMode=builtin.
	meRec := jsonRequest(t, s, http.MethodGet, "/api/v1/me", nil, adminCookie)
	if meRec.Code != http.StatusOK || !strings.Contains(meRec.Body.String(), `"isAdmin":true`) {
		t.Fatalf("admin me: status=%d body=%s", meRec.Code, meRec.Body.String())
	}

	// Verify custom models appear in /api/v1/models/catalog and can create tasks.
	catRec := jsonRequest(t, s, http.MethodGet, "/api/v1/models/catalog", nil, adminCookie)
	if catRec.Code != http.StatusOK || !strings.Contains(catRec.Body.String(), `"deepseek-chat"`) || !strings.Contains(catRec.Body.String(), `"qwen2.5:72b"`) {
		t.Fatalf("catalog=%d %s", catRec.Code, catRec.Body.String())
	}
	projRec := jsonRequest(t, s, http.MethodPost, "/api/v1/projects", map[string]string{"name": "Custom LLM Proj"}, adminCookie)
	if projRec.Code != http.StatusCreated || !strings.Contains(projRec.Body.String(), `"modelId":"deepseek-chat"`) {
		t.Fatalf("create project custom model: status=%d body=%s", projRec.Code, projRec.Body.String())
	}

	// Admin creates a member user; wrong password rejected; valid login succeeds.
	createRec := jsonRequest(t, s, http.MethodPost, "/api/v1/admin/users", map[string]string{
		"username":    "alice",
		"password":    "alice-secret-1",
		"displayName": "Alice",
		"role":        "member",
	}, adminCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create member: status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	badLogin := jsonRequest(t, s, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "alice",
		"password": "wrong-password",
	})
	if badLogin.Code != http.StatusUnauthorized {
		t.Fatalf("bad login: status=%d body=%s", badLogin.Code, badLogin.Body.String())
	}
	goodLogin := jsonRequest(t, s, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "alice",
		"password": "alice-secret-1",
	})
	if goodLogin.Code != http.StatusOK {
		t.Fatalf("good login: status=%d body=%s", goodLogin.Code, goodLogin.Body.String())
	}
	var aliceCookie *http.Cookie
	for _, c := range goodLogin.Result().Cookies() {
		if c.Name == "tugantry_session" {
			aliceCookie = c
		}
	}
	if aliceCookie == nil {
		t.Fatal("missing session cookie on alice login")
	}

	// Member cannot access admin user management.
	forbiddenAdmin := jsonRequest(t, s, http.MethodGet, "/api/v1/admin/users", nil, aliceCookie)
	if forbiddenAdmin.Code != http.StatusForbidden {
		t.Fatalf("member listed admin users: status=%d", forbiddenAdmin.Code)
	}

	// Admin disables alice; existing active session is immediately revoked and subsequent login returns 403.
	disabled := true
	patchRec := jsonRequest(t, s, http.MethodPatch, "/api/v1/admin/users/alice", map[string]any{"disabled": disabled}, adminCookie)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("disable member: status=%d body=%s", patchRec.Code, patchRec.Body.String())
	}
	revokedMe := jsonRequest(t, s, http.MethodGet, "/api/v1/me", nil, aliceCookie)
	if revokedMe.Code != http.StatusUnauthorized {
		t.Fatalf("disabled user existing session remained valid: status=%d body=%s", revokedMe.Code, revokedMe.Body.String())
	}
	disabledLogin := jsonRequest(t, s, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "alice",
		"password": "alice-secret-1",
	})
	if disabledLogin.Code != http.StatusForbidden {
		t.Fatalf("disabled login: status=%d body=%s", disabledLogin.Code, disabledLogin.Body.String())
	}

	// Re-enable alice, create two sessions, verify self password change revokes only the other session.
	enabled := false
	if rec := jsonRequest(t, s, http.MethodPatch, "/api/v1/admin/users/alice", map[string]any{"disabled": enabled}, adminCookie); rec.Code != http.StatusOK {
		t.Fatalf("re-enable member: status=%d body=%s", rec.Code, rec.Body.String())
	}
	loginA := jsonRequest(t, s, http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "alice", "password": "alice-secret-1"})
	loginB := jsonRequest(t, s, http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "alice", "password": "alice-secret-1"})
	var aliceSessionA, aliceSessionB *http.Cookie
	for _, c := range loginA.Result().Cookies() {
		if c.Name == "tugantry_session" {
			aliceSessionA = c
		}
	}
	for _, c := range loginB.Result().Cookies() {
		if c.Name == "tugantry_session" {
			aliceSessionB = c
		}
	}
	if aliceSessionA == nil || aliceSessionB == nil {
		t.Fatal("missing session cookies on re-enabled alice logins")
	}
	pwChange := jsonRequest(t, s, http.MethodPost, "/api/v1/auth/password", map[string]string{
		"currentPassword": "alice-secret-1",
		"newPassword":     "alice-secret-2",
	}, aliceSessionA)
	if pwChange.Code != http.StatusOK {
		t.Fatalf("change password: status=%d body=%s", pwChange.Code, pwChange.Body.String())
	}
	if rec := jsonRequest(t, s, http.MethodGet, "/api/v1/me", nil, aliceSessionA); rec.Code != http.StatusOK {
		t.Fatalf("current session revoked on self password change: status=%d", rec.Code)
	}
	if rec := jsonRequest(t, s, http.MethodGet, "/api/v1/me", nil, aliceSessionB); rec.Code != http.StatusUnauthorized {
		t.Fatalf("other session remained valid after password change: status=%d", rec.Code)
	}

	// Admin cannot delete themselves.
	selfDel := jsonRequest(t, s, http.MethodDelete, "/api/v1/admin/users/admin", nil, adminCookie)
	if selfDel.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting self, got %d", selfDel.Code)
	}
	// Admin deletes member; remaining active session is immediately revoked.
	delMember := jsonRequest(t, s, http.MethodDelete, "/api/v1/admin/users/alice", nil, adminCookie)
	if delMember.Code != http.StatusOK {
		t.Fatalf("delete member: status=%d body=%s", delMember.Code, delMember.Body.String())
	}
	if rec := jsonRequest(t, s, http.MethodGet, "/api/v1/me", nil, aliceSessionA); rec.Code != http.StatusUnauthorized {
		t.Fatalf("deleted user session remained valid: status=%d", rec.Code)
	}
}
