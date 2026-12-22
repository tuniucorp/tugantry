package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/wecomidentity"
	"tugantry/backend/internal/workspace"
)

type weComConfirmationAgent struct {
	*fakeAgent
	sent      bool
	sentFile  bool
	deadlines []time.Time
	afterSend func()
}

func (a *weComConfirmationAgent) AuthenticateWeComRuntime(context.Context, string, string) bool {
	return true
}
func (a *weComConfirmationAgent) ExecuteWeCom(ctx context.Context, _ string, request toolworker.Request) (toolworker.Result, error) {
	if deadline, ok := ctx.Deadline(); ok {
		a.deadlines = append(a.deadlines, deadline)
	}
	command := strings.Join(request.Argv, " ")
	switch command {
	case "identity whoami":
		return toolworker.Result{Stdout: `{"userid":"bot-owner"}`}, nil
	case "message aibot sessions list":
		return toolworker.Result{Stdout: `{"sessions":[{"chat_id":"internal-chat-id","chat_name":"研发群","chat_type":"group"}],"sessions_count":1}`}, nil
	default:
		if len(request.Argv) == 5 && strings.Join(request.Argv[:3], " ") == "message aibot send" {
			var payload struct {
				ChatID   string `json:"chat_id"`
				Type     string `json:"msg_type"`
				Markdown struct {
					Content string `json:"content"`
				} `json:"markdown"`
			}
			if json.Unmarshal([]byte(request.Argv[4]), &payload) != nil || payload.ChatID != "internal-chat-id" || payload.Type != "markdown" || payload.Markdown.Content != "发布完成" {
				return toolworker.Result{ExitCode: 2}, nil
			}
			a.sent = true
			return toolworker.Result{Stdout: `{}`}, nil
		}
	}
	return toolworker.Result{ExitCode: 2}, nil
}

func (a *weComConfirmationAgent) ExecuteWeComFile(ctx context.Context, _ string, request toolworker.FileRequest) (toolworker.Result, error) {
	if deadline, ok := ctx.Deadline(); ok {
		a.deadlines = append(a.deadlines, deadline)
	}
	if len(request.Argv) == 3 && strings.Join(request.Argv, " ") == "tugantry file stage" {
		data, decodeErr := base64.StdEncoding.DecodeString(request.File.DataBase64)
		if decodeErr != nil || request.File.Name != "季度报告.pdf" || string(data) != "quarterly report" {
			return toolworker.Result{ExitCode: 2}, nil
		}
		return toolworker.Result{Stdout: `{"stageId":"0123456789abcdef0123456789abcdef","fileName":"季度报告.pdf","size":16,"sha256":"` + request.File.SHA256 + `"}`}, nil
	}
	if len(request.Argv) != 5 || strings.Join(request.Argv[:3], " ") != "tugantry file send-staged" {
		return toolworker.Result{ExitCode: 2}, nil
	}
	var payload struct {
		TargetID string `json:"target_id"`
		Type     string `json:"msg_type"`
	}
	if json.Unmarshal([]byte(request.Argv[4]), &payload) != nil || payload.TargetID != "trusted-user-id" || payload.Type != "file" || request.File.Name != "季度报告.pdf" || request.File.StageID != "0123456789abcdef0123456789abcdef" || request.File.DataBase64 != "" {
		return toolworker.Result{ExitCode: 2}, nil
	}
	a.sentFile = true
	if a.afterSend != nil {
		a.afterSend()
	}
	return toolworker.Result{Stdout: `{"success":true}`}, nil
}

