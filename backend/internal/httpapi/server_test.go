package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/dingtalkbot"
	"tugantry/backend/internal/litellm"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/wecomidentity"
	"tugantry/backend/internal/workspace"
	"tugantry/backend/internal/xhsworker"
)

type fakeAgent struct {
	personalSkills      []runtime.Skill
	settings            runtime.ModelSettings
	configured          runtime.ModelConfig
	historyTask         runtime.TaskRef
	historyPage         *runtime.HistoryPage
	historyRuntimeReady bool
	historyErr          error
	memberMessageTask   runtime.TaskRef
	memberMessageOwner  string
	memberMessageActor  string
	memberMessageText   string
	archivedTask        runtime.TaskRef
	restoredTask        runtime.TaskRef
	replacedTask        runtime.TaskRef
	replacedText        string
	abortedTask         runtime.TaskRef
	abortTaskErr        error
	steeredTask         runtime.TaskRef
	steeredGuidanceID   string
	steeredText         string
	steerTaskErr        error
	resumedTask         runtime.TaskRef
	resumeDelay         time.Duration
	promptedTask        runtime.TaskRef
	promptTaskErr       error
	promptAfterDone     func()
	resumeAfterDone     func()
	dingTalkPrincipal   string
	dingTalkStatus      runtime.DingTalkAuthSettings
	openAIPrincipal     string
	openAIStatus        runtime.OpenAIAuthSettings
	openAIRemoved       bool
	xhsPrincipal        string
	xhsStatus           runtime.XiaohongshuAuthSettings
	xhsAuthErr          error
	xhsRuntimeErr       error
	skillPrincipal      string
	skillModelID        string
	skillsErr           error
	warmStarted         chan string
	runtimeStatus       runtime.RuntimeStatus
	runtimeEngine       string
	runtimeSwitchErr    error
	runtimeSwitchOwner  string
	filesEndpoint       *url.URL
	preparedProjectID   string
	preparedProjectKey  string
	promptPrincipal     string
	promptTask          runtime.TaskRef
	dingTalkStaffEmails map[string]string
	dingTalkStaffID     string
	dingTalkStaffOwner  string
	dingTalkStaffErr    error
	attachments         map[string]runtime.AttachmentContent
	workspaceUsage      runtime.WorkspaceUsage
	usagePrincipal      string
	cacheClearPrincipal string
	cacheClearErr       error
	liteLLMCredential   litellm.Credential
}

func (f *fakeAgent) LiteLLMCredential(context.Context, string) (litellm.Credential, bool, error) {
	return f.liteLLMCredential, f.liteLLMCredential.Key != "", nil
}
func (f *fakeAgent) StoreLiteLLMCredential(_ context.Context, _ string, credential litellm.Credential) error {
	f.liteLLMCredential = credential
	return nil
}

type fakeGoalEvaluator struct {
	status, resource, goal, answer string
	attempt                        int
	err                            error
}

func (f *fakeGoalEvaluator) EvaluateGoal(_ context.Context, _ litellm.CredentialStore, resource, goal, answer string, attempt int) (litellm.GoalEvaluation, error) {
	f.resource, f.goal, f.answer, f.attempt = resource, goal, answer, attempt
	return litellm.GoalEvaluation{Status: f.status}, f.err
}

type fakeNavigationAgent struct {
	*fakeAgent
	*workspace.Store
	migratedOwner string
	snapshot      workspace.NavigationSnapshot
	migrationErr  error
}

func (f *fakeNavigationAgent) MigrateNavigation(_ context.Context, owner string, snapshot workspace.NavigationSnapshot) error {
	f.migratedOwner, f.snapshot = owner, snapshot
	return f.migrationErr
}

func (f *fakeAgent) AuthenticateDreaminaRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "runtime-dreamina-token"
}

func (f *fakeAgent) AuthenticateOCRRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "runtime-ocr-token"
}
func (f *fakeAgent) AuthenticateMediaRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "runtime-media-token"
}

func (f *fakeAgent) PrepareProjectFiles(_ context.Context, _ string, projectID, projectKey string) error {
	f.preparedProjectID, f.preparedProjectKey = projectID, projectKey
	return nil
}
func (f *fakeAgent) ProjectFilesEndpoint(string) *url.URL { return f.filesEndpoint }
func (f *fakeAgent) XiaohongshuAuthorization(_ context.Context, principal string) (runtime.XiaohongshuAuthSettings, error) {
	f.xhsPrincipal = principal
	return f.xhsStatus, f.xhsAuthErr
}
func (f *fakeAgent) StartXiaohongshuAuthorization(_ context.Context, principal string) (runtime.XiaohongshuAuthSettings, error) {
	f.xhsPrincipal = principal
	if f.xhsAuthErr != nil {
		return runtime.XiaohongshuAuthSettings{}, f.xhsAuthErr
	}
	f.xhsStatus = runtime.XiaohongshuAuthSettings{State: "pending", QRImage: "data:image/png;base64,YWJjZA==", ExpiresAt: time.Now().Add(time.Minute).UTC().Format(time.RFC3339)}
	return f.xhsStatus, nil
}
func (f *fakeAgent) AuthenticateXiaohongshuRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "runtime-xhs-token"
}
func (f *fakeAgent) ExecuteXiaohongshu(_ context.Context, principal string, _ xhsworker.ExecuteRequest) (xhsworker.ExecuteResult, error) {
	f.xhsPrincipal = principal
	return xhsworker.ExecuteResult{}, f.xhsRuntimeErr
}

func (f *fakeAgent) Skills(_ context.Context, principal, modelID string) ([]runtime.Skill, error) {
	f.skillPrincipal, f.skillModelID = principal, modelID
	if f.skillsErr != nil {
		return nil, f.skillsErr
	}
	if f.personalSkills != nil {
		return f.personalSkills, nil
	}
	return []runtime.Skill{{ID: "dws", Name: "钉钉工作套件", Version: "1.1.0", VersionSource: "skill", Description: "操作表格和日程", Availability: "所有已支持模型", Enabled: true}}, nil
}

func (f *fakeAgent) Warm(_ context.Context, principal string) error {
	f.runtimeStatus = runtime.RuntimeStatus{State: "ready", Progress: 100}
	if f.warmStarted != nil {
		f.warmStarted <- principal
	}
	return nil
}
func (f *fakeAgent) RuntimeStatus(context.Context, string) (runtime.RuntimeStatus, error) {
	if f.runtimeStatus.State == "" {
		return runtime.RuntimeStatus{State: "ready", Progress: 100}, nil
	}
	return f.runtimeStatus, nil
}
func (f *fakeAgent) RuntimeEngine(context.Context, string) (string, error) {
	if f.runtimeEngine == "" {
		return "pi", nil
	}
	return f.runtimeEngine, nil
}
func (f *fakeAgent) SwitchRuntimeEngine(_ context.Context, principal, engine string) error {
	f.runtimeSwitchOwner = principal
	if f.runtimeSwitchErr != nil {
		return f.runtimeSwitchErr
	}
	f.runtimeEngine = engine
	return nil
}
func (f *fakeAgent) WorkspaceUsage(_ context.Context, principal string) (runtime.WorkspaceUsage, error) {
	f.usagePrincipal = principal
	if f.workspaceUsage.TotalBytes == 0 {
		return runtime.WorkspaceUsage{UsedBytes: 256 * 1024 * 1024, TotalBytes: 10 * 1024 * 1024 * 1024}, nil
	}
	return f.workspaceUsage, nil
}
func (f *fakeAgent) ClearDevelopmentCache(_ context.Context, principal string) (runtime.WorkspaceUsage, error) {
	f.cacheClearPrincipal = principal
	if f.cacheClearErr != nil {
		return runtime.WorkspaceUsage{}, f.cacheClearErr
	}
	f.workspaceUsage.DevelopmentCacheBytes = 0
	f.workspaceUsage.UsedBytes -= 128 * 1024 * 1024
	if f.workspaceUsage.UsedBytes < 0 {
		f.workspaceUsage.UsedBytes = 0
	}
	return f.workspaceUsage, nil
}

func (f *fakeAgent) DingTalkAuthorization(_ context.Context, principal string) (runtime.DingTalkAuthSettings, error) {
	f.dingTalkPrincipal = principal
	return f.dingTalkStatus, nil
}
func (f *fakeAgent) StartDingTalkAuthorization(_ context.Context, principal string) (runtime.DingTalkAuthSettings, error) {
	f.dingTalkPrincipal = principal
	f.dingTalkStatus = runtime.DingTalkAuthSettings{State: "pending", VerificationURI: "https://login.dingtalk.com/device?user_code=ABCD-EFGH", UserCode: "ABCD-EFGH"}
	return f.dingTalkStatus, nil
}
func (f *fakeAgent) OpenAIAuthorization(_ context.Context, principal string) (runtime.OpenAIAuthSettings, error) {
	f.openAIPrincipal = principal
	return f.openAIStatus, nil
}
func (f *fakeAgent) StartOpenAIAuthorization(_ context.Context, principal string) (runtime.OpenAIAuthSettings, error) {
	f.openAIPrincipal = principal
	f.openAIStatus = runtime.OpenAIAuthSettings{State: "pending", VerificationURI: "https://auth.openai.com/device", UserCode: "OPEN-AI"}
	return f.openAIStatus, nil
}
func (f *fakeAgent) RemoveOpenAIAuthorization(_ context.Context, principal string) error {
	f.openAIPrincipal, f.openAIRemoved = principal, true
	f.openAIStatus = runtime.OpenAIAuthSettings{State: "not_authorized"}
	return nil
}
func (f *fakeAgent) DingTalkStaffEmail(_ context.Context, principal, staffID string) (string, error) {
	f.dingTalkStaffOwner, f.dingTalkStaffID = principal, staffID
	if f.dingTalkStaffErr != nil {
		return "", f.dingTalkStaffErr
	}
	return f.dingTalkStaffEmails[staffID], nil
}
func (f *fakeAgent) TaskHistory(ctx context.Context, principal string, task runtime.TaskRef) (runtime.HistoryPage, error) {
	f.historyTask = task
	f.historyRuntimeReady = runtime.RuntimeReady(ctx, principal)
	if f.historyErr != nil {
		return runtime.HistoryPage{}, f.historyErr
	}
	if f.historyPage != nil {
		return *f.historyPage, nil
	}
	return runtime.HistoryPage{Turns: []runtime.HistoryTurn{{ID: "turn-1", Message: "历史", Events: []runtime.Event{{Type: "text_delta", Data: "回答"}}}}, NextCursor: "next-page", HasMore: true}, nil
}
func (f *fakeAgent) AppendTaskMemberMessage(_ context.Context, principal string, task runtime.TaskRef, actorUsername, message string) (runtime.HistoryTurn, error) {
	f.memberMessageOwner = principal
	f.memberMessageTask = task
	f.memberMessageActor = actorUsername
	f.memberMessageText = message
	return runtime.HistoryTurn{ID: "chat-1", Kind: "chat", Message: message, CreatedAt: "2026-07-19T08:00:00Z", ActorUsername: actorUsername}, nil
}
func (f *fakeAgent) ArchiveTask(_ context.Context, _ string, task runtime.TaskRef) error {
	f.archivedTask = task
	return nil
}
func (f *fakeAgent) RestoreTask(_ context.Context, _ string, task runtime.TaskRef) error {
	f.restoredTask = task
	return nil
}

