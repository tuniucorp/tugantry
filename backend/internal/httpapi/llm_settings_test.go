package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func sessionCookieFromRec(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == "tugantry_session" {
			return c
		}
	}
	t.Fatalf("missing session cookie in response: %s", rec.Body.String())
	return nil
}

func TestSystemLLMSettingsDevLifecycleAndCatalogReload(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "tugantry.db")
	store, err := workspace.Open(dbPath)
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	defer store.Close()

	agent, err := runtime.NewEcho(t.TempDir(), "http://127.0.0.1:8080/files")
	if err != nil {
		t.Fatalf("new echo agent: %v", err)
	}
	cfg := config.Config{
		Environment:     "local",
		PublicURL:       "http://tugantry.test",
		FrontendURL:     "http://tugantry.test",
		AuthMode:        "dev",
		DevPrincipal:    "employee",
		RuntimeMode:     "echo",
		SessionIdle:     time.Hour,
		SessionAbsolute: time.Hour,
		RequestTimeout:  time.Minute,
		DatabasePath:    dbPath,
	}
	srv := New(cfg, nil, agent, store)
	loginRec := jsonRequest(t, srv, http.MethodGet, "/api/v1/auth/login", nil)
	cookie := sessionCookieFromRec(t, loginRec)

	getRec := jsonRequest(t, srv, http.MethodGet, "/api/v1/settings/llm", nil, cookie)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on initial GET /api/v1/settings/llm, got %d: %s", getRec.Code, getRec.Body.String())
	}
	var initial struct {
		Configured   bool     `json:"configured"`
		Source       string   `json:"source"`
		RuntimeMode  string   `json:"runtimeMode"`
		CanConfigure bool     `json:"canConfigure"`
		Provider     string   `json:"provider"`
		BaseURL      string   `json:"baseUrl"`
		ModelID      string   `json:"modelId"`
		Models       []string `json:"models"`
		MaskedAPIKey string   `json:"maskedApiKey"`
	}
	if err := json.NewDecoder(getRec.Body).Decode(&initial); err != nil {
		t.Fatalf("decode initial GET response: %v", err)
	}
	if initial.Configured || initial.Source != "none" || !initial.CanConfigure || initial.RuntimeMode != "echo" {
		t.Fatalf("unexpected initial llm settings state: %+v", initial)
	}
	if initial.Provider != "deepseek" || initial.BaseURL != "https://api.deepseek.com/v1" || initial.ModelID != "deepseek-flash" {
		t.Fatalf("unexpected initial deepseek defaults: %+v", initial)
	}

	// Unsupported provider (e.g. anthropic/claude) is rejected cleanly.
	anthropicRec := jsonRequest(t, srv, http.MethodPut, "/api/v1/settings/llm", map[string]any{
		"provider": "anthropic",
		"apiKey":   "sk-ant-test-1234567890",
	}, cookie)
	if anthropicRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting unsupported anthropic provider, got %d: %s", anthropicRec.Code, anthropicRec.Body.String())
	}

	// Private URLs are rejected when AllowPrivateLLMEndpoints is false.
	badRec := jsonRequest(t, srv, http.MethodPut, "/api/v1/settings/llm", map[string]any{
		"provider": "openai-compatible",
		"baseUrl":  "http://127.0.0.1:11434/v1",
		"modelId":  "qwen2.5:72b",
		"apiKey":   "sk-test-1234567890",
	}, cookie)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting private LLM baseUrl, got %d: %s", badRec.Code, badRec.Body.String())
	}

	// Saving DeepSeek API key persists encrypted state and hot-reloads liteLLM + catalog.
	putRec := jsonRequest(t, srv, http.MethodPut, "/api/v1/settings/llm", map[string]any{
		"provider": "deepseek",
		"apiKey":   "sk-deepseek-live-abcdef1234",
	}, cookie)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on PUT /api/v1/settings/llm, got %d: %s", putRec.Code, putRec.Body.String())
	}
	rawBody := putRec.Body.String()
	if strings.Contains(rawBody, "sk-deepseek-live-abcdef1234") {
		t.Fatalf("raw API key must never be returned in HTTP response: %s", rawBody)
	}
	if srv.liteLLMClient() == nil || srv.goalEvaluatorClient() == nil {
		t.Fatal("expected liteLLM and goalEvaluator to be hot-reloaded after saving system LLM settings")
	}

	// Dynamic models appear in /api/v1/models/catalog.
	catRec := jsonRequest(t, srv, http.MethodGet, "/api/v1/models/catalog", nil, cookie)
	if catRec.Code != http.StatusOK || !strings.Contains(catRec.Body.String(), `"deepseek-flash"`) {
		t.Fatalf("expected saved deepseek-flash model in catalog: status=%d body=%s", catRec.Code, catRec.Body.String())
	}

	// Reopening server on the same database reloads persisted key automatically.
	restarted := New(cfg, nil, agent, store)
	if restarted.liteLLMClient() == nil {
		t.Fatal("expected persisted system LLM config to reload on server restart")
	}
	restartedLogin := jsonRequest(t, restarted, http.MethodGet, "/api/v1/auth/login", nil)
	restartedCookie := sessionCookieFromRec(t, restartedLogin)
	getAfterRec := jsonRequest(t, restarted, http.MethodGet, "/api/v1/settings/llm", nil, restartedCookie)
	var reloaded struct {
		Configured   bool   `json:"configured"`
		Source       string `json:"source"`
		MaskedAPIKey string `json:"maskedApiKey"`
	}
	if err := json.NewDecoder(getAfterRec.Body).Decode(&reloaded); err != nil {
		t.Fatalf("decode reloaded response: %v", err)
	}
	if !reloaded.Configured || reloaded.Source != "database" || reloaded.MaskedAPIKey != "sk-d...1234" {
		t.Fatalf("unexpected reloaded settings: %+v", reloaded)
	}
}

