package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/config"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func issueAutomationToken(t *testing.T, server *Server, cookie *http.Cookie) string {
	return issueAutomationTokenWithBody(t, server, cookie, `{"name":"Codex VAT regression"}`)
}

func issueAutomationTokenWithBody(t *testing.T, server *Server, cookie *http.Cookie, requestBody string) string {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/settings/automation-tokens", strings.NewReader(requestBody))
	request.Header.Set("Origin", "http://tugantry.test")
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	var body struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != http.StatusCreated || !strings.HasPrefix(body.Secret, "np_vat_") {
		t.Fatalf("issue automation token status=%d body=%s err=%v", response.Code, response.Body.String(), err)
	}
	return body.Secret
}

func TestAutomationScopesCapabilitiesAndOpenAPI(t *testing.T) {
	server := devServer(&fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	cookie := loginCookie(t, server)
	readToken := issueAutomationTokenWithBody(t, server, cookie, `{"name":"read only","scopes":["runtime:read"]}`)

	capabilities := httptest.NewRecorder()
	server.Handler().ServeHTTP(capabilities, automationRequest(http.MethodGet, "http://tugantry.test/api/v1/automation/capabilities", readToken, ""))
	if capabilities.Code != http.StatusOK || !strings.Contains(capabilities.Body.String(), `"openapi":"/api/v1/automation/openapi.json"`) {
		t.Fatalf("capabilities status=%d body=%s", capabilities.Code, capabilities.Body.String())
	}
	spec := httptest.NewRecorder()
	server.Handler().ServeHTTP(spec, automationRequest(http.MethodGet, "http://tugantry.test/api/v1/automation/openapi.json", readToken, ""))
	var document map[string]any
	if spec.Code != http.StatusOK || json.Unmarshal(spec.Body.Bytes(), &document) != nil || document["openapi"] != "3.1.0" {
		t.Fatalf("openapi status=%d body=%s", spec.Code, spec.Body.String())
	}

	forbidden := httptest.NewRecorder()
	server.Handler().ServeHTTP(forbidden, automationRequest(http.MethodGet, "http://tugantry.test/api/v1/automation/projects", readToken, ""))
	if forbidden.Code != http.StatusForbidden || !strings.Contains(forbidden.Body.String(), "automation_scope_forbidden") {
		t.Fatalf("scope status=%d body=%s", forbidden.Code, forbidden.Body.String())
	}
}

func TestAutomationCreateProjectRequiresAndReplaysIdempotencyKey(t *testing.T) {
	server := devServer(&fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	token := issueAutomationToken(t, server, loginCookie(t, server))
	target := "http://tugantry.test/api/v1/automation/projects"

	missing := httptest.NewRecorder()
	server.Handler().ServeHTTP(missing, automationRequest(http.MethodPost, target, token, `{"name":"API project"}`))
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body.String(), "invalid_idempotency_key") {
		t.Fatalf("missing key status=%d body=%s", missing.Code, missing.Body.String())
	}

	firstRequest := automationRequest(http.MethodPost, target, token, `{"name":"API project"}`)
	firstRequest.Header.Set("Idempotency-Key", "project-create-001")
	first := httptest.NewRecorder()
	server.Handler().ServeHTTP(first, firstRequest)
	if first.Code != http.StatusCreated {
		t.Fatalf("first status=%d body=%s", first.Code, first.Body.String())
	}
	secondRequest := automationRequest(http.MethodPost, target, token, `{"name":"API project"}`)
	secondRequest.Header.Set("Idempotency-Key", "project-create-001")
	second := httptest.NewRecorder()
	server.Handler().ServeHTTP(second, secondRequest)
	if second.Code != first.Code || second.Body.String() != first.Body.String() || second.Header().Get("X-TuGantry-Idempotent-Replay") != "true" {
		t.Fatalf("replay status=%d header=%q body=%s", second.Code, second.Header().Get("X-TuGantry-Idempotent-Replay"), second.Body.String())
	}

	conflictingRequest := automationRequest(http.MethodPost, target, token, `{"name":"Different"}`)
	conflictingRequest.Header.Set("Idempotency-Key", "project-create-001")
	conflicting := httptest.NewRecorder()
	server.Handler().ServeHTTP(conflicting, conflictingRequest)
	if conflicting.Code != http.StatusConflict || !strings.Contains(conflicting.Body.String(), "idempotency_key_conflict") {
		t.Fatalf("conflict status=%d body=%s", conflicting.Code, conflicting.Body.String())
	}
}

func TestAutomationOpenAPIPathsAreRegisteredAndAuthenticated(t *testing.T) {
	server := devServer(&fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	var document struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(automationOpenAPI, &document); err != nil {
		t.Fatal(err)
	}
	replacer := strings.NewReplacer(
		"{projectID}", "00000000000000000000000000000000",
		"{taskID}", "00000000000000000000000000000000",
		"{runID}", "00000000000000000000000000000000",
		"{queueID}", "00000000000000000000000000000000",
		"{timerID}", "00000000000000000000000000000000",
		"{attachmentID}", "00000000000000000000000000000000",
		"{chartID}", "00000000000000000000000000000000",
		"{skillID}", "test-skill",
		"{scheduleID}", "00000000000000000000000000000000",
		"{action}", "pause",
		"{confirmationKey}", "00000000000000000000000000000000",
	)
	for path, operations := range document.Paths {
		for method := range operations {
			request := httptest.NewRequest(strings.ToUpper(method), "http://tugantry.test/api/v1/automation"+replacer.Replace(path), nil)
			response := httptest.NewRecorder()
			server.Handler().ServeHTTP(response, request)
			if response.Code != http.StatusUnauthorized {
				t.Errorf("%s %s is not protected by Automation authentication: status=%d body=%s", method, path, response.Code, response.Body.String())
			}
		}
	}
}

func automationRequest(method, target, token, body string) *http.Request {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	return request
}

func TestAutomationTokenUsesCurrentEmployeeAndExistingHandlers(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true, Provider: "litellm", ModelID: "deepseek-flash"}}
	server := devServer(agent)
	aliceCookie := loginCookieAs(t, server, "alice")
	token := issueAutomationToken(t, server, aliceCookie)

	workspaceResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(workspaceResponse, automationRequest(http.MethodGet, "http://tugantry.test/api/v1/automation/projects", token, ""))
	var navigation struct {
		Projects []struct {
			ID    string `json:"id"`
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(workspaceResponse.Body.Bytes(), &navigation); err != nil || workspaceResponse.Code != http.StatusOK || len(navigation.Projects) != 1 {
		t.Fatalf("automation projects status=%d body=%s err=%v", workspaceResponse.Code, workspaceResponse.Body.String(), err)
	}

	taskID := navigation.Projects[0].Tasks[0].ID
	runID := "0123456789abcdef0123456789abcdef"
	turnResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(turnResponse, automationRequest(http.MethodPost, "http://tugantry.test/api/v1/automation/tasks/"+taskID+"/turns", token, `{"message":"你好","runId":"`+runID+`"}`))
	if turnResponse.Code != http.StatusOK || turnResponse.Header().Get("X-TuGantry-Run-ID") != runID || !strings.Contains(turnResponse.Body.String(), "event: text_delta") || !strings.Contains(turnResponse.Body.String(), "event: done") {
		t.Fatalf("automation turn status=%d headers=%v body=%s", turnResponse.Code, turnResponse.Header(), turnResponse.Body.String())
	}
	if agent.promptPrincipal == "" || agent.promptTask.LegacyID != taskID || agent.promptTask.Actor != agent.promptPrincipal {
		t.Fatalf("automation turn did not use employee task path: principal=%q task=%+v", agent.promptPrincipal, agent.promptTask)
	}

	bobToken := issueAutomationToken(t, server, loginCookieAs(t, server, "bob"))
	otherEmployeeHistory := httptest.NewRecorder()
	server.Handler().ServeHTTP(otherEmployeeHistory, automationRequest(http.MethodGet, "http://tugantry.test/api/v1/automation/tasks/"+taskID+"/history?limit=6", bobToken, ""))
	if otherEmployeeHistory.Code != http.StatusNotFound {
		t.Fatalf("another employee accessed task status=%d body=%s", otherEmployeeHistory.Code, otherEmployeeHistory.Body.String())
	}
}

func TestAutomationTokenRevocationAndProductionFailClosed(t *testing.T) {
	server := devServer(&fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	cookie := loginCookie(t, server)
	token := issueAutomationToken(t, server, cookie)

	listRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/settings/automation-tokens", nil)
	listRequest.AddCookie(cookie)
	listResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(listResponse, listRequest)
	var listed struct {
		Tokens []struct {
			ID string `json:"id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(listResponse.Body.Bytes(), &listed); err != nil || len(listed.Tokens) != 1 {
		t.Fatalf("list tokens status=%d body=%s err=%v", listResponse.Code, listResponse.Body.String(), err)
	}
	revoke := httptest.NewRequest(http.MethodDelete, "http://tugantry.test/api/v1/settings/automation-tokens/"+listed.Tokens[0].ID, nil)
	revoke.Header.Set("Origin", "http://tugantry.test")
	revoke.AddCookie(cookie)
	revokeResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(revokeResponse, revoke)
	if revokeResponse.Code != http.StatusNoContent {
		t.Fatalf("revoke status=%d body=%s", revokeResponse.Code, revokeResponse.Body.String())
	}
	denied := httptest.NewRecorder()
	server.Handler().ServeHTTP(denied, automationRequest(http.MethodGet, "http://tugantry.test/api/v1/automation/projects", token, ""))
	if denied.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token status=%d body=%s", denied.Code, denied.Body.String())
	}

	production := New(config.Config{Environment: "production", PublicURL: "https://tugantry.example.test", FrontendURL: "https://tugantry.example.test", AuthMode: "dev"}, nil, &fakeAgent{})
	closed := httptest.NewRecorder()
	production.Handler().ServeHTTP(closed, automationRequest(http.MethodGet, "https://tugantry.example.test/api/v1/automation/projects", token, ""))
	if closed.Code != http.StatusNotFound {
		t.Fatalf("production automation status=%d body=%s", closed.Code, closed.Body.String())
	}
}

func TestAutomationBackgroundTasksAndWakeupTimerRoutes(t *testing.T) {
	server, store, principal, task := newBackgroundTaskTestServer(t)
	cookie := loginCookieAs(t, server, "alice")
	token := issueAutomationToken(t, server, cookie)

	timer, err := store.CreateTaskWakeupTimer(t.Context(), workspace.TaskWakeupTimer{
		TaskID: task.ID, Owner: principal.ResourceKey, Prompt: "automation timer",
		CancelOnEvent: "never", FireAt: time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatal(err)
	}

	res := httptest.NewRecorder()
	server.Handler().ServeHTTP(res, automationRequest(http.MethodGet, "http://tugantry.test/api/v1/automation/tasks/"+task.ID+"/background-tasks?all=true", token, ""))
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), timer.ID) || !strings.Contains(res.Body.String(), `"backgroundActive":true`) {
		t.Fatalf("GET automation background-tasks status=%d body=%s", res.Code, res.Body.String())
	}

	readOnly := issueAutomationTokenWithBody(t, server, cookie, `{"name":"read only","scopes":["workspace:read"]}`)
	denied := httptest.NewRecorder()
	server.Handler().ServeHTTP(denied, automationRequest(http.MethodDelete, "http://tugantry.test/api/v1/automation/tasks/"+task.ID+"/wakeup-timers/"+timer.ID, readOnly, ""))
	if denied.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read-only token delete, got %d body=%s", denied.Code, denied.Body.String())
	}

	delRes := httptest.NewRecorder()
	server.Handler().ServeHTTP(delRes, automationRequest(http.MethodDelete, "http://tugantry.test/api/v1/automation/tasks/"+task.ID+"/wakeup-timers/"+timer.ID, token, ""))
	if delRes.Code != http.StatusNoContent {
		t.Fatalf("DELETE automation wakeup-timer status=%d body=%s", delRes.Code, delRes.Body.String())
	}

	afterRes := httptest.NewRecorder()
	server.Handler().ServeHTTP(afterRes, automationRequest(http.MethodGet, "http://tugantry.test/api/v1/automation/tasks/"+task.ID+"/background-tasks?all=true", token, ""))
	if afterRes.Code != http.StatusOK || !strings.Contains(afterRes.Body.String(), `"pendingWakeupTimers":0`) || !strings.Contains(afterRes.Body.String(), `"canceled_by_user"`) {
		t.Fatalf("after delete background-tasks status=%d body=%s", afterRes.Code, afterRes.Body.String())
	}
}