func TestWeComTaskFileIsSentDirectlyToSelf(t *testing.T) {
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprint("persist-failure-", fails), func(t *testing.T) {
			artifactData := []byte("quarterly report")
			agent := &weComConfirmationAgent{fakeAgent: &fakeAgent{}}
			s := devServer(agent)
			codec, err := wecomidentity.New(strings.Repeat("s", 32))
			if err != nil {
				t.Fatal(err)
			}
			if fails {
				agent.afterSend = func() { _ = s.workspace.Close() }
			}
			s.weComIdentityCodec = codec
			principal := localDevPrincipal("alice")
			ciphertext, err := codec.Encrypt("trusted-user-id")
			if err != nil {
				t.Fatal(err)
			}
			chatCiphertext, err := codec.EncryptChatID("trusted-single-chat")
			if err != nil {
				t.Fatal(err)
			}
			if err = s.workspace.UpsertWeComIdentity(context.Background(), workspace.WeComIdentity{
				Owner: principal.ResourceKey, CorpID: weComIdentityScope, UserLookup: codec.Lookup(weComIdentityScope, "trusted-user-id"), UserCiphertext: ciphertext, ChatCiphertext: chatCiphertext, DisplayName: "Alice",
			}); err != nil {
				t.Fatal(err)
			}
			project, err := s.workspace.CreateProject(context.Background(), principal.ResourceKey, "文件项目")
			if err != nil {
				t.Fatal(err)
			}
			send := map[string]any{
				"principal": principal.ResourceKey, "taskId": project.Tasks[0].ID, "runId": strings.Repeat("a", 32),
				"action": "wecom_file_send_self_direct", "fileData": base64.StdEncoding.EncodeToString(artifactData), "fileName": "季度报告.pdf",
			}
			sendJSON, _ := json.Marshal(send)
			sendRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(string(sendJSON)))
			sendRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
			sendResponse := httptest.NewRecorder()
			s.Handler().ServeHTTP(sendResponse, sendRequest)
			if len(agent.deadlines) != 3 || !agent.deadlines[0].Equal(agent.deadlines[1]) || !agent.deadlines[1].Equal(agent.deadlines[2]) || time.Until(agent.deadlines[0]) > 55*time.Second {
				t.Fatalf("file phases do not share one deadline: %v", agent.deadlines)
			}
			if fails {
				if sendResponse.Code != 502 || !agent.sentFile || !strings.Contains(sendResponse.Body.String(), "wecom_file_result_unknown") {
					t.Fatalf("false success: %d %s", sendResponse.Code, sendResponse.Body.String())
				}
				return
			}
			if sendResponse.Code != http.StatusOK || !agent.sentFile || strings.Contains(sendResponse.Body.String(), "trusted-user-id") || strings.Contains(sendResponse.Body.String(), "trusted-single-chat") || strings.Contains(sendResponse.Body.String(), "confirmationKey") || !strings.Contains(sendResponse.Body.String(), `"status":"success"`) {
				t.Fatalf("send status=%d sent=%t body=%s", sendResponse.Code, agent.sentFile, sendResponse.Body.String())
			}
		})
	}
}

func TestWeComTaskFileTargetUsesVerifiedUserWithoutChatRoute(t *testing.T) {
	agent := &weComConfirmationAgent{fakeAgent: &fakeAgent{}}
	s := devServer(agent)
	codec, err := wecomidentity.New(strings.Repeat("s", 32))
	if err != nil {
		t.Fatal(err)
	}
	s.weComIdentityCodec = codec
	principal := localDevPrincipal("alice")
	userCiphertext, err := codec.Encrypt("trusted-user-id")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.UpsertWeComIdentity(context.Background(), workspace.WeComIdentity{
		Owner: principal.ResourceKey, CorpID: weComIdentityScope, UserLookup: codec.Lookup(weComIdentityScope, "trusted-user-id"), UserCiphertext: userCiphertext,
	}); err != nil {
		t.Fatal(err)
	}
	targetID, _, credentialVersion, err := s.currentWeComSelf(context.Background(), agent, principal.ResourceKey)
	if err != nil || targetID != "trusted-user-id" || !strings.HasPrefix(credentialVersion, "wecom-self-3-") {
		t.Fatalf("target=%q credentialVersion=%q err=%v", targetID, credentialVersion, err)
	}
}

func TestWeComFileNameIsSingleSafeName(t *testing.T) {
	if name, ok := validWeComFileName("季度报告.pdf"); !ok || name != "季度报告.pdf" {
		t.Fatalf("expected valid filename, name=%q ok=%t", name, ok)
	}
	for _, name := range []string{"", "../secret.pdf", "nested/report.pdf", ".", ".."} {
		if _, ok := validWeComFileName(name); ok {
			t.Fatalf("unexpected accepted filename %q", name)
		}
	}
}

func TestWeComFileExecutionOutcomePreservesReviewedWorkerCodes(t *testing.T) {
	tests := []struct {
		name, workerCode, wantStatus, wantCode string
		wantHTTP                               int
	}{
		{name: "stage expired", workerCode: "wecom_file_stage_not_found", wantStatus: "failed", wantCode: "wecom_file_stage_not_found", wantHTTP: http.StatusConflict},
		{name: "upload failed", workerCode: "wecom_media_upload_failed", wantStatus: "failed", wantCode: "wecom_media_upload_failed", wantHTTP: http.StatusBadGateway},
		{name: "send uncertain", workerCode: "wecom_file_send_failed", wantStatus: "unknown", wantCode: "wecom_file_send_failed", wantHTTP: http.StatusBadGateway},
		{name: "unreviewed", workerCode: "unexpected_internal_detail", wantStatus: "unknown", wantCode: "wecom_file_result_unknown", wantHTTP: http.StatusBadGateway},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := &toolworker.WorkerError{StatusCode: http.StatusBadGateway, Code: test.workerCode}
			status, code, responseStatus := weComFileExecutionOutcome(toolworker.Result{}, err)
			if status != test.wantStatus || code != test.wantCode || responseStatus != test.wantHTTP {
				t.Fatalf("status=%q code=%q http=%d", status, code, responseStatus)
			}
		})
	}
	status, code, responseStatus := weComFileExecutionOutcome(toolworker.Result{}, errors.New("network failure"))
	if status != "unknown" || code != "wecom_file_result_unknown" || responseStatus != http.StatusBadGateway {
		t.Fatalf("fallback status=%q code=%q http=%d", status, code, responseStatus)
	}
}

