package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"tugantry/backend/internal/runtime"
)

type storageSummaryAgent struct {
	*fakeAgent
	summary    runtime.WorkspaceStorageSummary
	summaryErr error
	prepareErr error
	promptErr  error
}

func (a *storageSummaryAgent) WorkspaceStorageSummary(_ context.Context, _ string) (runtime.WorkspaceStorageSummary, error) {
	return a.summary, a.summaryErr
}

func (a *storageSummaryAgent) PrepareProjectFiles(_ context.Context, _, _, _ string) error {
	return a.prepareErr
}

func (a *storageSummaryAgent) ProjectFilesEndpoint(_ string) *url.URL {
	u, _ := url.Parse("http://127.0.0.1:8081")
	return u
}

func (a *storageSummaryAgent) PromptTask(_ context.Context, _ string, _ runtime.TaskRef, _ string, _ func(runtime.Event) error) error {
	return a.promptErr
}

func TestWorkspaceStorageSummaryEndpointAndDiskFullMapping(t *testing.T) {
	agent := &storageSummaryAgent{
		fakeAgent: &fakeAgent{
			settings: runtime.ModelSettings{Configured: true, Provider: "litellm", ModelID: "deepseek-flash"},
		},
		summary: runtime.WorkspaceStorageSummary{
			Available:      true,
			UsedBytes:      9_000_000_000,
			AvailableBytes: 500_000_000,
			TotalBytes:     9_500_000_000,
			UsageRatio:     0.9474,
			Level:          "critical",
		},
		prepareErr: runtime.ErrWorkspaceDiskFull,
		promptErr:  runtime.ErrWorkspaceDiskFull,
	}
	s := devServer(agent)
	cookie := loginCookieAs(t, s, "alice")

	req := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace/storage-summary", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected no-store cache header, got %q", rec.Header().Get("Cache-Control"))
	}
	var got runtime.WorkspaceStorageSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Available || got.Level != "critical" || got.AvailableBytes != 500_000_000 {
		t.Fatalf("unexpected summary payload: %+v", got)
	}

	// Ensure prompt SSE emits workspace_disk_full when runtime returns ErrWorkspaceDiskFull
	createProj := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/projects", strings.NewReader(`{"name":"空间测试"}`))
	createProj.Header.Set("Content-Type", "application/json")
	createProj.Header.Set("Origin", "http://tugantry.test")
	createProj.AddCookie(cookie)
	projRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(projRec, createProj)
	if projRec.Code != http.StatusCreated {
		t.Fatalf("create project status=%d body=%s", projRec.Code, projRec.Body.String())
	}
	var created struct {
		ID    string `json:"id"`
		Tasks []struct {
			ID string `json:"id"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(projRec.Body.Bytes(), &created); err != nil || len(created.Tasks) == 0 {
		t.Fatalf("unexpected project response: %s", projRec.Body.String())
	}

	turnReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"taskId":"`+created.Tasks[0].ID+`","message":"hello"}`))
	turnReq.Header.Set("Content-Type", "application/json")
	turnReq.Header.Set("Origin", "http://tugantry.test")
	turnReq.AddCookie(cookie)
	turnRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(turnRec, turnReq)
	if !strings.Contains(turnRec.Body.String(), `"code":"workspace_disk_full"`) {
		t.Fatalf("expected workspace_disk_full SSE event, got status=%d body=%s", turnRec.Code, turnRec.Body.String())
	}

	filesReq := httptest.NewRequest(http.MethodHead, "http://tugantry.test/api/v1/files/files/"+created.ID+"/", nil)
	filesReq.AddCookie(cookie)
	filesRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(filesRec, filesReq)
	if filesRec.Code != http.StatusInsufficientStorage {
		t.Fatalf("expected 507 for disk-full project files prepare, got status=%d body=%s", filesRec.Code, filesRec.Body.String())
	}
}
