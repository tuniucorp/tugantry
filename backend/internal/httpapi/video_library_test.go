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

	"tugantry/backend/internal/asr"
	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/videoindex"
	"tugantry/backend/internal/videoobjects"
	"tugantry/backend/internal/workspace"
)

type fakeVideoAnalyzer struct {
	result videoindex.Result
}

type fakeVideoSpeech struct{}

func (fakeVideoSpeech) Recognize(_ context.Context, body io.Reader, size int64, format string) (asr.FileResult, error) {
	data, _ := io.ReadAll(body)
	return asr.FileResult{Text: string(data), DurationMS: size, Segments: []asr.FileSegment{{StartMS: 0, EndMS: size, Text: format}}}, nil
}

func (f fakeVideoAnalyzer) Analyze(_ context.Context, body io.Reader, _ int64, _, _ string) (videoindex.Result, error) {
	_, _ = io.Copy(io.Discard, body)
	return f.result, nil
}

func (f fakeVideoAnalyzer) Embed(context.Context, string) ([]float64, error) {
	return []float64{1, 0}, nil
}

func TestVideoLibraryUploadProcessSearchAndRangePlayback(t *testing.T) {
	store, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cfg := config.Config{
		Environment: "test", AuthMode: "dev", PublicURL: "http://localhost:3000",
		SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Second,
		VideoLibraryEnabled: true, VideoObjectMode: "local", VideoObjectRoot: t.TempDir(), VideoMaxBytes: 1 << 20,
		VideoIndexWorkerURL: "http://video-worker.test", VideoIndexWorkerToken: "01234567890123456789012345678901", VideoIndexTimeout: time.Minute,
	}
	server := New(cfg, nil, &fakeAgent{}, store)
	server.videoAnalyzer = fakeVideoAnalyzer{result: videoindex.Result{DurationMS: 2000, Width: 1280, Height: 720, Segments: []videoindex.Segment{{StartMS: 0, EndMS: 2000, Title: "登机", Summary: "旅客正在机场登机", Labels: []string{"机场"}, VisualEmbedding: []float64{0, 1}, TextEmbedding: []float64{1, 0}, Confidence: .95}}}}
	server.videoSpeech = fakeVideoSpeech{}
	principal := auth.Principal{ResourceKey: "employee-a"}
	video := append([]byte{0, 0, 0, 20, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0}, bytes.Repeat([]byte{1}, 128)...)
	upload := httptest.NewRequest(http.MethodPost, "/api/v1/videos?filename=airport.mp4", bytes.NewReader(video))
	upload.Header.Set("Content-Type", "video/mp4")
	upload = upload.WithContext(context.WithValue(upload.Context(), principalKey, principal))
	recorder := httptest.NewRecorder()
	server.createVideo(recorder, upload)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("upload status = %d, body=%s", recorder.Code, recorder.Body.String())
	}
	assets, err := store.ListVideoAssets(context.Background(), principal.ResourceKey)
	if err != nil || len(assets) != 1 {
		t.Fatalf("assets = %#v, %v", assets, err)
	}
	if err = server.processOneVideoJob(context.Background()); err != nil {
		t.Fatal(err)
	}
	asset, err := store.VideoAsset(context.Background(), principal.ResourceKey, assets[0].ID)
	if err != nil || asset.Status != "ready" {
		t.Fatalf("asset = %#v, %v", asset, err)
	}

	search := httptest.NewRequest(http.MethodGet, "/api/v1/videos/search?q=机场", nil)
	search = search.WithContext(context.WithValue(search.Context(), principalKey, principal))
	recorder = httptest.NewRecorder()
	server.searchVideos(recorder, search)
	if recorder.Code != http.StatusOK || !bytes.Contains(recorder.Body.Bytes(), []byte("旅客正在机场登机")) {
		t.Fatalf("search status = %d, body=%s", recorder.Code, recorder.Body.String())
	}

	play := httptest.NewRequest(http.MethodGet, "/api/v1/videos/"+asset.ID+"/content", nil)
	play.SetPathValue("videoID", asset.ID)
	play.Header.Set("Range", "bytes=4-7")
	play = play.WithContext(context.WithValue(play.Context(), principalKey, principal))
	recorder = httptest.NewRecorder()
	server.videoContent(recorder, play)
	if recorder.Code != http.StatusPartialContent || recorder.Body.String() != "ftyp" || recorder.Header().Get("Content-Range") != "bytes 4-7/144" {
		t.Fatalf("range response = %d %q %#v", recorder.Code, recorder.Body.String(), recorder.Header())
	}
}

