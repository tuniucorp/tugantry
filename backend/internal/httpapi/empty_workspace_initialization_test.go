package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

type emptyWorkspaceAgent struct {
	fakeAgent
	calls   int
	who     workspace.WorkspaceInitializationIdentity
	attempt string
	err     error
}

func (a *emptyWorkspaceAgent) InitializeEmptyWorkspace(_ context.Context, who workspace.WorkspaceInitializationIdentity, attempt string) (runtime.RuntimeStatus, error) {
	a.calls++
	a.who = who
	a.attempt = attempt
	return runtime.RuntimeStatus{State: "ready", Progress: 100, AttemptID: attempt}, a.err
}

func TestEmptyWorkspaceHTTPRequiresBrowserConsentAndTrustedIdentity(t *testing.T) {
	a := &emptyWorkspaceAgent{}
	s := devServer(a)
	cookie := loginCookie(t, s)
	attempt := strings.Repeat("b", 32)
	body := `{"attemptId":"` + attempt + `","noticeVersion":1,"confirmed":true}`
	request := func(body, origin string, loggedIn bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/runtime/initialize-empty", strings.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Authorization", "Bearer not-a-browser-session")
		if loggedIn {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	if w := request(body, "http://tugantry.test", false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := request(body, "https://evil.test", true); w.Code != 403 {
		t.Fatal(w.Code)
	}
	for _, bad := range []string{`{}`, `null`, strings.Replace(body, "true", "false", 1), strings.Replace(body, "\"noticeVersion\":1", "\"noticeVersion\":2", 1), body + `{}`, strings.Replace(body, `}`, `,"owner":"victim"}`, 1), strings.Replace(body, attempt, "invalid", 1)} {
		if w := request(bad, "http://tugantry.test", true); w.Code != 400 {
			t.Fatalf("body=%s code=%d", bad, w.Code)
		}
	}
	if a.calls != 0 {
		t.Fatal("unauthorized initialization")
	}
	if w := request(body, "http://tugantry.test", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"ready"`) {
		t.Fatal(w.Body.String())
	}
	if a.calls != 1 || a.who.Subject == "" || a.who.ResourceKey == "" || a.attempt != attempt {
		t.Fatalf("unbound identity %+v", a)
	}
	a.err = workspace.ErrWorkspaceInitializationHasData
	if w := request(body, "http://tugantry.test", true); w.Code != 409 || !strings.Contains(w.Body.String(), "workspace_initialization_has_data") {
		t.Fatal(w.Body.String())
	}
	a.err = errors.New("private file name and connection detail")
	if w := request(body, "http://tugantry.test", true); strings.Contains(w.Body.String(), "private") {
		t.Fatal("leaked raw failure")
	}
}

func TestNormalRuntimeWarmDoesNotInitializeMissingNavigation(t *testing.T) {
	a := &emptyWorkspaceAgent{fakeAgent: fakeAgent{runtimeStatus: runtime.RuntimeStatus{State: "failed", ErrorCode: "navigation_missing"}}}
	s := devServer(a)
	cookie := loginCookie(t, s)
	r := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/runtime/initialize", strings.NewReader(`{"initializeEmpty":true,"confirmed":true}`))
	r.Header.Set("Origin", "http://tugantry.test")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusAccepted || a.calls != 0 {
		t.Fatalf("normal initialize entered repair: %d %d", w.Code, a.calls)
	}
}
