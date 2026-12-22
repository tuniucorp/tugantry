package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	hunyuan3d "tugantry/backend/internal/integrations/hunyuan3d"
)

func TestHunyuan3DCanExecuteThroughUnifiedConfirmationCenter(t *testing.T) {
	var generated bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/ai3d/submit":
			generated = true
			_, _ = w.Write([]byte(`{"Response":{"JobId":"job_test_123","RequestId":"req-1"}}`))
		case "/v1/ai3d/query":
			_, _ = w.Write([]byte(`{"Response":{"Status":"DONE","RequestId":"req-2","ResultFile3Ds":[{"Type":"GLB","Url":"https://example.invalid/model.glb"}]}}`))
		default:
			t.Fatalf("unexpected upstream request %s", r.URL.Path)
		}
	}))
	defer upstream.Close()

	s := devServer(&fakeAgent{})
	s.cfg.Hunyuan3DCredentialVersion = "test-v1"
	s.hunyuan3d = hunyuan3d.New(hunyuan3d.Config{
		BaseURL:      upstream.URL,
		APIKey:       strings.Repeat("h", 32),
		AllowPrivate: true,
		Timeout:      time.Second,
	})
	cookie := loginCookieAs(t, s, "alice")
	principal := localDevPrincipal("alice")
	project, err := s.workspace.CreateProject(context.Background(), principal.ResourceKey, "3D 项目")
	if err != nil {
		t.Fatal(err)
	}
	call := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
		result := httptest.NewRecorder()
		s.Handler().ServeHTTP(result, req)
		return result
	}
	prepare := call(`{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("a", 32) + `","action":"hunyuan_3d_prepare","prompt":"一只拿着工具的小牛","mode":"pro"}`)
	var prepared struct {
		ConfirmationKey string `json:"confirmationKey"`
	}
	_ = json.Unmarshal(prepare.Body.Bytes(), &prepared)
	if prepare.Code != http.StatusOK || prepared.ConfirmationKey == "" {
		t.Fatalf("prepare status=%d body=%s", prepare.Code, prepare.Body.String())
	}
	confirmReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/integrations/confirmations/"+prepared.ConfirmationKey, strings.NewReader(`{"decision":"confirm"}`))
	confirmReq.Header.Set("Origin", "http://tugantry.test")
	confirmReq.AddCookie(cookie)
	confirm := httptest.NewRecorder()
	s.Handler().ServeHTTP(confirm, confirmReq)
	var accepted struct {
		OperationID string `json:"operationId"`
	}
	_ = json.Unmarshal(confirm.Body.Bytes(), &accepted)
	if confirm.Code != http.StatusOK || !generated || accepted.OperationID == "" || !strings.Contains(confirm.Body.String(), `"status":"accepted"`) {
		t.Fatalf("confirm status=%d body=%s", confirm.Code, confirm.Body.String())
	}
	status := call(`{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("b", 32) + `","action":"hunyuan_3d_status","operationId":"` + accepted.OperationID + `"}`)
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"status":"success"`) {
		t.Fatalf("status=%d body=%s", status.Code, status.Body.String())
	}
	retrieve := call(`{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("c", 32) + `","action":"hunyuan_3d_retrieve","operationId":"` + accepted.OperationID + `"}`)
	if retrieve.Code != http.StatusOK || !strings.Contains(retrieve.Body.String(), `"projectId":"`+project.ID+`"`) || !strings.Contains(retrieve.Body.String(), `model.glb`) {
		t.Fatalf("retrieve=%d body=%s", retrieve.Code, retrieve.Body.String())
	}
}