func (f *fakeAgent) Health(context.Context) error { return nil }
func (f *fakeAgent) Model(context.Context, string) (runtime.ModelSettings, error) {
	return f.settings, nil
}
func (f *fakeAgent) ConfigureModel(_ context.Context, _ string, m runtime.ModelConfig) error {
	f.configured = m
	f.settings = runtime.ModelSettings{Configured: true, Provider: m.Provider, ModelID: m.ModelID}
	return nil
}
func (f *fakeAgent) Prompt(context.Context, string, string, func(runtime.Event) error) error {
	return nil
}
func (f *fakeAgent) PromptTask(_ context.Context, principal string, task runtime.TaskRef, _ string, emit func(runtime.Event) error) error {
	f.promptPrincipal, f.promptTask, f.promptedTask = principal, task, task
	if errors.Is(f.promptTaskErr, runtime.ErrRuntimeBusy) {
		return f.promptTaskErr
	}
	if err := emit(runtime.Event{Type: "text_delta", Data: "回答"}); err != nil {
		return err
	}
	if f.promptTaskErr != nil {
		return f.promptTaskErr
	}
	if err := emit(runtime.Event{Type: "done", Data: map[string]string{"reason": "complete"}}); err != nil {
		return err
	}
	if f.promptAfterDone != nil {
		f.promptAfterDone()
	}
	return nil
}
func (f *fakeAgent) ReplaceLatestTask(_ context.Context, _ string, task runtime.TaskRef, prompt string, emit func(runtime.Event) error) error {
	f.replacedTask, f.replacedText = task, prompt
	if err := emit(runtime.Event{Type: "text_delta", Data: "新回答"}); err != nil {
		return err
	}
	if err := emit(runtime.Event{Type: "done", Data: map[string]string{"reason": "complete"}}); err != nil {
		return err
	}
	if f.promptAfterDone != nil {
		f.promptAfterDone()
	}
	return nil
}
func (f *fakeAgent) AbortTask(_ context.Context, _ string, task runtime.TaskRef) error {
	f.abortedTask = task
	return f.abortTaskErr
}
func (f *fakeAgent) SteerTask(_ context.Context, _ string, task runtime.TaskRef, guidanceID, message string) error {
	f.steeredTask, f.steeredGuidanceID, f.steeredText = task, guidanceID, message
	return f.steerTaskErr
}
func (f *fakeAgent) ResumeTask(ctx context.Context, _ string, task runtime.TaskRef, emit func(runtime.Event) error) error {
	f.resumedTask = task
	if f.resumeDelay > 0 {
		select {
		case <-time.After(f.resumeDelay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for _, event := range []runtime.Event{
		{Sequence: task.AfterSequence + 1, Type: "turn_started", Data: map[string]any{"message": "恢复的请求", "actorUsername": "employee"}},
		{Sequence: task.AfterSequence + 2, Type: "text_delta", Data: "恢复的回答"},
		{Sequence: task.AfterSequence + 3, Type: "done", Data: map[string]string{"reason": "complete"}},
	} {
		if err := emit(event); err != nil {
			return err
		}
	}
	if f.resumeAfterDone != nil {
		f.resumeAfterDone()
	}
	return nil
}

func (f *fakeAgent) CreateTaskAttachment(_ context.Context, _ string, _ runtime.TaskRef, metadata runtime.Attachment, data []byte) (runtime.Attachment, error) {
	if f.attachments == nil {
		f.attachments = map[string]runtime.AttachmentContent{}
	}
	metadata.ID = "11111111111111111111111111111111"
	metadata.Size = int64(len(data))
	f.attachments[metadata.ID] = runtime.AttachmentContent{Attachment: metadata, Data: append([]byte(nil), data...)}
	return metadata, nil
}
func (f *fakeAgent) TaskAttachment(_ context.Context, _ string, _ runtime.TaskRef, attachmentID string, includeData bool) (runtime.AttachmentContent, error) {
	content, ok := f.attachments[attachmentID]
	if !ok {
		return runtime.AttachmentContent{}, errors.New("attachment_not_found")
	}
	if !includeData {
		content.Data = nil
	}
	return content, nil
}
func (f *fakeAgent) DeleteTaskAttachment(_ context.Context, _ string, _ runtime.TaskRef, attachmentID string) error {
	if _, ok := f.attachments[attachmentID]; !ok {
		return errors.New("attachment_not_found")
	}
	delete(f.attachments, attachmentID)
	return nil
}

func devServer(agent runtime.Agent) *Server {
	return New(config.Config{Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test", AuthMode: "dev", DevPrincipal: "employee", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Minute, RuntimeBridgeToken: "test-runtime-bridge-token-123456", LiteLLMModels: []string{"deepseek-flash"}, GiteaURL: testGiteaOrigin, NiuFluxURL: testNiuFluxURL}, nil, agent)
}
func loginCookie(t *testing.T, s *Server) *http.Cookie {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/auth/login", nil)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.Name == "tugantry_session" {
			return c
		}
	}
	t.Fatal("missing login cookie")
	return nil
}

func loginCookieAs(t *testing.T, s *Server, username string) *http.Cookie {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/auth/login?as="+url.QueryEscape(username), nil)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.Name == "tugantry_session" {
			return c
		}
	}
	t.Fatal("missing login cookie")
	return nil
}

func TestRequestMiddlewareGeneratesAndPropagatesTraceID(t *testing.T) {
	const supplied = "0123456789abcdef0123456789abcdef"
	var observed string
	handler := requestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		observed = observability.FromContext(r.Context()).TraceID
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/healthz", nil)
	request.Header.Set(observability.TraceHeader, supplied)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if observed != supplied || response.Header().Get(observability.TraceHeader) != supplied {
		t.Fatalf("observed=%q response=%q", observed, response.Header().Get(observability.TraceHeader))
	}

	generatedResponse := httptest.NewRecorder()
	handler.ServeHTTP(generatedResponse, httptest.NewRequest(http.MethodGet, "http://tugantry.test/healthz", nil))
	if !observability.ValidTraceID(generatedResponse.Header().Get(observability.TraceHeader)) {
		t.Fatalf("generated trace id is invalid: %q", generatedResponse.Header().Get(observability.TraceHeader))
	}
}

func TestOwnerInvitesAndRevokesSharedTask(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true, Provider: "litellm", ModelID: "deepseek-flash"}}
	s := devServer(agent)
	aliceCookie := loginCookieAs(t, s, "alice")
	bobCookie := loginCookieAs(t, s, "bob")

	workspaceRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	workspaceRequest.AddCookie(aliceCookie)
	workspaceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(workspaceResponse, workspaceRequest)
	var navigation struct {
		Projects []workspace.Project `json:"projects"`
	}
	if err := json.Unmarshal(workspaceResponse.Body.Bytes(), &navigation); err != nil || len(navigation.Projects) != 1 {
		t.Fatalf("workspace status=%d body=%s err=%v", workspaceResponse.Code, workspaceResponse.Body.String(), err)
	}
	taskID := navigation.Projects[0].Tasks[0].ID
	invite := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+taskID+"/members", strings.NewReader(`{"domainUsername":"bob"}`))
	invite.Header.Set("Origin", "http://tugantry.test")
	invite.Header.Set("Content-Type", "application/json")
	invite.AddCookie(aliceCookie)
	inviteResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(inviteResponse, invite)
	var member workspace.TaskMember
	if err := json.Unmarshal(inviteResponse.Body.Bytes(), &member); err != nil || inviteResponse.Code != http.StatusCreated || member.Username != "bob" {
		t.Fatalf("invite status=%d body=%s err=%v", inviteResponse.Code, inviteResponse.Body.String(), err)
	}
	ownerSharedNavigation := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	ownerSharedNavigation.AddCookie(aliceCookie)
	ownerSharedNavigationResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(ownerSharedNavigationResponse, ownerSharedNavigation)
	if ownerSharedNavigationResponse.Code != http.StatusOK || !strings.Contains(ownerSharedNavigationResponse.Body.String(), `"shared":true`) {
		t.Fatalf("owner shared navigation status=%d body=%s", ownerSharedNavigationResponse.Code, ownerSharedNavigationResponse.Body.String())
	}
	archiveSharedTask := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+taskID+"/archive", nil)
	archiveSharedTask.Header.Set("Origin", "http://tugantry.test")
	archiveSharedTask.AddCookie(aliceCookie)
	archiveSharedTaskResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(archiveSharedTaskResponse, archiveSharedTask)
	if archiveSharedTaskResponse.Code != http.StatusConflict || !strings.Contains(archiveSharedTaskResponse.Body.String(), `"task_still_shared"`) || agent.archivedTask.LegacyID != "" {
		t.Fatalf("archive shared task status=%d task=%+v body=%s", archiveSharedTaskResponse.Code, agent.archivedTask, archiveSharedTaskResponse.Body.String())
	}
	archiveSharedProject := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/projects/"+navigation.Projects[0].ID+"/archive", nil)
	archiveSharedProject.Header.Set("Origin", "http://tugantry.test")
	archiveSharedProject.AddCookie(aliceCookie)
	archiveSharedProjectResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(archiveSharedProjectResponse, archiveSharedProject)
	if archiveSharedProjectResponse.Code != http.StatusConflict || !strings.Contains(archiveSharedProjectResponse.Body.String(), `"project_contains_shared_tasks"`) || agent.archivedTask.LegacyID != "" {
		t.Fatalf("archive project with shared task status=%d task=%+v body=%s", archiveSharedProjectResponse.Code, agent.archivedTask, archiveSharedProjectResponse.Body.String())
	}

	sharedRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/shared-tasks", nil)
	sharedRequest.AddCookie(bobCookie)
	sharedResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(sharedResponse, sharedRequest)
	if sharedResponse.Code != http.StatusOK || !strings.Contains(sharedResponse.Body.String(), taskID) || !strings.Contains(sharedResponse.Body.String(), `"ownerUsername":"alice"`) {
		t.Fatalf("shared status=%d body=%s", sharedResponse.Code, sharedResponse.Body.String())
	}
	participantsRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+taskID+"/participants", nil)
	participantsRequest.AddCookie(bobCookie)
	participantsResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(participantsResponse, participantsRequest)
	if participantsResponse.Code != http.StatusOK || !strings.Contains(participantsResponse.Body.String(), `"username":"alice"`) || !strings.Contains(participantsResponse.Body.String(), `"username":"bob"`) {
		t.Fatalf("participants status=%d body=%s", participantsResponse.Code, participantsResponse.Body.String())
	}
	memberMessage := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+taskID+"/member-messages", strings.NewReader(`{"message":"@alice 请确认"}`))
	memberMessage.Header.Set("Origin", "http://tugantry.test")
	memberMessage.Header.Set("Content-Type", "application/json")
	memberMessage.AddCookie(bobCookie)
	memberMessageResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(memberMessageResponse, memberMessage)
	if memberMessageResponse.Code != http.StatusCreated || !strings.Contains(memberMessageResponse.Body.String(), `"kind":"chat"`) ||
		agent.memberMessageOwner != localDevPrincipal("alice").ResourceKey || agent.memberMessageTask.LegacyID != taskID ||
		agent.memberMessageActor != "bob" || agent.memberMessageText != "@alice 请确认" {
		t.Fatalf("member message status=%d owner=%q task=%+v actor=%q text=%q body=%s", memberMessageResponse.Code, agent.memberMessageOwner, agent.memberMessageTask, agent.memberMessageActor, agent.memberMessageText, memberMessageResponse.Body.String())
	}
	invalidMemberMessage := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+taskID+"/member-messages", strings.NewReader(`{"message":"@charlie 请确认"}`))
	invalidMemberMessage.Header.Set("Origin", "http://tugantry.test")
	invalidMemberMessage.Header.Set("Content-Type", "application/json")
	invalidMemberMessage.AddCookie(bobCookie)
	invalidMemberMessageResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(invalidMemberMessageResponse, invalidMemberMessage)
	if invalidMemberMessageResponse.Code != http.StatusBadRequest || !strings.Contains(invalidMemberMessageResponse.Body.String(), `"member_message_target_not_found"`) {
		t.Fatalf("invalid member message status=%d body=%s", invalidMemberMessageResponse.Code, invalidMemberMessageResponse.Body.String())
	}
	misdirectedAgentChat := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"taskId":"`+taskID+`","message":"@alice 不应进入 Agent"}`))
	misdirectedAgentChat.Header.Set("Origin", "http://tugantry.test")
	misdirectedAgentChat.Header.Set("Content-Type", "application/json")
	misdirectedAgentChat.AddCookie(bobCookie)
	misdirectedAgentChatResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(misdirectedAgentChatResponse, misdirectedAgentChat)
	if misdirectedAgentChatResponse.Code != http.StatusConflict || !strings.Contains(misdirectedAgentChatResponse.Body.String(), `"member_message_not_agent_turn"`) || agent.promptTask.LegacyID != "" {
		t.Fatalf("misdirected agent chat status=%d task=%+v body=%s", misdirectedAgentChatResponse.Code, agent.promptTask, misdirectedAgentChatResponse.Body.String())
	}
	chat := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"taskId":"`+taskID+`","message":"help"}`))
	chat.Header.Set("Origin", "http://tugantry.test")
	chat.Header.Set("Content-Type", "application/json")
	chat.AddCookie(bobCookie)
	chatResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(chatResponse, chat)
	aliceResource := localDevPrincipal("alice").ResourceKey
	bobResource := localDevPrincipal("bob").ResourceKey
	if chatResponse.Code != http.StatusOK || agent.promptPrincipal != aliceResource {
		t.Fatalf("chat status=%d body=%s principal=%q", chatResponse.Code, chatResponse.Body.String(), agent.promptPrincipal)
	}
	if agent.promptTask.ExecutionProfile != "collaborator_safe" || agent.promptTask.Actor != bobResource || agent.promptTask.ActorUsername != "bob" {
		t.Fatalf("shared task ref=%+v", agent.promptTask)
	}
	if !strings.Contains(chatResponse.Body.String(), "event: turn_actor") || !strings.Contains(chatResponse.Body.String(), `"username":"bob"`) {
		t.Fatalf("shared chat did not expose trusted actor metadata: %s", chatResponse.Body.String())
	}
	ownerChat := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"taskId":"`+taskID+`","message":"owner turn"}`))
	ownerChat.Header.Set("Origin", "http://tugantry.test")
	ownerChat.Header.Set("Content-Type", "application/json")
	ownerChat.AddCookie(aliceCookie)
	ownerChatResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(ownerChatResponse, ownerChat)
	if ownerChatResponse.Code != http.StatusOK || agent.promptTask.ExecutionProfile != "owner_normal" || agent.promptTask.ActorUsername != "alice" ||
		!strings.Contains(ownerChatResponse.Body.String(), "event: turn_actor") || !strings.Contains(ownerChatResponse.Body.String(), `"username":"alice"`) {
		t.Fatalf("owner shared turn metadata missing: task=%+v body=%s", agent.promptTask, ownerChatResponse.Body.String())
	}
	updatesRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/shared-task-updates", nil)
	updatesRequest.AddCookie(aliceCookie)
	updatesResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(updatesResponse, updatesRequest)
	var updates struct {
		Updates []workspace.SharedTaskUpdate `json:"updates"`
	}
	if err := json.Unmarshal(updatesResponse.Body.Bytes(), &updates); err != nil || updatesResponse.Code != http.StatusOK ||
		len(updates.Updates) != 1 || updates.Updates[0].TaskID != taskID || updates.Updates[0].Version != 3 {
		t.Fatalf("updates status=%d body=%s err=%v", updatesResponse.Code, updatesResponse.Body.String(), err)
	}

	remove := httptest.NewRequest(http.MethodDelete, "http://tugantry.test/api/v1/tasks/"+taskID+"/members/"+member.ID, nil)
	remove.Header.Set("Origin", "http://tugantry.test")
	remove.AddCookie(aliceCookie)
	removeResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(removeResponse, remove)
	if removeResponse.Code != http.StatusNoContent {
		t.Fatalf("remove status=%d body=%s", removeResponse.Code, removeResponse.Body.String())
	}
	ownerRevokedNavigation := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	ownerRevokedNavigation.AddCookie(aliceCookie)
	ownerRevokedNavigationResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(ownerRevokedNavigationResponse, ownerRevokedNavigation)
	if ownerRevokedNavigationResponse.Code != http.StatusOK || strings.Contains(ownerRevokedNavigationResponse.Body.String(), `"shared":true`) {
		t.Fatalf("owner revoked navigation status=%d body=%s", ownerRevokedNavigationResponse.Code, ownerRevokedNavigationResponse.Body.String())
	}
	revokedRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/shared-tasks", nil)
	revokedRequest.AddCookie(bobCookie)
	revokedResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(revokedResponse, revokedRequest)
	if revokedResponse.Code != http.StatusOK || strings.Contains(revokedResponse.Body.String(), taskID) {
		t.Fatalf("revoked status=%d body=%s", revokedResponse.Code, revokedResponse.Body.String())
	}
	archiveUnsharedTask := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+taskID+"/archive", nil)
	archiveUnsharedTask.Header.Set("Origin", "http://tugantry.test")
	archiveUnsharedTask.AddCookie(aliceCookie)
	archiveUnsharedTaskResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(archiveUnsharedTaskResponse, archiveUnsharedTask)
	if archiveUnsharedTaskResponse.Code != http.StatusOK || agent.archivedTask.LegacyID != taskID {
		t.Fatalf("archive unshared task status=%d task=%+v body=%s", archiveUnsharedTaskResponse.Code, agent.archivedTask, archiveUnsharedTaskResponse.Body.String())
	}
}

func TestRuntimeTaskAdminBindsOnlyOwnedSharedTask(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	s.cfg.DingTalkBotClientID = "ding-test-robot"
	aliceCookie := loginCookieAs(t, s, "alice")
	_ = loginCookieAs(t, s, "bob")
	workspaceRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	workspaceRequest.AddCookie(aliceCookie)
	workspaceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(workspaceResponse, workspaceRequest)
	var navigation struct {
		Projects []workspace.Project `json:"projects"`
	}
	if err := json.Unmarshal(workspaceResponse.Body.Bytes(), &navigation); err != nil {
		t.Fatal(err)
	}
	taskID := navigation.Projects[0].Tasks[0].ID
	body := `{"principal":"` + localDevPrincipal("alice").ResourceKey + `","taskId":"` + taskID + `","action":"bind_dingtalk_group","openConversationId":"cid-test-group==","conversationTitle":"测试群","robotCode":"ding-test-robot","robotConfirmedInGroup":true}`
	s.cfg.DingTalkBotClientID = ""
	notConfigured := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(body))
	notConfigured.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	notConfiguredResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(notConfiguredResponse, notConfigured)
	if notConfiguredResponse.Code != http.StatusServiceUnavailable ||
		!strings.Contains(notConfiguredResponse.Body.String(), `"error":"dingtalk_bot_not_configured"`) {
		t.Fatalf("not configured status=%d body=%s", notConfiguredResponse.Code, notConfiguredResponse.Body.String())
	}
	s.cfg.DingTalkBotClientID = "ding-test-robot"
	unauthorized := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(body))
	unauthorizedResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(unauthorizedResponse, unauthorized)
	if unauthorizedResponse.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status=%d", unauthorizedResponse.Code)
	}
	bind := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(body))
	bind.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	bindResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(bindResponse, bind)
	if bindResponse.Code != http.StatusOK || !strings.Contains(bindResponse.Body.String(), `"conversationTitle":"测试群"`) {
		t.Fatalf("bind status=%d body=%s", bindResponse.Code, bindResponse.Body.String())
	}
	if _, err := s.workspace.DingTalkTaskBinding(context.Background(), localDevPrincipal("alice").Subject, taskID); err != nil {
		t.Fatalf("ordinary owner task was not registered for group sharing: %v", err)
	}
	ownerBoundNavigation := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	ownerBoundNavigation.AddCookie(aliceCookie)
	ownerBoundNavigationResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(ownerBoundNavigationResponse, ownerBoundNavigation)
	if ownerBoundNavigationResponse.Code != http.StatusOK || !strings.Contains(ownerBoundNavigationResponse.Body.String(), `"shared":true`) {
		t.Fatalf("bound task missing shared navigation status=%d body=%s", ownerBoundNavigationResponse.Code, ownerBoundNavigationResponse.Body.String())
	}
	members, err := s.workspace.TaskMembers(context.Background(), localDevPrincipal("alice").Subject, taskID)
	if err != nil || len(members) != 0 {
		t.Fatalf("binding unexpectedly synchronized group members: members=%+v err=%v", members, err)
	}
	otherOwnerBody := strings.Replace(body, localDevPrincipal("alice").ResourceKey, localDevPrincipal("bob").ResourceKey, 1)
	otherOwner := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(otherOwnerBody))
	otherOwner.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	otherOwnerResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(otherOwnerResponse, otherOwner)
	if otherOwnerResponse.Code != http.StatusNotFound ||
		!strings.Contains(otherOwnerResponse.Body.String(), `"error":"task_binding_task_not_found"`) {
		t.Fatalf("other owner status=%d body=%s", otherOwnerResponse.Code, otherOwnerResponse.Body.String())
	}
	unbindBody := `{"principal":"` + localDevPrincipal("alice").ResourceKey + `","taskId":"` + taskID + `","action":"unbind_dingtalk_group"}`
	unbind := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(unbindBody))
	unbind.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	unbindResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(unbindResponse, unbind)
	if unbindResponse.Code != http.StatusOK ||
		!strings.Contains(unbindResponse.Body.String(), `"unbound":true`) ||
		!strings.Contains(unbindResponse.Body.String(), `"membersRevoked":0`) ||
		!strings.Contains(unbindResponse.Body.String(), `"openConversationId":"cid-test-group=="`) ||
		!strings.Contains(unbindResponse.Body.String(), `"conversationTitle":"测试群"`) {
		t.Fatalf("unbind status=%d body=%s", unbindResponse.Code, unbindResponse.Body.String())
	}
	ownerUnboundNavigation := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	ownerUnboundNavigation.AddCookie(aliceCookie)
	ownerUnboundNavigationResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(ownerUnboundNavigationResponse, ownerUnboundNavigation)
	if ownerUnboundNavigationResponse.Code != http.StatusOK || strings.Contains(ownerUnboundNavigationResponse.Body.String(), `"shared":true`) {
		t.Fatalf("unbound task retained shared navigation status=%d body=%s", ownerUnboundNavigationResponse.Code, ownerUnboundNavigationResponse.Body.String())
	}
	if members, err := s.workspace.TaskMembers(context.Background(), localDevPrincipal("alice").Subject, taskID); err != nil || len(members) != 0 {
		t.Fatalf("automatic group member survived unbind: members=%+v err=%v", members, err)
	}
	rebind := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(body))
	rebind.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	rebindResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(rebindResponse, rebind)
	if rebindResponse.Code != http.StatusOK {
		t.Fatalf("rebind status=%d body=%s", rebindResponse.Code, rebindResponse.Body.String())
	}
	deleteBinding := httptest.NewRequest(http.MethodDelete, "http://tugantry.test/api/v1/tasks/"+taskID+"/dingtalk-binding", nil)
	deleteBinding.Header.Set("Origin", "http://tugantry.test")
	deleteBinding.AddCookie(aliceCookie)
	deleteBindingResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(deleteBindingResponse, deleteBinding)
	if deleteBindingResponse.Code != http.StatusNoContent {
		t.Fatalf("delete binding status=%d body=%s", deleteBindingResponse.Code, deleteBindingResponse.Body.String())
	}
	if members, err := s.workspace.TaskMembers(context.Background(), localDevPrincipal("alice").Subject, taskID); err != nil || len(members) != 0 {
		t.Fatalf("permission-page unbind preserved automatic member: members=%+v err=%v", members, err)
	}
}

func TestRuntimeTaskAdminBindsOnlyCurrentOwnerTaskToVerifiedDingTalkIdentity(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	codec, err := wecomidentity.NewForChannel(strings.Repeat("s", 32), "dingtalk")
	if err != nil {
		t.Fatal(err)
	}
	s.dingTalkIdentityCodec = codec
	alice := localDevPrincipal("alice")
	aliceCookie := loginCookieAs(t, s, "alice")
	_ = loginCookieAs(t, s, "bob")
	projects, err := s.workspace.List(context.Background(), alice.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	taskID := projects[0].Tasks[0].ID
	ciphertext, err := codec.Encrypt("alice-staff-id")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.UpsertDingTalkIdentity(context.Background(), workspace.DingTalkIdentity{
		Owner: alice.ResourceKey, CorpID: "corp", StaffLookup: codec.Lookup("corp", "alice-staff-id"), StaffCiphertext: ciphertext, DisplayName: alice.DisplayName,
	}); err != nil {
		t.Fatal(err)
	}

	body := `{"principal":"` + alice.ResourceKey + `","taskId":"` + taskID + `","action":"bind_dingtalk_personal_task"}`
	bind := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(body))
	bind.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	bindResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(bindResponse, bind)
	if bindResponse.Code != http.StatusOK || !strings.Contains(bindResponse.Body.String(), `"taskId":"`+taskID+`"`) {
		t.Fatalf("bind status=%d body=%s", bindResponse.Code, bindResponse.Body.String())
	}
	if binding, bindErr := s.workspace.DingTalkPersonalTaskBinding(context.Background(), alice.ResourceKey); bindErr != nil || binding.TaskID != taskID {
		t.Fatalf("binding=%+v err=%v", binding, bindErr)
	}

	navigationRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	navigationRequest.AddCookie(aliceCookie)
	navigationResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(navigationResponse, navigationRequest)
	if navigationResponse.Code != http.StatusOK || strings.Contains(navigationResponse.Body.String(), `"shared":true`) {
		t.Fatalf("personal binding must not mark task shared: status=%d body=%s", navigationResponse.Code, navigationResponse.Body.String())
	}

	otherOwnerBody := strings.Replace(body, alice.ResourceKey, localDevPrincipal("bob").ResourceKey, 1)
	otherOwner := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(otherOwnerBody))
	otherOwner.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	otherOwnerResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(otherOwnerResponse, otherOwner)
	if otherOwnerResponse.Code != http.StatusUnauthorized || !strings.Contains(otherOwnerResponse.Body.String(), `"error":"dingtalk_not_authorized"`) {
		t.Fatalf("other owner status=%d body=%s", otherOwnerResponse.Code, otherOwnerResponse.Body.String())
	}

	unbindBody := `{"principal":"` + alice.ResourceKey + `","taskId":"` + taskID + `","action":"unbind_dingtalk_personal_task"}`
	unbind := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(unbindBody))
	unbind.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	unbindResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(unbindResponse, unbind)
	if unbindResponse.Code != http.StatusOK || !strings.Contains(unbindResponse.Body.String(), `"unbound":true`) {
		t.Fatalf("unbind status=%d body=%s", unbindResponse.Code, unbindResponse.Body.String())
	}
}

func TestArchiveWeComBoundTaskRequiresConfirmationAndKeepsIdentity(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookieAs(t, s, "alice")
	principal := localDevPrincipal("alice")
	projects, err := s.workspace.List(context.Background(), principal.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	project, task := projects[0], projects[0].Tasks[0]
	owner := workspace.DirectoryUser{Subject: principal.Subject, ResourceKey: principal.ResourceKey, Username: principal.Username, DisplayName: principal.DisplayName}
	if err = s.workspace.RegisterSharedTask(context.Background(), owner, project, task); err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.UpsertWeComIdentity(context.Background(), workspace.WeComIdentity{Owner: principal.ResourceKey, CorpID: weComIdentityScope, UserLookup: "lookup", UserCiphertext: "ciphertext"}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.BindWeComTask(context.Background(), principal.ResourceKey, task.ID); err != nil {
		t.Fatal(err)
	}

	archive := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+task.ID+"/archive", strings.NewReader(`{"confirmWeComUnbind":false}`))
	archive.Header.Set("Origin", "http://tugantry.test")
	archive.Header.Set("Content-Type", "application/json")
	archive.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, archive)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"error":"task_bound_to_wecom"`) || agent.archivedTask.LegacyID != "" {
		t.Fatalf("unconfirmed archive status=%d task=%+v body=%s", response.Code, agent.archivedTask, response.Body.String())
	}
	if _, err = s.workspace.WeComTaskBinding(context.Background(), principal.ResourceKey); err != nil {
		t.Fatalf("unconfirmed archive removed binding: %v", err)
	}

	confirmed := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+task.ID+"/archive", strings.NewReader(`{"confirmWeComUnbind":true}`))
	confirmed.Header.Set("Origin", "http://tugantry.test")
	confirmed.Header.Set("Content-Type", "application/json")
	confirmed.AddCookie(cookie)
	confirmedResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(confirmedResponse, confirmed)
	if confirmedResponse.Code != http.StatusOK || agent.archivedTask.LegacyID != task.ID {
		t.Fatalf("confirmed archive status=%d task=%+v body=%s", confirmedResponse.Code, agent.archivedTask, confirmedResponse.Body.String())
	}
	if _, err = s.workspace.WeComTaskBinding(context.Background(), principal.ResourceKey); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("confirmed archive retained task binding: %v", err)
	}
	if _, err = s.workspace.WeComIdentity(context.Background(), principal.ResourceKey); err != nil {
		t.Fatalf("confirmed archive removed WeCom identity: %v", err)
	}
}

