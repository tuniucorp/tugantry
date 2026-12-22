package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tugantry/backend/internal/auth"
)

type unavailableBrowserSessions struct {
	auth.SessionManager
	err     error
	touched bool
}

func (s *unavailableBrowserSessions) LookupSession(_ context.Context, _ string, touch bool) (auth.Session, bool, error) {
	s.touched = touch
	return auth.Session{}, false, s.err
}
func TestBrowserSessionStorageFailureIsNotAnExpiredLogin(t *testing.T) {
	for _, touch := range []bool{true, false} {
		for _, unavailable := range []bool{true, false} {
			store := &unavailableBrowserSessions{}
			if unavailable {
				store.err = errors.New("private database details")
			}
			s := &Server{sessions: store}
			req := httptest.NewRequest("GET", "/api/v1/me", nil)
			req.AddCookie(&http.Cookie{Name: "tugantry_session", Value: "existing-session"})
			rec := httptest.NewRecorder()
			if touch {
				s.require(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("unauthenticated request reached upstream") })).ServeHTTP(rec, req)
			} else {
				s.sessionStatus(rec, req)
			}
			want := http.StatusUnauthorized
			if unavailable {
				want = http.StatusServiceUnavailable
			}
			if rec.Code != want || store.touched != touch {
				t.Fatalf("code=%d want=%d touched=%v", rec.Code, want, store.touched)
			}
			if len(rec.Header().Values("Set-Cookie")) != 0 || strings.Contains(rec.Body.String(), "private") {
				t.Fatal("session cookie modified or private details leaked")
			}
			if unavailable && !strings.Contains(rec.Body.String(), "session_store_unavailable") {
				t.Fatal(rec.Body.String())
			}
		}
	}
}