func TestSystemLLMSettingsBuiltinAdminGateAndBridgePush(t *testing.T) {
	var mu sync.Mutex
	var pushed []runtime.SystemLLMConfig
	bridgeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/llm-config" && r.Method == http.MethodPost {
			if r.Header.Get("Authorization") != "Bearer bridge-secret-token-1234" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var body runtime.SystemLLMConfig
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			pushed = append(pushed, body)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		if r.URL.Path == "/readyz" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true,"engine":"pi","active":0,"queued":0}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer bridgeServer.Close()

	store, err := workspace.Open(filepath.Join(t.TempDir(), "builtin-llm.db"))
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	defer store.Close()

	bridge := runtime.NewBridge(bridgeServer.URL, "bridge-secret-token-1234", 5*time.Second)
	cfg := config.Config{
		Environment:              "local",
		PublicURL:                "http://tugantry.test",
		FrontendURL:              "http://tugantry.test",
		AuthMode:                 "builtin",
		AdminUsername:            "admin",
		RuntimeMode:              "bridge",
		RuntimeBridgeURL:         bridgeServer.URL,
		RuntimeBridgeToken:       "bridge-secret-token-1234",
		SessionSecret:            strings.Repeat("s", 32),
		AllowPrivateLLMEndpoints: true,
		SessionIdle:              time.Hour,
		SessionAbsolute:          time.Hour,
		RequestTimeout:           time.Minute,
	}
	srv := New(cfg, nil, bridge, store)

	setupRec := jsonRequest(t, srv, http.MethodPost, "/api/v1/auth/setup", map[string]string{
		"username":    "admin",
		"password":    "correct-horse-battery-99",
		"displayName": "Site Admin",
		"email":       "admin@example.test",
	})
	if setupRec.Code != http.StatusOK {
		t.Fatalf("setup admin: status=%d body=%s", setupRec.Code, setupRec.Body.String())
	}
	adminCookie := sessionCookieFromRec(t, setupRec)

	createRec := jsonRequest(t, srv, http.MethodPost, "/api/v1/admin/users", map[string]string{
		"username":    "alice",
		"password":    "alice-password-123",
		"displayName": "Alice",
		"role":        "member",
	}, adminCookie)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create member: status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	loginRec := jsonRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "alice",
		"password": "alice-password-123",
	})
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login member: status=%d body=%s", loginRec.Code, loginRec.Body.String())
	}
	aliceCookie := sessionCookieFromRec(t, loginRec)

	// Member sees canConfigure=false and cannot update system LLM settings.
	memberGet := jsonRequest(t, srv, http.MethodGet, "/api/v1/settings/llm", nil, aliceCookie)
	if memberGet.Code != http.StatusOK || !strings.Contains(memberGet.Body.String(), `"canConfigure":false`) {
		t.Fatalf("expected member GET canConfigure=false, got %d: %s", memberGet.Code, memberGet.Body.String())
	}
	userRec := jsonRequest(t, srv, http.MethodPut, "/api/v1/settings/llm", map[string]any{
		"provider": "deepseek",
		"apiKey":   "sk-user-attempt-1234",
	}, aliceCookie)
	if userRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin user, got %d: %s", userRec.Code, userRec.Body.String())
	}

	// Admin saves config and pushes to Bridge /v1/llm-config.
	adminRec := jsonRequest(t, srv, http.MethodPut, "/api/v1/settings/llm", map[string]any{
		"provider": "deepseek",
		"baseUrl":  "https://api.deepseek.com/v1",
		"modelId":  "deepseek-reasoner",
		"models":   []string{"deepseek-reasoner", "deepseek-chat"},
		"apiKey":   "sk-admin-key-987654321",
	}, adminCookie)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin PUT, got %d: %s", adminRec.Code, adminRec.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(pushed) != 1 || pushed[0].APIKey != "sk-admin-key-987654321" || pushed[0].ModelID != "deepseek-reasoner" {
		t.Fatalf("expected Bridge to receive live /v1/llm-config push, got %+v", pushed)
	}
}

