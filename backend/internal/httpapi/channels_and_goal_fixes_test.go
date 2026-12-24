package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/dingtalkbot"
	"tugantry/backend/internal/litellm"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/wecomidentity"
	"tugantry/backend/internal/workspace"
)

type recordingPromptAgent struct {
	*fakeAgent
	lastDisabled []string
	staffEmails  map[string]string
}

func (a *recordingPromptAgent) PromptTask(ctx context.Context, resourceKey string, task runtime.TaskRef, prompt string, emit func(runtime.Event) error) error {
	a.lastDisabled = append([]string(nil), task.DisabledSkills...)
	return a.fakeAgent.PromptTask(ctx, resourceKey, task, prompt, emit)
}

func (a *recordingPromptAgent) DingTalkStaffEmail(_ context.Context, _ string, staffID string) (string, error) {
	if email, ok := a.staffEmails[staffID]; ok {
		return email, nil
	}
	return "", context.DeadlineExceeded
}

func TestPersonalChannelWorkersDisableLocalComputerOnSharedTasks(t *testing.T) {
	agent := &recordingPromptAgent{fakeAgent: &fakeAgent{}}
	s := devServer(agent)
	ctx := context.Background()
	alice := localDevPrincipal("alice")
	if err := s.workspace.UpsertDirectoryUser(ctx, directoryUser(alice)); err != nil {
		t.Fatal(err)
	}
	projects, err := s.workspace.List(ctx, alice.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace projects=%+v err=%v", projects, err)
	}
	task := projects[0].Tasks[0]
	bob := localDevPrincipal("bob")
	if _, err = s.workspace.ShareTask(ctx, directoryUser(alice), projects[0], task, directoryUser(bob)); err != nil {
		t.Fatal(err)
	}
	// Bind the task to a DingTalk group so it is classified as a shared task.
	if _, err = s.workspace.BindDingTalkTask(ctx, alice.Subject, task.ID, "cid-shared-guard==", "共享群"); err != nil {
		t.Fatal(err)
	}

	// 1. DingTalk personal chat turn must strip local-computer on shared tasks.
	dtCodec, err := wecomidentity.NewForChannel(strings.Repeat("s", 32), "dingtalk")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.DingTalkBotClientID = "dt-client"
	s.cfg.DingTalkWorkerToken = strings.Repeat("d", 32)
	s.dingTalkIdentityCodec = dtCodec
	dtCipher, err := dtCodec.Encrypt("staff-alice")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.UpsertDingTalkIdentity(ctx, workspace.DingTalkIdentity{
		Owner: alice.ResourceKey, CorpID: "corp-1", StaffLookup: dtCodec.Lookup("corp-1", "staff-alice"), StaffCiphertext: dtCipher, DisplayName: alice.DisplayName,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.BindDingTalkPersonalTask(ctx, alice.ResourceKey, task.ID); err != nil {
		t.Fatal(err)
	}
	reply, err := s.ProcessDingTalkMessage(ctx, dingtalkbot.Message{
		ID: "dt-shared-guard-1", ConversationType: "1", OpenConversationID: "cid-single==", SenderCorpID: "corp-1", SenderStaffID: "staff-alice", Text: "继续任务",
	})
	if err != nil || reply == "" {
		t.Fatalf("dingtalk personal reply=%q err=%v", reply, err)
	}
	if !slices.Contains(agent.lastDisabled, "local-computer") {
		t.Fatalf("expected local-computer to be disabled on shared DingTalk personal task, got %v", agent.lastDisabled)
	}

	// 2. WeCom personal chat turn must also strip local-computer on shared tasks.
	agent.lastDisabled = nil
	wcCodec, err := wecomidentity.New(strings.Repeat("s", 32))
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.WeComWorkerURL = "http://wecom.test:8805"
	s.cfg.WeComWorkerToken = strings.Repeat("w", 32)
	s.weComIdentityCodec = wcCodec
	wcCipher, err := wcCodec.Encrypt("wc-alice")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.UpsertWeComIdentity(ctx, workspace.WeComIdentity{
		Owner: alice.ResourceKey, CorpID: weComIdentityScope, UserLookup: wcCodec.Lookup(weComIdentityScope, "wc-alice"), UserCiphertext: wcCipher, DisplayName: alice.DisplayName,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.BindWeComTask(ctx, alice.ResourceKey, task.ID); err != nil {
		t.Fatal(err)
	}
	wcReply, err := s.processWeComMessage(ctx, weComInboundMessage{
		MessageID: "wc-shared-guard-1", SenderUserID: "wc-alice", ChatID: "wc-alice", ChatType: "single", MessageType: "text", Text: "继续任务",
	}, nil)
	if err != nil || wcReply == "" {
		t.Fatalf("wecom personal reply=%q err=%v", wcReply, err)
	}
	if !slices.Contains(agent.lastDisabled, "local-computer") {
		t.Fatalf("expected local-computer to be disabled on shared WeCom personal task, got %v", agent.lastDisabled)
	}
}

func TestDingTalkGroupResolvesPairedAndEmailMatchedUsersWithoutUsernamePrefixAssumption(t *testing.T) {
	agent := &recordingPromptAgent{
		fakeAgent: &fakeAgent{},
		staffEmails: map[string]string{
			"staff-carol": "carol.chen@external-org.example",
		},
	}
	s := devServer(agent)
	ctx := context.Background()
	alice := localDevPrincipal("alice")
	if err := s.workspace.UpsertDirectoryUser(ctx, directoryUser(alice)); err != nil {
		t.Fatal(err)
	}
	// External OIDC / builtin users whose login username differs from their email prefix.
	bobExternal := workspace.DirectoryUser{
		Subject: "sub-bob-ext", ResourceKey: auth.ResourceKey("oidc", "sub-bob-ext"),
		Username: "bob_login", DisplayName: "Bob Lin", Email: "bob.lin@external-org.example",
	}
	carolExternal := workspace.DirectoryUser{
		Subject: "sub-carol-ext", ResourceKey: auth.ResourceKey("oidc", "sub-carol-ext"),
		Username: "carol_login", DisplayName: "Carol Chen", Email: "carol.chen@external-org.example",
	}
	for _, u := range []workspace.DirectoryUser{bobExternal, carolExternal} {
		if err := s.workspace.UpsertDirectoryUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	projects, err := s.workspace.List(ctx, alice.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace err=%v", err)
	}
	task := projects[0].Tasks[0]
	if _, err = s.workspace.ShareTask(ctx, directoryUser(alice), projects[0], task, bobExternal); err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.BindDingTalkTask(ctx, alice.Subject, task.ID, "cid-oss-group==", "开源测试群"); err != nil {
		t.Fatal(err)
	}

	dtCodec, err := wecomidentity.NewForChannel(strings.Repeat("s", 32), "dingtalk")
	if err != nil {
		t.Fatal(err)
	}
	s.dingTalkIdentityCodec = dtCodec
	bobCipher, err := dtCodec.Encrypt("staff-bob")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.UpsertDingTalkIdentity(ctx, workspace.DingTalkIdentity{
		Owner: bobExternal.ResourceKey, CorpID: "corp-oss", StaffLookup: dtCodec.Lookup("corp-oss", "staff-bob"), StaffCiphertext: bobCipher, DisplayName: bobExternal.DisplayName,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Paired member resolves directly via DingTalk identity even without staff-email lookup.
	reply, err := s.ProcessDingTalkMessage(ctx, dingtalkbot.Message{
		ID: "oss-group-1", ConversationType: "2", OpenConversationID: "cid-oss-group==", SenderCorpID: "corp-oss", SenderStaffID: "staff-bob", Text: "检查进展",
	})
	if err != nil || reply == "" {
		t.Fatalf("paired group member failed: reply=%q err=%v", reply, err)
	}

	// 2. Unpaired member resolves via DirectoryUserByEmail even when username != email prefix.
	reply, err = s.ProcessDingTalkMessage(ctx, dingtalkbot.Message{
		ID: "oss-group-2", ConversationType: "2", OpenConversationID: "cid-oss-group==", SenderCorpID: "corp-oss", SenderStaffID: "staff-carol", Text: "检查进展",
	})
	if err != nil || reply == "" {
		t.Fatalf("email-matched group member failed: reply=%q err=%v", reply, err)
	}
}

func TestEvaluateGoalWorksInDirectModeWithoutCredentialStore(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "complete"}},
			},
		})
	}))
	defer upstream.Close()

	store, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// runtime.Echo does NOT implement litellm.CredentialStore (mirrors RUNTIME_MODE=bridge).
	agent, err := runtime.NewEcho("", "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Environment:              "test",
		AuthMode:                 "dev",
		DevPrincipal:             "alice",
		RuntimeMode:              "echo",
		PublicURL:                "http://tugantry.test",
		FrontendURL:              "http://tugantry.test",
		AllowedOrigins:           []string{"http://tugantry.test"},
		SessionSecret:            strings.Repeat("s", 32),
		SessionIdle:              time.Hour,
		SessionAbsolute:          time.Hour,
		RequestTimeout:           time.Minute,
		LiteLLMBaseURL:           upstream.URL + "/v1",
		LiteLLMAPIKey:            "sk-direct-test-key",
		LiteLLMModels:            []string{"deepseek-chat"},
		CompanyDefaultModel:      "deepseek-chat",
		GoalEvaluationModel:      "deepseek-chat",
		AllowPrivateLLMEndpoints: true,
	}
	s := New(cfg, nil, agent, store)
	cookie := loginCookie(t, s)
	projects, err := store.List(context.Background(), localDevPrincipal("alice").ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("projects=%+v err=%v", projects, err)
	}
	task := projects[0].Tasks[0]
	id := strings.Repeat("b", 32)
	req := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+task.ID+"/goal/evaluate",
		strings.NewReader(`{"id":"`+id+`","goal":"验证目标模式","answer":"已全部完成并验证","attempt":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://tugantry.test")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"complete"`) {
		t.Fatalf("expected direct-mode goal evaluation 200 complete, got status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Non-direct LiteLLM client without CredentialStore must still fail closed with 503.
	nonDirect, err := litellm.New(upstream.URL+"/v1", strings.Repeat("a", 16), "tugantry", []string{"deepseek-chat"}, 5e9)
	if err != nil {
		t.Fatal(err)
	}
	nonDirect.SetAllowPrivateEndpoints(true)
	if err = nonDirect.ConfigureGoalModel("deepseek-chat"); err != nil {
		t.Fatal(err)
	}
	s.llmMu.Lock()
	s.goalEvaluator = nonDirect
	s.llmMu.Unlock()
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+task.ID+"/goal/evaluate",
		strings.NewReader(`{"id":"`+id+`","goal":"验证目标模式","answer":"已完成","attempt":1}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Origin", "http://tugantry.test")
	req2.AddCookie(cookie)
	s.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected non-direct goal evaluation without CredentialStore to fail closed 503, got %d body=%s", rec2.Code, rec2.Body.String())
	}
}
