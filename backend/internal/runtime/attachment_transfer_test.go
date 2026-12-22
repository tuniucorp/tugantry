package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAttachmentDiscoveryBoundToActualRuntime(t *testing.T) {
	for _, c := range []struct {
		name        string
		status      int
		body, state string
		invalid     bool
	}{
		{"legacy", 404, `{}`, "legacy", false},
		{"compatibility foundation", 200, `{"version":1,"instance":"` + strings.Repeat("c", 48) + `","engine":"pi"}`, "legacy", false},
		{"malformed", 200, `{}`, "", true},
		{"failure", 503, `{}`, "", true},
		{"engine mismatch", 200, `{"version":2,"instance":"` + strings.Repeat("a", 48) + `","engine":"codex"}`, "", true},
		{"expanded", 200, `{"version":2,"instance":"` + strings.Repeat("b", 48) + `","engine":"pi"}`, "enhanced", false},
		{"previous ten-file release", 200, `{"version":3,"instance":"` + strings.Repeat("d", 48) + `","engine":"pi"}`, "enhanced", false},
		{"current", 200, `{"version":4,"instance":"` + strings.Repeat("f", 48) + `","engine":"pi"}`, "enhanced", false},
		{"unknown version", 200, `{"version":5,"instance":"` + strings.Repeat("e", 48) + `","engine":"pi"}`, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-TuGantry-Principal") != "task-owner" || !strings.HasSuffix(r.URL.Path, "/attachment-policy") {
					t.Error("discovery identity or route changed")
				}
				w.WriteHeader(c.status)
				_, _ = io.WriteString(w, c.body)
			}))
			defer server.Close()
			bridge := NewBridge(server.URL, "token", time.Second)
			policy, err := bridge.TaskAttachmentPolicy(context.Background(), "task-owner", TaskRef{ProjectKey: "aaaa", Key: "bbbb", Engine: "pi"})
			if (err != nil) != c.invalid || policy.State != c.state {
				t.Fatalf("policy=%+v err=%v", policy, err)
			}
			if c.name == "compatibility foundation" {
				if policy.Reason != "runtime_update_required" || policy.Policy.Version != 1 || policy.Policy.MaxCount != 4 || policy.Policy.DocumentBytes != 15*1024*1024 {
					t.Fatalf("foundation must retain legacy uploads and offer an update: %+v", policy)
				}
			}
			if c.name == "expanded" && (policy.Policy.Version != 2 || policy.Policy.MaxCount != 20 || policy.Policy.DocumentBytes != 50*1024*1024 || policy.Reason != "runtime_update_required") {
				t.Fatalf("previous release must retain its actual quota and offer an update: %+v", policy)
			}
			if c.name == "previous ten-file release" && (policy.Policy.Version != 3 || policy.Policy.MaxCount != 10 || policy.Policy.DocumentBytes != 30*1024*1024 || policy.Reason != "runtime_update_required") {
				t.Fatalf("policy 3 must retain its actual 30 MiB quota and offer an update: %+v", policy)
			}
			if c.name == "current" && (policy.Policy.Version != 4 || policy.Policy.MaxCount != 10 || policy.Policy.DocumentBytes != 50*1024*1024 || policy.Reason != "") {
				t.Fatalf("updated Runtime must enable current uploads: %+v", policy)
			}
		})
	}
}
func TestAttachmentBinaryWriteNeverFallsBackAfterFailure(t *testing.T) {
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writes++
		if r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("X-TuGantry-Attachment-Instance") != strings.Repeat("a", 48) {
			t.Error("invalid binary envelope")
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != "hello" {
			t.Error("binary body changed")
		}
		w.WriteHeader(503)
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	_, err := bridge.CreateTaskAttachmentStream(context.Background(), "owner", TaskRef{ProjectKey: "aaaa", Key: "bbbb"}, Attachment{Name: "a.txt", Size: 5}, strings.NewReader("hello"), AttachmentPolicy{State: "enhanced", Instance: strings.Repeat("a", 48)})
	if err == nil || writes != 1 {
		t.Fatalf("err=%v writes=%d", err, writes)
	}
}
func TestAttachmentReadLeaseHeldUntilClose(t *testing.T) {
	released := 0
	reader := &attachmentLeaseReader{ReadCloser: io.NopCloser(bytes.NewReader([]byte("hello"))), done: func() { released++ }}
	data, _ := io.ReadAll(reader)
	if string(data) != "hello" || released != 0 {
		t.Fatal("lease released before stream closes")
	}
	_ = reader.Close()
	_ = reader.Close()
	if released != 1 {
		t.Fatal("lease not released exactly once")
	}
}
func TestAttachmentDownloadReadsLargeDocumentsAtOriginalName(t *testing.T) {
	const size = 50 * 1024 * 1024
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("metadata") == "1" {
			_ = json.NewEncoder(w).Encode(Attachment{ID: strings.Repeat("a", 32), Name: "客户.csv", MIMEType: "text/csv", Size: size})
			return
		}
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Content-Length", "52428800")
		buffer := bytes.Repeat([]byte("a"), 64*1024)
		for range size / len(buffer) {
			if _, err := w.Write(buffer); err != nil {
				return
			}
		}
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	meta, reader, err := bridge.OpenTaskAttachment(context.Background(), "owner", TaskRef{ProjectKey: "aaaa", Key: "bbbb"}, strings.Repeat("a", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	n, err := io.Copy(io.Discard, reader)
	if err != nil || n != size || meta.Name != "客户.csv" {
		t.Fatalf("size=%d metadata=%+v err=%v", n, meta, err)
	}
}