func TestSystemLLMSettingsManagedByLiteLLMProxy(t *testing.T) {
	store, err := workspace.Open(filepath.Join(t.TempDir(), "proxy-llm.db"))
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	defer store.Close()

	var userCreated, keyCreated bool
	var createdUserID string
	litellmServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/user/info":
			if !userCreated {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"user_id":"` + createdUserID + `","models":["deepseek-flash"]}`))
		case "/user/new":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdUserID, _ = body["user_id"].(string)
			userCreated = true
			w.WriteHeader(http.StatusCreated)
		case "/key/info":
			if !keyCreated {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"info":{"user_id":"` + createdUserID + `","models":["deepseek-flash"]}}`))
		case "/key/generate":
			keyCreated = true
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer litellmServer.Close()

	cfg := config.Config{
		Environment:              "local",
		PublicURL:                "http://tugantry.test",
		FrontendURL:              "http://tugantry.test",
		AuthMode:                 "builtin",
		AdminUsername:            "admin",
		RuntimeMode:              "kubernetes",
		LLMProvider:              "litellm",
		LiteLLMBaseURL:           litellmServer.URL + "/v1",
		LiteLLMModels:            []string{"deepseek-flash"},
		LiteLLMAdminKey:          "sk-litellm-admin-secret-9876543210",
		LiteLLMUserPrefix:        "tugantry",
		AllowPrivateLLMEndpoints: true,
		SessionSecret:            strings.Repeat("s", 32),
		SessionIdle:              time.Hour,
		SessionAbsolute:          time.Hour,
		RequestTimeout:           time.Minute,
	}
	srv := New(cfg, nil, &fakeAgent{}, store)

	setupRec := jsonRequest(t, srv, http.MethodPost, "/api/v1/auth/setup", map[string]string{
		"username":    "admin",
		"password":    "correct-horse-battery-99",
		"displayName": "Site Admin",
		"email":       "admin@example.test",
	})
	if setupRec.Code != http.StatusOK {
		t.Fatalf("builtin setup: status=%d body=%s", setupRec.Code, setupRec.Body.String())
	}
	cookie := sessionCookieFromRec(t, setupRec)

	getRec := jsonRequest(t, srv, http.MethodGet, "/api/v1/settings/llm", nil, cookie)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/settings/llm failed: status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	var got struct {
		Configured     bool   `json:"configured"`
		Source         string `json:"source"`
		ManagedByProxy bool   `json:"managedByProxy"`
		Provider       string `json:"provider"`
		BaseURL        string `json:"baseUrl"`
		ModelID        string `json:"modelId"`
		MaskedAPIKey   string `json:"maskedApiKey"`
	}
	if err := json.NewDecoder(getRec.Body).Decode(&got); err != nil {
		t.Fatalf("decode GET /api/v1/settings/llm: %v", err)
	}
	if !got.Configured || !got.ManagedByProxy || got.Source != "env" || got.Provider != "litellm" || got.BaseURL != litellmServer.URL+"/v1" || got.MaskedAPIKey != "" {
		t.Fatalf("unexpected managed proxy settings payload: %+v", got)
	}
	if strings.Contains(getRec.Body.String(), "9876543210") {
		t.Fatalf("expected LITELLM_ADMIN_KEY never to be exposed in GET response: %s", getRec.Body.String())
	}

	putRec := jsonRequest(t, srv, http.MethodPut, "/api/v1/settings/llm", map[string]any{
		"provider": "deepseek",
		"apiKey":   "sk-override-should-fail",
	}, cookie)
	if putRec.Code != http.StatusConflict || !strings.Contains(putRec.Body.String(), `"managed_by_litellm_proxy"`) {
		t.Fatalf("expected 409 managed_by_litellm_proxy, got %d: %s", putRec.Code, putRec.Body.String())
	}
}

