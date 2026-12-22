package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	minimaxadapter "tugantry/backend/internal/integrations/minimax"
)

func TestMiniMaxVideoCanExecuteThroughUnifiedConfirmationCenter(t *testing.T) {
	var generated bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/image_generation":
			generated = true
			_, _ = w.Write([]byte(`{"id":"img-req-1","data":{"image_urls":["https://cdn.example/cat-1.jpg","https://cdn.example/cat-2.jpg"]},"metadata":{"success_count":"2","failed_count":"0"},"base_resp":{"status_code":0}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v2/video_generation":
			generated = true
			_, _ = w.Write([]byte(`{"task_id":"minimax-video-task"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v2/query/video_generation/minimax-video-task":
			_, _ = w.Write([]byte(`{"task":{"id":"minimax-video-task","status":"succeeded","content":{"url":"https://example.invalid/minimax-video.mp4"}}}`))
		default:
			t.Fatalf("unexpected MiniMax request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer upstream.Close()

	s := devServer(&fakeAgent{})
	s.cfg.MiniMaxCredentialVersion = "test-v1"
	s.minimax = minimaxadapter.New(minimaxadapter.Config{
		BaseURL:      upstream.URL,
		APIKey:       strings.Repeat("t", 32),
		AllowPrivate: true,
		Timeout:      time.Second,
	})
	principal := localDevPrincipal("alice")
	project, err := s.workspace.CreateProject(context.Background(), principal.ResourceKey, "视频项目")
	if err != nil {
		t.Fatal(err)
	}

	prepareBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("a", 32) + `","action":"minimax_video_prepare","prompt":"生成一段海边日落视频","duration":5,"resolution":"2K","ratio":"16:9"}`
	prepareRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(prepareBody))
	prepareRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	prepareResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(prepareResponse, prepareRequest)
	if prepareResponse.Code != http.StatusOK {
		t.Fatalf("prepare status=%d body=%s", prepareResponse.Code, prepareResponse.Body.String())
	}
	var prepared struct {
		ConfirmationKey string `json:"confirmationKey"`
	}
	if json.Unmarshal(prepareResponse.Body.Bytes(), &prepared) != nil || prepared.ConfirmationKey == "" {
		t.Fatalf("missing confirmation key: %s", prepareResponse.Body.String())
	}
	sameTurnBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("a", 32) + `","action":"integration_confirmation_decide","decision":"confirm","confirmationKey":"` + prepared.ConfirmationKey + `"}`
	sameTurnRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(sameTurnBody))
	sameTurnRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	sameTurnResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(sameTurnResponse, sameTurnRequest)
	if sameTurnResponse.Code != http.StatusConflict || !strings.Contains(sameTurnResponse.Body.String(), "confirmation_requires_later_turn") || generated {
		t.Fatalf("same-turn confirmation status=%d generated=%t body=%s", sameTurnResponse.Code, generated, sameTurnResponse.Body.String())
	}
	otherProject, err := s.workspace.CreateProject(context.Background(), principal.ResourceKey, "其他项目")
	if err != nil {
		t.Fatal(err)
	}
	wrongTaskBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + otherProject.Tasks[0].ID + `","runId":"` + strings.Repeat("e", 32) + `","action":"integration_confirmation_decide","decision":"confirm","confirmationKey":"` + prepared.ConfirmationKey + `"}`
	wrongTaskRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(wrongTaskBody))
	wrongTaskRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	wrongTaskResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(wrongTaskResponse, wrongTaskRequest)
	if wrongTaskResponse.Code != http.StatusNotFound || generated {
		t.Fatalf("cross-task confirmation status=%d generated=%t body=%s", wrongTaskResponse.Code, generated, wrongTaskResponse.Body.String())
	}

	confirmBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("d", 32) + `","action":"integration_confirmation_decide","decision":"confirm","confirmationKey":"` + prepared.ConfirmationKey + `"}`
	confirmRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(confirmBody))
	confirmRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	confirmResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(confirmResponse, confirmRequest)
	if confirmResponse.Code != http.StatusOK || !generated || !strings.Contains(confirmResponse.Body.String(), `"status":"accepted"`) ||
		!strings.Contains(confirmResponse.Body.String(), `"continuation":{"message":"[TuGantry 确认结果]`) ||
		!strings.Contains(confirmResponse.Body.String(), `"taskId":"`+project.Tasks[0].ID+`"`) ||
		!strings.Contains(confirmResponse.Body.String(), `不得再次调用 video generate`) {
		t.Fatalf("confirm status=%d generated=%t body=%s", confirmResponse.Code, generated, confirmResponse.Body.String())
	}
	var confirmed struct {
		OperationID string `json:"operationId"`
	}
	if json.Unmarshal(confirmResponse.Body.Bytes(), &confirmed) != nil || confirmed.OperationID == "" {
		t.Fatalf("missing operation id: %s", confirmResponse.Body.String())
	}
	statusBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("b", 32) + `","action":"minimax_video_status","operationId":"` + confirmed.OperationID + `"}`
	statusRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(statusBody))
	statusRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	statusResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(statusResponse, statusRequest)
	if statusResponse.Code != http.StatusOK || !strings.Contains(statusResponse.Body.String(), `"status":"success"`) {
		t.Fatalf("status response=%d body=%s", statusResponse.Code, statusResponse.Body.String())
	}
	retrieveBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("c", 32) + `","action":"minimax_video_retrieve","operationId":"` + confirmed.OperationID + `"}`
	retrieveRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(retrieveBody))
	retrieveRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	retrieveResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(retrieveResponse, retrieveRequest)
	if retrieveResponse.Code != http.StatusOK || !strings.Contains(retrieveResponse.Body.String(), `"projectId":"`+project.ID+`"`) {
		t.Fatalf("retrieve response=%d body=%s", retrieveResponse.Code, retrieveResponse.Body.String())
	}

	// Verify image.generate returns continuation + billing without Backend base64 download, and supports minimax_image_retrieve.
	imgPrepareBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("1", 32) + `","action":"minimax_image_prepare","prompt":"森林木屋","aspectRatio":"16:9","count":2}`
	imgPrepareReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(imgPrepareBody))
	imgPrepareReq.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	imgPrepareRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(imgPrepareRec, imgPrepareReq)
	var imgPrep struct {
		ConfirmationKey string `json:"confirmationKey"`
	}
	if imgPrepareRec.Code != http.StatusOK || json.Unmarshal(imgPrepareRec.Body.Bytes(), &imgPrep) != nil || imgPrep.ConfirmationKey == "" {
		t.Fatalf("image prepare=%d body=%s", imgPrepareRec.Code, imgPrepareRec.Body.String())
	}
	imgConfirmBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("2", 32) + `","action":"integration_confirmation_decide","decision":"confirm","confirmationKey":"` + imgPrep.ConfirmationKey + `"}`
	imgConfirmReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(imgConfirmBody))
	imgConfirmReq.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	imgConfirmRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(imgConfirmRec, imgConfirmReq)
	var imgConf struct {
		OperationID string `json:"operationId"`
	}
	if imgConfirmRec.Code != http.StatusOK || json.Unmarshal(imgConfirmRec.Body.Bytes(), &imgConf) != nil ||
		!strings.Contains(imgConfirmRec.Body.String(), `"status":"success"`) ||
		!strings.Contains(imgConfirmRec.Body.String(), `minimax image retrieve --operation-id `+imgConf.OperationID) ||
		!strings.Contains(imgConfirmRec.Body.String(), `"billingEstimate"`) {
		t.Fatalf("image confirm=%d body=%s", imgConfirmRec.Code, imgConfirmRec.Body.String())
	}
	imgRetrieveBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("3", 32) + `","action":"minimax_image_retrieve","operationId":"` + imgConf.OperationID + `"}`
	imgRetrieveReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(imgRetrieveBody))
	imgRetrieveReq.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	imgRetrieveRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(imgRetrieveRec, imgRetrieveReq)
	if imgRetrieveRec.Code != http.StatusOK || !strings.Contains(imgRetrieveRec.Body.String(), `https://cdn.example/cat-2.jpg`) || !strings.Contains(imgRetrieveRec.Body.String(), `"projectId":"`+project.ID+`"`) {
		t.Fatalf("image retrieve=%d body=%s", imgRetrieveRec.Code, imgRetrieveRec.Body.String())
	}
}
