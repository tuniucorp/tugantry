package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/config"
)

func TestFluxAndVideoLibraryKeepIndependentAvailability(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		for _, library := range []bool{false, true} {
			t.Run("flux="+strconv.FormatBool(enabled)+"/library="+strconv.FormatBool(library), func(t *testing.T) {
				t.Setenv("NIUFLUX_ENABLED", strconv.FormatBool(enabled))
				s := New(config.Config{
					Environment: "test", AuthMode: "dev", PublicURL: "http://tugantry.test",
					FrontendURL: "http://tugantry.test", SessionIdle: time.Hour, SessionAbsolute: time.Hour,
					DatabasePath:        filepath.Join(t.TempDir(), "tugantry.db"),
					VideoLibraryEnabled: library, VideoObjectMode: "local", VideoObjectRoot: t.TempDir(),
					VideoIndexWorkerURL: "http://video-index.test", VideoIndexWorkerToken: strings.Repeat("v", 32),
					VideoIndexTimeout: time.Minute, VideoASRTimeout: time.Minute, VolcASRAPIKey: "fixture-only-key",
				}, nil, &fakeAgent{})
				defer s.workspace.Close()
				if (s.videoObjects != nil) != (enabled || library) {
					t.Fatal("unexpected shared object storage availability")
				}
				if (s.videoAnalyzer != nil) != library || (s.imageAnalyzer != nil) != library || (s.videoSpeech != nil) != library {
					t.Fatal("NiuFlux changed video analysis activation")
				}
				session := s.sessions.Create(localDevPrincipal("alice"))
				for _, path := range []string{"/healthz", "/api/v1/videos/status"} {
					request := httptest.NewRequest(http.MethodGet, path, nil)
					request.AddCookie(&http.Cookie{Name: "tugantry_session", Value: session})
					response := httptest.NewRecorder()
					s.Handler().ServeHTTP(response, request)
					if response.Code != http.StatusOK {
						t.Fatalf("%s returned %d: %s", path, response.Code, response.Body.String())
					}
					if path == "/api/v1/videos/status" {
						var status struct {
							Enabled bool `json:"enabled"`
						}
						if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil || status.Enabled != library {
							t.Fatalf("NiuFlux changed video library status: %s (%v)", response.Body.String(), err)
						}
					}
				}
			})
		}
	}
}