func TestDingTalkSharedTurnReturnsTextForRobotWebhookReply(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}, dingTalkStaffEmails: map[string]string{"staff-bob": "bob@local.invalid"}}
	s := devServer(agent)
	alice := localDevPrincipal("alice")
	bob := localDevPrincipal("bob")
	projects, err := s.workspace.List(context.Background(), alice.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	task := projects[0].Tasks[0]
	if _, err = s.workspace.ShareTask(context.Background(), directoryUser(alice), projects[0], task, directoryUser(bob)); err != nil {
		t.Fatal(err)
	}
	members, err := s.workspace.TaskMembers(context.Background(), alice.Subject, task.ID)
	if err != nil || len(members) != 1 {
		t.Fatalf("seed member failed: members=%+v err=%v", members, err)
	}
	if _, err = s.workspace.RemoveTaskMember(context.Background(), alice.Subject, task.ID, members[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.BindDingTalkTaskFromRuntime(
		context.Background(), alice.ResourceKey, task.ID, "cid-bot-reply-group==", "机器人回复测试群",
	); err != nil {
		t.Fatal(err)
	}

	reply, err := s.ProcessDingTalkMessage(context.Background(), dingtalkbot.Message{
		ID: "msg-bot-reply-1", OpenConversationID: "cid-bot-reply-group==", SenderStaffID: "staff-bob", Text: "执行共享任务",
	})
	if err != nil || reply != "回答" {
		t.Fatalf("bot webhook reply=%q err=%v", reply, err)
	}
	if agent.dingTalkStaffOwner != alice.ResourceKey || agent.dingTalkStaffID != "staff-bob" {
		t.Fatalf("staff lookup owner=%q id=%q", agent.dingTalkStaffOwner, agent.dingTalkStaffID)
	}
	if members, err = s.workspace.TaskMembers(context.Background(), alice.Subject, task.ID); err != nil || len(members) != 1 || members[0].Username != "bob" {
		t.Fatalf("DingTalk sender was not granted access: members=%+v err=%v", members, err)
	}
	if agent.promptPrincipal != alice.ResourceKey || agent.promptTask.Actor != bob.ResourceKey ||
		agent.promptTask.ExecutionProfile != "collaborator_safe" {
		t.Fatalf("prompt route=%q task=%+v", agent.promptPrincipal, agent.promptTask)
	}
	_, revoked, err := s.workspace.UnbindDingTalkTaskFromRuntime(context.Background(), alice.ResourceKey, task.ID)
	if err != nil || len(revoked) != 1 || revoked[0] != bob.Subject {
		t.Fatalf("unbind revoked=%v err=%v", revoked, err)
	}
	if members, err = s.workspace.TaskMembers(context.Background(), alice.Subject, task.ID); err != nil || len(members) != 0 {
		t.Fatalf("group-source member survived unbind: members=%+v err=%v", members, err)
	}
}

func TestDingTalkPictureKeepsDeepSeekAndAttachesImage(t *testing.T) {
	agent := &fakeAgent{
		settings:            runtime.ModelSettings{Configured: true},
		dingTalkStaffEmails: map[string]string{"staff-alice": "alice@local.invalid"},
	}
	s := devServer(agent)
	alice := localDevPrincipal("alice")
	projects, err := s.workspace.List(context.Background(), alice.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	task, err := s.workspace.SetTaskModel(context.Background(), alice.ResourceKey, projects[0].Tasks[0].ID, "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.ShareTask(context.Background(), directoryUser(alice), projects[0], task, directoryUser(localDevPrincipal("bob"))); err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.BindDingTalkTaskFromRuntime(
		context.Background(), alice.ResourceKey, task.ID, "cid-picture-group==", "图片测试群",
	); err != nil {
		t.Fatal(err)
	}
	source := image.NewRGBA(image.Rect(0, 0, 2, 2))
	source.Set(0, 0, color.RGBA{R: 255, A: 255})
	var imageBytes bytes.Buffer
	if err = png.Encode(&imageBytes, source); err != nil {
		t.Fatal(err)
	}

	reply, err := s.ProcessDingTalkMessage(context.Background(), dingtalkbot.Message{
		ID: "msg-picture-1", OpenConversationID: "cid-picture-group==", SenderStaffID: "staff-alice",
		Text: "分析这张图片", Images: []dingtalkbot.Image{{Name: "群图片", Data: imageBytes.Bytes()}},
	})
	if err != nil || reply != "回答" {
		t.Fatalf("picture reply=%q err=%v", reply, err)
	}
	if len(agent.promptTask.Attachments) != 1 || agent.promptTask.Attachments[0].MIMEType != "image/png" {
		t.Fatalf("prompt attachments=%+v", agent.promptTask.Attachments)
	}
	content := agent.attachments[agent.promptTask.Attachments[0].ID]
	if content.Width != 2 || content.Height != 2 || len(content.Data) == 0 {
		t.Fatalf("stored attachment=%+v", content.Attachment)
	}
	updated, err := s.workspace.ResolveDingTalkTask(context.Background(), "cid-picture-group==", alice.Subject)
	if err != nil || updated.ModelID != "deepseek-flash" || updated.Engine != task.Engine {
		t.Fatalf("updated task=%+v err=%v", updated, err)
	}
	updates, err := s.workspace.ListSharedTaskUpdates(context.Background(), alice.Subject)
	if err != nil || len(updates) != 1 || updates[0].ModelID != "deepseek-flash" || updates[0].Engine != task.Engine {
		t.Fatalf("shared updates=%+v err=%v", updates, err)
	}
}

func TestDingTalkSharedTurnUsesConfiguredLocalDomainIdentity(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}, dingTalkStaffEmails: map[string]string{"staff-alice": "employee.one@example.com"}}
	cfg := config.Config{
		Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test",
		AuthMode: "dev", DevPrincipal: "alice", DevAliceDomainUsername: "employee.one", DevAliceEmail: "employee.one@example.com",
		SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Minute,
	}
	s := New(cfg, nil, agent)
	alice := localDevPrincipalForConfig(cfg, "alice")
	projects, err := s.workspace.List(context.Background(), alice.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	task := projects[0].Tasks[0]
	bob := localDevPrincipalForConfig(cfg, "bob")
	if _, err = s.workspace.ShareTask(context.Background(), directoryUser(alice), projects[0], task, directoryUser(bob)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.BindDingTalkTaskFromRuntime(context.Background(), alice.ResourceKey, task.ID, "cid-domain-identity==", "域身份测试群"); err != nil {
		t.Fatal(err)
	}
	reply, err := s.ProcessDingTalkMessage(context.Background(), dingtalkbot.Message{
		ID: "msg-domain-identity", OpenConversationID: "cid-domain-identity==", SenderStaffID: "staff-alice", Text: "执行任务",
	})
	if err != nil || reply != "回答" {
		t.Fatalf("bot webhook reply=%q err=%v", reply, err)
	}
	if agent.promptTask.Actor != alice.ResourceKey || agent.promptTask.ExecutionProfile != "owner_normal" {
		t.Fatalf("prompt task=%+v", agent.promptTask)
	}
}

func TestDingTalkSharedTurnRejectsRosterEmailThatDoesNotMatchDirectory(t *testing.T) {
	agent := &fakeAgent{
		settings:            runtime.ModelSettings{Configured: true},
		dingTalkStaffEmails: map[string]string{"staff-bob": "bob@evil.example"},
	}
	s := devServer(agent)
	alice := localDevPrincipal("alice")
	bob := localDevPrincipal("bob")
	projects, err := s.workspace.List(context.Background(), alice.ResourceKey)
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	member, err := s.workspace.ShareTask(context.Background(), directoryUser(alice), projects[0], task, directoryUser(bob))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.RemoveTaskMember(context.Background(), alice.Subject, task.ID, member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.BindDingTalkTaskFromRuntime(context.Background(), alice.ResourceKey, task.ID, "cid-email-mismatch==", "邮箱校验群"); err != nil {
		t.Fatal(err)
	}
	reply, err := s.ProcessDingTalkMessage(context.Background(), dingtalkbot.Message{
		ID: "msg-email-mismatch", OpenConversationID: "cid-email-mismatch==", SenderStaffID: "staff-bob", Text: "执行共享任务",
	})
	if !errors.Is(err, dingtalkbot.ErrUnauthorized) || !strings.Contains(reply, "尚未绑定") {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	if members, listErr := s.workspace.TaskMembers(context.Background(), alice.Subject, task.ID); listErr != nil || len(members) != 0 {
		t.Fatalf("mismatched email changed ACL: members=%+v err=%v", members, listErr)
	}
}

func TestModelMustBeConfiguredBeforeChat(t *testing.T) {
	agent := &fakeAgent{}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	r := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"message":"hello"}`))
	r.Header.Set("Origin", "http://tugantry.test")
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAuthenticatedEmployeeStartsOwnedRuntimeAndReadsProgress(t *testing.T) {
	agent := &fakeAgent{runtimeStatus: runtime.RuntimeStatus{State: "storage", Progress: 25}, warmStarted: make(chan string, 1)}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/runtime/initialize", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	select {
	case principal := <-agent.warmStarted:
		if principal == "" {
			t.Fatal("runtime warmup did not receive an owned resource key")
		}
	case <-time.After(time.Second):
		t.Fatal("runtime warmup was not started")
	}
	statusRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/runtime/status", nil)
	statusRequest.AddCookie(cookie)
	statusResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(statusResponse, statusRequest)
	if statusResponse.Code != http.StatusOK || !strings.Contains(statusResponse.Body.String(), `"state":"ready"`) || !strings.Contains(statusResponse.Body.String(), `"progress":100`) {
		t.Fatalf("status=%d body=%s", statusResponse.Code, statusResponse.Body.String())
	}
}

func TestRuntimeInitializeReturnsReadyWithoutStartingAnotherWarmup(t *testing.T) {
	agent := &fakeAgent{runtimeStatus: runtime.RuntimeStatus{State: "ready", Progress: 100}, warmStarted: make(chan string, 1)}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/runtime/initialize", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"state":"ready"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	select {
	case principal := <-agent.warmStarted:
		t.Fatalf("ready Runtime unexpectedly started another warmup for %s", principal)
	default:
	}
}

func TestRuntimeDependentRequestStartsWarmupBeforeBusinessHandler(t *testing.T) {
	agent := &fakeAgent{
		runtimeStatus: runtime.RuntimeStatus{State: "idle", Progress: 0},
		warmStarted:   make(chan string, 1),
	}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/skills?modelId=deepseek-flash", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()

	s.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusTooEarly {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if response.Header().Get("Retry-After") != "1" || !strings.Contains(response.Body.String(), `"error":"runtime_initializing"`) || !strings.Contains(response.Body.String(), `"state":"idle"`) {
		t.Fatalf("headers=%v body=%s", response.Header(), response.Body.String())
	}
	if agent.skillPrincipal != "" {
		t.Fatal("runtime-dependent handler ran before the runtime was ready")
	}
	select {
	case principal := <-agent.warmStarted:
		if principal == "" {
			t.Fatal("runtime warmup did not receive the authenticated employee resource key")
		}
	case <-time.After(time.Second):
		t.Fatal("runtime warmup was not started")
	}

	retry := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/skills?modelId=deepseek-flash", nil)
	retry.AddCookie(cookie)
	retryResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(retryResponse, retry)
	if retryResponse.Code != http.StatusOK || agent.skillPrincipal == "" {
		t.Fatalf("retry status=%d body=%s", retryResponse.Code, retryResponse.Body.String())
	}
}

func TestRuntimeGateDoesNotBlockControlPlaneRequest(t *testing.T) {
	agent := &fakeAgent{runtimeStatus: runtime.RuntimeStatus{State: "idle", Progress: 0}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/models/catalog", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()

	s.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestProjectFilesAreOwnedWritableAndProxyAuthenticated(t *testing.T) {
	upstreamHeadRequests := 0
	upstreamRawRequests := 0
	previewLogins := 0
	previewRequests := 0
	lastPreviewPath := ""
	lastPreviewQuery := ""
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/files/api/login" && r.Header.Get("X-TuGantry-User") == fileBrowserPreviewPrincipal {
			previewLogins++
			w.Write([]byte("preview.header.signature"))
			return
		}
		if r.Method == http.MethodHead {
			upstreamHeadRequests++
		}
		cookieHeader := r.Header.Get("Cookie")
		authHeader := r.Header.Get("X-Auth")
		if r.Header.Get("X-TuGantry-User") == "" || (cookieHeader != "" && cookieHeader != "auth=header.payload.signature" && cookieHeader != "auth=preview.header.signature") {
			t.Fatal("unsafe proxy headers")
		}
		if authHeader != "" && authHeader != "header.payload.signature" && authHeader != "preview.header.signature" {
			t.Fatalf("unsafe X-Auth header %q", authHeader)
		}
		if authHeader == "preview.header.signature" && r.Header.Get("X-TuGantry-User") != fileBrowserPreviewPrincipal {
			t.Fatalf("preview request used employee proxy identity %q", r.Header.Get("X-TuGantry-User"))
		}
		if strings.Contains(r.URL.Path, "/api/raw/") {
			upstreamRawRequests++
		}
		if authHeader == "preview.header.signature" {
			previewRequests++
			lastPreviewPath = r.URL.Path
			lastPreviewQuery = r.URL.RawQuery
		}
		w.Header().Set("Set-Cookie", "filebrowser=must-not-reach-browser")
		if r.URL.Path == "/api/v1/files/api/resources/" {
			w.Write([]byte("resource-root"))
			return
		}
		w.Write([]byte("file-browser"))
	}))
	defer upstream.Close()
	endpoint, _ := url.Parse(upstream.URL)
	agent := &fakeAgent{filesEndpoint: endpoint}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	workspaceRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	workspaceRequest.AddCookie(cookie)
	workspaceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(workspaceResponse, workspaceRequest)
	var body struct {
		Projects []struct {
			ID string `json:"id"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(workspaceResponse.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	headRequest := httptest.NewRequest(http.MethodHead, "http://tugantry.test/api/v1/files/files/"+body.Projects[0].ID+"/", nil)
	headRequest.AddCookie(cookie)
	headResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(headResponse, headRequest)
	if headResponse.Code != http.StatusNoContent || headResponse.Body.Len() != 0 {
		t.Fatalf("head status=%d body=%s", headResponse.Code, headResponse.Body.String())
	}
	if upstreamHeadRequests != 0 {
		t.Fatal("project file readiness HEAD must not be forwarded to File Browser")
	}
	if agent.preparedProjectID != body.Projects[0].ID || len(agent.preparedProjectKey) != 4 {
		t.Fatal("HEAD did not prepare the owned project")
	}
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/files/files/"+body.Projects[0].ID+"/", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "file-browser" {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if agent.preparedProjectID != body.Projects[0].ID || len(agent.preparedProjectKey) != 4 {
		t.Fatal("owned project was not resolved to its internal key")
	}
	if response.Header().Get("Set-Cookie") != "" {
		t.Fatal("File Browser cookies must not escape the backend proxy")
	}
	rootRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/files/api/resources", nil)
	rootRequest.AddCookie(cookie)
	rootResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(rootResponse, rootRequest)
	if rootResponse.Code != http.StatusOK || rootResponse.Body.String() != "resource-root" {
		t.Fatalf("resource root status=%d body=%s", rootResponse.Code, rootResponse.Body.String())
	}
	for _, authPath := range []string{"/api/v1/files/api/login", "/api/v1/files/api/renew"} {
		authRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test"+authPath, nil)
		authRequest.Header.Set("Origin", "http://tugantry.test")
		authRequest.AddCookie(cookie)
		authResponse := httptest.NewRecorder()
		s.Handler().ServeHTTP(authResponse, authRequest)
		if authResponse.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", authPath, authResponse.Code, authResponse.Body.String())
		}
	}
	preferenceRequest := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/files/api/users/1", strings.NewReader(`{"what":"user","which":["locale","sorting"],"data":{"id":1,"locale":"zh-cn","sorting":{"by":"name","asc":true}}}`))
	preferenceRequest.Header.Set("Origin", "http://tugantry.test")
	preferenceRequest.AddCookie(cookie)
	preferenceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(preferenceResponse, preferenceRequest)
	if preferenceResponse.Code != http.StatusOK {
		t.Fatalf("preference update status=%d body=%s", preferenceResponse.Code, preferenceResponse.Body.String())
	}
	unsafePreferenceRequest := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/files/api/users/1", strings.NewReader(`{"what":"user","which":["password"],"data":{"id":1,"password":"unsafe"}}`))
	unsafePreferenceRequest.Header.Set("Origin", "http://tugantry.test")
	unsafePreferenceRequest.AddCookie(cookie)
	unsafePreferenceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(unsafePreferenceResponse, unsafePreferenceRequest)
	if unsafePreferenceResponse.Code != http.StatusBadRequest {
		t.Fatalf("unsafe preference update status=%d body=%s", unsafePreferenceResponse.Code, unsafePreferenceResponse.Body.String())
	}
	permissionPreferenceRequest := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/files/api/users/1", strings.NewReader(`{"what":"user","which":["permissions"],"data":{"id":1,"permissions":{"download":true}}}`))
	permissionPreferenceRequest.Header.Set("Origin", "http://tugantry.test")
	permissionPreferenceRequest.AddCookie(cookie)
	permissionPreferenceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(permissionPreferenceResponse, permissionPreferenceRequest)
	if permissionPreferenceResponse.Code != http.StatusBadRequest {
		t.Fatalf("permission preference update status=%d body=%s", permissionPreferenceResponse.Code, permissionPreferenceResponse.Body.String())
	}
	for _, methodAndPath := range [][2]string{
		{http.MethodPost, "/api/v1/files/api/resources/" + body.Projects[0].ID + "/upload.txt"},
		{http.MethodPut, "/api/v1/files/api/resources/" + body.Projects[0].ID + "/upload.txt"},
		{http.MethodPatch, "/api/v1/files/api/resources/" + body.Projects[0].ID + "/upload.txt?action=rename&destination=" + body.Projects[0].ID + "%2Frenamed.txt"},
		{http.MethodDelete, "/api/v1/files/api/resources/" + body.Projects[0].ID + "/upload.txt"},
		{http.MethodPost, "/api/v1/files/api/tus/" + body.Projects[0].ID + "/large.bin"},
		{http.MethodPatch, "/api/v1/files/api/tus/" + body.Projects[0].ID + "/large.bin"},
		{http.MethodDelete, "/api/v1/files/api/tus/" + body.Projects[0].ID + "/large.bin"},
	} {
		writeRequest := httptest.NewRequest(methodAndPath[0], "http://tugantry.test"+methodAndPath[1], nil)
		writeRequest.Header.Set("Origin", "http://tugantry.test")
		writeRequest.AddCookie(cookie)
		writeResponse := httptest.NewRecorder()
		s.Handler().ServeHTTP(writeResponse, writeRequest)
		if writeResponse.Code != http.StatusOK {
			t.Fatalf("%s %s status=%d body=%s", methodAndPath[0], methodAndPath[1], writeResponse.Code, writeResponse.Body.String())
		}
	}
	invalidRenameRequest := httptest.NewRequest(http.MethodPatch, "http://tugantry.test/api/v1/files/api/resources/"+body.Projects[0].ID+"/upload.txt?action=copy&destination="+body.Projects[0].ID+"%2Fcopied.txt", nil)
	invalidRenameRequest.Header.Set("Origin", "http://tugantry.test")
	invalidRenameRequest.AddCookie(cookie)
	invalidRenameResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(invalidRenameResponse, invalidRenameRequest)
	if invalidRenameResponse.Code != http.StatusBadRequest {
		t.Fatalf("invalid rename status=%d body=%s", invalidRenameResponse.Code, invalidRenameResponse.Body.String())
	}
	crossProjectRenameRequest := httptest.NewRequest(http.MethodPatch, "http://tugantry.test/api/v1/files/api/resources/"+body.Projects[0].ID+"/upload.txt?action=rename&destination=00000000000000000000000000000000%2Frenamed.txt", nil)
	crossProjectRenameRequest.Header.Set("Origin", "http://tugantry.test")
	crossProjectRenameRequest.AddCookie(cookie)
	crossProjectRenameResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(crossProjectRenameResponse, crossProjectRenameRequest)
	if crossProjectRenameResponse.Code != http.StatusBadRequest {
		t.Fatalf("cross-project rename status=%d body=%s", crossProjectRenameResponse.Code, crossProjectRenameResponse.Body.String())
	}
	unknownProjectRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/files/api/resources/00000000000000000000000000000000/upload.txt", nil)
	unknownProjectRequest.Header.Set("Origin", "http://tugantry.test")
	unknownProjectRequest.AddCookie(cookie)
	unknownProjectResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(unknownProjectResponse, unknownProjectRequest)
	if unknownProjectResponse.Code != http.StatusNotFound {
		t.Fatalf("unknown project status=%d body=%s", unknownProjectResponse.Code, unknownProjectResponse.Body.String())
	}
	downloadRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/files/api/raw/"+body.Projects[0].ID+"/upload.txt", nil)
	downloadRequest.AddCookie(cookie)
	downloadRequest.AddCookie(&http.Cookie{Name: "auth", Value: "header.payload.signature"})
	downloadResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(downloadResponse, downloadRequest)
	if downloadResponse.Code != http.StatusForbidden || !strings.Contains(downloadResponse.Body.String(), `"error":"project_file_download_disabled"`) {
		t.Fatalf("download status=%d body=%s", downloadResponse.Code, downloadResponse.Body.String())
	}
	if upstreamRawRequests != 0 {
		t.Fatal("disabled downloads must not reach File Browser")
	}
	inlineRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/files/api/raw/"+body.Projects[0].ID+"/upload.txt?inline=true", nil)
	inlineRequest.Header.Set("X-Auth", "header.payload.signature")
	inlineRequest.AddCookie(cookie)
	inlineRequest.AddCookie(&http.Cookie{Name: "auth", Value: "header.payload.signature"})
	inlineResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(inlineResponse, inlineRequest)
	if inlineResponse.Code != http.StatusOK || inlineResponse.Body.String() != "file-browser" {
		t.Fatalf("inline preview status=%d body=%s", inlineResponse.Code, inlineResponse.Body.String())
	}
	if upstreamRawRequests != 1 || previewLogins != 1 || previewRequests != 1 {
		t.Fatalf("inline preview raw=%d logins=%d authorized=%d", upstreamRawRequests, previewLogins, previewRequests)
	}
	canonicalPath := "/api/v1/files/files/" + body.Projects[0].ID + "/generated/minimax/" + strings.Repeat("c", 32) + "/minimax-video.mp4"
	canonicalRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test"+canonicalPath, nil)
	canonicalRequest.AddCookie(cookie)
	canonicalResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(canonicalResponse, canonicalRequest)
	if canonicalResponse.Code != http.StatusOK || canonicalResponse.Body.String() != "file-browser" {
		t.Fatalf("canonical generated file status=%d body=%s", canonicalResponse.Code, canonicalResponse.Body.String())
	}
	expectedUpstreamPath := "/api/v1/files/api/raw/" + body.Projects[0].ID + "/generated/minimax/" + strings.Repeat("c", 32) + "/minimax-video.mp4"
	if lastPreviewPath != expectedUpstreamPath || lastPreviewQuery != "inline=true" || upstreamRawRequests != 2 || previewLogins != 2 || previewRequests != 2 {
		t.Fatalf("canonical generated file path=%q query=%q raw=%d logins=%d authorized=%d", lastPreviewPath, lastPreviewQuery, upstreamRawRequests, previewLogins, previewRequests)
	}
	legacyPath := "/api/v1/files/" + body.Projects[0].ID + "/generated/minimax/" + strings.Repeat("c", 32) + "/minimax-video.mp4"
	legacyRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test"+legacyPath, nil)
	legacyRequest.AddCookie(cookie)
	legacyResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(legacyResponse, legacyRequest)
	if legacyResponse.Code != http.StatusOK || legacyResponse.Body.String() != "file-browser" || upstreamRawRequests != 3 || previewLogins != 3 || previewRequests != 3 {
		t.Fatalf("legacy generated file status=%d raw=%d logins=%d authorized=%d", legacyResponse.Code, upstreamRawRequests, previewLogins, previewRequests)
	}
	archiveRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/files/api/raw/"+body.Projects[0].ID+"/upload.txt?inline=true&algo=zip", nil)
	archiveRequest.AddCookie(cookie)
	archiveResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(archiveResponse, archiveRequest)
	if archiveResponse.Code != http.StatusForbidden || upstreamRawRequests != 3 {
		t.Fatalf("archive-shaped inline request status=%d raw=%d", archiveResponse.Code, upstreamRawRequests)
	}
	resourceRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/files/api/resources/"+body.Projects[0].ID+"/upload.txt", nil)
	resourceRequest.Header.Set("X-Auth", "header.payload.signature")
	resourceRequest.AddCookie(cookie)
	resourceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(resourceResponse, resourceRequest)
	if resourceResponse.Code != http.StatusOK || previewLogins != 4 || previewRequests != 4 {
		t.Fatalf("resource preview status=%d logins=%d authorized=%d", resourceResponse.Code, previewLogins, previewRequests)
	}
	directoryRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/files/api/resources/"+body.Projects[0].ID+"/nested/", nil)
	directoryRequest.AddCookie(cookie)
	directoryResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(directoryResponse, directoryRequest)
	if directoryResponse.Code != http.StatusOK || previewLogins != 4 || previewRequests != 4 {
		t.Fatalf("directory listing status=%d logins=%d authorized=%d", directoryResponse.Code, previewLogins, previewRequests)
	}
	imageRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/files/api/preview/big/"+body.Projects[0].ID+"/image.png?inline=true&key=123", nil)
	imageRequest.AddCookie(cookie)
	imageResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(imageResponse, imageRequest)
	if imageResponse.Code != http.StatusOK || previewLogins != 5 || previewRequests != 5 {
		t.Fatalf("image preview status=%d logins=%d authorized=%d", imageResponse.Code, previewLogins, previewRequests)
	}
	for _, file := range []struct{ stored, name string }{
		{"artifact--n-1b5f4ff196aa566c-0123456789abcdef.docx", "季度产品方案（修订版·交付版）.docx"},
		{"artifact--n-09a317b3faf7f35f-0123456789abcdef.pdf", "季度产品方案（修订版·交付版）.pdf"},
	} {
		artifactPath := "/api/v1/files/files/" + body.Projects[0].ID + "/generated/artifacts/" + strings.Repeat("c", 32) + "/" + file.stored
		name := file.name
		namedRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test"+artifactPath+"?downloadName="+url.QueryEscape(name), nil)
		namedRequest.AddCookie(cookie)
		namedResponse := httptest.NewRecorder()
		s.Handler().ServeHTTP(namedResponse, namedRequest)
		_, params, err := mime.ParseMediaType(namedResponse.Header().Get("Content-Disposition"))
		if namedResponse.Code != http.StatusOK || err != nil || params["filename"] != name || lastPreviewQuery != "inline=true" {
			t.Fatalf("document name/forwarding mismatch: %d %v %q", namedResponse.Code, params, lastPreviewQuery)
		}
		// Supplying a filename does not substitute for the existing employee
		// session or broaden access to another project's artifact.
		anonymous := httptest.NewRecorder()
		s.Handler().ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, "http://tugantry.test"+artifactPath+"?downloadName="+url.QueryEscape(name), nil))
		if anonymous.Code != http.StatusUnauthorized {
			t.Fatal("filename parameter bypassed session authorization")
		}
	}
}

func TestRuntimeInitializationRequiresEmployeeSession(t *testing.T) {
	s := devServer(&fakeAgent{})
	for _, methodAndPath := range [][2]string{{http.MethodPost, "/api/v1/runtime/initialize"}, {http.MethodGet, "/api/v1/runtime/status"}} {
		request := httptest.NewRequest(methodAndPath[0], "http://tugantry.test"+methodAndPath[1], nil)
		request.Header.Set("Origin", "http://tugantry.test")
		response := httptest.NewRecorder()
		s.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s status=%d", methodAndPath[0], methodAndPath[1], response.Code)
		}
	}
}

