package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBridgeWorkspaceStorageSummaryAndDiskFullErrors(t *testing.T) {
	var mode string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspace/storage-summary":
			if mode == "legacy" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"not_found"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"available":      true,
				"usedBytes":      9_000_000_000,
				"availableBytes": 500_000_000,
				"totalBytes":     9_500_000_000,
				"minFreeBytes":   67_108_864,
				"usageRatio":     0.9474,
				"level":          "critical",
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/turns"):
			w.WriteHeader(http.StatusInsufficientStorage)
			_, _ = w.Write([]byte(`{"error":"workspace_disk_full"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/files/prepare"):
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"workspace_disk_full"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/attachments"):
			w.WriteHeader(http.StatusInsufficientStorage)
			_, _ = w.Write([]byte(`{"error":"workspace_disk_full"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "test-token", 5*time.Second)

	summary, err := bridge.WorkspaceStorageSummary(context.Background(), "principal-1")
	if err != nil {
		t.Fatalf("unexpected summary error: %v", err)
	}
	if !summary.Available || summary.Level != "critical" || summary.AvailableBytes != 500_000_000 {
		t.Fatalf("unexpected summary: %+v", summary)
	}

	mode = "legacy"
	legacy, err := bridge.WorkspaceStorageSummary(context.Background(), "principal-1")
	if err != nil {
		t.Fatalf("expected graceful degradation on 404, got %v", err)
	}
	if legacy.Available || legacy.State != "upgrade_required" {
		t.Fatalf("unexpected legacy summary: %+v", legacy)
	}

	task := TaskRef{ProjectKey: "4da2", Key: "cac0", LegacyID: strings.Repeat("a", 32), OwnerUsername: "alice"}
	if err := bridge.PromptTask(context.Background(), "principal-1", task, "hi", func(Event) error { return nil }); !errors.Is(err, ErrWorkspaceDiskFull) {
		t.Fatalf("expected ErrWorkspaceDiskFull from PromptTask, got %v", err)
	}
	if err := bridge.PrepareProjectFiles(context.Background(), "principal-1", strings.Repeat("b", 32), "4da2"); !errors.Is(err, ErrWorkspaceDiskFull) {
		t.Fatalf("expected ErrWorkspaceDiskFull from PrepareProjectFiles, got %v", err)
	}
	if _, err := bridge.CreateTaskAttachment(context.Background(), "principal-1", task, Attachment{Name: "a.txt", MIMEType: "text/plain"}, []byte("hello")); !errors.Is(err, ErrWorkspaceDiskFull) {
		t.Fatalf("expected ErrWorkspaceDiskFull from CreateTaskAttachment, got %v", err)
	}
}

func TestKubernetesRuntimeEnvSetsAuthoritativeFS(t *testing.T) {
	k := &Kubernetes{cfg: KubernetesConfig{Namespace: "tugantry"}}
	envs := k.runtimeEnv("principal-1", true, "pi")
	found := false
	for _, item := range envs {
		if item.Name == "TUGANTRY_WORKSPACE_FS_AUTHORITATIVE" && item.Value == "1" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected TUGANTRY_WORKSPACE_FS_AUTHORITATIVE=1 in runtimeEnv, got %+v", envs)
	}
}
