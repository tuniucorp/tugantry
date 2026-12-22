package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/workspace"
)

type qichachaHTTPAgent struct {
	*fakeAgent
	request    toolworker.Request
	calls      int
	executeErr error
	exitCode   int
	onExecute  func()
}

func (a *qichachaHTTPAgent) AuthenticateQichachaRuntime(_ context.Context, principal, token string) bool {
	return principal == "employee-a" && token == "employee-runtime-token"
}

func (a *qichachaHTTPAgent) ExecuteQichacha(_ context.Context, _ string, request toolworker.Request) (toolworker.Result, error) {
	a.calls++
	a.request = request
	if a.onExecute != nil {
		a.onExecute()
	}
	return toolworker.Result{ExitCode: a.exitCode, Stdout: `{"ok":true}`}, a.executeErr
}

func TestQichachaWorkerRouteReauthorizesAndUsesReviewedTools(t *testing.T) {
	agent := &qichachaHTTPAgent{fakeAgent: &fakeAgent{}}
	server := devServer(agent)

	read := requestQichacha(t, server, "employee-a", "employee-runtime-token", toolworker.Request{Argv: []string{"company", "get_company_registration_info", "企查查科技股份有限公司", "--json"}})
	if read.Code != http.StatusOK || agent.calls != 1 {
		t.Fatalf("reviewed read status=%d calls=%d body=%s", read.Code, agent.calls, read.Body.String())
	}
	if agent.request.Principal != "employee-a" || agent.request.Environment != nil {
		t.Fatalf("Backend did not bind trusted principal: %+v", agent.request)
	}

	unreviewed := requestQichacha(t, server, "employee-a", "employee-runtime-token", toolworker.Request{Argv: []string{"company", "new_tool", "某公司", "--json"}})
	if unreviewed.Code != http.StatusForbidden || agent.calls != 1 {
		t.Fatalf("unreviewed status=%d calls=%d body=%s", unreviewed.Code, agent.calls, unreviewed.Body.String())
	}
	override := requestQichacha(t, server, "employee-a", "employee-runtime-token", toolworker.Request{Argv: []string{"company", "get_company_registration_info", "某公司", "--authorization=stolen", "--json"}})
	if override.Code != http.StatusBadRequest || agent.calls != 1 {
		t.Fatalf("override status=%d calls=%d body=%s", override.Code, agent.calls, override.Body.String())
	}
	injected := requestQichacha(t, server, "employee-a", "employee-runtime-token", toolworker.Request{Argv: []string{"company", "get_company_registration_info", "某公司", "--json"}, Environment: map[string]string{"QICHACHA_API_KEY": "attacker"}})
	if injected.Code != http.StatusBadRequest || agent.calls != 1 {
		t.Fatalf("environment injection status=%d calls=%d body=%s", injected.Code, agent.calls, injected.Body.String())
	}
	unauthorized := requestQichacha(t, server, "employee-a", "wrong", toolworker.Request{Argv: []string{"company", "get_company_registration_info", "某公司", "--json"}})
	if unauthorized.Code != http.StatusUnauthorized || agent.calls != 1 {
		t.Fatalf("unauthorized status=%d calls=%d", unauthorized.Code, agent.calls)
	}
	u, err := server.workspace.QichachaUsage(context.Background(), "employee-a")
	if err != nil || u.Requests != 1 || u.Succeeded != 1 || u.EstimatedCostMilliCNY != 300 {
		t.Fatalf("usage=%+v err=%v", u, err)
	}
}

func TestQichachaUsageFailureClassification(t *testing.T) {
	for _, tt := range []struct {
		name                      string
		err                       error
		exitCode                  int
		requests, failed, unknown int64
	}{
		{"busy", toolworker.ErrBusy, 0, 0, 0, 0},
		{"timeout", context.DeadlineExceeded, 0, 1, 0, 1},
		{"transport", errors.New("upstream unavailable"), 0, 1, 0, 1},
		{"command", nil, 1, 1, 1, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := &qichachaHTTPAgent{fakeAgent: &fakeAgent{}, executeErr: tt.err, exitCode: tt.exitCode}
			s := devServer(a)
			requestQichacha(t, s, "employee-a", "employee-runtime-token", toolworker.Request{Argv: []string{"tender", "search_tenders", "test", "--json"}})
			u, err := s.workspace.QichachaUsage(context.Background(), "employee-a")
			if err != nil || u.Requests != tt.requests || u.Failed != tt.failed || u.Unknown != tt.unknown || u.EstimatedCostMilliCNY != 0 || u.PricedRequests != 0 {
				t.Fatalf("usage=%+v %v", u, err)
			}
		})
	}
}

func TestQichachaReceiptFailureDoesNotDispatch(t *testing.T) {
	a := &qichachaHTTPAgent{fakeAgent: &fakeAgent{}}
	s := devServer(a)
	if err := s.workspace.Close(); err != nil {
		t.Fatal(err)
	}
	r := requestQichacha(t, s, "employee-a", "employee-runtime-token", toolworker.Request{Argv: []string{"tender", "search_tenders", "test", "--json"}})
	if r.Code != http.StatusServiceUnavailable || a.calls != 0 {
		t.Fatalf("status=%d calls=%d", r.Code, a.calls)
	}
}

func TestQichachaCompletionPersistsAfterRequestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &qichachaHTTPAgent{fakeAgent: &fakeAgent{}, onExecute: cancel}
	s := devServer(a)
	r := httptest.NewRequest(http.MethodPost, "/internal/v1/qichacha/execute", bytes.NewBufferString(`{"argv":["tender","search_tenders","test","--json"]}`)).WithContext(ctx)
	r.Header.Set("X-TuGantry-Principal", "employee-a")
	r.Header.Set("Authorization", "Bearer employee-runtime-token")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	u, err := s.workspace.QichachaUsage(context.Background(), "employee-a")
	if err != nil || u.Succeeded != 1 || u.EstimatedCostMilliCNY != 300 {
		t.Fatalf("usage=%+v err=%v", u, err)
	}
}

func TestProfileQichachaUsesSessionOwner(t *testing.T) {
	s := devServer(&fakeAgent{})
	for _, owner := range []string{"alice", "bob"} {
		id, err := s.workspace.StartQichachaUsage(context.Background(), auth.ResourceKey("dev", owner), "tender", "search_tenders")
		if err != nil {
			t.Fatal(err)
		}
		if err = s.workspace.FinishQichachaUsage(context.Background(), auth.ResourceKey("dev", owner), id, "succeeded"); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/profile?resourceKey=bob", nil)
	r.AddCookie(loginCookieAs(t, s, "alice"))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	var body struct {
		Qichacha workspace.QichachaUsage `json:"qichacha"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || body.Qichacha.Requests != 1 || body.Qichacha.EstimatedCostMilliCNY != 300 {
		t.Fatalf("profile %d %+v", w.Code, body)
	}
	r = httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/profile", nil)
	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated profile=%d", w.Code)
	}
}

func requestQichacha(t *testing.T, server *Server, principal, token string, input toolworker.Request) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/internal/v1/qichacha/execute", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-TuGantry-Principal", principal)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}