func TestSessionStatusObservesExpiryWithoutRefreshingIdleLifetime(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)
	before, ok := s.sessions.Peek(cookie.Value)
	if !ok {
		t.Fatal("login session unavailable")
	}
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/auth/session", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("cache-control=%q", response.Header().Get("Cache-Control"))
	}
	var body struct {
		ExpiresAt time.Time `json:"expiresAt"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.ExpiresAt.IsZero() {
		t.Fatalf("body=%s err=%v", response.Body.String(), err)
	}
	after, ok := s.sessions.Peek(cookie.Value)
	if !ok {
		t.Fatal("session unavailable after status request")
	}
	if !after.LastSeen.Equal(before.LastSeen) {
		t.Fatalf("status request refreshed last_seen: before=%s after=%s", before.LastSeen, after.LastSeen)
	}

	unauthenticated := httptest.NewRecorder()
	s.Handler().ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/auth/session", nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d", unauthenticated.Code)
	}
}

func TestFrontendCompletionClosesLoginInitialization(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)
	before, ok := s.sessions.Get(cookie.Value)
	if !ok || !observability.ValidTraceID(before.Initialization.TraceID) || !observability.ValidSpanID(before.Initialization.RootSpanID) || !before.Initialization.CompletedAt.IsZero() {
		t.Fatalf("pending initialization=%+v ok=%v", before.Initialization, ok)
	}
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/runtime/initialization/complete", strings.NewReader(`{"outcome":"ready"}`))
	request.Header.Set("Origin", "http://tugantry.test")
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	after, ok := s.sessions.Get(cookie.Value)
	if !ok || after.Initialization.CompletedAt.IsZero() || after.Initialization.TraceID != before.Initialization.TraceID {
		t.Fatalf("completed initialization=%+v ok=%v", after.Initialization, ok)
	}

	duplicate := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/runtime/initialization/complete", strings.NewReader(`{"outcome":"ready"}`))
	duplicate.Header.Set("Origin", "http://tugantry.test")
	duplicate.AddCookie(cookie)
	duplicateResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(duplicateResponse, duplicate)
	if duplicateResponse.Code != http.StatusNoContent {
		t.Fatalf("duplicate status=%d body=%s", duplicateResponse.Code, duplicateResponse.Body.String())
	}
}

func TestEmployeeProfileUsesSessionIdentityAndOwnedWorkspaceUsage(t *testing.T) {
	agent := &fakeAgent{workspaceUsage: runtime.WorkspaceUsage{UsedBytes: 768 * 1024 * 1024, DevelopmentCacheBytes: 512 * 1024 * 1024, TotalBytes: 10 * 1024 * 1024 * 1024}}
	s := devServer(agent)
	cookie := loginCookieAs(t, s, "alice")
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/profile?resourceKey=dev%3Abob", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()

	s.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("profile response is cacheable: %q", response.Header().Get("Cache-Control"))
	}
	var body struct {
		DisplayName string                 `json:"displayName"`
		Username    string                 `json:"username"`
		Email       string                 `json:"email"`
		Storage     runtime.WorkspaceUsage `json:"storage"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.DisplayName != "Alice" || body.Username != "alice" || body.Email != "alice@local.invalid" {
		t.Fatalf("identity=%+v", body)
	}
	if !reflect.DeepEqual(body.Storage, agent.workspaceUsage) || agent.usagePrincipal != auth.ResourceKey("dev", "alice") {
		t.Fatalf("storage=%+v usage principal=%q", body.Storage, agent.usagePrincipal)
	}
	if !strings.Contains(response.Body.String(), `"litellm":{"available":false`) {
		t.Fatalf("profile omitted LiteLLM usage availability: %s", response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"minimax":{"available":true`) {
		t.Fatalf("profile omitted employee MiniMax usage: %s", response.Body.String())
	}
}

func TestEmployeeClearsOnlyOwnedDevelopmentCacheWithConfirmation(t *testing.T) {
	agent := &fakeAgent{workspaceUsage: runtime.WorkspaceUsage{UsedBytes: 768 * 1024 * 1024, DevelopmentCacheBytes: 512 * 1024 * 1024, TotalBytes: 10 * 1024 * 1024 * 1024}}
	s := devServer(agent)
	cookie := loginCookieAs(t, s, "alice")

	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/profile/development-cache/clear", strings.NewReader(`{"confirmed":true}`))
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if agent.cacheClearPrincipal != auth.ResourceKey("dev", "alice") {
		t.Fatalf("cache clear principal=%q", agent.cacheClearPrincipal)
	}
	var usage runtime.WorkspaceUsage
	if err := json.Unmarshal(response.Body.Bytes(), &usage); err != nil {
		t.Fatal(err)
	}
	if usage.DevelopmentCacheBytes != 0 || usage.UsedBytes != 640*1024*1024 {
		t.Fatalf("usage after cache cleanup=%+v", usage)
	}
}

func TestEmployeeDevelopmentCacheCleanupRequiresConfirmationAndIdleRuntime(t *testing.T) {
	agent := &fakeAgent{cacheClearErr: runtime.ErrRuntimeBusy}
	s := devServer(agent)
	cookie := loginCookieAs(t, s, "alice")

	for _, test := range []struct {
		body string
		want int
	}{
		{body: `{}`, want: http.StatusBadRequest},
		{body: `{"confirmed":true}`, want: http.StatusConflict},
	} {
		request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/profile/development-cache/clear", strings.NewReader(test.body))
		request.Header.Set("Origin", "http://tugantry.test")
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		s.Handler().ServeHTTP(response, request)
		if response.Code != test.want {
			t.Fatalf("body=%s status=%d want=%d response=%s", test.body, response.Code, test.want, response.Body.String())
		}
	}
}

func TestLiteLLMKeyRotationRequiresAuthenticatedSameOriginConfirmation(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)

	unauthenticated := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/profile/litellm-key/rotate", strings.NewReader(`{"confirmed":true}`))
	unauthenticated.Header.Set("Origin", "http://tugantry.test")
	unauthenticated.Header.Set("Content-Type", "application/json")
	unauthenticatedResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(unauthenticatedResponse, unauthenticated)
	if unauthenticatedResponse.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d", unauthenticatedResponse.Code)
	}

	crossOrigin := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/profile/litellm-key/rotate", strings.NewReader(`{"confirmed":true}`))
	crossOrigin.Header.Set("Origin", "http://evil.invalid")
	crossOrigin.Header.Set("Content-Type", "application/json")
	crossOrigin.AddCookie(cookie)
	crossOriginResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(crossOriginResponse, crossOrigin)
	if crossOriginResponse.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status=%d", crossOriginResponse.Code)
	}

	unconfirmed := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/profile/litellm-key/rotate", strings.NewReader(`{"confirmed":false}`))
	unconfirmed.Header.Set("Origin", "http://tugantry.test")
	unconfirmed.Header.Set("Content-Type", "application/json")
	unconfirmed.AddCookie(cookie)
	unconfirmedResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(unconfirmedResponse, unconfirmed)
	if unconfirmedResponse.Code != http.StatusBadRequest || !strings.Contains(unconfirmedResponse.Body.String(), "confirmation_required") {
		t.Fatalf("unconfirmed status=%d body=%s", unconfirmedResponse.Code, unconfirmedResponse.Body.String())
	}
	if unconfirmedResponse.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("rotation response is cacheable")
	}
}

func TestAuthenticatedEmployeeReadsOwnedRuntimeSkills(t *testing.T) {
	agent := &fakeAgent{}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/skills?modelId=deepseek-flash", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"id":"dws"`) || !strings.Contains(response.Body.String(), `"version":"1.1.0"`) || !strings.Contains(response.Body.String(), `"versionSource":"skill"`) || agent.skillPrincipal == "" || agent.skillModelID != "deepseek-flash" {
		t.Fatalf("status=%d body=%s principal=%q model=%q", response.Code, response.Body.String(), agent.skillPrincipal, agent.skillModelID)
	}

	unauthorized := httptest.NewRecorder()
	s.Handler().ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/skills", nil))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status=%d", unauthorized.Code)
	}

	wsReq := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/skills?modelId=%20", nil)
	wsReq.AddCookie(cookie)
	wsResp := httptest.NewRecorder()
	s.Handler().ServeHTTP(wsResp, wsReq)
	if wsResp.Code != http.StatusBadRequest || !strings.Contains(wsResp.Body.String(), `"error":"invalid_model_id"`) {
		t.Fatalf("whitespace modelId status=%d body=%s", wsResp.Code, wsResp.Body.String())
	}

	for _, errCase := range []error{runtime.ErrInvalidModelID, runtime.ErrPersonalModelUnsupported} {
		agent.skillsErr = errCase
		badReq := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/skills?modelId=bogus-model", nil)
		badReq.AddCookie(cookie)
		badResp := httptest.NewRecorder()
		s.Handler().ServeHTTP(badResp, badReq)
		if badResp.Code != http.StatusBadRequest || !strings.Contains(badResp.Body.String(), `"error":"invalid_model_id"`) {
			t.Fatalf("err=%v status=%d body=%s", errCase, badResp.Code, badResp.Body.String())
		}
	}

	agent.skillsErr = errors.New("bridge_timeout")
	downReq := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/skills?modelId=deepseek-flash", nil)
	downReq.AddCookie(cookie)
	downResp := httptest.NewRecorder()
	s.Handler().ServeHTTP(downResp, downReq)
	if downResp.Code != http.StatusServiceUnavailable || !strings.Contains(downResp.Body.String(), `"error":"skills_unavailable"`) {
		t.Fatalf("503 status=%d body=%s", downResp.Code, downResp.Body.String())
	}
	agent.skillsErr = nil
}

