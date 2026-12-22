package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/config"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/wecomidentity"
	"tugantry/backend/internal/workspace"
)

func newBoundWeComWorkerTestServer(t *testing.T, agent *fakeAgent) (*Server, workspace.DirectoryUser, workspace.Project, workspace.Task) {
	t.Helper()
	server := devServer(agent)
	server.cfg.WeComWorkerURL = "http://wecom-worker"
	server.cfg.WeComWorkerToken = strings.Repeat("w", 32)
	codec, err := wecomidentity.New(strings.Repeat("s", 32))
	if err != nil {
		t.Fatal(err)
	}
	server.weComIdentityCodec = codec
	principal := localDevPrincipal("alice")
	owner := workspace.DirectoryUser{Subject: principal.Subject, ResourceKey: principal.ResourceKey, Username: principal.Username, DisplayName: principal.DisplayName}
	ctx := context.Background()
	if err = server.workspace.UpsertDirectoryUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	projects, err := server.workspace.List(ctx, owner.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	project, task := projects[0], projects[0].Tasks[0]
	if err = server.workspace.UpsertWeComIdentity(ctx, workspace.WeComIdentity{Owner: owner.ResourceKey, CorpID: weComIdentityScope, UserLookup: codec.Lookup(weComIdentityScope, "alice-wecom"), UserCiphertext: "ciphertext"}); err != nil {
		t.Fatal(err)
	}
	if err = server.workspace.RegisterSharedTask(ctx, owner, project, task); err != nil {
		t.Fatal(err)
	}
	if _, err = server.workspace.BindWeComTask(ctx, owner.ResourceKey, task.ID); err != nil {
		t.Fatal(err)
	}
	return server, owner, project, task
}

func TestWeComArchivedBoundTaskReturnsSpecificReason(t *testing.T) {
	server, owner, _, task := newBoundWeComWorkerTestServer(t, &fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	if _, err := server.workspace.ArchiveNavigationTask(context.Background(), owner.ResourceKey, task.ID); err != nil {
		t.Fatal(err)
	}
	reply, err := server.processWeComMessage(context.Background(), weComInboundMessage{MessageID: "archived-task-message", SenderUserID: "alice-wecom", ChatID: "single-chat", ChatType: "single", MessageType: "text", Text: "继续"}, nil)
	if err == nil || !strings.Contains(reply, "已归档") || !strings.Contains(reply, "将当前任务绑定到我的企微") {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
}

func TestWeComRuntimeFailureDoesNotAskUserToRebind(t *testing.T) {
	baseAgent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	server, owner, _, _ := newBoundWeComWorkerTestServer(t, baseAgent)
	server.agent = &fakeNavigationAgent{fakeAgent: baseAgent, Store: server.workspace, migrationErr: errors.New("runtime starting")}
	reply, err := server.processWeComMessage(context.Background(), weComInboundMessage{MessageID: "runtime-unavailable-message", SenderUserID: "alice-wecom", ChatID: "single-chat", ChatType: "single", MessageType: "text", Text: "继续"}, nil)
	if err == nil || !strings.Contains(reply, "运行环境暂时不可用") || strings.Contains(reply, "重新绑定") {
		t.Fatalf("owner=%q reply=%q err=%v", owner.ResourceKey, reply, err)
	}
}

func TestWeComRuntimeEngineMismatchReturnsSpecificReason(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}, promptTaskErr: runtime.ErrRuntimeEngineMismatch, runtimeEngine: "codex"}
	server, _, _, task := newBoundWeComWorkerTestServer(t, agent)
	reply, err := server.processWeComMessage(context.Background(), weComInboundMessage{MessageID: "runtime-engine-mismatch-message", SenderUserID: "alice-wecom", ChatID: "single-chat", ChatType: "single", MessageType: "text", Text: "继续"}, nil)
	if !errors.Is(err, runtime.ErrRuntimeEngineMismatch) || !strings.Contains(reply, task.Name) || !strings.Contains(reply, "Pi Runtime") || !strings.Contains(reply, "Codex Runtime") || !strings.Contains(reply, "重新绑定企微") {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
}

func TestWeComPairingCodeParsingRequiresExplicitTextCommand(t *testing.T) {
	code, ok := weComPairingCodeFromMessage(weComInboundMessage{MessageType: "text", Text: "绑定 ABCDE-FGHJK"})
	if !ok || code != "ABCDEFGHJK" {
		t.Fatalf("code=%q ok=%v", code, ok)
	}
	for _, message := range []weComInboundMessage{
		{MessageType: "voice", Text: "绑定 ABCDE-FGHJK"},
		{MessageType: "text", Text: "请绑定 ABCDE-FGHJK"},
		{MessageType: "text", Text: "绑定 OOOOO-OOOOO"},
	} {
		if _, accepted := weComPairingCodeFromMessage(message); accepted {
			t.Fatalf("unexpected accepted message: %+v", message)
		}
	}
}

func TestWeComPairingConsumesCodeAndLinksTrustedSender(t *testing.T) {
	store, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	codec, err := wecomidentity.New(strings.Repeat("s", 32))
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{
		cfg:       config.Config{WeComWorkerURL: "http://worker", WeComWorkerToken: strings.Repeat("w", 32)},
		workspace: store, weComIdentityCodec: codec,
	}
	ctx := context.Background()
	owner := workspace.DirectoryUser{Subject: "subject", ResourceKey: "resource", Username: "employee", DisplayName: "员工"}
	if err = store.UpsertDirectoryUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	code := "ABCDEFGHJK"
	if err = store.PutWeComPairingCode(ctx, workspace.WeComPairingCode{
		CodeHash: codec.PairingCodeHash(code), Owner: owner.ResourceKey, SessionID: "session",
		ExpiresAt: time.Now().UTC().Add(time.Minute).Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatal(err)
	}
	message := weComInboundMessage{MessageID: "message-1", SenderUserID: "trusted-user-id", ChatID: "single-chat-session-1", ChatType: "single", MessageType: "text", Text: "绑定 ABCDE-FGHJK"}
	reply, err := server.processWeComMessage(ctx, message, nil)
	if err != nil || !strings.Contains(reply, "绑定成功") {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	linked, err := store.WeComOwnerByLookup(ctx, codec.Lookup(weComIdentityScope, message.SenderUserID))
	if err != nil || linked.ResourceKey != owner.ResourceKey {
		t.Fatalf("linked=%+v err=%v", linked, err)
	}
	identity, err := store.WeComIdentity(ctx, owner.ResourceKey)
	if err != nil {
		t.Fatal(err)
	}
	linkedUserID, userErr := codec.Decrypt(identity.UserCiphertext)
	linkedChatID, chatErr := codec.DecryptChatID(identity.ChatCiphertext)
	if userErr != nil || chatErr != nil || linkedUserID != message.SenderUserID || linkedChatID != message.ChatID {
		t.Fatalf("linked user=%q chat=%q userErr=%v chatErr=%v", linkedUserID, linkedChatID, userErr, chatErr)
	}
	message.MessageID = "message-2"
	if _, err = server.processWeComMessage(ctx, message, nil); err == nil {
		t.Fatal("pairing code must not be reusable")
	}
}

func TestWeComInboundMessageRefreshesLegacyChatRoute(t *testing.T) {
	server, owner, _, task := newBoundWeComWorkerTestServer(t, &fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	if _, err := server.workspace.ArchiveNavigationTask(context.Background(), owner.ResourceKey, task.ID); err != nil {
		t.Fatal(err)
	}
	message := weComInboundMessage{MessageID: "refresh-chat-message", SenderUserID: "alice-wecom", ChatID: "current-single-chat", ChatType: "single", MessageType: "text", Text: "继续"}
	_, _ = server.processWeComMessage(context.Background(), message, nil)
	identity, err := server.workspace.WeComIdentity(context.Background(), owner.ResourceKey)
	if err != nil {
		t.Fatal(err)
	}
	chatID, err := server.weComIdentityCodec.DecryptChatID(identity.ChatCiphertext)
	if err != nil || chatID != message.ChatID {
		t.Fatalf("chatID=%q err=%v", chatID, err)
	}
}

func TestValidWeComInboundMessageTreatsChatIDAsRoutingMetadata(t *testing.T) {
	valid := weComInboundMessage{
		MessageID:    "message-1",
		SenderUserID: "employee-userid-456",
		ChatID:       "single-chat-session-123",
		ChatType:     "single",
		MessageType:  "text",
		Text:         "绑定 ABCDE-FGHJK",
	}
	if !validWeComInboundMessage(valid) {
		t.Fatal("single-chat messages must not require chatID to equal senderUserID")
	}

	for name, mutate := range map[string]func(*weComInboundMessage){
		"empty chat ID":   func(message *weComInboundMessage) { message.ChatID = "" },
		"control chat ID": func(message *weComInboundMessage) { message.ChatID = "chat\nother" },
		"group chat":      func(message *weComInboundMessage) { message.ChatType = "group" },
	} {
		t.Run(name, func(t *testing.T) {
			message := valid
			mutate(&message)
			if validWeComInboundMessage(message) {
				t.Fatalf("unexpected accepted message: %+v", message)
			}
		})
	}
}

func TestValidateWeComArgvAllowsOnlyReviewedReads(t *testing.T) {
	allowed := [][]string{
		{"identity", "whoami"},
		{"contact", "users", "search", "--json", `{"keywords":["张三"]}`},
		{"meeting", "original", "get", "--json", `{"meeting_id":"m1"}`},
		{"calendar", "schedules", "search", "--json", `{}`},
		{"meeting", "rooms", "search", "--json", `{}`},
		{"doc", "search", "--schema"},
	}
	for _, argv := range allowed {
		if status, code := validateWeComArgv(argv); status != 0 {
			t.Fatalf("argv=%v status=%d code=%s", argv, status, code)
		}
	}
	blocked := [][]string{
		{"auth", "init"},
		{"message", "aibot", "send", "--json", `{"content":"hello"}`},
		{"message", "aibot", "send-file", "--json", `{"chat_id":"self","msg_type":"file"}`},
		{"todo", "create", "--json", `{}`},
		{"disk", "files", "download", "--json", `{"file_id":"f1"}`},
		{"doc", "search", "--output", "/tmp/result.json"},
	}
	for _, argv := range blocked {
		if status, _ := validateWeComArgv(argv); status != http.StatusForbidden {
			t.Fatalf("argv=%v should be forbidden, got %d", argv, status)
		}
	}
}

func TestSanitizeWeComSessionsRemovesInternalChatID(t *testing.T) {
	result := sanitizeWeComSessions(toolworker.Result{Stdout: `{"sessions":[{"chat_id":"secret","chat_name":"研发群","chat_type":"group"}],"sessions_count":1}`})
	if result.ExitCode != 0 || strings.Contains(result.Stdout, "secret") || !strings.Contains(result.Stdout, "研发群") {
		t.Fatalf("unexpected sanitized result: %+v", result)
	}
}

func TestValidateWeComArgvRejectsMalformedJSON(t *testing.T) {
	if status, _ := validateWeComArgv([]string{"todo", "list", "--json", "[]"}); status != http.StatusBadRequest {
		t.Fatalf("expected bad request, got %d", status)
	}
}

func TestRuntimeWeComProxyCannotAttachFileContent(t *testing.T) {
	agent := &weComConfirmationAgent{fakeAgent: &fakeAgent{}}
	s := devServer(agent)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/wecom/execute", strings.NewReader(`{"argv":["identity","whoami"],"file":{"name":"secret.txt","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","dataBase64":"c2VjcmV0"}}`))
	request.Header.Set("X-TuGantry-Principal", "alice")
	request.Header.Set("Authorization", "Bearer runtime-token")
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "invalid_request") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}
