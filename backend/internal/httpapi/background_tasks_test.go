package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func newBackgroundTaskTestServer(t *testing.T) (*Server, *workspace.Store, auth.Principal, workspace.Task) {
	t.Helper()
	ctx := context.Background()
	backendStore, err := workspace.Open(filepath.Join(t.TempDir(), "backend.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = backendStore.Close() })
	runtimeStore, err := workspace.Open(filepath.Join(t.TempDir(), "runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtimeStore.Close() })

	principal := localDevPrincipal("alice")
	if err = backendStore.UpsertDirectoryUser(ctx, directoryUser(principal)); err != nil {
		t.Fatal(err)
	}
	project, err := runtimeStore.CreateProject(ctx, principal.ResourceKey, "BG Project")
	if err != nil {
		t.Fatal(err)
	}
	task, err := runtimeStore.CreateTask(ctx, principal.ResourceKey, project.ID, "BG Task")
	if err != nil {
		t.Fatal(err)
	}
	agent := &fakeNavigationAgent{
		fakeAgent: &fakeAgent{settings: runtime.ModelSettings{Configured: true}},
		Store:     runtimeStore,
	}
	s := New(config.Config{
		Environment:     "test",
		PublicURL:       "http://tugantry.test",
		FrontendURL:     "http://tugantry.test",
		AuthMode:        "dev",
		DevPrincipal:    "alice",
		SessionIdle:     time.Hour,
		SessionAbsolute: time.Hour,
		RequestTimeout:  time.Minute,
	}, nil, agent, backendStore)
	return s, backendStore, principal, task
}

func TestWakeupTimerAgentFlowAndDueDispatch(t *testing.T) {
	ctx := context.Background()
	s, store, principal, task := newBackgroundTaskTestServer(t)

	// Reject too-short delay (< 30s).
	res := httptest.NewRecorder()
	s.createWakeupTimerForAgent(res, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: principal.ResourceKey, TaskID: task.ID, DelaySeconds: 10, Prompt: "too fast",
	})
	if res.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for 10s delay, got %d body=%s", res.Code, res.Body.String())
	}

	// Reject invalid cancel_on_event.
	res = httptest.NewRecorder()
	s.createWakeupTimerForAgent(res, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: principal.ResourceKey, TaskID: task.ID, DelaySeconds: 60, Prompt: "bad cond", CancelOnEvent: "invalid:foo",
	})
	if res.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid cancelOnEvent, got %d", res.Code)
	}

	// Create valid timer.
	res = httptest.NewRecorder()
	s.createWakeupTimerForAgent(res, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: principal.ResourceKey, TaskID: task.ID, DelaySeconds: 60, Prompt: "检查 Jenkins 构建状态", CancelOnEvent: "user_message",
	})
	if res.Code != http.StatusOK {
		t.Fatalf("create timer status=%d body=%s", res.Code, res.Body.String())
	}
	var created struct {
		Timer       workspace.TaskWakeupTimer `json:"timer"`
		BudgetUsed  int                       `json:"budgetUsed"`
		BudgetLimit int                       `json:"budgetLimit"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil || created.Timer.ID == "" {
		t.Fatalf("decode create response err=%v body=%s", err, res.Body.String())
	}
	if created.BudgetUsed != 0 || created.BudgetLimit != workspace.MaxAutoWakeupsPerChain {
		t.Fatalf("unexpected budget=%+v", created)
	}

	// Queue snapshot reports pendingWakeupTimers=1.
	snapshot, err := s.taskTurnQueueSnapshot(ctx, task.ID)
	if err != nil || snapshot["pendingWakeupTimers"] != 1 {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}

	// Create an already-due timer directly and run dispatcher.
	due, err := store.CreateTaskWakeupTimer(ctx, workspace.TaskWakeupTimer{
		TaskID: task.ID, Owner: principal.ResourceKey, ActorUsername: principal.Username,
		Prompt: "继续跟进构建", CancelOnEvent: "never", FireAt: time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.runDueWakeupTimers(ctx, "worker-test")

	queued, err := store.ListTaskTurnQueue(ctx, task.ID)
	if err != nil || len(queued) != 1 {
		t.Fatalf("queued=%+v err=%v", queued, err)
	}
	if queued[0].Source != "background_wakeup" || queued[0].ID != wakeupTimerQueueID(due.ID) {
		t.Fatalf("unexpected queued item=%+v", queued[0])
	}
	if !strings.Contains(queued[0].Message, "第 1/10 次") || !strings.Contains(queued[0].Message, "继续跟进构建") {
		t.Fatalf("unexpected wakeup message: %s", queued[0].Message)
	}

	// Cancel the first pending timer via agent action.
	res = httptest.NewRecorder()
	s.cancelWakeupTimerForAgent(res, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: principal.ResourceKey, TaskID: task.ID, TimerID: created.Timer.ID,
	})
	if res.Code != http.StatusOK {
		t.Fatalf("cancel timer status=%d body=%s", res.Code, res.Body.String())
	}
}

func TestBackgroundTaskEventIdempotencyTimerCancelAndBudgetCap(t *testing.T) {
	ctx := context.Background()
	s, store, principal, task := newBackgroundTaskTestServer(t)

	// Register a timer tied to background_task:bg_build01.
	_, err := store.CreateTaskWakeupTimer(ctx, workspace.TaskWakeupTimer{
		TaskID: task.ID, Owner: principal.ResourceKey, Prompt: "timeout fallback",
		CancelOnEvent: "background_task:bg_build01",
		FireAt:        time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Mark background activity lease, then deliver an exit event with BackgroundRemaining=1:
	// backgroundActive must stay true until remaining drops to 0.
	leaseRes := httptest.NewRecorder()
	s.leaseBackgroundTaskForAgent(leaseRes, httptest.NewRequest(http.MethodPost, "/internal", nil), taskAdminInput{
		Principal: principal.ResourceKey, TaskID: task.ID, TimeoutSeconds: 300,
	})
	if leaseRes.Code != http.StatusOK {
		t.Fatalf("lease status=%d body=%s", leaseRes.Code, leaseRes.Body.String())
	}

	exitCode := 0
	eventInput := taskAdminInput{
		Principal:            principal.ResourceKey,
		TaskID:               task.ID,
		BackgroundTaskID:     "bg_build01",
		BackgroundEventKind:  "exited",
		BackgroundEventSeq:   1,
		BackgroundLabel:      "npm build",
		BackgroundCommand:    "npm run build",
		BackgroundStatus:     "completed",
		BackgroundExitCode:   &exitCode,
		BackgroundDurationMs: 4200,
		BackgroundOutputTail: "Compiled successfully",
		BackgroundRemaining:  1,
	}

	// First delivery enqueues and cancels the linked timer, while keeping backgroundActive=true.
	res := httptest.NewRecorder()
	s.handleBackgroundTaskEventForAgent(res, httptest.NewRequest(http.MethodPost, "/internal", nil), eventInput)
	if res.Code != http.StatusOK {
		t.Fatalf("event status=%d body=%s", res.Code, res.Body.String())
	}
	if active, _ := store.TaskHasBackgroundActivity(ctx, task.ID); !active {
		t.Fatalf("expected backgroundActive to remain true when BackgroundRemaining=1")
	}
	if pending, _ := store.CountPendingTaskWakeupTimers(ctx, task.ID); pending != 0 {
		t.Fatalf("expected linked timer canceled, pending=%d", pending)
	}
	used, _, _ := store.TaskWakeupBudget(ctx, task.ID)
	if used != 1 {
		t.Fatalf("expected budget used=1, got %d", used)
	}

	// Duplicate delivery with same seq is idempotent and does NOT consume budget twice.
	res = httptest.NewRecorder()
	s.handleBackgroundTaskEventForAgent(res, httptest.NewRequest(http.MethodPost, "/internal", nil), eventInput)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"idempotent":true`) {
		t.Fatalf("duplicate event status=%d body=%s", res.Code, res.Body.String())
	}
	used, _, _ = store.TaskWakeupBudget(ctx, task.ID)
	if used != 1 {
		t.Fatalf("duplicate event consumed extra budget: used=%d", used)
	}

	// Exhaust remaining budget and confirm hard 409 wakeup_budget_exceeded cap.
	for i := 2; i <= workspace.MaxAutoWakeupsPerChain; i++ {
		if _, err = store.ConsumeTaskWakeupBudget(ctx, task.ID, principal.ResourceKey, workspace.MaxAutoWakeupsPerChain); err != nil {
			t.Fatal(err)
		}
	}
	eventInput.BackgroundEventSeq = 2
	res = httptest.NewRecorder()
	s.handleBackgroundTaskEventForAgent(res, httptest.NewRequest(http.MethodPost, "/internal", nil), eventInput)
	if res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "wakeup_budget_exceeded") {
		t.Fatalf("expected 409 wakeup_budget_exceeded, got %d body=%s", res.Code, res.Body.String())
	}
}