func TestAuthenticatedEmployeeDisablesSkillAndCatalogReflectsEffectiveState(t *testing.T) {
	agent := &fakeAgent{}
	s := devServer(agent)
	cookie := loginCookie(t, s)

	put := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/skills/dws", strings.NewReader(`{"enabled":false}`))
	put.Header.Set("Content-Type", "application/json")
	put.Header.Set("Origin", "http://tugantry.test")
	put.AddCookie(cookie)
	putResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(putResponse, put)
	if putResponse.Code != http.StatusOK || !strings.Contains(putResponse.Body.String(), `"userEnabled":false`) {
		t.Fatalf("put status=%d body=%s", putResponse.Code, putResponse.Body.String())
	}

	get := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/skills?modelId=deepseek-flash", nil)
	get.AddCookie(cookie)
	getResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(getResponse, get)
	if getResponse.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", getResponse.Code, getResponse.Body.String())
	}
	var body struct {
		Skills []runtime.Skill `json:"skills"`
	}
	if err := json.NewDecoder(getResponse.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Skills) != 1 || body.Skills[0].ID != "dws" || body.Skills[0].CLI != "dws" || !body.Skills[0].Available || body.Skills[0].UserEnabled || body.Skills[0].Enabled {
		t.Fatalf("skills=%+v", body.Skills)
	}

	invalid := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/skills/not-installed", strings.NewReader(`{"enabled":false}`))
	invalid.Header.Set("Content-Type", "application/json")
	invalid.Header.Set("Origin", "http://tugantry.test")
	invalid.AddCookie(cookie)
	invalidResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(invalidResponse, invalid)
	if invalidResponse.Code != http.StatusBadRequest {
		t.Fatalf("invalid status=%d body=%s", invalidResponse.Code, invalidResponse.Body.String())
	}
}

func TestChatPassesEmployeeDisabledSkillsToTaskRuntime(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true, Provider: "litellm", ModelID: "deepseek-flash"}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	owner := auth.ResourceKey("dev", "employee")
	projects, err := s.workspace.List(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	taskID := projects[0].Tasks[0].ID
	if err = s.workspace.SetSkillEnabled(context.Background(), owner, "dws", false); err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.SetSkillEnabled(context.Background(), owner, "qichacha", false); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"message":"hello","taskId":"`+taskID+`"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if strings.Join(agent.promptedTask.DisabledSkills, ",") != "dws,qichacha" {
		t.Fatalf("disabled skills=%v", agent.promptedTask.DisabledSkills)
	}
}

func TestGoalEvaluationIsSeparateFromAgentTurn(t *testing.T) {
	agent := &fakeAgent{}
	s := devServer(agent)
	evaluator := &fakeGoalEvaluator{status: "continue"}
	s.goalEvaluator = evaluator
	cookie := loginCookie(t, s)
	owner := auth.ResourceKey("dev", "employee")
	projects, err := s.workspace.List(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	id := strings.Repeat("a", 32)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+task.ID+"/goal/evaluate", strings.NewReader(`{"id":"`+id+`","goal":"完成迁移","answer":"本轮完成复制，尚未验证","attempt":2}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"continue"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if evaluator.resource != owner || evaluator.goal != "完成迁移" || evaluator.answer != "本轮完成复制，尚未验证" || evaluator.attempt != 2 {
		t.Fatalf("unexpected evaluator input: %+v", evaluator)
	}
	if agent.promptedTask.Key != "" {
		t.Fatalf("goal evaluation entered Agent Turn: %+v", agent.promptedTask)
	}
}

func TestImageAttachmentRequiresNativeModelAndReachesTaskRuntime(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true, Provider: "litellm", ModelID: "deepseek-flash"}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	owner := auth.ResourceKey("dev", "employee")
	projects, err := s.workspace.List(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]

	var imageBytes bytes.Buffer
	source := image.NewRGBA(image.Rect(0, 0, 2, 2))
	source.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err = png.Encode(&imageBytes, source); err != nil {
		t.Fatal(err)
	}
	var uploadBody bytes.Buffer
	writer := multipart.NewWriter(&uploadBody)
	part, err := writer.CreateFormFile("file", "clipboard.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(imageBytes.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	upload := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+task.ID+"/attachments", &uploadBody)
	upload.Header.Set("Origin", "http://tugantry.test")
	upload.Header.Set("Content-Type", writer.FormDataContentType())
	upload.AddCookie(cookie)
	uploadResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(uploadResponse, upload)
	var attachment runtime.Attachment
	if err = json.Unmarshal(uploadResponse.Body.Bytes(), &attachment); err != nil || uploadResponse.Code != http.StatusCreated || attachment.Width != 2 || attachment.Height != 2 || attachment.URL == "" {
		t.Fatalf("attachment=%+v err=%v status=%d body=%s", attachment, err, uploadResponse.Code, uploadResponse.Body.String())
	}

	delegated := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"message":"看图","taskId":"`+task.ID+`","attachmentIds":["`+attachment.ID+`"]}`))
	delegated.Header.Set("Origin", "http://tugantry.test")
	delegated.Header.Set("Content-Type", "application/json")
	delegated.AddCookie(cookie)
	delegatedResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(delegatedResponse, delegated)
	if delegatedResponse.Code != http.StatusOK || len(agent.promptedTask.Attachments) != 1 || agent.promptedTask.Attachments[0].ID != attachment.ID {
		t.Fatalf("status=%d task=%+v body=%s", delegatedResponse.Code, agent.promptedTask, delegatedResponse.Body.String())
	}

	get := httptest.NewRequest(http.MethodGet, "http://tugantry.test"+attachment.URL, nil)
	get.AddCookie(cookie)
	getResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(getResponse, get)
	if getResponse.Code != http.StatusOK || getResponse.Header().Get("Content-Type") != "image/png" || getResponse.Body.Len() == 0 {
		t.Fatalf("status=%d headers=%v", getResponse.Code, getResponse.Header())
	}
}

func TestAttachmentUploadRejectsSpoofedImage(t *testing.T) {
	s := devServer(&fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, _ := writer.CreateFormFile("file", "fake.png")
	_, _ = part.Write([]byte("not a png"))
	_ = writer.Close()
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+projects[0].Tasks[0].ID+"/attachments", &body)
	request.Header.Set("Origin", "http://tugantry.test")
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "unsupported_attachment_type") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestLogoutRevokesServerSessionAndExpiresCookie(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/auth/logout", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"redirectUrl":"/"`) {
		t.Fatalf("logout redirect body=%s", response.Body.String())
	}
	expired := false
	for _, resultCookie := range response.Result().Cookies() {
		if resultCookie.Name == "tugantry_session" && resultCookie.MaxAge < 0 {
			expired = true
		}
	}
	if !expired {
		t.Fatal("logout did not expire the browser session cookie")
	}
	meRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/me", nil)
	meRequest.AddCookie(cookie)
	meResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(meResponse, meRequest)
	if meResponse.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session still authorized: status=%d", meResponse.Code)
	}
}

func TestEmployeeCanSelectExternalDeepSeekWithoutPersonalKey(t *testing.T) {
	agent := &fakeAgent{}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	r := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/settings/model", strings.NewReader(`{"provider":"deepseek","modelId":"deepseek-flash"}`))
	r.Header.Set("Origin", "http://tugantry.test")
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if agent.configured.APIKey != "" {
		t.Fatal("external DeepSeek must not accept an employee API key")
	}
	var got runtime.ModelSettings
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Configured || got.Provider != "deepseek" || got.ModelID != "deepseek-flash" {
		t.Fatalf("settings=%+v", got)
	}
}

