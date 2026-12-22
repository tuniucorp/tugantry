package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"tugantry/backend/internal/toolworker"
)

type gcxHTTPAgent struct {
	*fakeAgent
	executeErr error
	exitCode   int
	lastArgs   []string
}

func (a *gcxHTTPAgent) AuthenticateGCXRuntime(_ context.Context, principal, token string) bool {
	return principal == "employee-a" && token == "employee-runtime-token"
}

func (a *gcxHTTPAgent) ExecuteGCX(_ context.Context, _ string, request toolworker.Request) (toolworker.Result, error) {
	a.lastArgs = append([]string(nil), request.Argv...)
	if a.executeErr != nil {
		return toolworker.Result{}, a.executeErr
	}
	return toolworker.Result{ExitCode: a.exitCode, Stdout: `{"status":"ok"}`}, nil
}

func TestGCXWorkerRouteAuthenticatesAndValidatesCommands(t *testing.T) {
	agent := &gcxHTTPAgent{fakeAgent: &fakeAgent{}}
	server := devServer(agent)

	unauthorized := requestGCX(t, server, "employee-a", "wrong-token", `{"argv":["config","check"]}`)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", unauthorized.Code)
	}

	forbiddenCmd := requestGCX(t, server, "employee-a", "employee-runtime-token", `{"argv":["login"]}`)
	if forbiddenCmd.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for login, got %d %s", forbiddenCmd.Code, forbiddenCmd.Body.String())
	}

	forbiddenFlag := requestGCX(t, server, "employee-a", "employee-runtime-token", `{"argv":["dashboards","list","--server=http://evil"]}`)
	if forbiddenFlag.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for --server flag, got %d %s", forbiddenFlag.Code, forbiddenFlag.Body.String())
	}

	injectedEnv := requestGCX(t, server, "employee-a", "employee-runtime-token", `{"argv":["config","check"],"environment":{"GRAFANA_TOKEN":"evil"}}`)
	if injectedEnv.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for caller environment injection, got %d %s", injectedEnv.Code, injectedEnv.Body.String())
	}

	ok := requestGCX(t, server, "employee-a", "employee-runtime-token", `{"argv":["alert","rules","list","-o","json"]}`)
	if ok.Code != http.StatusOK || len(agent.lastArgs) != 5 {
		t.Fatalf("expected 200, got %d args=%v body=%s", ok.Code, agent.lastArgs, ok.Body.String())
	}

	for _, tc := range []struct {
		err  error
		want int
		code string
	}{
		{err: toolworker.ErrUnavailable, want: http.StatusServiceUnavailable, code: "gcx_unavailable"},
		{err: toolworker.ErrBusy, want: http.StatusTooManyRequests, code: "gcx_busy"},
		{err: &toolworker.WorkerError{StatusCode: http.StatusForbidden, Code: "grafana_not_authorized"}, want: http.StatusForbidden, code: "grafana_not_authorized"},
		{err: errors.New("boom"), want: http.StatusBadGateway, code: "gcx_failed"},
	} {
		a := &gcxHTTPAgent{fakeAgent: &fakeAgent{}, executeErr: tc.err}
		srv := devServer(a)
		rec := requestGCX(t, srv, "employee-a", "employee-runtime-token", `{"argv":["config","check"]}`)
		if rec.Code != tc.want {
			t.Fatalf("err=%v got=%d want=%d body=%s", tc.err, rec.Code, tc.want, rec.Body.String())
		}
		var body map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body["error"] != tc.code {
			t.Fatalf("err=%v got error=%q want %q", tc.err, body["error"], tc.code)
		}
	}
}

func requestGCX(t *testing.T, server *Server, principal, token, rawJSON string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/gcx/execute", bytes.NewBufferString(rawJSON))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-TuGantry-Principal", principal)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	return rec
}