func TestVideoASRRequiresWorkerTokenAndKeepsProviderCredentialsInBackend(t *testing.T) {
	store, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	token := "01234567890123456789012345678901"
	server := New(config.Config{Environment: "test", AuthMode: "dev", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Second, VideoLibraryEnabled: false, VideoIndexWorkerToken: token}, nil, &fakeAgent{}, store)
	server.cfg.VideoLibraryEnabled = true
	server.videoSpeech = fakeVideoSpeech{}

	unauthorized := httptest.NewRequest(http.MethodPost, "/internal/v1/video/asr", bytes.NewReader([]byte("audio")))
	unauthorized.Header.Set("Content-Type", "audio/mpeg")
	recorder := httptest.NewRecorder()
	server.recognizeVideoAudio(recorder, unauthorized)
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d", recorder.Code)
	}

	request := httptest.NewRequest(http.MethodPost, "/internal/v1/video/asr", bytes.NewReader([]byte("audio")))
	request.Header.Set("Content-Type", "audio/mpeg")
	request.Header.Set("Authorization", "Bearer "+token)
	recorder = httptest.NewRecorder()
	server.recognizeVideoAudio(recorder, request)
	if recorder.Code != http.StatusOK || !bytes.Contains(recorder.Body.Bytes(), []byte(`"text":"audio"`)) {
		t.Fatalf("ASR response = %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestVideoLibraryOwnerIsolation(t *testing.T) {
	store, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	asset, _, err := store.CreateVideoAsset(context.Background(), "owner-a", "a.mp4", "video/mp4", 10, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "originals/a.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.VideoAsset(context.Background(), "owner-b", asset.ID); err == nil {
		t.Fatal("another owner could read the video asset")
	}
}

func TestVideoLibraryAgentUsesCurrentTaskOwner(t *testing.T) {
	s := devServer(&fakeAgent{})
	principal := localDevPrincipal("alice")
	project, err := s.workspace.CreateProject(context.Background(), principal.ResourceKey, "视频检索")
	if err != nil {
		t.Fatal(err)
	}
	asset, _, err := s.workspace.CreateVideoAsset(context.Background(), principal.ResourceKey, "generated/minimax/operation-1/airport.mp4", "video/mp4", 10, strings.Repeat("d", 64), "originals/airport.mp4")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.VideoLibraryEnabled = true
	s.videoObjects, err = videoobjects.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.videoAnalyzer = fakeVideoAnalyzer{}
	s.videoSpeech = fakeVideoSpeech{}

	call := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/internal/v1/task-admin/execute", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
		response := httptest.NewRecorder()
		s.Handler().ServeHTTP(response, request)
		return response
	}
	prefix := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `",`
	listed := call(prefix + `"action":"video_library_list"}`)
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), `"filename":"airport.mp4"`) ||
		!strings.Contains(listed.Body.String(), `"contentPath":"/api/v1/videos/`+asset.ID+`/content"`) ||
		strings.Contains(listed.Body.String(), "generated/minimax") {
		t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String())
	}
	searched := call(prefix + `"action":"video_library_search","query":"机场"}`)
	if searched.Code != http.StatusOK || !strings.Contains(searched.Body.String(), `"results":[]`) {
		t.Fatalf("search status=%d body=%s", searched.Code, searched.Body.String())
	}
	forbidden := call(`{"principal":"` + localDevPrincipal("bob").ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","action":"video_library_list"}`)
	if forbidden.Code != http.StatusNotFound || !strings.Contains(forbidden.Body.String(), `task_not_found`) {
		t.Fatalf("cross-owner status=%d body=%s", forbidden.Code, forbidden.Body.String())
	}
}