func TestWeComMessageUsesUnifiedConfirmationAndHidesChatID(t *testing.T) {
	agent := &weComConfirmationAgent{fakeAgent: &fakeAgent{}}
	s := devServer(agent)
	cookie := loginCookieAs(t, s, "alice")
	principal := localDevPrincipal("alice")
	project, err := s.workspace.CreateProject(context.Background(), principal.ResourceKey, "消息项目")
	if err != nil {
		t.Fatal(err)
	}
	prepareBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + strings.Repeat("a", 32) + `","action":"wecom_message_prepare","chatName":"研发群","content":"发布完成"}`
	prepareRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(prepareBody))
	prepareRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	prepareResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(prepareResponse, prepareRequest)
	if prepareResponse.Code != http.StatusOK || strings.Contains(prepareResponse.Body.String(), "internal-chat-id") {
		t.Fatalf("prepare status=%d body=%s", prepareResponse.Code, prepareResponse.Body.String())
	}
	var prepared struct {
		ConfirmationKey string `json:"confirmationKey"`
	}
	if json.Unmarshal(prepareResponse.Body.Bytes(), &prepared) != nil || prepared.ConfirmationKey == "" {
		t.Fatalf("missing confirmation: %s", prepareResponse.Body.String())
	}
	confirmRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/integrations/confirmations/"+prepared.ConfirmationKey, strings.NewReader(`{"decision":"confirm"}`))
	confirmRequest.Header.Set("Origin", "http://tugantry.test")
	confirmRequest.AddCookie(cookie)
	confirmResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(confirmResponse, confirmRequest)
	if confirmResponse.Code != http.StatusOK || !agent.sent || strings.Contains(confirmResponse.Body.String(), "internal-chat-id") {
		t.Fatalf("confirm status=%d sent=%t body=%s", confirmResponse.Code, agent.sent, confirmResponse.Body.String())
	}
}

func TestLegacyConfirmedWeComFileSharesDeadlineAndCannotBeReclaimed(t *testing.T) {
	ctx := context.Background()
	agent := &weComConfirmationAgent{fakeAgent: &fakeAgent{}}
	s := devServer(agent)
	codec, err := wecomidentity.New(strings.Repeat("s", 32))
	if err != nil {
		t.Fatal(err)
	}
	s.weComIdentityCodec = codec
	principal := localDevPrincipal("alice")
	cipher, err := codec.Encrypt("trusted-user-id")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.UpsertWeComIdentity(ctx, workspace.WeComIdentity{Owner: principal.ResourceKey, CorpID: weComIdentityScope, UserLookup: codec.Lookup(weComIdentityScope, "trusted-user-id"), UserCiphertext: cipher}); err != nil {
		t.Fatal(err)
	}
	project, err := s.workspace.CreateProject(ctx, principal.ResourceKey, "旧确认文件")
	if err != nil {
		t.Fatal(err)
	}
	_, _, version, err := s.currentWeComSelf(ctx, agent, principal.ResourceKey)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(weComFilePayload{StageID: "0123456789abcdef0123456789abcdef", FileName: "季度报告.pdf", Size: 16, SHA256: strings.Repeat("a", 64)})
	operation, err := s.workspace.CreateIntegrationOperation(ctx, workspace.IntegrationOperation{
		Owner: principal.ResourceKey, ActorUsername: "alice", TaskID: project.Tasks[0].ID, ProjectID: project.ID, PreparedRunID: strings.Repeat("b", 32), Provider: "wecom", Operation: "file.send_self", Risk: "write", InputDigest: strings.Repeat("a", 64), PayloadJSON: string(payload), CredentialVersion: version,
	})
	if err != nil {
		t.Fatal(err)
	}
	input, _ := json.Marshal(map[string]any{"principal": principal.ResourceKey, "taskId": project.Tasks[0].ID, "runId": strings.Repeat("c", 32), "action": "wecom_file_send_self", "confirmed": true, "confirmationKey": operation.ConfirmationKey})
	for attempt := 0; attempt < 2; attempt++ {
		agent.sentFile = false
		req := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(string(input)))
		req.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, req)
		if attempt == 0 && (res.Code != 200 || !agent.sentFile) {
			t.Fatalf("first send: %d %s", res.Code, res.Body)
		}
		if attempt == 1 && (res.Code != 409 || agent.sentFile) {
			t.Fatalf("repeated send: %d %s", res.Code, res.Body)
		}
	}
	if len(agent.deadlines) != 3 || !agent.deadlines[0].Equal(agent.deadlines[1]) || time.Until(agent.deadlines[0]) > 55*time.Second {
		t.Fatalf("missing legacy deadline: %v", agent.deadlines)
	}
}