func TestOIDCAdminRoleAndUserDesignation(t *testing.T) {
	store, err := workspace.Open(filepath.Join(t.TempDir(), "oidc-admin.db"))
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	defer store.Close()

	cfg := config.Config{
		Environment:              "local",
		PublicURL:                "https://tugantry.example.test",
		FrontendURL:              "https://tugantry.example.test",
		AuthMode:                 "oidc",
		OIDCIssuer:               "https://sso.example.test/realms/tugantry",
		OIDCClientID:             "tugantry",
		OIDCClientSecret:         "secret",
		OIDCAdminRole:            "tugantry-admin",
		OIDCAdminUsers:           []string{"alice", "ops-lead@example.test"},
		RuntimeMode:              "bridge",
		RuntimeBridgeURL:         "http://127.0.0.1:8787",
		RuntimeBridgeToken:       "bridge-secret-token-1234",
		SessionSecret:            strings.Repeat("s", 32),
		AllowPrivateLLMEndpoints: true,
		SessionIdle:              time.Hour,
		SessionAbsolute:          time.Hour,
		RequestTimeout:           time.Minute,
	}
	srv := New(cfg, nil, &fakeAgent{}, store)

	cases := []struct {
		name      string
		principal auth.Principal
		wantAdmin bool
	}{
		{
			name: "custom oidc admin role",
			principal: auth.Principal{
				Issuer: cfg.OIDCIssuer, Subject: "sub-role", ResourceKey: "rk-role",
				Username: "role-admin", DisplayName: "Role Admin", Email: "role@example.test", Roles: []string{"tugantry-user", "tugantry-admin"},
			},
			wantAdmin: true,
		},
		{
			name: "designated admin by username",
			principal: auth.Principal{
				Issuer: cfg.OIDCIssuer, Subject: "sub-alice", ResourceKey: "rk-alice",
				Username: "Alice", DisplayName: "Alice", Email: "alice@example.test", Roles: []string{"tugantry-user"},
			},
			wantAdmin: true,
		},
		{
			name: "designated admin by email",
			principal: auth.Principal{
				Issuer: cfg.OIDCIssuer, Subject: "sub-ops", ResourceKey: "rk-ops",
				Username: "ops", DisplayName: "Ops Lead", Email: "OPS-Lead@example.test", Roles: []string{"employee"},
			},
			wantAdmin: true,
		},
		{
			name: "regular member without admin role or user match",
			principal: auth.Principal{
				Issuer: cfg.OIDCIssuer, Subject: "sub-bob", ResourceKey: "rk-bob",
				Username: "bob", DisplayName: "Bob", Email: "bob@example.test", Roles: []string{"tugantry-user"},
			},
			wantAdmin: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := srv.ensureDirectoryUser(t.Context(), directoryUser(tc.principal)); err != nil {
				t.Fatalf("seed directory user: %v", err)
			}
			sid := srv.sessions.Create(tc.principal)
			cookie := &http.Cookie{Name: "tugantry_session", Value: sid}

			meRec := jsonRequest(t, srv, http.MethodGet, "/api/v1/me", nil, cookie)
			if meRec.Code != http.StatusOK {
				t.Fatalf("GET /api/v1/me failed: %d %s", meRec.Code, meRec.Body.String())
			}
			var meBody struct {
				IsAdmin bool `json:"isAdmin"`
			}
			if err := json.NewDecoder(meRec.Body).Decode(&meBody); err != nil {
				t.Fatal(err)
			}
			if meBody.IsAdmin != tc.wantAdmin {
				t.Fatalf("/api/v1/me isAdmin=%v want=%v body=%s", meBody.IsAdmin, tc.wantAdmin, meRec.Body.String())
			}

			settingsRec := jsonRequest(t, srv, http.MethodGet, "/api/v1/settings/llm", nil, cookie)
			if settingsRec.Code != http.StatusOK {
				t.Fatalf("GET /api/v1/settings/llm failed: %d %s", settingsRec.Code, settingsRec.Body.String())
			}
			var settingsBody struct {
				CanConfigure bool `json:"canConfigure"`
			}
			if err := json.NewDecoder(settingsRec.Body).Decode(&settingsBody); err != nil {
				t.Fatal(err)
			}
			if settingsBody.CanConfigure != tc.wantAdmin {
				t.Fatalf("/api/v1/settings/llm canConfigure=%v want=%v", settingsBody.CanConfigure, tc.wantAdmin)
			}

			if !tc.wantAdmin {
				putRec := jsonRequest(t, srv, http.MethodPut, "/api/v1/settings/llm", map[string]any{
					"provider": "deepseek",
					"apiKey":   "sk-forbidden-1234",
				}, cookie)
				if putRec.Code != http.StatusForbidden {
					t.Fatalf("expected 403 for non-admin OIDC user, got %d: %s", putRec.Code, putRec.Body.String())
				}
			}
		})
	}
}