func TestProjectVideoImportRequiresOwnedActiveTaskAndQueuesIndex(t *testing.T) {
	s := devServer(&fakeAgent{})
	principal := localDevPrincipal("alice")
	project, err := s.workspace.CreateProject(context.Background(), principal.ResourceKey, "项目视频")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.VideoLibraryEnabled = true
	s.cfg.VideoMaxBytes = 1 << 20
	s.videoObjects, err = videoobjects.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.videoAnalyzer = fakeVideoAnalyzer{}
	s.videoSpeech = fakeVideoSpeech{}
	runID := strings.Repeat("a", 32)
	if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), project.Tasks[0].ID, runID, "alice-subject", time.Hour); err != nil {
		t.Fatal(err)
	}
	video := append([]byte{0, 0, 0, 20, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0}, bytes.Repeat([]byte{1}, 128)...)

	request := httptest.NewRequest(http.MethodPost, "/internal/v1/video-library/import?filename=generated%2Fminimax%2Foperation-1%2Fclip.mp4", bytes.NewReader(video))
	request.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	request.Header.Set("Content-Type", "video/mp4")
	request.Header.Set("X-TuGantry-Principal", principal.ResourceKey)
	request.Header.Set("X-TuGantry-Task-ID", project.Tasks[0].ID)
	request.Header.Set("X-TuGantry-Run-ID", runID)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), `"filename":"clip.mp4"`) ||
		!strings.Contains(response.Body.String(), `"contentPath":"/api/v1/videos/`) ||
		strings.Contains(response.Body.String(), "generated/minimax") {
		t.Fatalf("import status=%d body=%s", response.Code, response.Body.String())
	}
	assets, err := s.workspace.ListVideoAssets(context.Background(), principal.ResourceKey)
	if err != nil || len(assets) != 1 || assets[0].Status != "queued" {
		t.Fatalf("assets=%#v err=%v", assets, err)
	}

	stale := httptest.NewRequest(http.MethodPost, "/internal/v1/video-library/import?filename=other.mp4", bytes.NewReader(video))
	stale.Header = request.Header.Clone()
	stale.Header.Set("X-TuGantry-Run-ID", strings.Repeat("b", 32))
	response = httptest.NewRecorder()
	s.Handler().ServeHTTP(response, stale)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "invalid_integration_run") {
		t.Fatalf("stale import status=%d body=%s", response.Code, response.Body.String())
	}

	otherOwner := httptest.NewRequest(http.MethodPost, "/internal/v1/video-library/import?filename=other.mp4", bytes.NewReader(video))
	otherOwner.Header = request.Header.Clone()
	otherOwner.Header.Set("X-TuGantry-Principal", localDevPrincipal("bob").ResourceKey)
	response = httptest.NewRecorder()
	s.Handler().ServeHTTP(response, otherOwner)
	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), "task_not_found") {
		t.Fatalf("cross-owner import status=%d body=%s", response.Code, response.Body.String())
	}

	escape := httptest.NewRequest(http.MethodPost, "/internal/v1/video-library/import?filename=..%2Fescape.mp4", bytes.NewReader(video))
	escape.Header = request.Header.Clone()
	response = httptest.NewRecorder()
	s.Handler().ServeHTTP(response, escape)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "invalid_video_path") {
		t.Fatalf("escape import status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestVideoSearchResultUsesProtectedObjectContentPath(t *testing.T) {
	assetID := strings.Repeat("a", 32)
	views := videoSearchResultsForAPI([]workspace.VideoSearchResult{{
		VideoSegment: workspace.VideoSegment{AssetID: assetID, StartMS: 1000, EndMS: 2000},
		Filename:     "generated/minimax/operation-1/minimax-video.mp4",
		Score:        0.747,
	}})
	if len(views) != 1 || views[0].Filename != "minimax-video.mp4" ||
		views[0].ContentPath != "/api/v1/videos/"+assetID+"/content" || views[0].Score != 0.747 {
		t.Fatalf("unexpected views: %#v", views)
	}
}

func TestParseSingleRangeSupportsVideoSuffixRequests(t *testing.T) {
	rangeValue, err := parseSingleRange("bytes=-16", 100)
	if err != nil || rangeValue.Start != 84 || rangeValue.End != 99 {
		t.Fatalf("suffix range = %#v, %v", rangeValue, err)
	}
}
