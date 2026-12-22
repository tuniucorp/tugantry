package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tugantry/backend/internal/auth"
)

func TestPublicFileBrowserDeniedBeforeAuthenticationAndRuntime(t *testing.T) {
	s := devServer(nil)
	s.cfg.PublicAccessURL = "https://public.test"
	s.cfg.PublicAccessAliases = []string{"https://public-alias.example.test", "https://www.public-alias.example.test"}
	for _, host := range []string{"public.test", "public-alias.example.test", "www.public-alias.example.test", "PUBLIC-ALIAS.EXAMPLE.TEST", "public-alias.example.test:443", "public-alias.example.test."} {
		for _, path := range []string{"/api/v1/files", "/api/v1/files/", "/api/v1/files/files/project/", "/api/v1/files/api/login", "/api/v1/files/api/renew", "/api/v1/files/api/raw/project/a.html?inline=true", "/api/v1/files/api/resources/project", "/api/v1/files/api/tus/project", "/api/v1/files/api/users/1", "/api/v1/files/static/app.js"} {
			for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
				r := httptest.NewRequest(method, "https://"+host+path, nil)
				r.Header.Set("X-Forwarded-Host", "internal.test")
				w := httptest.NewRecorder()
				s.Handler().ServeHTTP(w, r)
				if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "public_file_browser_disabled") {
					t.Fatalf("%s %s%s: %d %s", method, host, path, w.Code, w.Body.String())
				}
			}
		}
	}
}

func TestFileBrowserCapabilityUsesRequestHost(t *testing.T) {
	s := devServer(nil)
	s.cfg.PublicAccessURL = "https://public.test"
	s.cfg.PublicAccessAliases = []string{"https://public-alias.example.test"}
	for _, tc := range []struct {
		host    string
		enabled bool
	}{{"internal.test", true}, {"public.test", false}, {"public-alias.example.test:443", false}} {
		r := httptest.NewRequest("GET", "https://"+tc.host+"/api/v1/me", nil)
		r.Header.Set("X-Forwarded-Host", "public.test")
		r = r.WithContext(context.WithValue(r.Context(), principalKey, auth.Principal{Username: "test"}))
		w := httptest.NewRecorder()
		s.me(w, r)
		var body struct {
			FileBrowserEnabled bool `json:"fileBrowserEnabled"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.FileBrowserEnabled != tc.enabled {
			t.Fatalf("host=%s enabled=%v", tc.host, body.FileBrowserEnabled)
		}
	}
	// Internal requests still reach the existing authentication boundary.
	r := httptest.NewRequest("GET", "https://internal.test/api/v1/files/", nil)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("internal status=%d", w.Code)
	}
}