type mockProxyModel struct {
	ID      string
	Name    string
	Target  string
	APIBase string
	APIKey  string
	DBModel bool
}

func newManagedLiteLLMMock(t *testing.T, adminKey string, initial []mockProxyModel) (*httptest.Server, *[]mockProxyModel, *[]string, *int, *int) {
	t.Helper()
	var mu sync.Mutex
	models := append([]mockProxyModel(nil), initial...)
	var deletedIDs []string
	var usersCreated, keysGenerated int
	var createdUserID string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+adminKey {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/model/info":
			rows := make([]map[string]any, 0, len(models))
			for _, m := range models {
				rows = append(rows, map[string]any{
					"model_name": m.Name,
					"litellm_params": map[string]any{
						"model":    m.Target,
						"api_base": m.APIBase,
					},
					"model_info": map[string]any{
						"id":       m.ID,
						"db_model": m.DBModel,
					},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": rows})
		case "/model/new":
			var body struct {
				ModelName     string `json:"model_name"`
				LiteLLMParams struct {
					Model   string `json:"model"`
					APIBase string `json:"api_base"`
					APIKey  string `json:"api_key"`
				} `json:"litellm_params"`
				ModelInfo struct {
					ID string `json:"id"`
				} `json:"model_info"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			models = append(models, mockProxyModel{
				ID:      body.ModelInfo.ID,
				Name:    body.ModelName,
				Target:  body.LiteLLMParams.Model,
				APIBase: body.LiteLLMParams.APIBase,
				APIKey:  body.LiteLLMParams.APIKey,
				DBModel: true,
			})
			w.WriteHeader(http.StatusOK)
		case "/model/delete":
			var body struct {
				ID string `json:"id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			deletedIDs = append(deletedIDs, body.ID)
			kept := models[:0]
			for _, m := range models {
				if m.ID != body.ID {
					kept = append(kept, m)
				}
			}
			models = kept
			w.WriteHeader(http.StatusOK)
		case "/v2/user/info":
			if usersCreated == 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			names := make([]string, 0, len(models))
			for _, m := range models {
				names = append(names, m.Name)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"user_id": createdUserID, "models": names})
		case "/user/new":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdUserID, _ = body["user_id"].(string)
			usersCreated++
			w.WriteHeader(http.StatusCreated)
		case "/key/info":
			if keysGenerated == 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			names := make([]string, 0, len(models))
			for _, m := range models {
				names = append(names, m.Name)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"info": map[string]any{"user_id": createdUserID, "models": names}})
		case "/key/generate":
			keysGenerated++
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server, &models, &deletedIDs, &usersCreated, &keysGenerated
}

func TestSystemLLMSettingsManagedLiteLLMOnboardingLifecycle(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "managed-onboarding.db")
	store, err := workspace.Open(dbPath)
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	defer store.Close()

	const adminKey = "sk-litellm-admin-secret-9876543210"
	litellmServer, proxyModels, deletedIDs, usersCreated, keysGenerated := newManagedLiteLLMMock(t, adminKey, nil)

	cfg := config.Config{
		Environment:              "local",
		PublicURL:                "http://tugantry.test",
		FrontendURL:              "http://tugantry.test",
		AuthMode:                 "builtin",
		AdminUsername:            "admin",
		RuntimeMode:              "kubernetes",
		LLMProvider:              "litellm",
		LiteLLMBaseURL:           litellmServer.URL + "/v1",
		LiteLLMModels:            []string{"deepseek-flash"},
		LiteLLMAdminKey:          adminKey,
		LiteLLMUserPrefix:        "tugantry",
		LiteLLMManageModels:      true,
		AllowPrivateLLMEndpoints: true,
		DatabasePath:             dbPath,
		SessionSecret:            strings.Repeat("s", 32),
		SessionIdle:              time.Hour,
		SessionAbsolute:          time.Hour,
		RequestTimeout:           time.Minute,
	}
	srv := New(cfg, nil, &fakeAgent{}, store)

	// Setup must succeed without creating premature LiteLLM users/keys before Onboarding.
	setupRec := jsonRequest(t, srv, http.MethodPost, "/api/v1/auth/setup", map[string]string{
		"username":    "admin",
		"password":    "correct-horse-battery-99",
		"displayName": "Site Admin",
		"email":       "admin@example.test",
	})
	if setupRec.Code != http.StatusOK {
		t.Fatalf("builtin setup failed: status=%d body=%s", setupRec.Code, setupRec.Body.String())
	}
	if *usersCreated != 0 || *keysGenerated != 0 {
		t.Fatalf("expected LiteLLM user/key provisioning deferred before onboarding, got users=%d keys=%d", *usersCreated, *keysGenerated)
	}
	cookie := sessionCookieFromRec(t, setupRec)

	// GET /api/v1/settings/llm reports configured=false, managedByProxy=false so Web Onboarding appears.
	getRec := jsonRequest(t, srv, http.MethodGet, "/api/v1/settings/llm", nil, cookie)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/settings/llm failed: status=%d body=%s", getRec.Code, getRec.Body.String())
	}
	var initial struct {
		Configured     bool   `json:"configured"`
		Source         string `json:"source"`
		ManagedByProxy bool   `json:"managedByProxy"`
		CanConfigure   bool   `json:"canConfigure"`
		Provider       string `json:"provider"`
		BaseURL        string `json:"baseUrl"`
		ModelID        string `json:"modelId"`
	}
	if err := json.NewDecoder(getRec.Body).Decode(&initial); err != nil {
		t.Fatal(err)
	}
	if initial.Configured || initial.ManagedByProxy || !initial.CanConfigure || initial.Source != "none" {
		t.Fatalf("expected unconfigured managed onboarding state, got %+v", initial)
	}
	if initial.Provider != "deepseek" || initial.BaseURL != "https://api.deepseek.com/v1" || initial.ModelID != "deepseek-flash" {
		t.Fatalf("expected DeepSeek onboarding defaults, got %+v", initial)
	}

	// Runtime initialize rejects before Onboarding completes.
	initRec := jsonRequest(t, srv, http.MethodPost, "/api/v1/runtime/initialize", nil, cookie)
	if initRec.Code != http.StatusServiceUnavailable || !strings.Contains(initRec.Body.String(), `"runtime_model_provisioning_unavailable"`) {
		t.Fatalf("expected runtime/initialize rejected before onboarding, got %d: %s", initRec.Code, initRec.Body.String())
	}

	// Self-loop LiteLLM baseUrl must be rejected.
	loopRec := jsonRequest(t, srv, http.MethodPut, "/api/v1/settings/llm", map[string]any{
		"provider": "litellm",
		"baseUrl":  litellmServer.URL + "/v1",
		"modelId":  "deepseek-flash",
		"apiKey":   "sk-self-loop-attempt-1234",
	}, cookie)
	if loopRec.Code != http.StatusBadRequest || !strings.Contains(loopRec.Body.String(), `"invalid_base_url"`) {
		t.Fatalf("expected 400 invalid_base_url on LiteLLM self-loop, got %d: %s", loopRec.Code, loopRec.Body.String())
	}

	// Admin finishes Onboarding with DeepSeek API key.
	const onboardingKey = "sk-deepseek-onboarding-1234567890"
	putRec := jsonRequest(t, srv, http.MethodPut, "/api/v1/settings/llm", map[string]any{
		"provider": "deepseek",
		"baseUrl":  "https://api.deepseek.com/v1",
		"modelId":  "deepseek-flash",
		"models":   []string{"deepseek-flash"},
		"apiKey":   onboardingKey,
	}, cookie)
	if putRec.Code != http.StatusOK {
		t.Fatalf("onboarding PUT failed: status=%d body=%s", putRec.Code, putRec.Body.String())
	}
	if strings.Contains(putRec.Body.String(), onboardingKey) || strings.Contains(putRec.Body.String(), adminKey) {
		t.Fatalf("raw API or admin key leaked in PUT response: %s", putRec.Body.String())
	}
	if len(*proxyModels) != 1 || (*proxyModels)[0].Name != "deepseek-flash" || (*proxyModels)[0].Target != "deepseek/deepseek-chat" || (*proxyModels)[0].APIKey != onboardingKey {
		t.Fatalf("expected LiteLLM DB model registered, got %+v", *proxyModels)
	}
	if *usersCreated != 1 || *keysGenerated != 1 {
		t.Fatalf("expected admin Virtual Key provisioned after onboarding, got users=%d keys=%d", *usersCreated, *keysGenerated)
	}

	// Catalog now advertises platform litellm provider with deepseek-flash.
	catRec := jsonRequest(t, srv, http.MethodGet, "/api/v1/models/catalog", nil, cookie)
	if catRec.Code != http.StatusOK || !strings.Contains(catRec.Body.String(), `"deepseek-flash"`) || !strings.Contains(catRec.Body.String(), `"id":"litellm"`) {
		t.Fatalf("expected catalog to advertise synced platform model, got %d: %s", catRec.Code, catRec.Body.String())
	}

	// Updating model list without re-entering API key reuses stored encrypted key and replaces old deployment.
	firstID := (*proxyModels)[0].ID
	updateRec := jsonRequest(t, srv, http.MethodPut, "/api/v1/settings/llm", map[string]any{
		"provider": "deepseek",
		"baseUrl":  "https://api.deepseek.com/v1",
		"modelId":  "deepseek-reasoner",
		"models":   []string{"deepseek-reasoner", "deepseek-flash"},
	}, cookie)
	if updateRec.Code != http.StatusOK {
		t.Fatalf("keyless model update failed: status=%d body=%s", updateRec.Code, updateRec.Body.String())
	}
	if len(*deletedIDs) != 1 || (*deletedIDs)[0] != firstID || len(*proxyModels) != 2 {
		t.Fatalf("expected old DB deployment %q replaced by 2 new deployments, got deleted=%v models=%+v", firstID, *deletedIDs, *proxyModels)
	}

	// Simulate LiteLLM DB reset: backend self-heals from encrypted DB config on next GET /api/v1/settings/llm.
	*proxyModels = nil
	healRec := jsonRequest(t, srv, http.MethodGet, "/api/v1/settings/llm", nil, cookie)
	if healRec.Code != http.StatusOK || !strings.Contains(healRec.Body.String(), `"configured":true`) {
		t.Fatalf("expected healed GET /api/v1/settings/llm configured=true, got %d: %s", healRec.Code, healRec.Body.String())
	}
	if len(*proxyModels) != 2 || (*proxyModels)[0].APIKey != onboardingKey {
		t.Fatalf("expected persisted key re-synced into LiteLLM DB on reload, got %+v", *proxyModels)
	}
}

func TestSystemLLMSettingsManagedLiteLLMPreseededEnv(t *testing.T) {
	store, err := workspace.Open(filepath.Join(t.TempDir(), "managed-preseeded.db"))
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	defer store.Close()

	const adminKey = "sk-litellm-admin-secret-9876543210"
	seeded := []mockProxyModel{{
		ID:      "tugantry-seed-deepseek-flash-0",
		Name:    "deepseek-flash",
		Target:  "deepseek/deepseek-chat",
		APIBase: "https://api.deepseek.com/v1",
		APIKey:  "sk-preseeded-from-tf",
		DBModel: true,
	}}
	litellmServer, proxyModels, deletedIDs, usersCreated, keysGenerated := newManagedLiteLLMMock(t, adminKey, seeded)

	cfg := config.Config{
		Environment:              "local",
		PublicURL:                "http://tugantry.test",
		FrontendURL:              "http://tugantry.test",
		AuthMode:                 "builtin",
		AdminUsername:            "admin",
		RuntimeMode:              "kubernetes",
		LLMProvider:              "litellm",
		LiteLLMBaseURL:           litellmServer.URL + "/v1",
		LiteLLMModels:            []string{"deepseek-flash"},
		LiteLLMAdminKey:          adminKey,
		LiteLLMUserPrefix:        "tugantry",
		LiteLLMManageModels:      true,
		AllowPrivateLLMEndpoints: true,
		SessionSecret:            strings.Repeat("s", 32),
		SessionIdle:              time.Hour,
		SessionAbsolute:          time.Hour,
		RequestTimeout:           time.Minute,
	}
	srv := New(cfg, nil, &fakeAgent{}, store)

	setupRec := jsonRequest(t, srv, http.MethodPost, "/api/v1/auth/setup", map[string]string{
		"username":    "admin",
		"password":    "correct-horse-battery-99",
		"displayName": "Site Admin",
		"email":       "admin@example.test",
	})
	if setupRec.Code != http.StatusOK {
		t.Fatalf("builtin setup failed: status=%d body=%s", setupRec.Code, setupRec.Body.String())
	}
	if *usersCreated != 1 || *keysGenerated != 1 {
		t.Fatalf("expected pre-seeded proxy to provision Virtual Key during setup, got users=%d keys=%d", *usersCreated, *keysGenerated)
	}
	cookie := sessionCookieFromRec(t, setupRec)

	getRec := jsonRequest(t, srv, http.MethodGet, "/api/v1/settings/llm", nil, cookie)
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), `"configured":true`) || !strings.Contains(getRec.Body.String(), `"source":"env"`) || !strings.Contains(getRec.Body.String(), `"managedByProxy":false`) {
		t.Fatalf("expected pre-seeded GET configured=true source=env managedByProxy=false, got %d: %s", getRec.Code, getRec.Body.String())
	}

	// Admin can still rotate the pre-seeded upstream key through Web Settings.
	rotateRec := jsonRequest(t, srv, http.MethodPut, "/api/v1/settings/llm", map[string]any{
		"provider": "deepseek",
		"baseUrl":  "https://api.deepseek.com/v1",
		"modelId":  "deepseek-flash",
		"models":   []string{"deepseek-flash"},
		"apiKey":   "sk-rotated-in-settings-9999",
	}, cookie)
	if rotateRec.Code != http.StatusOK || !strings.Contains(rotateRec.Body.String(), `"source":"database"`) {
		t.Fatalf("expected admin rotation of pre-seeded model to succeed, got %d: %s", rotateRec.Code, rotateRec.Body.String())
	}
	if len(*deletedIDs) != 1 || (*deletedIDs)[0] != "tugantry-seed-deepseek-flash-0" || len(*proxyModels) != 1 || (*proxyModels)[0].APIKey != "sk-rotated-in-settings-9999" {
		t.Fatalf("expected pre-seeded deployment rotated cleanly, deleted=%v models=%+v", *deletedIDs, *proxyModels)
	}
}