func TestBrowserBackgroundTasksEndpoints(t *testing.T) {
	ctx := context.Background()
	s, store, principal, task := newBackgroundTaskTestServer(t)

	timer, err := store.CreateTaskWakeupTimer(ctx, workspace.TaskWakeupTimer{
		TaskID: task.ID, Owner: principal.ResourceKey, Prompt: "browser check",
		CancelOnEvent: "never", FireAt: time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatal(err)
	}

	cookie := loginCookie(t, s)

	req := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+task.ID+"/background-tasks", nil)
	req.AddCookie(cookie)
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), timer.ID) {
		t.Fatalf("GET background-tasks status=%d body=%s", res.Code, res.Body.String())
	}

	// DELETE without Origin header must be rejected by sameOrigin CSRF check.
	delNoOrigin := httptest.NewRequest(http.MethodDelete, "http://tugantry.test/api/v1/tasks/"+task.ID+"/wakeup-timers/"+timer.ID, nil)
	delNoOrigin.AddCookie(cookie)
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, delNoOrigin)
	if res.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without Origin, got %d", res.Code)
	}

	// DELETE with valid Origin succeeds.
	delReq := httptest.NewRequest(http.MethodDelete, "http://tugantry.test/api/v1/tasks/"+task.ID+"/wakeup-timers/"+timer.ID, nil)
	delReq.Header.Set("Origin", "http://tugantry.test")
	delReq.AddCookie(cookie)
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, delReq)
	if res.Code != http.StatusNoContent {
		t.Fatalf("DELETE wakeup-timer status=%d body=%s", res.Code, res.Body.String())
	}

	// Exhaust wakeup budget, create a user_message timer, and send a direct chat turn:
	// the interactive user turn must reset the chain budget and cancel the user_message timer.
	for range 3 {
		if _, err = store.ConsumeTaskWakeupBudget(ctx, task.ID, principal.ResourceKey, workspace.MaxAutoWakeupsPerChain); err != nil {
			t.Fatal(err)
		}
	}
	_, err = store.CreateTaskWakeupTimer(ctx, workspace.TaskWakeupTimer{
		TaskID: task.ID, Owner: principal.ResourceKey, Prompt: "cancel on human reply",
		CancelOnEvent: "user_message", FireAt: time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatal(err)
	}
	chatReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"taskId":"`+task.ID+`","message":"我回来了","runId":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`))
	chatReq.Header.Set("Content-Type", "application/json")
	chatReq.Header.Set("Origin", "http://tugantry.test")
	chatReq.AddCookie(cookie)
	chatRes := httptest.NewRecorder()
	s.Handler().ServeHTTP(chatRes, chatReq)
	if chatRes.Code != http.StatusOK {
		t.Fatalf("chat stream status=%d body=%s", chatRes.Code, chatRes.Body.String())
	}
	if used, _, _ := store.TaskWakeupBudget(ctx, task.ID); used != 0 {
		t.Fatalf("expected interactive chat turn to reset budget to 0, got %d", used)
	}
	if pending, _ := store.CountPendingTaskWakeupTimers(ctx, task.ID); pending != 0 {
		t.Fatalf("expected user_message timer canceled by chat turn, pending=%d", pending)
	}
}
