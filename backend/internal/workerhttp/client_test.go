package workerhttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClientPostAndStatus(t *testing.T) {
	errBusy := errors.New("busy")
	errForbidden := errors.New("forbidden")
	token := strings.Repeat("k", 32)
	mode := "ok"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/status" {
			_, _ = w.Write([]byte(`{"envConfigured":true}`))
			return
		}
		switch mode {
		case "busy":
			w.WriteHeader(http.StatusTooManyRequests)
		case "forbidden":
			w.WriteHeader(http.StatusForbidden)
		case "oversize":
			_, _ = w.Write([]byte(strings.Repeat("x", 64)))
		case "badjson":
			_, _ = w.Write([]byte("not-json"))
		default:
			if r.Header.Get("X-Custom") != "v1" {
				t.Fatalf("missing custom header")
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	c := New(srv.URL+"/", token, time.Second)
	if !c.Enabled() {
		t.Fatal("expected client to be enabled")
	}
	envOK, reachable := c.WorkerStatus(context.Background())
	if !envOK || !reachable {
		t.Fatalf("expected envOK & reachable, got %v %v", envOK, reachable)
	}

	out, ct, err := c.PostRaw(context.Background(), PostOptions{
		Path:           "/v1/exec",
		ContentType:    "application/json",
		Headers:        map[string]string{"X-Custom": "v1"},
		Body:           []byte(`{}`),
		MaxOutputBytes: 32,
		WorkerName:     "test worker",
		ErrBusy:        errBusy,
		ErrForbidden:   errForbidden,
		RequireJSON:    true,
	})
	if err != nil || string(out) != `{"ok":true}` || !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("unexpected result: out=%q ct=%q err=%v", string(out), ct, err)
	}

	mode = "busy"
	if _, err := c.Post(context.Background(), PostOptions{Path: "/v1/exec", MaxOutputBytes: 32, WorkerName: "test worker", ErrBusy: errBusy}); !errors.Is(err, errBusy) {
		t.Fatalf("expected errBusy, got %v", err)
	}
	mode = "forbidden"
	if _, err := c.Post(context.Background(), PostOptions{Path: "/v1/exec", MaxOutputBytes: 32, WorkerName: "test worker", ErrForbidden: errForbidden}); !errors.Is(err, errForbidden) {
		t.Fatalf("expected errForbidden, got %v", err)
	}
	mode = "oversize"
	if _, err := c.Post(context.Background(), PostOptions{Path: "/v1/exec", MaxOutputBytes: 32, WorkerName: "test worker"}); err == nil || !strings.Contains(err.Error(), "response too large") {
		t.Fatalf("expected size error, got %v", err)
	}
	mode = "badjson"
	if _, err := c.Post(context.Background(), PostOptions{Path: "/v1/exec", MaxOutputBytes: 32, WorkerName: "test worker", RequireJSON: true}); err == nil {
		t.Fatal("expected invalid JSON failure")
	}
}
