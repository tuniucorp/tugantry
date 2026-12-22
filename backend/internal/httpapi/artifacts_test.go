package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"tugantry/backend/internal/config"
	"tugantry/backend/internal/objectstore"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

type memoryObjectStore struct {
	mu   sync.Mutex
	data map[string]struct {
		body        []byte
		contentType string
	}
}

func newMemoryObjectStore() *memoryObjectStore {
	return &memoryObjectStore{
		data: map[string]struct {
			body        []byte
			contentType string
		}{},
	}
}

func (m *memoryObjectStore) Put(_ context.Context, key string, r io.Reader, _ int64, ct string) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = struct {
		body        []byte
		contentType string
	}{body: b, contentType: ct}
	return nil
}

func (m *memoryObjectStore) Open(_ context.Context, key string, rng *objectstore.ByteRange) (objectstore.Object, error) {
	m.mu.Lock()
	item, ok := m.data[key]
	m.mu.Unlock()
	if !ok {
		return objectstore.Object{}, objectstore.ErrNotFound
	}
	total := int64(len(item.body))
	slice := item.body
	var outRange *objectstore.ByteRange
	if rng != nil {
		end := min(rng.End, total-1)
		slice = item.body[rng.Start : end+1]
		outRange = &objectstore.ByteRange{Start: rng.Start, End: end}
	}
	return objectstore.Object{
		Body:        io.NopCloser(bytes.NewReader(slice)),
		Size:        int64(len(slice)),
		TotalSize:   total,
		ContentType: item.contentType,
		Range:       outRange,
	}, nil
}

func (m *memoryObjectStore) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

func TestTaskArtifactsLifecycleOwnerIsolationAndWorkspaceSync(t *testing.T) {
	store, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	echo, err := runtime.NewEcho(t.TempDir(), "http://127.0.0.1:8081")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Environment:           "test",
		PublicURL:             "https://tugantry.example.test",
		FrontendURL:           "https://tugantry.example.test",
		AllowedOrigins:        []string{"https://tugantry.example.test"},
		AuthMode:              "dev",
		SessionSecret:         strings.Repeat("s", 32),
		SessionIdle:           time.Hour,
		SessionAbsolute:       8 * time.Hour,
		CompanyDefaultModel:   workspace.DefaultModelID,
		LiteLLMModels:         []string{workspace.DefaultModelID},
		LiteLLMUserPrefix:     "tugantry",
		ObjectStorageMaxBytes: 1 << 20,
	}
	srv := New(cfg, nil, echo, store)
	objStore := newMemoryObjectStore()
	srv.SetObjectStore(objStore)

	alice := localDevPrincipalForConfig(cfg, "alice")
	bob := localDevPrincipalForConfig(cfg, "bob")
	aliceSID := srv.sessions.Create(alice)
	bobSID := srv.sessions.Create(bob)

	proj, err := store.CreateProject(context.Background(), alice.ResourceKey, "S3 Project")
	if err != nil {
		t.Fatal(err)
	}
	task, err := store.CreateTask(context.Background(), alice.ResourceKey, proj.ID, "S3 Task")
	if err != nil {
		t.Fatal(err)
	}

	// Upload with syncWorkspace=1 so both S3 and workspace attachment receive the file.
	uploadReq := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/"+task.ID+"/artifacts?filename=notes.txt&syncWorkspace=1", strings.NewReader("hello-tugantry-s3"))
	uploadReq.Header.Set("Origin", cfg.PublicURL)
	uploadReq.Header.Set("Content-Type", "text/plain")
	uploadReq.AddCookie(&http.Cookie{Name: "tugantry_session", Value: aliceSID})
	uploadRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(uploadRec, uploadReq)
	if uploadRec.Code != http.StatusCreated {
		t.Fatalf("upload failed: %d %s", uploadRec.Code, uploadRec.Body.String())
	}
	var uploaded struct {
		Artifact        workspace.TaskArtifact `json:"artifact"`
		WorkspaceSynced bool                   `json:"workspaceSynced"`
	}
	if err := json.Unmarshal(uploadRec.Body.Bytes(), &uploaded); err != nil {
		t.Fatal(err)
	}
	if !uploaded.WorkspaceSynced || uploaded.Artifact.ID == "" {
		t.Fatalf("unexpected upload payload: %+v", uploaded)
	}

	// Bob must not be able to download Alice's artifact.
	bobReq := httptest.NewRequest(http.MethodGet, "/api/v1/artifacts/"+uploaded.Artifact.ID+"/content", nil)
	bobReq.AddCookie(&http.Cookie{Name: "tugantry_session", Value: bobSID})
	bobRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(bobRec, bobReq)
	if bobRec.Code != http.StatusNotFound {
		t.Fatalf("expected cross-user download 404, got %d", bobRec.Code)
	}

	// Alice range download returns 206 + strict headers.
	dlReq := httptest.NewRequest(http.MethodGet, "/api/v1/artifacts/"+uploaded.Artifact.ID+"/content", nil)
	dlReq.Header.Set("Range", "bytes=0-4")
	dlReq.AddCookie(&http.Cookie{Name: "tugantry_session", Value: aliceSID})
	dlRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusPartialContent || dlRec.Body.String() != "hello" || dlRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected download response: code=%d body=%q headers=%v", dlRec.Code, dlRec.Body.String(), dlRec.Header())
	}
	if !strings.Contains(dlRec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("missing sandbox CSP header: %q", dlRec.Header().Get("Content-Security-Policy"))
	}

	// Delete removes both metadata and object.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/artifacts/"+uploaded.Artifact.ID, nil)
	delReq.Header.Set("Origin", cfg.PublicURL)
	delReq.AddCookie(&http.Cookie{Name: "tugantry_session", Value: aliceSID})
	delRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete failed: %d %s", delRec.Code, delRec.Body.String())
	}
	if len(objStore.data) != 0 {
		t.Fatalf("expected S3 object to be deleted, remaining=%d", len(objStore.data))
	}
}