func TestEmployeeAgentSettingControlsNewProjectAndTaskEngines(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)

	get := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/settings/agent", nil)
	get.AddCookie(cookie)
	getResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(getResponse, get)
	if getResponse.Code != http.StatusOK || !strings.Contains(getResponse.Body.String(), `"engine":"pi"`) {
		t.Fatalf("default status=%d body=%s", getResponse.Code, getResponse.Body.String())
	}

	put := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/settings/agent", strings.NewReader(`{"engine":"codex","modelId":"deepseek-flash"}`))
	put.Header.Set("Origin", "http://tugantry.test")
	put.Header.Set("Content-Type", "application/json")
	put.AddCookie(cookie)
	putResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(putResponse, put)
	if putResponse.Code != http.StatusOK {
		t.Fatalf("put status=%d body=%s", putResponse.Code, putResponse.Body.String())
	}
	if !strings.Contains(putResponse.Body.String(), `"runtimeEngine":"codex"`) {
		t.Fatalf("runtime engine was not returned after switch: body=%s", putResponse.Body.String())
	}

	createProject := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/projects", strings.NewReader(`{"name":"Codex 项目"}`))
	createProject.Header.Set("Origin", "http://tugantry.test")
	createProject.Header.Set("Content-Type", "application/json")
	createProject.AddCookie(cookie)
	projectResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(projectResponse, createProject)
	var project workspace.Project
	if err := json.Unmarshal(projectResponse.Body.Bytes(), &project); err != nil {
		t.Fatal(err)
	}
	if projectResponse.Code != http.StatusCreated || len(project.Tasks) != 1 || project.Tasks[0].Engine != "codex" || project.Tasks[0].ModelID != "deepseek-flash" {
		t.Fatalf("status=%d project=%+v body=%s", projectResponse.Code, project, projectResponse.Body.String())
	}

	createTask := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/projects/"+project.ID+"/tasks", strings.NewReader(`{"name":"新任务","engine":"pi"}`))
	createTask.Header.Set("Origin", "http://tugantry.test")
	createTask.Header.Set("Content-Type", "application/json")
	createTask.AddCookie(cookie)
	taskResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(taskResponse, createTask)
	var task workspace.Task
	if err := json.Unmarshal(taskResponse.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	if taskResponse.Code != http.StatusCreated || task.Engine != "codex" || task.ModelID != "deepseek-flash" {
		t.Fatalf("status=%d task=%+v body=%s", taskResponse.Code, task, taskResponse.Body.String())
	}
}

func TestAgentSettingRejectsBusyRuntimeSwitchWithoutChangingDefaults(t *testing.T) {
	agent := &fakeAgent{runtimeEngine: "pi", runtimeSwitchErr: runtime.ErrRuntimeBusy}
	s := devServer(agent)
	cookie := loginCookie(t, s)

	put := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/settings/agent", strings.NewReader(`{"engine":"codex","modelId":"deepseek-flash"}`))
	put.Header.Set("Origin", "http://tugantry.test")
	put.Header.Set("Content-Type", "application/json")
	put.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, put)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), `"error":"runtime_busy"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}

	get := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/settings/agent", nil)
	get.AddCookie(cookie)
	getResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(getResponse, get)
	if getResponse.Code != http.StatusOK || !strings.Contains(getResponse.Body.String(), `"engine":"pi"`) || !strings.Contains(getResponse.Body.String(), `"runtimeEngine":"pi"`) {
		t.Fatalf("defaults changed after rejected switch: status=%d body=%s", getResponse.Code, getResponse.Body.String())
	}
}

func TestTaskHistoryReportsRuntimeEngineMismatchWithoutSwitching(t *testing.T) {
	agent := &fakeAgent{runtimeEngine: "pi", historyErr: runtime.ErrRuntimeEngineMismatch}
	s := devServer(agent)
	cookie := loginCookie(t, s)

	list := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	list.AddCookie(cookie)
	listResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(listResponse, list)
	var initial struct {
		Projects []workspace.Project `json:"projects"`
	}
	if err := json.Unmarshal(listResponse.Body.Bytes(), &initial); err != nil || len(initial.Projects) == 0 || len(initial.Projects[0].Tasks) == 0 {
		t.Fatalf("initial=%+v err=%v body=%s", initial, err, listResponse.Body.String())
	}

	history := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+initial.Projects[0].Tasks[0].ID+"/history", nil)
	history.AddCookie(cookie)
	historyResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(historyResponse, history)
	if historyResponse.Code != http.StatusConflict || !strings.Contains(historyResponse.Body.String(), `"error":"runtime_engine_mismatch"`) {
		t.Fatalf("status=%d body=%s", historyResponse.Code, historyResponse.Body.String())
	}
	if agent.runtimeEngine != "pi" {
		t.Fatalf("history request switched Runtime to %q", agent.runtimeEngine)
	}
}

func TestAgentSettingsRejectRetiredOverseasModel(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)
	r := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/settings/agent", strings.NewReader(`{"engine":"codex","modelId":"claude-fable-5"}`))
	r.Header.Set("Origin", "http://tugantry.test")
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"error":"invalid_agent_settings"`) {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestAgentSettingsRejectRetiredGLMModel(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)
	r := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/settings/agent", strings.NewReader(`{"engine":"pi","modelId":"glm-5.2"}`))
	r.Header.Set("Origin", "http://tugantry.test")
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"error":"invalid_agent_settings"`) {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestDeepSeekIsTheOnlyDefaultAndTaskModel(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)

	list := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	list.AddCookie(cookie)
	listResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(listResponse, list)
	var initial struct {
		Projects []workspace.Project `json:"projects"`
	}
	if err := json.Unmarshal(listResponse.Body.Bytes(), &initial); err != nil || len(initial.Projects) != 1 || len(initial.Projects[0].Tasks) != 1 {
		t.Fatalf("initial=%+v err=%v body=%s", initial, err, listResponse.Body.String())
	}
	existing := initial.Projects[0].Tasks[0]
	if existing.ModelID != workspace.DefaultModelID {
		t.Fatalf("existing model=%s", existing.ModelID)
	}

	putSettings := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/settings/agent", strings.NewReader(`{"engine":"pi","modelId":"kimi-k3"}`))
	putSettings.Header.Set("Origin", "http://tugantry.test")
	putSettings.Header.Set("Content-Type", "application/json")
	putSettings.AddCookie(cookie)
	settingsResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(settingsResponse, putSettings)
	if settingsResponse.Code != http.StatusBadRequest {
		t.Fatalf("retired settings model status=%d body=%s", settingsResponse.Code, settingsResponse.Body.String())
	}

	createTask := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/projects/"+initial.Projects[0].ID+"/tasks", strings.NewReader(`{"name":"新模型任务"}`))
	createTask.Header.Set("Origin", "http://tugantry.test")
	createTask.Header.Set("Content-Type", "application/json")
	createTask.AddCookie(cookie)
	createResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(createResponse, createTask)
	var created workspace.Task
	if err := json.Unmarshal(createResponse.Body.Bytes(), &created); err != nil || createResponse.Code != http.StatusCreated || created.ModelID != "deepseek-flash" {
		t.Fatalf("created=%+v err=%v status=%d body=%s", created, err, createResponse.Code, createResponse.Body.String())
	}

	putTask := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/tasks/"+existing.ID+"/model", strings.NewReader(`{"modelId":"kimi-k3"}`))
	putTask.Header.Set("Origin", "http://tugantry.test")
	putTask.Header.Set("Content-Type", "application/json")
	putTask.AddCookie(cookie)
	taskResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(taskResponse, putTask)
	if taskResponse.Code != http.StatusBadRequest {
		t.Fatalf("retired task model status=%d body=%s", taskResponse.Code, taskResponse.Body.String())
	}

	getSettings := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/settings/agent", nil)
	getSettings.AddCookie(cookie)
	getSettingsResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(getSettingsResponse, getSettings)
	if getSettingsResponse.Code != http.StatusOK || !strings.Contains(getSettingsResponse.Body.String(), `"modelId":"deepseek-flash"`) {
		t.Fatalf("default changed status=%d body=%s", getSettingsResponse.Code, getSettingsResponse.Body.String())
	}
}

func TestTaskReasoningEffortIsExplicitAndPersisted(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)
	list := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	list.AddCookie(cookie)
	listResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(listResponse, list)
	var initial struct {
		Projects []workspace.Project `json:"projects"`
	}
	if err := json.Unmarshal(listResponse.Body.Bytes(), &initial); err != nil || len(initial.Projects) != 1 || len(initial.Projects[0].Tasks) != 1 {
		t.Fatalf("initial=%+v err=%v body=%s", initial, err, listResponse.Body.String())
	}
	task := initial.Projects[0].Tasks[0]
	if task.ReasoningEffort != workspace.DefaultReasoningEffort {
		t.Fatalf("reasoning=%q", task.ReasoningEffort)
	}
	put := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/tasks/"+task.ID+"/reasoning", strings.NewReader(`{"reasoningEffort":"medium"}`))
	put.Header.Set("Origin", "http://tugantry.test")
	put.Header.Set("Content-Type", "application/json")
	put.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, put)
	var updated workspace.Task
	if err := json.Unmarshal(response.Body.Bytes(), &updated); err != nil || response.Code != http.StatusOK || updated.ReasoningEffort != workspace.DefaultReasoningEffort {
		t.Fatalf("updated=%+v err=%v status=%d body=%s", updated, err, response.Code, response.Body.String())
	}

	invalid := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/tasks/"+task.ID+"/reasoning", strings.NewReader(`{"reasoningEffort":"low"}`))
	invalid.Header.Set("Origin", "http://tugantry.test")
	invalid.Header.Set("Content-Type", "application/json")
	invalid.AddCookie(cookie)
	invalidResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(invalidResponse, invalid)
	var converged workspace.Task
	if err := json.Unmarshal(invalidResponse.Body.Bytes(), &converged); err != nil || invalidResponse.Code != http.StatusOK || converged.ReasoningEffort != workspace.DefaultReasoningEffort {
		t.Fatalf("status=%d body=%s", invalidResponse.Code, invalidResponse.Body.String())
	}
}

func TestExistingTaskAgentIsImmutable(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)

	list := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	list.AddCookie(cookie)
	listResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(listResponse, list)
	var initial struct {
		Projects []workspace.Project `json:"projects"`
	}
	if err := json.Unmarshal(listResponse.Body.Bytes(), &initial); err != nil || len(initial.Projects) != 1 || len(initial.Projects[0].Tasks) != 1 {
		t.Fatalf("initial=%+v err=%v body=%s", initial, err, listResponse.Body.String())
	}
	existing := initial.Projects[0].Tasks[0]

	putTask := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/tasks/"+existing.ID+"/agent", strings.NewReader(`{"engine":"codex"}`))
	putTask.Header.Set("Origin", "http://tugantry.test")
	putTask.Header.Set("Content-Type", "application/json")
	putTask.AddCookie(cookie)
	taskResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(taskResponse, putTask)
	if taskResponse.Code != http.StatusNotFound {
		t.Fatalf("task Agent mutation must not be exposed: status=%d body=%s", taskResponse.Code, taskResponse.Body.String())
	}

	getSettings := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/settings/agent", nil)
	getSettings.AddCookie(cookie)
	settingsResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(settingsResponse, getSettings)
	if settingsResponse.Code != http.StatusOK || !strings.Contains(settingsResponse.Body.String(), `"engine":"pi"`) {
		t.Fatalf("default changed status=%d body=%s", settingsResponse.Code, settingsResponse.Body.String())
	}
}

func TestExternalDeepSeekCatalogListsFlashAsDefault(t *testing.T) {
	s := devServer(&fakeAgent{})
	cookie := loginCookie(t, s)
	r := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/models/catalog", nil)
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var catalog struct {
		Providers []struct {
			ID     string `json:"id"`
			Models []struct {
				ID    string `json:"id"`
				Group string `json:"group"`
			} `json:"models"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	if len(catalog.Providers) != 2 || catalog.Providers[0].ID != "litellm" || len(catalog.Providers[0].Models) != 1 || catalog.Providers[0].Models[0].ID != "deepseek-flash" || catalog.Providers[1].ID != "openai-chatgpt" || catalog.Providers[1].Models[0].ID != workspace.OpenAICodexModelID {
		t.Fatalf("catalog=%+v", catalog)
	}
	if strings.Contains(w.Body.String(), `"id":"claude-fable-5"`) {
		t.Fatalf("retired overseas models must not be exposed: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"id":"glm-5.2"`) {
		t.Fatalf("retired GLM model must not be exposed: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"id":"deepseek-v4-pro"`) {
		t.Fatalf("retired DeepSeek Pro model must not be exposed: %s", w.Body.String())
	}
	expectedGroups := map[string]string{"deepseek-flash": "domestic"}
	for _, provider := range catalog.Providers {
		if provider.ID != "litellm" {
			continue
		}
		for _, model := range provider.Models {
			if expected, ok := expectedGroups[model.ID]; ok && model.Group == expected {
				delete(expectedGroups, model.ID)
			}
		}
	}
	if len(expectedGroups) != 0 {
		t.Fatalf("LiteLLM models must expose only the domestic group; missing=%v body=%s", expectedGroups, w.Body.String())
	}
}

func TestLiteLLMCatalogRequiresDeploymentAllowlist(t *testing.T) {
	agent := &fakeAgent{}
	cfg := config.Config{Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test", AuthMode: "dev", DevPrincipal: "employee", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Minute, LiteLLMModels: []string{"deepseek-flash"}}
	s := New(cfg, nil, agent)
	cookie := loginCookie(t, s)
	r := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/models/catalog", nil)
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"id":"litellm"`) || !strings.Contains(w.Body.String(), `"id":"deepseek-flash"`) || !strings.Contains(w.Body.String(), `"group":"domestic"`) || !strings.Contains(w.Body.String(), `"platformManagedKey":true`) {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}

	put := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/settings/model", strings.NewReader(`{"provider":"litellm","modelId":"deepseek-flash"}`))
	put.Header.Set("Origin", "http://tugantry.test")
	put.Header.Set("Content-Type", "application/json")
	put.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, put)
	if response.Code != http.StatusOK || agent.configured.APIKey != "" {
		t.Fatalf("status=%d config=%+v body=%s", response.Code, agent.configured, response.Body.String())
	}
}

func TestPlatformManagedProviderRejectsBrowserAPIKey(t *testing.T) {
	agent := &fakeAgent{}
	cfg := config.Config{Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test", AuthMode: "dev", DevPrincipal: "employee", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Minute, LiteLLMModels: []string{"deepseek-flash"}}
	s := New(cfg, nil, agent)
	cookie := loginCookie(t, s)
	r := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/settings/model", strings.NewReader(`{"provider":"litellm","modelId":"deepseek-flash","apiKey":"user-supplied-secret"}`))
	r.Header.Set("Origin", "http://tugantry.test")
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || agent.configured.Provider != "" {
		t.Fatalf("status=%d config=%+v body=%s", w.Code, agent.configured, w.Body.String())
	}
}

func TestDingTalkAuthorizationIsBoundToAuthenticatedEmployee(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}, dingTalkStatus: runtime.DingTalkAuthSettings{State: "not_authorized"}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/settings/dingtalk/authorize", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || agent.dingTalkPrincipal == "" || !strings.Contains(response.Body.String(), "ABCD-EFGH") {
		t.Fatalf("status=%d principal=%q body=%s", response.Code, agent.dingTalkPrincipal, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "bundle") {
		t.Fatal("credential bundle leaked to browser")
	}
}

func TestOpenAIDeviceAuthorizationIsBoundToAuthenticatedEmployee(t *testing.T) {
	agent := &fakeAgent{runtimeEngine: "codex", openAIStatus: runtime.OpenAIAuthSettings{State: "not_authorized"}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/settings/openai/authorize", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || agent.openAIPrincipal == "" || !strings.Contains(response.Body.String(), "OPEN-AI") {
		t.Fatalf("status=%d principal=%q body=%s", response.Code, agent.openAIPrincipal, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "auth.json") || strings.Contains(response.Body.String(), "bundle") {
		t.Fatal("OpenAI credential leaked to browser")
	}
	remove := httptest.NewRequest(http.MethodDelete, "http://tugantry.test/api/v1/settings/openai", nil)
	remove.Header.Set("Origin", "http://tugantry.test")
	remove.AddCookie(cookie)
	removed := httptest.NewRecorder()
	s.Handler().ServeHTTP(removed, remove)
	if removed.Code != http.StatusNoContent || !agent.openAIRemoved {
		t.Fatalf("status=%d removed=%v body=%s", removed.Code, agent.openAIRemoved, removed.Body.String())
	}
}

func TestXiaohongshuAuthorizationIsBoundToAuthenticatedEmployee(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}, xhsStatus: runtime.XiaohongshuAuthSettings{State: "not_authorized"}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/settings/xiaohongshu/authorize", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("QR authorization response must not be cached")
	}
	if response.Code != http.StatusOK || agent.xhsPrincipal == "" || !strings.Contains(response.Body.String(), "data:image/png;base64") {
		t.Fatalf("status=%d principal=%q body=%s", response.Code, agent.xhsPrincipal, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "bundle") || strings.Contains(response.Body.String(), "web_session") {
		t.Fatal("xiaohongshu credential leaked to browser")
	}
}

func TestXiaohongshuAuthorizationBusyIsNotAGenericFailure(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}, xhsAuthErr: xhsworker.ErrBusy}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/settings/xiaohongshu/authorize", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusTooManyRequests || !strings.Contains(response.Body.String(), `"xiaohongshu_busy"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("busy response must not be cached")
	}
	statusRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/settings/xiaohongshu", nil)
	statusRequest.AddCookie(cookie)
	statusResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(statusResponse, statusRequest)
	if statusResponse.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("status response must not be cached")
	}
}

func TestEmployeeCanReplaceLatestOwnedTaskTurn(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	workspaceRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	workspaceRequest.AddCookie(cookie)
	workspaceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(workspaceResponse, workspaceRequest)
	var workspaceBody struct {
		Projects []struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(workspaceResponse.Body.Bytes(), &workspaceBody); err != nil {
		t.Fatal(err)
	}
	taskID := workspaceBody.Projects[0].Tasks[0].ID
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"message":"修改后的输入","taskId":"`+taskID+`","replaceLatest":true}`))
	request.Header.Set("Origin", "http://tugantry.test")
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || agent.replacedTask.LegacyID != taskID || agent.replacedText != "修改后的输入" || !strings.Contains(response.Body.String(), "新回答") {
		t.Fatalf("status=%d task=%+v prompt=%q body=%s", response.Code, agent.replacedTask, agent.replacedText, response.Body.String())
	}
}

func TestEmployeeCanExplicitlyAbortOwnedTaskRun(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	runID := strings.Repeat("b", 32)
	if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), task.ID, runID, "dev:employee", time.Hour); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+task.ID+"/abort", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusAccepted || agent.abortedTask.LegacyID != task.ID || agent.abortedTask.Key != task.Key || agent.abortedTask.RunID != runID || !strings.Contains(response.Body.String(), `"state":"cancelling"`) {
		t.Fatalf("status=%d task=%+v body=%s", response.Code, agent.abortedTask, response.Body.String())
	}
	active, err := s.workspace.ActiveTaskRun(context.Background(), task.ID)
	if err != nil || active.RunID != runID {
		t.Fatalf("abort acknowledgement prematurely cleared active run: active=%+v error=%v", active, err)
	}
}

func TestStoppingAlreadyFinishedTaskRunReconcilesStaleBrowserState(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+task.ID+"/abort", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"state":"finished"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if agent.abortedTask.LegacyID != "" {
		t.Fatalf("finished task was forwarded to Runtime: %+v", agent.abortedTask)
	}
}

func TestRuntimeTerminalAbortAcknowledgementClearsMatchingActiveRun(t *testing.T) {
	agent := &fakeAgent{
		settings:     runtime.ModelSettings{Configured: true},
		abortTaskErr: runtime.ErrTaskRunFinished,
	}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	runID := strings.Repeat("d", 32)
	if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), task.ID, runID, "dev:employee", time.Hour); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+task.ID+"/abort", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || agent.abortedTask.RunID != runID || !strings.Contains(response.Body.String(), `"state":"finished"`) {
		t.Fatalf("status=%d task=%+v body=%s", response.Code, agent.abortedTask, response.Body.String())
	}
	if _, err = s.workspace.ActiveTaskRun(context.Background(), task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("terminal Run remained active: %v", err)
	}
}

func TestResumableStreamInterruptionDoesNotFailOrClearActiveRun(t *testing.T) {
	agent := &fakeAgent{
		settings:      runtime.ModelSettings{Configured: true},
		promptTaskErr: runtime.ErrRuntimeStreamInterrupted,
	}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	runID := strings.Repeat("c", 32)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream",
		strings.NewReader(`{"message":"长任务","taskId":"`+task.ID+`","runId":"`+runID+`"}`))
	request.Header.Set("Origin", "http://tugantry.test")
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "event: text_delta") ||
		strings.Contains(response.Body.String(), "event: error") || strings.Contains(response.Body.String(), "event: done") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	active, err := s.workspace.ActiveTaskRun(context.Background(), task.ID)
	if err != nil || active.RunID != runID {
		t.Fatalf("resumable interruption cleared active run: active=%+v error=%v", active, err)
	}
}

func TestPageRefreshFindsAndResumesActiveOwnedTaskRun(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}, resumeDelay: 40 * time.Millisecond}
	s := devServer(agent)
	s.cfg.RequestTimeout = 10 * time.Millisecond
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	runID := strings.Repeat("a", 32)
	if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), task.ID, runID, "dev:employee", time.Hour); err != nil {
		t.Fatal(err)
	}

	statusRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+task.ID+"/active-run", nil)
	statusRequest.AddCookie(cookie)
	statusResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(statusResponse, statusRequest)
	if statusResponse.Code != http.StatusOK || !strings.Contains(statusResponse.Body.String(), `"active":true`) || !strings.Contains(statusResponse.Body.String(), runID) {
		t.Fatalf("status=%d body=%s", statusResponse.Code, statusResponse.Body.String())
	}

	streamRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+task.ID+"/active-run/events?runId="+runID+"&after=4", nil)
	streamRequest.AddCookie(cookie)
	streamResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(streamResponse, streamRequest)
	if streamResponse.Code != http.StatusOK || agent.resumedTask.RunID != runID || agent.resumedTask.AfterSequence != 4 {
		t.Fatalf("status=%d task=%+v body=%s", streamResponse.Code, agent.resumedTask, streamResponse.Body.String())
	}
	if body := streamResponse.Body.String(); !strings.Contains(body, "event: turn_started") || !strings.Contains(body, "id: 7") || !strings.Contains(body, "event: done") {
		t.Fatalf("body=%s", body)
	}
	if _, err = s.workspace.ActiveTaskRun(context.Background(), task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("completed active run remained: %v", err)
	}
}

func TestChatStreamClearsActiveRunBeforeFlushingTerminal(t *testing.T) {
	firstDoneFlushed := make(chan struct{})
	releaseFirstPrompt := make(chan struct{})
	var calls int
	agent := &fakeAgent{
		settings: runtime.ModelSettings{Configured: true},
		promptAfterDone: func() {
			calls++
			if calls == 1 {
				close(firstDoneFlushed)
				<-releaseFirstPrompt
			}
		},
	}
	s := devServer(agent)
	defer s.workspace.Close()
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]

	req1, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/chat/stream",
		strings.NewReader(`{"message":"先分析并确认","taskId":"`+task.ID+`","runId":"`+strings.Repeat("1", 32)+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	req1.Header.Set("Origin", "http://tugantry.test")
	req1.Header.Set("Content-Type", "application/json")
	req1.AddCookie(cookie)
	resp1, err := ts.Client().Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	defer resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("first status=%d", resp1.StatusCode)
	}
	scanner := bufio.NewScanner(resp1.Body)
	sawDone := false
	for scanner.Scan() {
		if scanner.Text() == "event: done" {
			sawDone = true
			break
		}
	}
	if !sawDone {
		t.Fatalf("missing done event: err=%v", scanner.Err())
	}
	<-firstDoneFlushed
	if _, err := s.workspace.ActiveTaskRun(context.Background(), task.ID); !errors.Is(err, sql.ErrNoRows) {
		close(releaseFirstPrompt)
		t.Fatalf("active run still present after done reached browser: %v", err)
	}

	req2, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/chat/stream",
		strings.NewReader(`{"message":"确定","taskId":"`+task.ID+`","runId":"`+strings.Repeat("2", 32)+`"}`))
	if err != nil {
		close(releaseFirstPrompt)
		t.Fatal(err)
	}
	req2.Header.Set("Origin", "http://tugantry.test")
	req2.Header.Set("Content-Type", "application/json")
	req2.AddCookie(cookie)
	resp2, err := ts.Client().Do(req2)
	close(releaseFirstPrompt)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("follow-up Turn returned %d (expected 200 instead of task_busy)", resp2.StatusCode)
	}
}

