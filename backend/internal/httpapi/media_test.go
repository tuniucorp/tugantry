package httpapi

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"tugantry/backend/internal/config"
	"tugantry/backend/internal/workspace"
)

func TestMediaProxyAuthenticatesRuntimeAndForwardsControlledRequest(t *testing.T) {
	workerToken := "media-worker-token-012345678901234"
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/process" || r.Header.Get("Authorization") != "Bearer "+workerToken {
			t.Fatalf("unexpected worker request %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if r.Header.Get("X-TuGantry-Media-Operation") != "transcode" || r.Header.Get("X-TuGantry-Input-Extension") != ".wav" || r.Header.Get("X-TuGantry-Output-Extension") != ".mp3" {
			t.Fatalf("unexpected media headers: %#v", r.Header)
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("encoded"))
	}))
	defer worker.Close()

	store, err := workspace.Open(filepath.Join(t.TempDir(), "tugantry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := config.Config{Environment: "test", AuthMode: "dev", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Second, MediaWorkerURL: worker.URL, MediaWorkerToken: workerToken}
	server := New(cfg, nil, &fakeAgent{}, store)
	options := base64.RawURLEncoding.EncodeToString([]byte(`{"audioCodec":"mp3"}`))
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/media/process", bytes.NewReader([]byte("audio")))
	req.Header.Set("Authorization", "Bearer runtime-media-token")
	req.Header.Set("X-TuGantry-Principal", "runtime-principal")
	req.Header.Set("X-TuGantry-Media-Operation", "transcode")
	req.Header.Set("X-TuGantry-Input-Extension", ".wav")
	req.Header.Set("X-TuGantry-Output-Extension", ".mp3")
	req.Header.Set("X-TuGantry-Media-Options", options)
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "encoded" || rec.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("status=%d content-type=%q body=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
}

func TestMediaProxyRejectsInvalidRuntimeAndOptions(t *testing.T) {
	server := New(config.Config{Environment: "test", AuthMode: "dev", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Second, MediaWorkerURL: "http://media.invalid", MediaWorkerToken: "01234567890123456789012345678901"}, nil, &fakeAgent{})
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/media/process", bytes.NewReader([]byte("audio")))
	req.Header.Set("Authorization", "Bearer wrong")
	req.Header.Set("X-TuGantry-Principal", "runtime-principal")
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/internal/v1/media/process", bytes.NewReader([]byte("audio")))
	req.Header.Set("Authorization", "Bearer runtime-media-token")
	req.Header.Set("X-TuGantry-Principal", "runtime-principal")
	req.Header.Set("X-TuGantry-Media-Operation", "arbitrary-shell")
	req.Header.Set("X-TuGantry-Input-Extension", ".wav")
	req.Header.Set("X-TuGantry-Media-Options", base64.RawURLEncoding.EncodeToString([]byte(`{}`)))
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d", rec.Code)
	}
}
