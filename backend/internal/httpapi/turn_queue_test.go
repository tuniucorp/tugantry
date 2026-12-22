package httpapi

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

func TestDirectTurnUsesRuntimeNavigationWithoutBackendTaskRow(t *testing.T) {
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
	owner := auth.ResourceKey("dev", "employee")
	project, err := runtimeStore.CreateProject(context.Background(), owner, "Runtime project")
	if err != nil {
		t.Fatal(err)
	}
	task, err := runtimeStore.CreateTask(context.Background(), owner, project.ID, "Runtime task")
	if err != nil {
		t.Fatal(err)
	}
	agent := &fakeNavigationAgent{fakeAgent: &fakeAgent{settings: runtime.ModelSettings{Configured: true}}, Store: runtimeStore}
	s := New(config.Config{Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test", AuthMode: "dev", DevPrincipal: "employee", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Minute}, nil, agent, backendStore)
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"taskId":"`+task.ID+`","message":"hello","runId":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(loginCookie(t, s))
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "event: done") {
		t.Fatalf("direct turn status=%d body=%s", response.Code, response.Body.String())
	}
	if _, err = backendStore.ResolveTask(context.Background(), owner, task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("Backend navigation unexpectedly gained Runtime task: %v", err)
	}
}

func TestManualTurnQueueOnlyAcceptsFollowUpWhileTaskIsActive(t *testing.T) {
	s := devServer(&fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	p := localDevPrincipal("employee")
	if err := s.workspace.UpsertDirectoryUser(context.Background(), directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	projects, err := s.workspace.List(context.Background(), p.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	taskID := projects[0].Tasks[0].ID
	cookie := loginCookie(t, s)

	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+taskID+"/queue", strings.NewReader(`{"message":"稍后执行"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "task_not_busy") {
		t.Fatalf("idle manual queue status=%d body=%s", response.Code, response.Body.String())
	}
	items, err := s.workspace.ListTaskTurnQueue(context.Background(), taskID)
	if err != nil || len(items) != 0 {
		t.Fatalf("idle manual queue unexpectedly persisted items=%+v err=%v", items, err)
	}
	const activeRunID = "22222222222222222222222222222222"
	if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), taskID, activeRunID, p.Subject, time.Hour); err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+taskID+"/queue", strings.NewReader(`{"message":"稍后执行"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response = httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("active manual queue status=%d body=%s", response.Code, response.Body.String())
	}
	var queued workspace.TaskTurnQueueItem
	if err = json.Unmarshal(response.Body.Bytes(), &queued); err != nil || queued.Source != "manual" || queued.Status != "waiting" {
		t.Fatalf("queued=%+v err=%v", queued, err)
	}
	request = httptest.NewRequest(http.MethodDelete, "http://tugantry.test/api/v1/tasks/"+taskID+"/queue/"+queued.ID, nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response = httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("cancel queued follow-up status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestWaitingFollowUpCanSteerTheActiveTurn(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	p := localDevPrincipal("employee")
	if err := s.workspace.UpsertDirectoryUser(context.Background(), directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	projects, err := s.workspace.List(context.Background(), p.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	taskID := projects[0].Tasks[0].ID
	const activeRunID = "44444444444444444444444444444444"
	if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), taskID, activeRunID, p.Subject, time.Hour); err != nil {
		t.Fatal(err)
	}
	queued, err := s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{
		TaskID: taskID, Owner: p.ResourceKey, ActorResource: p.ResourceKey, ActorSubject: p.Subject,
		ExecutionProfile: "owner_normal", Source: "manual", Message: "改为优先检查测试",
	})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+taskID+"/queue/"+queued.ID+"/steer", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(loginCookie(t, s))
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("steer status=%d body=%s", response.Code, response.Body.String())
	}
	if agent.steeredGuidanceID != queued.ID || agent.steeredText != queued.Message || agent.steeredTask.RunID != activeRunID {
		t.Fatalf("steered id=%q text=%q task=%+v", agent.steeredGuidanceID, agent.steeredText, agent.steeredTask)
	}
	if _, err = s.workspace.TaskTurnQueueItem(context.Background(), taskID, queued.ID); err != nil {
		t.Fatal(err)
	}
	items, err := s.workspace.ListTaskTurnQueue(context.Background(), taskID)
	if err != nil || len(items) != 0 {
		t.Fatalf("steered queue snapshot=%+v err=%v", items, err)
	}
}

func TestUncertainSteerCannotBeRetriedIntoANewerTurn(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	p := localDevPrincipal("employee")
	if err := s.workspace.UpsertDirectoryUser(context.Background(), directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	projects, err := s.workspace.List(context.Background(), p.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	taskID := projects[0].Tasks[0].ID
	queued, err := s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{
		TaskID: taskID, Owner: p.ResourceKey, ActorResource: p.ResourceKey, ActorSubject: p.Subject,
		ExecutionProfile: "owner_normal", Source: "manual", Message: "只属于旧 Turn 的引导",
	})
	if err != nil {
		t.Fatal(err)
	}
	const oldRunID = "55555555555555555555555555555555"
	if err = s.workspace.BeginTaskTurnSteer(context.Background(), taskID, queued.ID, p.Subject, oldRunID, true); err != nil {
		t.Fatal(err)
	}
	const newRunID = "66666666666666666666666666666666"
	if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), taskID, newRunID, p.Subject, time.Hour); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+taskID+"/queue/"+queued.ID+"/steer", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(loginCookie(t, s))
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "steer_turn_changed") {
		t.Fatalf("steer status=%d body=%s", response.Code, response.Body.String())
	}
	if agent.steeredGuidanceID != "" {
		t.Fatalf("new Turn received old guidance %q", agent.steeredGuidanceID)
	}
}

func TestWaitingFollowUpsCanBeReordered(t *testing.T) {
	s := devServer(&fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	p := localDevPrincipal("employee")
	if err := s.workspace.UpsertDirectoryUser(context.Background(), directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	projects, err := s.workspace.List(context.Background(), p.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	taskID := projects[0].Tasks[0].ID
	first, _ := s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{TaskID: taskID, Owner: p.ResourceKey, ActorResource: p.ResourceKey, ActorSubject: p.Subject, ExecutionProfile: "owner_normal", Source: "manual", Message: "first"})
	time.Sleep(time.Millisecond)
	second, _ := s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{TaskID: taskID, Owner: p.ResourceKey, ActorResource: p.ResourceKey, ActorSubject: p.Subject, ExecutionProfile: "owner_normal", Source: "manual", Message: "second"})
	body, _ := json.Marshal(map[string]any{"ids": []string{second.ID, first.ID}})
	request := httptest.NewRequest(http.MethodPut, "http://tugantry.test/api/v1/tasks/"+taskID+"/queue/order", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(loginCookie(t, s))
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("reorder status=%d body=%s", response.Code, response.Body.String())
	}
	items, err := s.workspace.ListTaskTurnQueue(context.Background(), taskID)
	if err != nil || len(items) != 2 || items[0].ID != second.ID || items[1].ID != first.ID {
		t.Fatalf("reordered=%+v err=%v", items, err)
	}
}

func TestTaskTurnQueueEventsStartsWithAuthorizedSnapshot(t *testing.T) {
	s := devServer(&fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	p := localDevPrincipal("employee")
	if err := s.workspace.UpsertDirectoryUser(context.Background(), directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	projects, err := s.workspace.List(context.Background(), p.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	taskID := projects[0].Tasks[0].ID
	queued, err := s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{
		TaskID: taskID, Owner: p.ResourceKey, ActorResource: p.ResourceKey, ActorSubject: p.Subject,
		ExecutionProfile: "owner_normal", Source: "manual", Message: "等待执行",
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s.Handler())
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/api/v1/tasks/"+taskID+"/queue/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.AddCookie(loginCookie(t, s))
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("queue event stream status=%d content-type=%q", response.StatusCode, response.Header.Get("Content-Type"))
	}
	reader := bufio.NewReader(response.Body)
	eventLine, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(eventLine) != "event: snapshot" {
		t.Fatalf("event line=%q error=%v", eventLine, err)
	}
	dataLine, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(dataLine, queued.ID) || !strings.Contains(dataLine, `"status":"waiting"`) {
		t.Fatalf("snapshot=%q error=%v", dataLine, err)
	}
	cancel()
}

func TestDirectTurnDoesNotLeapfrogWaitingFollowUp(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	p := localDevPrincipal("employee")
	if err := s.workspace.UpsertDirectoryUser(context.Background(), directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	projects, err := s.workspace.List(context.Background(), p.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	task := projects[0].Tasks[0]
	if _, err = s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{
		TaskID: task.ID, Owner: p.ResourceKey, ActorResource: p.ResourceKey, ActorSubject: p.Subject,
		ExecutionProfile: "owner_normal", Source: "manual", Message: "先执行我",
	}); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"taskId":"`+task.ID+`","message":"不能插队","runId":"33333333333333333333333333333333"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(loginCookie(t, s))
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "task_busy") {
		t.Fatalf("direct leapfrog status=%d body=%s", response.Code, response.Body.String())
	}
	if agent.promptTask.RunID != "" {
		t.Fatalf("direct Turn reached Runtime ahead of queue: %+v", agent.promptTask)
	}
}

func TestQueuedTurnUsesStableRunAndClosesActiveState(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	p := localDevPrincipal("employee")
	if err := s.workspace.UpsertDirectoryUser(context.Background(), directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	projects, err := s.workspace.List(context.Background(), p.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	task := projects[0].Tasks[0]
	queued, err := s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{
		TaskID: task.ID, Owner: p.ResourceKey, ActorResource: p.ResourceKey, ActorSubject: p.Subject,
		ExecutionProfile: "owner_normal", Source: "manual", Message: "按顺序执行",
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.workspace.ClaimTaskTurn(context.Background(), "test-worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	s.executeQueuedTaskTurn(context.Background(), claimed)
	if agent.promptTask.RunID != queued.ID || agent.promptTask.LegacyID != task.ID {
		t.Fatalf("prompt task=%+v queued=%+v", agent.promptTask, queued)
	}
	if _, err = s.workspace.ActiveTaskRun(context.Background(), task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("active run remained: %v", err)
	}
	items, err := s.workspace.ListTaskTurnQueue(context.Background(), task.ID)
	if err != nil || len(items) != 0 {
		t.Fatalf("waiting items=%+v err=%v", items, err)
	}
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+task.ID+"/queue", nil)
	request.AddCookie(loginCookie(t, s))
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("queue snapshot status=%d body=%s", response.Code, response.Body.String())
	}
	var snapshot struct {
		Items          []workspace.TaskTurnQueueItem `json:"items"`
		LatestFinished struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"latestFinished"`
	}
	if err = json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil || len(snapshot.Items) != 0 || snapshot.LatestFinished.ID != queued.ID || snapshot.LatestFinished.Status != "completed" {
		t.Fatalf("queue snapshot=%+v error=%v", snapshot, err)
	}
}

func TestQueuedTurnReturnsToFIFOWhenRuntimeCapacityIsBusy(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}, promptTaskErr: runtime.ErrRuntimeBusy}
	s := devServer(agent)
	p := localDevPrincipal("employee")
	if err := s.workspace.UpsertDirectoryUser(context.Background(), directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	projects, err := s.workspace.List(context.Background(), p.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	task := projects[0].Tasks[0]
	queued, err := s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{
		TaskID: task.ID, Owner: p.ResourceKey, ActorResource: p.ResourceKey, ActorSubject: p.Subject,
		ExecutionProfile: "owner_normal", Source: "manual", Message: "等待容量",
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.workspace.ClaimTaskTurn(context.Background(), "test-worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	s.executeQueuedTaskTurn(context.Background(), claimed)
	items, err := s.workspace.ListTaskTurnQueue(context.Background(), task.ID)
	if err != nil || len(items) != 1 || items[0].ID != queued.ID {
		t.Fatalf("waiting items=%+v err=%v", items, err)
	}
	if _, err = s.workspace.ActiveTaskRun(context.Background(), task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("active run remained: %v", err)
	}
}

func TestScheduledTurnWaitsBehindDirectActiveRun(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	p := localDevPrincipal("employee")
	if err := s.workspace.UpsertDirectoryUser(context.Background(), directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	projects, err := s.workspace.List(context.Background(), p.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	task := projects[0].Tasks[0]
	queued, err := s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{
		TaskID: task.ID, Owner: p.ResourceKey, ActorResource: p.ResourceKey, ActorSubject: p.Subject,
		ExecutionProfile: "owner_normal", Source: "scheduled", Message: "计划执行",
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.workspace.ClaimTaskTurn(context.Background(), "test-worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	const directRunID = "11111111111111111111111111111111"
	if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), task.ID, directRunID, p.Subject, time.Hour); err != nil {
		t.Fatal(err)
	}

	s.executeQueuedTaskTurn(context.Background(), claimed)

	if agent.promptTask.RunID != "" {
		t.Fatalf("scheduled turn reached Runtime while direct turn was active: %+v", agent.promptTask)
	}
	items, err := s.workspace.ListTaskTurnQueue(context.Background(), task.ID)
	if err != nil || len(items) != 1 || items[0].ID != queued.ID || items[0].Status != "waiting" {
		t.Fatalf("scheduled turn was not returned to FIFO: items=%+v err=%v", items, err)
	}
	active, err := s.workspace.ActiveTaskRun(context.Background(), task.ID)
	if err != nil || active.RunID != directRunID {
		t.Fatalf("direct active run changed: active=%+v err=%v", active, err)
	}
}

func TestBackendObserverClosesQueuedRunAfterOriginalDispatcherDisconnects(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	p := localDevPrincipal("employee")
	if err := s.workspace.UpsertDirectoryUser(context.Background(), directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	projects, err := s.workspace.List(context.Background(), p.ResourceKey)
	if err != nil || len(projects) == 0 || len(projects[0].Tasks) == 0 {
		t.Fatalf("seed workspace unavailable: projects=%+v err=%v", projects, err)
	}
	task := projects[0].Tasks[0]
	_, err = s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{
		TaskID: task.ID, Owner: p.ResourceKey, ActorResource: p.ResourceKey, ActorSubject: p.Subject,
		ExecutionProfile: "owner_normal", Source: "manual", Message: "发布后继续观察",
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := s.workspace.ClaimTaskTurn(context.Background(), "old-backend", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), task.ID, claimed.ID, p.Subject, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.MarkTaskTurnRunning(context.Background(), claimed); err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.RenewTaskTurnLease(context.Background(), claimed, -time.Minute); err != nil {
		t.Fatal(err)
	}
	recoverable, err := s.workspace.ClaimRecoverableTaskTurn(context.Background(), "new-backend", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	s.observeRecoverableTaskTurn(context.Background(), recoverable)
	if agent.resumedTask.RunID != claimed.ID || agent.resumedTask.AfterSequence != 0 {
		t.Fatalf("resumed task=%+v", agent.resumedTask)
	}
	if _, err = s.workspace.ActiveTaskRun(context.Background(), task.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("active run remained: %v", err)
	}
}
