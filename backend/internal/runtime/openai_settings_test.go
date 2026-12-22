package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"tugantry/backend/internal/workspace"
	"testing"
	"time"
)

func TestBridgePropagatesPersonalModelAndCreationReasoning(t *testing.T) {
	count := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["modelId"] != "gpt-5.6-terra" || body["reasoningEffort"] != "ultra" {
			t.Errorf("creation settings=%v", body)
		}
		count++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()
	b := NewBridge(server.URL, "test-bridge-token", time.Second)
	ctx := workspace.WithCreationReasoning(context.Background(), "ultra")
	if _, err := b.CreateProjectWithRuntime(ctx, "alice", "project", "codex", "gpt-5.6-terra"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.CreateTaskWithRuntime(ctx, "alice", "project", "task", "codex", "gpt-5.6-terra"); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("requests=%d", count)
	}
}

func TestPersonalModelHeadersUseOwnerAndFailClosed(t *testing.T) {
	b := NewBridge("http://unused", "test", time.Second)
	b.ConfigurePersonalModelResolver(func(_ context.Context, owner string) (string, string, error) {
		if owner != "owner-alice" {
			t.Fatalf("used actor instead of owner: %s", owner)
		}
		return "gpt-6-astra", "max", nil
	})
	req := httptest.NewRequest("POST", "/turns", nil)
	if err := b.personalModelHeaders(context.Background(), "owner-alice", req); err != nil {
		t.Fatal(err)
	}
	if req.Header.Get("X-TuGantry-OpenAI-Model") != "gpt-6-astra" || req.Header.Get("X-TuGantry-OpenAI-Effort") != "max" {
		t.Fatal("missing settings")
	}
	b.ConfigurePersonalModelResolver(func(context.Context, string) (string, string, error) { return "unknown", "high", nil })
	if b.personalModelHeaders(context.Background(), "owner-alice", req) == nil {
		t.Fatal("invalid settings accepted")
	}
}
