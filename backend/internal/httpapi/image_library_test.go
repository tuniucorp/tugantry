package httpapi

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/videoindex"
	"tugantry/backend/internal/videoobjects"
	"tugantry/backend/internal/workspace"
)

type fakeImageAnalyzer struct{}

func (fakeImageAnalyzer) Embed(context.Context, string) ([]float64, error) {
	return []float64{1, 0}, nil
}
func (fakeImageAnalyzer) AnalyzeImage(_ context.Context, body io.Reader, _ int64, _, _ string) (videoindex.ImageResult, error) {
	_, _ = io.Copy(io.Discard, body)
	return videoindex.ImageResult{Width: 640, Height: 480, Title: "机场", Summary: "旅客在值机柜台", OCRText: "行李托运", Labels: []string{"机场"}, VisualEmbedding: []float64{1, 0}, TextEmbedding: []float64{0, 1}, Confidence: .9, SemanticGroup: "出行"}, nil
}

func TestImageLibraryUploadProcessSearchAndProtectedView(t *testing.T) {
	store, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := config.Config{Environment: "test", AuthMode: "dev", PublicURL: "http://localhost:3000", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Second, VideoLibraryEnabled: true, VideoObjectMode: "local", VideoObjectRoot: t.TempDir(), VideoMaxBytes: 1 << 20, VideoIndexWorkerURL: "http://worker.test", VideoIndexWorkerToken: "01234567890123456789012345678901", VideoIndexTimeout: time.Minute}
	server := New(cfg, nil, &fakeAgent{}, store)
	server.imageAnalyzer = fakeImageAnalyzer{}
	principal := auth.Principal{ResourceKey: "employee-a"}
	image := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 128)...)
	upload := httptest.NewRequest(http.MethodPost, "/api/v1/images?filename=airport.png", bytes.NewReader(image))
	upload.Header.Set("Content-Type", "image/png")
	upload = upload.WithContext(context.WithValue(upload.Context(), principalKey, principal))
	recorder := httptest.NewRecorder()
	server.createImage(recorder, upload)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("upload=%d %s", recorder.Code, recorder.Body.String())
	}
	assets, err := store.ListImageAssets(context.Background(), principal.ResourceKey)
	if err != nil || len(assets) != 1 {
		t.Fatalf("assets=%+v err=%v", assets, err)
	}
	if err = server.processOneImageJob(context.Background()); err != nil {
		t.Fatal(err)
	}
	search := httptest.NewRequest(http.MethodGet, "/api/v1/images/search?q=机场", nil)
	search = search.WithContext(context.WithValue(search.Context(), principalKey, principal))
	recorder = httptest.NewRecorder()
	server.searchImages(recorder, search)
	if recorder.Code != 200 || !bytes.Contains(recorder.Body.Bytes(), []byte("旅客在值机柜台")) {
		t.Fatalf("search=%d %s", recorder.Code, recorder.Body.String())
	}
	view := httptest.NewRequest(http.MethodGet, "/api/v1/images/"+assets[0].ID+"/content", nil)
	view.SetPathValue("imageID", assets[0].ID)
	view = view.WithContext(context.WithValue(view.Context(), principalKey, principal))
	recorder = httptest.NewRecorder()
	server.imageContent(recorder, view)
	if recorder.Code != 200 || !bytes.Equal(recorder.Body.Bytes(), image) || recorder.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("view=%d headers=%v", recorder.Code, recorder.Header())
	}
}

func TestProjectImageImportRequiresOwnedActiveRunAndHidesSourcePath(t *testing.T) {
	s := devServer(&fakeAgent{})
	principal := localDevPrincipal("alice")
	project, err := s.workspace.CreateProject(context.Background(), principal.ResourceKey, "项目图片")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.VideoLibraryEnabled = true
	s.videoObjects, err = videoobjects.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.imageAnalyzer = fakeImageAnalyzer{}
	runID := strings.Repeat("a", 32)
	if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), project.Tasks[0].ID, runID, "alice-subject", time.Hour); err != nil {
		t.Fatal(err)
	}
	image := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 32)...)
	request := httptest.NewRequest(http.MethodPost, "/internal/v1/image-library/import?filename=assets%2Fairport.png", bytes.NewReader(image))
	request.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	request.Header.Set("Content-Type", "image/png")
	request.Header.Set("X-TuGantry-Principal", principal.ResourceKey)
	request.Header.Set("X-TuGantry-Task-ID", project.Tasks[0].ID)
	request.Header.Set("X-TuGantry-Run-ID", runID)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), `"filename":"airport.png"`) || !strings.Contains(response.Body.String(), `"contentPath":"/api/v1/images/`) || strings.Contains(response.Body.String(), "assets/") {
		t.Fatalf("import=%d %s", response.Code, response.Body.String())
	}
	escape := httptest.NewRequest(http.MethodPost, "/internal/v1/image-library/import?filename=..%2Fescape.png", bytes.NewReader(image))
	escape.Header = request.Header.Clone()
	response = httptest.NewRecorder()
	s.Handler().ServeHTTP(response, escape)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "invalid_image_path") {
		t.Fatalf("escape=%d %s", response.Code, response.Body.String())
	}
}
