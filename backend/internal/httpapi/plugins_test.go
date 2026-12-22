package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/plugins"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/toolworker"
)

func TestDeclaredPluginCatalogToggleAndExecution(t *testing.T) {
	var seen toolworker.Request
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/execute" || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("w", 32) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&seen); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(toolworker.Result{ExitCode: 0, Stdout: `{"ok":true}`})
	}))
	defer worker.Close()

	reg, err := plugins.LoadJSON([]byte(`[{
		"id": "erp-query",
		"name": "ERP Inventory",
		"cli": "erp",
		"description": "Query stock levels",
		"workerUrl": "`+worker.URL+`/v1/execute",
		"workerTokenEnv": "TEST_ERP_TOKEN",
		"allowedSubcommands": ["stock"]
	}]`), nil, func(k string) string {
		if k == "TEST_ERP_TOKEN" {
			return strings.Repeat("w", 32)
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}

	bridgeSecret := "bridge-secret-0123456789abcdefgh"
	cfg := config.Config{
		Environment:        "test",
		PublicURL:          "http://tugantry.test",
		FrontendURL:        "http://tugantry.test",
		AuthMode:           "dev",
		DevPrincipal:       "alice",
		SessionIdle:        time.Hour,
		SessionAbsolute:    time.Hour,
		RequestTimeout:     time.Second,
		RuntimeBridgeToken: bridgeSecret,
		LiteLLMModels:      []string{"deepseek-flash"},
		Plugins:            reg,
	}
	s := New(cfg, nil, &fakeAgent{})
	cookie := loginCookie(t, s)

	getSkills := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/skills?modelId=deepseek-flash", nil)
	getSkills.AddCookie(cookie)
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, getSkills)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"id":"erp-query"`) {
		t.Fatalf("expected declared plugin in skills catalog: status=%d body=%s", res.Code, res.Body.String())
	}

	toggle := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/skills/erp-query", strings.NewReader(`{"enabled":false}`))
	toggle.Header.Set("Origin", "http://tugantry.test")
	toggle.AddCookie(cookie)
	toggleRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(toggleRes, toggle)
	if toggleRes.Code != http.StatusOK || !strings.Contains(toggleRes.Body.String(), `"userEnabled":false`) {
		t.Fatalf("toggle failed: status=%d body=%s", toggleRes.Code, toggleRes.Body.String())
	}

	principal := auth.ResourceKey("dev", "alice")
	tok := plugins.RuntimeToken(bridgeSecret, principal, "erp-query")
	badAuth := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/plugins/erp-query/execute", strings.NewReader(`{"argv":["stock"]}`))
	badAuth.Header.Set("X-TuGantry-Principal", "bob")
	badAuth.Header.Set("Authorization", "Bearer "+tok)
	badAuthRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(badAuthRes, badAuth)
	if badAuthRes.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on principal mismatch, got %d", badAuthRes.Code)
	}

	badCmd := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/plugins/erp-query/execute", strings.NewReader(`{"argv":["drop"]}`))
	badCmd.Header.Set("X-TuGantry-Principal", principal)
	badCmd.Header.Set("Authorization", "Bearer "+tok)
	badCmdRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(badCmdRes, badCmd)
	if badCmdRes.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on disallowed subcommand, got %d", badCmdRes.Code)
	}

	good := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/plugins/erp-query/execute", strings.NewReader(`{"argv":["stock","SKU-1"]}`))
	good.Header.Set("X-TuGantry-Principal", principal)
	good.Header.Set("Authorization", "Bearer "+tok)
	goodRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(goodRes, good)
	if goodRes.Code != http.StatusOK || seen.Principal != principal || len(seen.Argv) != 2 || seen.Argv[1] != "SKU-1" {
		t.Fatalf("unexpected execute outcome: status=%d seen=%+v body=%s", goodRes.Code, seen, goodRes.Body.String())
	}

	// Ensure Skill Cataloger interface remains intact for built-ins alongside plugins.
	if !runtime.ValidSkillID("scm-git") {
		t.Fatal("expected scm-git built-in skill valid")
	}
}

func TestDeclaredPluginConfirmationGateAndDynamicAuth(t *testing.T) {
	var calls atomic.Int32
	var lastCredHeader, lastSingleCred string
	var lastArgv []string
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/status" {
			_ = json.NewEncoder(w).Encode(map[string]bool{"envConfigured": false})
			return
		}
		if r.URL.Path != "/v1/execute" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		lastCredHeader = r.Header.Get("X-TuGantry-Plugin-Credentials")
		lastSingleCred = r.Header.Get("X-TuGantry-Upstream-Credential")
		var req toolworker.Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		lastArgv = req.Argv
		_ = json.NewEncoder(w).Encode(toolworker.Result{ExitCode: 0, Stdout: `{"created":"PROJ-9"}`})
	}))
	defer worker.Close()

	reg, err := plugins.LoadJSON([]byte(`[{
		"id": "jira-sync",
		"name": "Jira Sync",
		"cli": "jira",
		"description": "Manage Jira tickets",
		"workerUrl": "`+worker.URL+`/v1/execute",
		"workerTokenEnv": "TEST_JIRA_TOKEN",
		"allowedSubcommands": ["list", "create"],
		"confirmSubcommands": ["create"],
		"auth": {
			"displayName": "Jira Workspace",
			"summary": "输入 Jira Token",
			"fields": [
				{"key": "apiToken", "label": "API Token", "type": "password"},
				{"key": "site", "label": "Site", "type": "text", "required": false}
			]
		}
	}]`), nil, func(k string) string {
		if k == "TEST_JIRA_TOKEN" {
			return strings.Repeat("j", 32)
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}

	s := devServer(&fakeAgent{})
	// Swap in test registry on fresh server with admin+dev setup via New.
	cfg := s.cfg
	cfg.Plugins = reg
	s = New(cfg, nil, &fakeAgent{}, s.workspace)
	cookie := loginCookieAs(t, s, "alice")
	principal := auth.ResourceKey("dev", "alice")
	project, err := s.workspace.CreateProject(context.Background(), principal, "Jira测试项目")
	if err != nil {
		t.Fatal(err)
	}
	taskID := project.Tasks[0].ID
	tok := plugins.RuntimeToken(cfg.RuntimeBridgeToken, principal, "jira-sync")

	// 1. Dynamic integration listing exposes plugin:jira-sync with custom fields.
	listReq := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/settings/integrations", nil)
	listReq.AddCookie(cookie)
	listRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(listRes, listReq)
	if listRes.Code != http.StatusOK || !strings.Contains(listRes.Body.String(), `"provider":"plugin:jira-sync"`) || !strings.Contains(listRes.Body.String(), `"key":"apiToken"`) {
		t.Fatalf("expected dynamic plugin auth in integrations list: status=%d body=%s", listRes.Code, listRes.Body.String())
	}

	// 2. Execute without saved credentials fails closed (403 plugin_not_authorized).
	unauthReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/plugins/jira-sync/execute", strings.NewReader(`{"argv":["list"]}`))
	unauthReq.Header.Set("X-TuGantry-Principal", principal)
	unauthReq.Header.Set("Authorization", "Bearer "+tok)
	unauthRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(unauthRes, unauthReq)
	if unauthRes.Code != http.StatusForbidden || !strings.Contains(unauthRes.Body.String(), "plugin_not_authorized") || calls.Load() != 0 {
		t.Fatalf("expected 403 plugin_not_authorized: status=%d calls=%d body=%s", unauthRes.Code, calls.Load(), unauthRes.Body.String())
	}

	// 3. Save personal credentials via dynamic PUT /api/v1/settings/integrations/plugin:jira-sync.
	putReq := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/settings/integrations/plugin:jira-sync", strings.NewReader(`{"scope":"personal","apiToken":"my-secret-jira-token","site":"jira.internal"}`))
	putReq.Header.Set("Origin", "http://tugantry.test")
	putReq.AddCookie(cookie)
	putRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(putRes, putReq)
	if putRes.Code != http.StatusOK || !strings.Contains(putRes.Body.String(), `"effectiveSource":"personal"`) {
		t.Fatalf("save personal credential failed: status=%d body=%s", putRes.Code, putRes.Body.String())
	}

	// 4. Read subcommand ("list") bypasses confirmation and receives decrypted credentials.
	listExec := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/plugins/jira-sync/execute", strings.NewReader(`{"argv":["list"]}`))
	listExec.Header.Set("X-TuGantry-Principal", principal)
	listExec.Header.Set("Authorization", "Bearer "+tok)
	listExecRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(listExecRes, listExec)
	if listExecRes.Code != http.StatusOK || calls.Load() != 1 || !strings.Contains(lastCredHeader, `"apiToken":"my-secret-jira-token"`) || lastSingleCred != "my-secret-jira-token" {
		t.Fatalf("read subcommand failed: status=%d calls=%d credHeader=%s single=%s body=%s", listExecRes.Code, calls.Load(), lastCredHeader, lastSingleCred, listExecRes.Body.String())
	}

	// 5. Confirmation-gated subcommand ("create") requires task/run context headers.
	noCtxReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/plugins/jira-sync/execute", strings.NewReader(`{"argv":["create","PROJ"]}`))
	noCtxReq.Header.Set("X-TuGantry-Principal", principal)
	noCtxReq.Header.Set("Authorization", "Bearer "+tok)
	noCtxRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(noCtxRes, noCtxReq)
	if noCtxRes.Code != http.StatusBadRequest || !strings.Contains(noCtxRes.Body.String(), "confirmation_context_required") {
		t.Fatalf("expected 400 confirmation_context_required, got %d body=%s", noCtxRes.Code, noCtxRes.Body.String())
	}

	// 6. Prepare confirmation in Turn 1 (worker must not be called).
	run1 := strings.Repeat("a", 32)
	prepReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/plugins/jira-sync/execute", strings.NewReader(`{"argv":["create","PROJ-1"]}`))
	prepReq.Header.Set("X-TuGantry-Principal", principal)
	prepReq.Header.Set("Authorization", "Bearer "+tok)
	prepReq.Header.Set("X-TuGantry-Task-Id", taskID)
	prepReq.Header.Set("X-TuGantry-Run-Id", run1)
	prepRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(prepRes, prepReq)
	if prepRes.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("prepare confirmation failed: status=%d calls=%d body=%s", prepRes.Code, calls.Load(), prepRes.Body.String())
	}
	var workerResp toolworker.Result
	_ = json.Unmarshal(prepRes.Body.Bytes(), &workerResp)
	var prepBody struct {
		PendingConfirmation bool   `json:"pendingConfirmation"`
		ConfirmationKey     string `json:"confirmationKey"`
	}
	if json.Unmarshal([]byte(workerResp.Stdout), &prepBody) != nil || !prepBody.PendingConfirmation || prepBody.ConfirmationKey == "" {
		t.Fatalf("unexpected prepared stdout: %s", workerResp.Stdout)
	}

	// 7. Same-turn confirm must fail closed (409 confirmation_requires_later_turn).
	sameTurn := `{"principal":"` + principal + `","taskId":"` + taskID + `","runId":"` + run1 + `","action":"integration_confirmation_decide","decision":"confirm","confirmationKey":"` + prepBody.ConfirmationKey + `"}`
	sameReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(sameTurn))
	sameReq.Header.Set("Authorization", "Bearer "+cfg.RuntimeBridgeToken)
	sameRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(sameRes, sameReq)
	if sameRes.Code != http.StatusConflict || !strings.Contains(sameRes.Body.String(), "confirmation_requires_later_turn") || calls.Load() != 1 {
		t.Fatalf("same-turn confirm should fail: status=%d calls=%d body=%s", sameRes.Code, calls.Load(), sameRes.Body.String())
	}

	// 8. Later-turn confirm executes once with stored argv and decrypted credentials.
	run2 := strings.Repeat("b", 32)
	confirmBody := `{"principal":"` + principal + `","taskId":"` + taskID + `","runId":"` + run2 + `","action":"integration_confirmation_decide","decision":"confirm","confirmationKey":"` + prepBody.ConfirmationKey + `"}`
	confirmReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(confirmBody))
	confirmReq.Header.Set("Authorization", "Bearer "+cfg.RuntimeBridgeToken)
	confirmRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(confirmRes, confirmReq)
	if confirmRes.Code != http.StatusOK || calls.Load() != 2 || len(lastArgv) != 2 || lastArgv[1] != "PROJ-1" || !strings.Contains(confirmRes.Body.String(), `"status":"success"`) {
		t.Fatalf("confirm execute failed: status=%d calls=%d argv=%v body=%s", confirmRes.Code, calls.Load(), lastArgv, confirmRes.Body.String())
	}

	// 9. Replay confirm in Turn 3 returns 409 conflict without re-executing worker.
	replayReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(strings.ReplaceAll(confirmBody, run2, strings.Repeat("c", 32))))
	replayReq.Header.Set("Authorization", "Bearer "+cfg.RuntimeBridgeToken)
	replayRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(replayRes, replayReq)
	if replayRes.Code != http.StatusConflict || calls.Load() != 2 {
		t.Fatalf("replay confirm should conflict without calling worker: status=%d calls=%d", replayRes.Code, calls.Load())
	}
}

func TestPluginActorIdentityDelegationAndSkillOnlyBehavior(t *testing.T) {
	var seenActorUser, seenActorEmail, seenActorSub, seenDelegated string
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/execute" || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("w", 32) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		seenActorUser = r.Header.Get("X-TuGantry-Actor-Username")
		seenActorEmail = r.Header.Get("X-TuGantry-Actor-Email")
		seenActorSub = r.Header.Get("X-TuGantry-Actor-Subject")
		seenDelegated = r.Header.Get("X-TuGantry-Delegated-Token")
		_ = json.NewEncoder(w).Encode(toolworker.Result{ExitCode: 0, Stdout: `{"ok":true}`})
	}))
	defer worker.Close()

	reg, err := plugins.Build([]plugins.Plugin{
		{
			ID:            "local-helper",
			Kind:          "skill",
			Name:          "Local Helper",
			Description:   "Skill-only helper",
			SkillMarkdown: "---\nname: local-helper\ndescription: Skill-only helper\n---\n\nRun local-computer.",
		},
		{
			ID:             "delegated-mcp",
			Name:           "Delegated MCP",
			CLI:            "dmcp",
			Description:    "Delegated enterprise MCP",
			WorkerURL:      worker.URL + "/v1/execute",
			WorkerTokenEnv: "TOK",
			Delegation: &plugins.PluginDelegationSpec{
				Audience:           "dmcp-api",
				Scope:              "dmcp-audience",
				RequiredClientRole: "dmcp-read",
			},
		},
	}, nil, func(k string) string {
		if k == "TOK" {
			return strings.Repeat("w", 32)
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}

	bridgeSecret := "bridge-secret-0123456789abcdefgh"
	cfg := config.Config{
		Environment:        "test",
		PublicURL:          "http://tugantry.test",
		FrontendURL:        "http://tugantry.test",
		AuthMode:           "dev",
		DevPrincipal:       "alice",
		SessionIdle:        time.Hour,
		SessionAbsolute:    time.Hour,
		RequestTimeout:     time.Second,
		RuntimeBridgeToken: bridgeSecret,
		OIDCClientID:       "tugantry-web",
		LiteLLMModels:      []string{"deepseek-flash"},
		Plugins:            reg,
	}
	s := New(cfg, nil, &fakeAgent{})
	cookie := loginCookie(t, s)

	// Pure-skill plugin appears in /api/v1/skills, has no worker endpoint (503).
	getSkills := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/skills?modelId=deepseek-flash", nil)
	getSkills.AddCookie(cookie)
	skillsRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(skillsRes, getSkills)
	if skillsRes.Code != http.StatusOK || !strings.Contains(skillsRes.Body.String(), `"id":"local-helper"`) {
		t.Fatalf("expected skill-only plugin in catalog: status=%d body=%s", skillsRes.Code, skillsRes.Body.String())
	}

	principal := auth.ResourceKey("dev", "alice")
	skillTok := plugins.RuntimeToken(bridgeSecret, principal, "local-helper")
	skillExec := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/plugins/local-helper/execute", strings.NewReader(`{"argv":["run"]}`))
	skillExec.Header.Set("X-TuGantry-Principal", principal)
	skillExec.Header.Set("Authorization", "Bearer "+skillTok)
	skillExecRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(skillExecRes, skillExec)
	if skillExecRes.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for skill-only plugin execution, got %d", skillExecRes.Code)
	}

	// Delegated plugin must fail closed when delegation backend/OIDC session is missing.
	dmcpTok := plugins.RuntimeToken(bridgeSecret, principal, "delegated-mcp")
	execReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/plugins/delegated-mcp/execute", strings.NewReader(`{"argv":["query"]}`))
	execReq.Header.Set("X-TuGantry-Principal", principal)
	execReq.Header.Set("Authorization", "Bearer "+dmcpTok)
	noDelRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(noDelRes, execReq)
	if noDelRes.Code != http.StatusServiceUnavailable || !strings.Contains(noDelRes.Body.String(), "plugin_delegation_unavailable") {
		t.Fatalf("expected 503 plugin_delegation_unavailable, got %d body=%s", noDelRes.Code, noDelRes.Body.String())
	}

	// Configure delegate + OIDC session -> worker receives verified actor headers + delegated token.
	alice := localDevPrincipalForConfig(cfg, "alice")
	_ = s.sessions.CreateOIDC(alice, &oauth2.Token{AccessToken: "source-token"})
	var seenPolicy auth.DelegationPolicy
	s.pluginDelegate = func(_ context.Context, p auth.Principal, src *oauth2.Token, policy auth.DelegationPolicy) (*oauth2.Token, auth.DelegatedToken, error) {
		seenPolicy = policy
		return src, auth.DelegatedToken{AccessToken: "delegated-jwt-for-" + p.Username, Expiry: time.Now().Add(5 * time.Minute)}, nil
	}
	okReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/plugins/delegated-mcp/execute", strings.NewReader(`{"argv":["query"]}`))
	okReq.Header.Set("X-TuGantry-Principal", principal)
	okReq.Header.Set("Authorization", "Bearer "+dmcpTok)
	okRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(okRes, okReq)
	if okRes.Code != http.StatusOK || seenActorUser != alice.Username || seenActorEmail != alice.Email || seenActorSub != alice.Subject || seenDelegated != "delegated-jwt-for-alice" {
		t.Fatalf("delegated execution mismatch: status=%d user=%q email=%q sub=%q tok=%q body=%s", okRes.Code, seenActorUser, seenActorEmail, seenActorSub, seenDelegated, okRes.Body.String())
	}
	if seenPolicy.Audience != "dmcp-api" || seenPolicy.AuthorizedParty != "tugantry-web" || seenPolicy.RequiredClientRole != "dmcp-read" {
		t.Fatalf("unexpected delegation policy passed: %+v", seenPolicy)
	}
}