func TestResumeActiveTaskRunClearsActiveRunBeforeFlushingTerminal(t *testing.T) {
	resumeBlocked := make(chan struct{})
	releaseResume := make(chan struct{})
	agent := &fakeAgent{
		settings: runtime.ModelSettings{Configured: true},
		resumeAfterDone: func() {
			close(resumeBlocked)
			<-releaseResume
		},
	}
	s := devServer(agent)
	defer s.workspace.Close()
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	runID := strings.Repeat("e", 32)
	if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), task.ID, runID, "dev:employee", time.Hour); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/tasks/"+task.ID+"/active-run/events?runId="+runID+"&after=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	sawDone := false
	for scanner.Scan() {
		if scanner.Text() == "event: done" {
			sawDone = true
			break
		}
	}
	if !sawDone {
		close(releaseResume)
		t.Fatalf("missing done event on resume: %v", scanner.Err())
	}
	<-resumeBlocked
	_, activeErr := s.workspace.ActiveTaskRun(context.Background(), task.ID)
	close(releaseResume)
	if !errors.Is(activeErr, sql.ErrNoRows) {
		t.Fatalf("resumed active run remained after done reached browser: %v", activeErr)
	}
}

func TestKnownQueuedRunWaitsForDispatcherRegistration(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	runID := strings.Repeat("d", 32)
	if _, err = s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{ID: runID, TaskID: task.ID, Owner: auth.ResourceKey("dev", "employee"), ActorResource: auth.ResourceKey("dev", "employee"), ActorSubject: "dev:employee", ExecutionProfile: "owner_normal", Source: "manual", Message: "你好"}); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+task.ID+"/active-run/events?runId="+runID+"&after=0", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusTooEarly || !strings.Contains(response.Body.String(), "queued_run_pending") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestAccountScheduledTasksListAndPrepareTrustedAction(t *testing.T) {
	s := devServer(&fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	cookie := loginCookie(t, s)
	owner := auth.ResourceKey("dev", "employee")
	projects, err := s.workspace.List(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	schedule, err := s.workspace.CreateScheduledTask(context.Background(), workspace.ScheduledTask{Owner: owner, ActorUsername: "employee", ProjectID: task.ProjectID, TaskID: task.ID, Name: "早报", Prompt: "生成早报", Cron: "0 9 * * *", Timezone: "Asia/Shanghai", NextRunAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)})
	if err != nil {
		t.Fatal(err)
	}
	listRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/scheduled-tasks", nil)
	listRequest.AddCookie(cookie)
	listResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(listResponse, listRequest)
	if listResponse.Code != http.StatusOK || !strings.Contains(listResponse.Body.String(), `"name":"早报"`) || !strings.Contains(listResponse.Body.String(), `"projectName":`) || !strings.Contains(listResponse.Body.String(), `"taskName":`) {
		t.Fatalf("status=%d body=%s", listResponse.Code, listResponse.Body.String())
	}
	prepareRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/scheduled-tasks/"+schedule.ID+"/pause", nil)
	prepareRequest.Header.Set("Origin", "http://tugantry.test")
	prepareRequest.AddCookie(cookie)
	prepareResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(prepareResponse, prepareRequest)
	if prepareResponse.Code != http.StatusOK || !strings.Contains(prepareResponse.Body.String(), `"provider":"scheduled-task"`) || !strings.Contains(prepareResponse.Body.String(), `"status":"pending"`) {
		t.Fatalf("status=%d body=%s", prepareResponse.Code, prepareResponse.Body.String())
	}
	stored, err := s.workspace.ScheduledTask(context.Background(), owner, task.ID, schedule.ID)
	if err != nil || stored.Status != "active" {
		t.Fatalf("action changed schedule before confirmation: %+v %v", stored, err)
	}
	for _, tc := range []struct{ action, want string }{{"pause", "paused"}, {"resume", "active"}, {"delete", ""}} {
		req := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/scheduled-tasks/"+schedule.ID+"/actions/"+tc.action, nil)
		req.Header.Set("Origin", "http://tugantry.test")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("%s: %d %s", tc.action, rec.Code, rec.Body.String())
		}
		got, readErr := s.workspace.ScheduledTask(context.Background(), owner, task.ID, schedule.ID)
		if tc.want == "" {
			if readErr == nil {
				t.Fatal("schedule still present after delete")
			}
		} else if readErr != nil || got.Status != tc.want {
			t.Fatalf("%s: %v %v", tc.action, got.Status, readErr)
		}
	}

	// Verify one-shot list action guardrails: expired resume -> 400 scheduled_run_at_in_past; completed pause/resume -> 400 scheduled_task_already_completed.
	pastRunAt := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour).Format(time.RFC3339)
	expiredOneShot, err := s.workspace.CreateScheduledTask(context.Background(), workspace.ScheduledTask{
		Owner: owner, ActorUsername: "employee", ProjectID: task.ProjectID, TaskID: task.ID,
		Name: "已过期一次性", Prompt: "提醒", ScheduleType: "once", RunAt: pastRunAt, Timezone: "Asia/Shanghai", NextRunAt: pastRunAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.SetScheduledTaskStatus(context.Background(), owner, task.ID, expiredOneShot.ID, "paused", ""); err != nil {
		t.Fatal(err)
	}
	resumeReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/scheduled-tasks/"+expiredOneShot.ID+"/actions/resume", nil)
	resumeReq.Header.Set("Origin", "http://tugantry.test")
	resumeReq.AddCookie(cookie)
	resumeRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(resumeRec, resumeReq)
	if resumeRec.Code != http.StatusBadRequest || !strings.Contains(resumeRec.Body.String(), `"scheduled_run_at_in_past"`) {
		t.Fatalf("expired resume: %d %s", resumeRec.Code, resumeRec.Body.String())
	}

	completedOneShot, err := s.workspace.CreateScheduledTask(context.Background(), workspace.ScheduledTask{
		Owner: owner, ActorUsername: "employee", ProjectID: task.ProjectID, TaskID: task.ID,
		Name: "已完成一次性", Prompt: "提醒", ScheduleType: "once", RunAt: pastRunAt, Timezone: "Asia/Shanghai", NextRunAt: pastRunAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.workspace.ClaimDueScheduledTask(context.Background(), "test-worker", time.Now().UTC(), time.Minute)
	if err != nil || claimed.ID != completedOneShot.ID {
		t.Fatalf("claim completed candidate: %+v %v", claimed, err)
	}
	if err = s.workspace.CompleteOneShotScheduledTask(context.Background(), claimed); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"pause", "resume"} {
		req := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/scheduled-tasks/"+completedOneShot.ID+"/actions/"+action, nil)
		req.Header.Set("Origin", "http://tugantry.test")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"scheduled_task_already_completed"`) {
			t.Fatalf("completed %s: %d %s", action, rec.Code, rec.Body.String())
		}
	}
	delReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/scheduled-tasks/"+completedOneShot.ID+"/actions/delete", nil)
	delReq.Header.Set("Origin", "http://tugantry.test")
	delReq.AddCookie(cookie)
	delRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("completed delete: %d %s", delRec.Code, delRec.Body.String())
	}
}

func TestTaskHistoryUsesOwnedTaskAndRuntimeSession(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	workspaceRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	workspaceRequest.AddCookie(cookie)
	workspaceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(workspaceResponse, workspaceRequest)
	var workspaceBody struct {
		Projects []struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(workspaceResponse.Body.Bytes(), &workspaceBody); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(workspaceResponse.Body.String(), "taskKey") || strings.Contains(workspaceResponse.Body.String(), "task_key") || strings.Contains(workspaceResponse.Body.String(), "projectKey") || strings.Contains(workspaceResponse.Body.String(), "project_key") {
		t.Fatal("internal project/task key leaked to browser")
	}
	taskID := workspaceBody.Projects[0].Tasks[0].ID
	historyRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+taskID+"/history?limit=6&before=previous-page", nil)
	historyRequest.AddCookie(cookie)
	historyResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(historyResponse, historyRequest)
	if historyResponse.Code != http.StatusOK || agent.historyTask.LegacyID != taskID || len(agent.historyTask.ProjectKey) != 4 || len(agent.historyTask.Key) != 4 || agent.historyTask.HistoryBefore != "previous-page" || !agent.historyTask.HistoryPaginated || !agent.historyRuntimeReady || !strings.Contains(historyResponse.Body.String(), "回答") || !strings.Contains(historyResponse.Body.String(), `"nextCursor":"next-page"`) || !strings.Contains(historyResponse.Body.String(), `"hasMore":true`) {
		t.Fatalf("status=%d task=%+v ready=%v body=%s", historyResponse.Code, agent.historyTask, agent.historyRuntimeReady, historyResponse.Body.String())
	}
}

func TestPiHistoryDetailUsesTaskAuthorizationAndSanitizesWithinBudget(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}, historyPage: &runtime.HistoryPage{
		FormatVersion: 2, State: "ready", Snapshot: "snapshot",
		Turns: []runtime.HistoryTurn{{ID: "turn", Fragment: &runtime.HistoryFragment{Position: 1}, Events: []runtime.Event{
			{Type: "tool_end", Data: map[string]any{"id": "tool-1", "name": "bash", "output": "password=hidden-value\n" + strings.Repeat("界", 6000), "state": "completed"}},
		}}},
	}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := func(path string, authorized bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://tugantry.test"+path, nil)
		if authorized {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	var navigation struct {
		Projects []struct{ Tasks []struct{ ID string } }
	}
	if err := json.Unmarshal(request("/api/v1/workspace", true).Body.Bytes(), &navigation); err != nil {
		t.Fatal(err)
	}
	id := navigation.Projects[0].Tasks[0].ID
	path := "/api/v1/tasks/" + id + "/history/detail?cursor=detail"
	if got := request(path, false); got.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated detail status = %d", got.Code)
	}
	if got := request("/api/v1/tasks/"+strings.Repeat("f", 32)+"/history/detail?cursor=detail", true); got.Code != http.StatusNotFound {
		t.Fatalf("unknown task detail status = %d", got.Code)
	}
	response := request(path, true)
	if response.Code != http.StatusOK || !agent.historyTask.HistoryDetail || agent.historyTask.HistoryFormat != 2 || agent.historyTask.HistoryBefore != "detail" {
		t.Fatalf("detail status = %d task = %+v", response.Code, agent.historyTask)
	}
	if response.Body.Len() > 100_000 || strings.Contains(response.Body.String(), "hidden-value") || !strings.Contains(response.Body.String(), `"truncated":true`) {
		t.Fatalf("unsafe detail response, size = %d", response.Body.Len())
	}
	agent.historyPage.Turns[0].Message = strings.Repeat("<", 20_000)
	if got := request(path, true); got.Code != http.StatusServiceUnavailable || !strings.Contains(got.Body.String(), "history_incomplete") {
		t.Fatalf("oversize detail status = %d, body size = %d", got.Code, got.Body.Len())
	}
	agent.historyErr = runtime.ErrHistorySnapshotChanged
	if got := request(path, true); got.Code != http.StatusConflict || !strings.Contains(got.Body.String(), "history_snapshot_expired") {
		t.Fatalf("expired detail status = %d", got.Code)
	}
}

func TestEmployeeCreatesProjectWithInitialTask(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/projects", strings.NewReader(`{"name":"数据项目"}`))
	request.Header.Set("Origin", "http://tugantry.test")
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var project struct {
		ID    string                      `json:"id"`
		Name  string                      `json:"name"`
		Tasks []struct{ ID, Name string } `json:"tasks"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &project); err != nil {
		t.Fatal(err)
	}
	if project.ID == "" || project.Name != "数据项目" || len(project.Tasks) != 1 || project.Tasks[0].ID == "" || project.Tasks[0].Name != "任务 1" {
		t.Fatalf("project=%+v", project)
	}
	if strings.Contains(response.Body.String(), "projectKey") || strings.Contains(response.Body.String(), "taskKey") {
		t.Fatal("internal key leaked")
	}
}

func TestWorkspaceNavigationUsesEmployeeRuntimeStoreAfterSeedingMigration(t *testing.T) {
	backendStore, err := workspace.Open(filepath.Join(t.TempDir(), "backend.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer backendStore.Close()
	runtimeStore, err := workspace.Open(filepath.Join(t.TempDir(), "runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer runtimeStore.Close()
	principal := auth.ResourceKey("dev", "employee")
	if _, err = backendStore.CreateProject(context.Background(), principal, "Backend 迁移种子"); err != nil {
		t.Fatal(err)
	}
	if _, err = runtimeStore.CreateProject(context.Background(), principal, "Runtime 个人导航"); err != nil {
		t.Fatal(err)
	}
	agent := &fakeNavigationAgent{fakeAgent: &fakeAgent{settings: runtime.ModelSettings{Configured: true}}, Store: runtimeStore}
	s := New(config.Config{Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test", AuthMode: "dev", DevPrincipal: "employee", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Minute}, nil, agent, backendStore)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Runtime 个人导航") || strings.Contains(response.Body.String(), "Backend 迁移种子") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if agent.migratedOwner == "" || len(agent.snapshot.Projects) != 1 || agent.snapshot.Projects[0].Name != "Backend 迁移种子" {
		t.Fatalf("owner=%q snapshot=%+v", agent.migratedOwner, agent.snapshot)
	}
}

func TestWorkspaceNavigationWaitsForRuntimeWhenMigrationFails(t *testing.T) {
	backendStore, err := workspace.Open(filepath.Join(t.TempDir(), "backend.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer backendStore.Close()
	runtimeStore, err := workspace.Open(filepath.Join(t.TempDir(), "runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer runtimeStore.Close()
	principal := auth.ResourceKey("dev", "employee")
	if _, err = backendStore.CreateProject(context.Background(), principal, "保留的 Backend 导航"); err != nil {
		t.Fatal(err)
	}
	warmStarted := make(chan string, 1)
	agent := &fakeNavigationAgent{fakeAgent: &fakeAgent{settings: runtime.ModelSettings{Configured: true}, warmStarted: warmStarted}, Store: runtimeStore, migrationErr: errors.New("runtime unavailable")}
	s := New(config.Config{Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test", AuthMode: "dev", DevPrincipal: "employee", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Minute}, nil, agent, backendStore)
	cookie := loginCookie(t, s)
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusTooEarly || response.Header().Get("Retry-After") != "1" || !strings.Contains(response.Body.String(), `"error":"runtime_initializing"`) || strings.Contains(response.Body.String(), "保留的 Backend 导航") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	select {
	case <-warmStarted:
	case <-time.After(time.Second):
		t.Fatal("runtime warmup was not started")
	}

	agent.migrationErr = nil
	retry := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	retry.AddCookie(cookie)
	retryResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(retryResponse, retry)
	if retryResponse.Code != http.StatusOK || !strings.Contains(retryResponse.Body.String(), "项目 1") || strings.Contains(retryResponse.Body.String(), "保留的 Backend 导航") {
		t.Fatalf("retry status=%d body=%s", retryResponse.Code, retryResponse.Body.String())
	}
}

func TestEmployeeRenamesOwnedProjectAndTask(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	workspaceRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	workspaceRequest.AddCookie(cookie)
	workspaceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(workspaceResponse, workspaceRequest)
	var body struct {
		Projects []struct {
			ID    string `json:"id"`
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(workspaceResponse.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	tests := []struct{ path, payload, want string }{
		{"/api/v1/projects/" + body.Projects[0].ID, `{"name":"新项目名"}`, "新项目名"},
		{"/api/v1/tasks/" + body.Projects[0].Tasks[0].ID, `{"name":"新任务名"}`, "新任务名"},
	}
	for _, tc := range tests {
		request := httptest.NewRequest(http.MethodPatch, "http://tugantry.test"+tc.path, strings.NewReader(tc.payload))
		request.Header.Set("Origin", "http://tugantry.test")
		request.Header.Set("Content-Type", "application/json")
		request.AddCookie(cookie)
		response := httptest.NewRecorder()
		s.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), tc.want) {
			t.Fatalf("path=%s status=%d body=%s", tc.path, response.Code, response.Body.String())
		}
	}
}

func TestEmployeeArchivesListsAndRestoresOwnedTask(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	workspaceRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	workspaceRequest.AddCookie(cookie)
	workspaceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(workspaceResponse, workspaceRequest)
	var workspaceBody struct {
		Projects []struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(workspaceResponse.Body.Bytes(), &workspaceBody); err != nil {
		t.Fatal(err)
	}
	taskID := workspaceBody.Projects[0].Tasks[0].ID

	archiveRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+taskID+"/archive", nil)
	archiveRequest.Header.Set("Origin", "http://tugantry.test")
	archiveRequest.AddCookie(cookie)
	archiveResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(archiveResponse, archiveRequest)
	if archiveResponse.Code != http.StatusOK || agent.archivedTask.LegacyID != taskID {
		t.Fatalf("status=%d ref=%+v body=%s", archiveResponse.Code, agent.archivedTask, archiveResponse.Body.String())
	}

	listRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/archived-tasks", nil)
	listRequest.AddCookie(cookie)
	listResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(listResponse, listRequest)
	if listResponse.Code != http.StatusOK || !strings.Contains(listResponse.Body.String(), taskID) || strings.Contains(listResponse.Body.String(), "taskKey") {
		t.Fatalf("status=%d body=%s", listResponse.Code, listResponse.Body.String())
	}

	restoreRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/archived-tasks/"+taskID+"/restore", nil)
	restoreRequest.Header.Set("Origin", "http://tugantry.test")
	restoreRequest.AddCookie(cookie)
	restoreResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(restoreResponse, restoreRequest)
	if restoreResponse.Code != http.StatusOK || agent.restoredTask.LegacyID != taskID {
		t.Fatalf("status=%d ref=%+v body=%s", restoreResponse.Code, agent.restoredTask, restoreResponse.Body.String())
	}
}

func TestEmployeeMustConfirmPermanentArchivedTaskDeletion(t *testing.T) {
	s := devServer(&fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	cookie := loginCookie(t, s)
	workspaceRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	workspaceRequest.AddCookie(cookie)
	workspaceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(workspaceResponse, workspaceRequest)
	var body struct {
		Projects []struct {
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(workspaceResponse.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	taskID := body.Projects[0].Tasks[0].ID
	archiveRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+taskID+"/archive", nil)
	archiveRequest.Header.Set("Origin", "http://tugantry.test")
	archiveRequest.AddCookie(cookie)
	archiveResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(archiveResponse, archiveRequest)
	if archiveResponse.Code != http.StatusOK {
		t.Fatalf("archive status=%d body=%s", archiveResponse.Code, archiveResponse.Body.String())
	}

	unconfirmed := httptest.NewRequest(http.MethodDelete, "http://tugantry.test/api/v1/archived-tasks/"+taskID, strings.NewReader(`{"confirmed":false}`))
	unconfirmed.Header.Set("Origin", "http://tugantry.test")
	unconfirmed.Header.Set("Content-Type", "application/json")
	unconfirmed.AddCookie(cookie)
	unconfirmedResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(unconfirmedResponse, unconfirmed)
	if unconfirmedResponse.Code != http.StatusBadRequest || !strings.Contains(unconfirmedResponse.Body.String(), "confirmation_required") {
		t.Fatalf("unconfirmed status=%d body=%s", unconfirmedResponse.Code, unconfirmedResponse.Body.String())
	}

	confirmed := httptest.NewRequest(http.MethodDelete, "http://tugantry.test/api/v1/archived-tasks/"+taskID, strings.NewReader(`{"confirmed":true}`))
	confirmed.Header.Set("Origin", "http://tugantry.test")
	confirmed.Header.Set("Content-Type", "application/json")
	confirmed.AddCookie(cookie)
	confirmedResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(confirmedResponse, confirmed)
	if confirmedResponse.Code != http.StatusNoContent {
		t.Fatalf("confirmed status=%d body=%s", confirmedResponse.Code, confirmedResponse.Body.String())
	}
}

func TestEmployeeArchivesListsAndRestoresOwnedProject(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	workspaceRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	workspaceRequest.AddCookie(cookie)
	workspaceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(workspaceResponse, workspaceRequest)
	var workspaceBody struct {
		Projects []struct {
			ID    string `json:"id"`
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(workspaceResponse.Body.Bytes(), &workspaceBody); err != nil {
		t.Fatal(err)
	}
	projectID := workspaceBody.Projects[0].ID
	taskID := workspaceBody.Projects[0].Tasks[0].ID

	archiveRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/projects/"+projectID+"/archive", nil)
	archiveRequest.Header.Set("Origin", "http://tugantry.test")
	archiveRequest.AddCookie(cookie)
	archiveResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(archiveResponse, archiveRequest)
	if archiveResponse.Code != http.StatusOK || agent.archivedTask.LegacyID != taskID || !strings.Contains(archiveResponse.Body.String(), projectID) {
		t.Fatalf("status=%d task=%+v body=%s", archiveResponse.Code, agent.archivedTask, archiveResponse.Body.String())
	}

	listRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/archived-tasks", nil)
	listRequest.AddCookie(cookie)
	listResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(listResponse, listRequest)
	if listResponse.Code != http.StatusOK || !strings.Contains(listResponse.Body.String(), `"projects"`) || !strings.Contains(listResponse.Body.String(), projectID) || strings.Contains(listResponse.Body.String(), "projectKey") {
		t.Fatalf("status=%d body=%s", listResponse.Code, listResponse.Body.String())
	}

	restoreRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/archived-projects/"+projectID+"/restore", nil)
	restoreRequest.Header.Set("Origin", "http://tugantry.test")
	restoreRequest.AddCookie(cookie)
	restoreResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(restoreResponse, restoreRequest)
	if restoreResponse.Code != http.StatusOK || agent.restoredTask.LegacyID != taskID || !strings.Contains(restoreResponse.Body.String(), projectID) {
		t.Fatalf("status=%d task=%+v body=%s", restoreResponse.Code, agent.restoredTask, restoreResponse.Body.String())
	}
}

func TestEmployeeMustRestoreProjectBeforeSeparatelyArchivedTask(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookie(t, s)

	workspaceRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/workspace", nil)
	workspaceRequest.AddCookie(cookie)
	workspaceResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(workspaceResponse, workspaceRequest)
	var body struct {
		Projects []struct {
			ID    string `json:"id"`
			Tasks []struct {
				ID string `json:"id"`
			} `json:"tasks"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(workspaceResponse.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	projectID, separatelyArchivedID := body.Projects[0].ID, body.Projects[0].Tasks[0].ID

	archiveTaskRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+separatelyArchivedID+"/archive", nil)
	archiveTaskRequest.Header.Set("Origin", "http://tugantry.test")
	archiveTaskRequest.AddCookie(cookie)
	archiveTaskResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(archiveTaskResponse, archiveTaskRequest)
	if archiveTaskResponse.Code != http.StatusOK {
		t.Fatalf("archive task status=%d body=%s", archiveTaskResponse.Code, archiveTaskResponse.Body.String())
	}

	createTaskRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/projects/"+projectID+"/tasks", strings.NewReader(`{"name":"项目归档任务"}`))
	createTaskRequest.Header.Set("Origin", "http://tugantry.test")
	createTaskRequest.Header.Set("Content-Type", "application/json")
	createTaskRequest.AddCookie(cookie)
	createTaskResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(createTaskResponse, createTaskRequest)
	if createTaskResponse.Code != http.StatusCreated {
		t.Fatalf("create task status=%d body=%s", createTaskResponse.Code, createTaskResponse.Body.String())
	}

	archiveProjectRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/projects/"+projectID+"/archive", nil)
	archiveProjectRequest.Header.Set("Origin", "http://tugantry.test")
	archiveProjectRequest.AddCookie(cookie)
	archiveProjectResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(archiveProjectResponse, archiveProjectRequest)
	if archiveProjectResponse.Code != http.StatusOK {
		t.Fatalf("archive project status=%d body=%s", archiveProjectResponse.Code, archiveProjectResponse.Body.String())
	}

	listRequest := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/archived-tasks", nil)
	listRequest.AddCookie(cookie)
	listResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(listResponse, listRequest)
	if listResponse.Code != http.StatusOK || !strings.Contains(listResponse.Body.String(), separatelyArchivedID) || !strings.Contains(listResponse.Body.String(), `"projectArchived":true`) {
		t.Fatalf("archive list status=%d body=%s", listResponse.Code, listResponse.Body.String())
	}

	restoreTaskRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/archived-tasks/"+separatelyArchivedID+"/restore", nil)
	restoreTaskRequest.Header.Set("Origin", "http://tugantry.test")
	restoreTaskRequest.AddCookie(cookie)
	restoreTaskResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(restoreTaskResponse, restoreTaskRequest)
	if restoreTaskResponse.Code != http.StatusConflict || !strings.Contains(restoreTaskResponse.Body.String(), "project_archived") || agent.restoredTask.LegacyID != "" {
		t.Fatalf("restore task status=%d ref=%+v body=%s", restoreTaskResponse.Code, agent.restoredTask, restoreTaskResponse.Body.String())
	}
}

func TestDeepSeekModelAllowlist(t *testing.T) {
	s := &Server{}
	if !s.validModel("deepseek", "deepseek-flash") {
		t.Fatal("approved DeepSeek model must be accepted")
	}
	for _, tc := range [][2]string{{"deepseek", "deepseek-v4-pro"}, {"deepseek", "deepseek-chat"}, {"deepseek", "arbitrary-model"}, {"unknown", "deepseek-flash"}} {
		if s.validModel(tc[0], tc[1]) {
			t.Fatalf("unexpected allowed model %q/%q", tc[0], tc[1])
		}
	}
}

func TestInternalDeepSeekModelAllowlist(t *testing.T) {
	s := &Server{}
	if !s.validModel("deepseek-internal", "deepseek-v4-flash") {
		t.Fatal("approved internal DeepSeek model must be accepted")
	}
	for _, modelID := range []string{"deepseek-v4-pro", "deepseek-chat", "arbitrary-model"} {
		if s.validModel("deepseek-internal", modelID) {
			t.Fatalf("unexpected allowed internal DeepSeek model %q", modelID)
		}
	}
}

// Business tests use a fake credential provider; identity isolation is covered
// separately with principal-bound credentials in task_admin_auth_test.go.
func (f *fakeAgent) AuthenticateTaskAdminRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "test-runtime-bridge-token-123456"
}

func (f *fakeAgent) AuthenticateSupplyCarRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "test-runtime-bridge-token-123456"
}

func (f *fakeAgent) AuthenticateSupplyConfirmRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "test-runtime-bridge-token-123456"
}

func (f *fakeAgent) AuthenticatePGAOrderSummaryRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "test-runtime-bridge-token-123456"
}

func (f *fakeAgent) AuthenticateWeComChatMsgRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "test-runtime-bridge-token-123456"
}
