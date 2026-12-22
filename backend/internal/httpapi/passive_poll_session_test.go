package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
)

type trackingBrowserSessions struct {
	*auth.Store
	touches []bool
}

func (s *trackingBrowserSessions) LookupSession(_ context.Context, id string, touch bool) (auth.Session, bool, error) {
	s.touches = append(s.touches, touch)
	if touch {
		session, ok := s.Store.Get(id)
		return session, ok, nil
	}
	session, ok := s.Store.Peek(id)
	return session, ok, nil
}

func TestPassivePollingEndpointsDoNotExtendSessionIdleLifetime(t *testing.T) {
	s := devServer(&fakeAgent{})
	tracker := &trackingBrowserSessions{Store: auth.NewStore(time.Hour, 8*time.Hour)}
	s.sessions = tracker
	principal := localDevPrincipal("alice")
	sessionID := tracker.Create(principal)
	cookie := &http.Cookie{Name: "tugantry_session", Value: sessionID}

	before, ok := tracker.Peek(sessionID)
	if !ok {
		t.Fatal("session missing")
	}
	time.Sleep(2 * time.Millisecond)

	for _, path := range []string{"/api/v1/shared-tasks", "/api/v1/shared-task-updates"} {
		tracker.touches = nil
		req := httptest.NewRequest(http.MethodGet, "http://tugantry.test"+path, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if len(tracker.touches) != 1 || tracker.touches[0] {
			t.Fatalf("%s touches=%v, want single passive lookup (touch=false)", path, tracker.touches)
		}
		after, ok := tracker.Peek(sessionID)
		if !ok || !after.LastSeen.Equal(before.LastSeen) {
			t.Fatalf("%s extended session last_seen: before=%s after=%s", path, before.LastSeen, after.LastSeen)
		}
	}

	// Active user endpoints must still refresh last_seen.
	tracker.touches = nil
	req := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/me", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/v1/me status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(tracker.touches) != 1 || !tracker.touches[0] {
		t.Fatalf("/api/v1/me touches=%v, want single active lookup (touch=true)", tracker.touches)
	}
	afterActive, ok := tracker.Peek(sessionID)
	if !ok || !afterActive.LastSeen.After(before.LastSeen) {
		t.Fatalf("/api/v1/me did not refresh last_seen: before=%s after=%s", before.LastSeen, afterActive.LastSeen)
	}
}

func TestEnsureDirectoryUserCachesUnchangedPrincipalAndUpdatesOnChange(t *testing.T) {
	s := devServer(&fakeAgent{})
	ctx := context.Background()
	principal := auth.Principal{
		Subject:     "sub-cache-1",
		ResourceKey: "res-cache-1",
		Username:    "carol",
		DisplayName: "Carol",
		Email:       "carol@example.test",
	}
	if err := s.ensureDirectoryUser(ctx, directoryUser(principal)); err != nil {
		t.Fatal(err)
	}
	stored, err := s.workspace.DirectoryUserBySubject(ctx, principal.Subject)
	if err != nil || stored.DisplayName != "Carol" {
		t.Fatalf("stored=%+v err=%v", stored, err)
	}
	// Second call with unchanged attributes should succeed via cache even if workspace is unavailable.
	savedWorkspace := s.workspace
	s.workspace = nil
	if err := s.ensureDirectoryUser(ctx, directoryUser(principal)); err != nil {
		t.Fatalf("cached ensureDirectoryUser unexpectedly failed: %v", err)
	}
	s.workspace = savedWorkspace

	// Updating display name must bypass cache and persist the new value.
	principal.DisplayName = "Carol Chen"
	if err := s.ensureDirectoryUser(ctx, directoryUser(principal)); err != nil {
		t.Fatal(err)
	}
	updated, err := s.workspace.DirectoryUserBySubject(ctx, principal.Subject)
	if err != nil || updated.DisplayName != "Carol Chen" {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
}
