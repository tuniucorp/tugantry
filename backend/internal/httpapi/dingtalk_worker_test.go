package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tugantry/backend/internal/dingtalkbot"
)

func TestDingTalkWorkerEndpointAuthenticatesAndStreamsSafeFailure(t *testing.T) {
	s := devServer(&fakeAgent{})
	s.cfg.DingTalkWorkerToken = strings.Repeat("d", 32)
	payload, _ := json.Marshal(dingtalkbot.WorkerRequest{Version: dingtalkbot.WorkerProtocolVersion, Message: dingtalkbot.Message{
		ID: "worker-message-1", OpenConversationID: "cid-unbound==", ConversationType: "2", SenderCorpID: "corp-1", SenderStaffID: "staff-1", Text: "你好",
	}})

	unauthorized := httptest.NewRequest(http.MethodPost, "/internal/v1/dingtalk/messages", strings.NewReader(string(payload)))
	unauthorizedResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(unauthorizedResponse, unauthorized)
	if unauthorizedResponse.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status=%d body=%s", unauthorizedResponse.Code, unauthorizedResponse.Body.String())
	}

	request := httptest.NewRequest(http.MethodPost, "/internal/v1/dingtalk/messages", strings.NewReader(string(payload)))
	request.Header.Set("Authorization", "Bearer "+strings.Repeat("d", 32))
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/x-ndjson" ||
		!strings.Contains(response.Body.String(), `"type":"result"`) || !strings.Contains(response.Body.String(), `"failed":true`) ||
		!strings.Contains(response.Body.String(), "该群尚未绑定共享任务") {
		t.Fatalf("status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
}
