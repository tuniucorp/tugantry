package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"tugantry/backend/internal/runtime"
	"strings"
	"testing"
)

type imageUpdateAgent struct {
	fakeAgent
	owner   string
	calls   int
	changed bool
	err     error
}

func (a *imageUpdateAgent) UpdateRuntimeImage(_ context.Context, owner string) (bool, error) {
	a.owner = owner
	a.calls++
	return a.changed, a.err
}
func TestRuntimeImageUpdateAuthorizationAndResults(t *testing.T) {
	a := &imageUpdateAgent{}
	s := devServer(a)
	cookie := loginCookie(t, s)
	request := func(origin string, login bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://tugantry.test/api/v1/settings/agent/check-update", strings.NewReader(`{"principal":"victim","engine":"codex","image":"evil"}`))
		r.Header.Set("Origin", origin)
		if login {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	if w := request("http://tugantry.test", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauth: %d", w.Code)
	}
	if w := request("https://evil.test", true); w.Code != http.StatusForbidden {
		t.Fatalf("origin: %d", w.Code)
	}
	if a.calls != 0 {
		t.Fatal("unauthorized mutation")
	}
	if w := request("http://tugantry.test", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"updated":false`) {
		t.Fatal(w.Body.String())
	}
	if a.owner == "" || a.owner == "victim" {
		t.Fatal("trusted caller owner")
	}
	a.changed = true
	if w := request("http://tugantry.test", true); w.Code != 200 || !strings.Contains(w.Body.String(), `"updated":true`) {
		t.Fatal(w.Body.String())
	}
	a.err = runtime.ErrRuntimeBusy
	if w := request("http://tugantry.test", true); w.Code != 409 || !strings.Contains(w.Body.String(), "runtime_busy") {
		t.Fatal(w.Body.String())
	}
}
