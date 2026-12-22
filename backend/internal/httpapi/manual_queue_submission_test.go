package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

const manualTestKey = "0123456789abcdef0123456789abcdef"
const manualTestRun = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func queueRequest(ctx context.Context, s *Server, cookie *http.Cookie, method, task, suffix, payload string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, method, "http://tugantry.test/api/v1/tasks/"+task+"/queue"+suffix, strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://tugantry.test")
	req.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, req)
	return response
}

func checkQueueResponse(t *testing.T, response *httptest.ResponseRecorder, code int, value string) map[string]string {
	t.Helper()
	var body map[string]string
	if response.Code != code || json.Unmarshal(response.Body.Bytes(), &body) != nil || (body["status"] != value && body["error"] != value) {
		t.Fatalf("expected %d %q, got %d %s", code, value, response.Code, response.Body.String())
	}
	if code < 300 && (len(body) != 2 || !attachmentIDPattern.MatchString(body["id"]) || response.Header().Get("Cache-Control") != "no-store") {
		t.Fatalf("invalid receipt: %s", response.Body.String())
	}
	return body
}

func createBusyQueueTask(t *testing.T, s *Server, username string) (workspace.Project, workspace.Task) {
	t.Helper()
	p, ctx := localDevPrincipal(username), t.Context()
	if err := s.workspace.UpsertDirectoryUser(ctx, directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	project, err := s.workspace.CreateProject(ctx, p.ResourceKey, "Queue test")
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.workspace.CreateTask(ctx, p.ResourceKey, project.ID, "Busy task")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.RegisterActiveTaskRun(ctx, task.ID, manualTestRun, p.Subject, time.Hour); err != nil {
		t.Fatal(err)
	}
	return project, task
}

func TestManualQueueSubmissionReplayAndScope(t *testing.T) {
	ctx := t.Context()
	const first = "11111111111111111111111111111111"
	const second = "22222222222222222222222222222222"
	agent := &fakeAgent{attachments: map[string]runtime.AttachmentContent{}}
	for _, id := range []string{first, second} {
		agent.attachments[id] = runtime.AttachmentContent{Attachment: runtime.Attachment{ID: id, MIMEType: "text/plain", Size: 4}}
	}
	s := devServer(agent)
	t.Cleanup(func() { s.workspace.Close() })
	project, task := createBusyQueueTask(t, s, "alice")
	alice, bob := loginCookieAs(t, s, "alice"), loginCookieAs(t, s, "bob")
	path := "/submissions/" + manualTestKey
	req := func(cookie *http.Cookie, method, suffix, content string) *httptest.ResponseRecorder {
		return queueRequest(ctx, s, cookie, method, task.ID, suffix, content)
	}
	for _, key := range []string{"ABCDEF0123456789ABCDEF0123456789", "123"} {
		checkQueueResponse(t, req(alice, "PUT", "/submissions/"+key, `{"message":"test"}`), 400, "invalid_submission_id")
	}
	checkQueueResponse(t, req(alice, "GET", path, ""), 404, "queue_submission_not_found")
	payload := fmt.Sprintf(`{"message":"  original  ","attachmentIds":["%s","%s"]}`, first, second)
	replay := strings.Replace(payload, "  original  ", "original", 1)
	id := checkQueueResponse(t, req(alice, "PUT", path, payload), 202, "waiting")["id"]
	if checkQueueResponse(t, req(alice, "GET", path, ""), 200, "waiting")["id"] != id {
		t.Fatal("receipt ID changed")
	}
	checkQueueResponse(t, req(alice, "PUT", path, strings.Replace(payload, "original", "changed", 1)), 409, "idempotency_key_conflict")
	checkQueueResponse(t, req(alice, "PUT", path, fmt.Sprintf(`{"message":"original","attachmentIds":["%s","%s"]}`, second, first)), 409, "idempotency_key_conflict")

	owner, member := directoryUser(localDevPrincipal("alice")), directoryUser(localDevPrincipal("bob"))
	membership, err := s.workspace.ShareTask(ctx, owner, project, task, member)
	if err != nil {
		t.Fatal(err)
	}
	checkQueueResponse(t, req(bob, "GET", path, ""), 404, "queue_submission_not_found")
	memberID := checkQueueResponse(t, req(bob, "PUT", path, payload), 202, "waiting")["id"]
	if memberID == id {
		t.Fatal("actors shared an intent")
	}
	if _, err = s.workspace.RemoveTaskMember(ctx, owner.Subject, task.ID, membership.ID); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "PUT"} {
		checkQueueResponse(t, req(bob, method, path, payload), 404, "task_not_found")
	}

	_, other := createBusyQueueTask(t, s, "alice")
	otherID := checkQueueResponse(t, queueRequest(ctx, s, alice, "PUT", other.ID, path, payload), 202, "waiting")["id"]
	if otherID == id {
		t.Fatal("two tasks shared an intent")
	}
	checkState := func(key, content, state string) {
		t.Helper()
		for _, method := range []string{"GET", "PUT"} {
			checkQueueResponse(t, queueRequest(ctx, s, alice, method, other.ID, "/submissions/"+key, content), 200, state)
		}
	}
	if err = s.workspace.BeginTaskTurnSteer(ctx, other.ID, otherID, owner.Subject, manualTestRun, true); err != nil {
		t.Fatal(err)
	}
	checkState(manualTestKey, payload, "steering")
	if err = s.workspace.FinishTaskTurnSteer(ctx, other.ID, otherID); err != nil {
		t.Fatal(err)
	}
	checkState(manualTestKey, payload, "steered")
	key, content := strings.Repeat("e", 32), `{"message":"another intent"}`
	dispatchID := checkQueueResponse(t, queueRequest(ctx, s, alice, "PUT", other.ID, "/submissions/"+key, content), 202, "waiting")["id"]
	if err = s.workspace.EndActiveTaskRun(ctx, other.ID, manualTestRun); err != nil {
		t.Fatal(err)
	}
	claimed, err := s.workspace.ClaimTaskTurn(ctx, "worker", time.Minute)
	if err != nil || claimed.ID != dispatchID {
		t.Fatalf("claimed=%s err=%v", claimed.ID, err)
	}
	checkState(key, content, "dispatching")
	if err = s.workspace.MarkTaskTurnRunning(ctx, claimed); err != nil {
		t.Fatal(err)
	}
	checkState(key, content, "running")
	if err = s.workspace.FinishTaskTurn(ctx, claimed.ID, "failed", "runtime_error"); err != nil {
		t.Fatal(err)
	}
	checkState(key, content, "failed")

	for i := 0; i < 8; i++ {
		newID := checkQueueResponse(t, req(alice, "PUT", fmt.Sprintf("/submissions/%032x", i+1), payload), 202, "waiting")["id"]
		if newID == id {
			t.Fatal("intentional equal text was deduplicated")
		}
	}
	checkQueueResponse(t, req(alice, "PUT", "/submissions/"+strings.Repeat("a", 32), payload), 409, "task_queue_full")
	agent.attachments = nil
	if checkQueueResponse(t, req(alice, "PUT", path, replay), 200, "waiting")["id"] != id {
		t.Fatal("replay changed ID on full queue")
	}

	items, err := s.workspace.ListTaskTurnQueue(ctx, task.ID)
	if err != nil || len(items) != 10 {
		t.Fatalf("items=%d err=%v", len(items), err)
	}
	for _, item := range items {
		if err = s.workspace.CancelTaskTurnQueueItem(ctx, task.ID, item.ID, owner.Subject, true); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.workspace.EndActiveTaskRun(ctx, task.ID, manualTestRun); err != nil {
		t.Fatal(err)
	}
	checkQueueResponse(t, req(alice, "PUT", path, replay), 200, "canceled")
	checkQueueResponse(t, req(alice, "GET", path, ""), 200, "canceled")
	checkQueueResponse(t, req(alice, "PUT", "/submissions/"+strings.Repeat("a", 32), payload), 409, "task_not_busy")
}

func TestManualQueueSubmissionLegacyAndAutomation(t *testing.T) {
	s := devServer(&fakeAgent{})
	t.Cleanup(func() { s.workspace.Close() })
	_, task := createBusyQueueTask(t, s, "employee")
	cookie := loginCookie(t, s)
	const payload = `{"message":"same text"}`
	legacy := func() string {
		r := queueRequest(t.Context(), s, cookie, "POST", task.ID, "", payload)
		var item workspace.TaskTurnQueueItem
		if r.Code != 202 || json.Unmarshal(r.Body.Bytes(), &item) != nil || item.Source != "manual" || item.Message != "same text" || item.TaskID != task.ID {
			t.Fatalf("legacy POST contract changed: %d %s", r.Code, r.Body.String())
		}
		return item.ID
	}
	if legacy() == legacy() {
		t.Fatal("independent legacy requests were collapsed")
	}
	token := issueAutomationToken(t, s, cookie)
	automate := func(key, body string) *httptest.ResponseRecorder {
		r := automationRequest("POST", "http://tugantry.test/api/v1/automation/tasks/"+task.ID+"/queue", token, body)
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		response := httptest.NewRecorder()
		s.Handler().ServeHTTP(response, r)
		return response
	}
	checkQueueResponse(t, automate("", payload), 400, "invalid_idempotency_key")
	first, replay := automate("automation-key-1", payload), automate("automation-key-1", payload)
	if first.Code != 202 || replay.Code != 202 || first.Body.String() != replay.Body.String() || replay.Header().Get("X-TuGantry-Idempotent-Replay") != "true" {
		t.Fatalf("automation replay changed: %d %d", first.Code, replay.Code)
	}
	checkQueueResponse(t, automate("automation-key-1", `{"message":"changed"}`), 409, "idempotency_key_conflict")
	items, err := s.workspace.ListTaskTurnQueue(t.Context(), task.ID)
	if err != nil || len(items) != 3 {
		t.Fatalf("items=%d err=%v", len(items), err)
	}
}

type manualQueueCountingAgent struct {
	*fakeAgent
	calls atomic.Int32
}

func (a *manualQueueCountingAgent) PromptTask(_ context.Context, _ string, _ runtime.TaskRef, _ string, emit func(runtime.Event) error) error {
	a.calls.Add(1)
	return emit(runtime.Event{Type: "done", Data: map[string]string{"reason": "complete"}})
}

func TestManualQueueSubmissionPostgres(t *testing.T) {
	dsn := os.Getenv("TUGANTRY_QUEUE_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("requires a dedicated PostgreSQL database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	agent := &manualQueueCountingAgent{fakeAgent: &fakeAgent{}}
	var servers []*Server
	var cookies []*http.Cookie
	for range 2 {
		store, err := workspace.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		s := New(config.Config{Environment: "test", PublicURL: "http://tugantry.test", FrontendURL: "http://tugantry.test", AuthMode: "dev", DevPrincipal: "employee", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Minute}, nil, agent, store)
		servers = append(servers, s)
		cookies = append(cookies, loginCookie(t, s))
	}
	_, task := createBusyQueueTask(t, servers[0], "employee")
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if _, err = conn.Exec(ctx, "LISTEN tugantry_task_turn_queue"); err != nil {
		t.Fatal(err)
	}
	const total = 48
	path, payload := "/submissions/"+manualTestKey, `{"message":"same intent"}`
	responses := make(chan *httptest.ResponseRecorder, total)
	start := make(chan struct{})
	for i := range total {
		go func() {
			<-start
			responses <- queueRequest(ctx, servers[i%2], cookies[i%2], "PUT", task.ID, path, payload)
		}()
	}
	close(start)
	results := make([]*httptest.ResponseRecorder, total)
	for i := range results {
		results[i] = <-responses
	}
	created, id := 0, ""
	for _, r := range results {
		if r.Code == 202 {
			created++
		} else if r.Code != 200 {
			t.Fatalf("concurrent PUT: %d %s", r.Code, r.Body.String())
		}
		nextID := checkQueueResponse(t, r, r.Code, "waiting")["id"]
		if id != "" && nextID != id {
			t.Fatal("concurrent requests got different receipts")
		}
		id = nextID
	}
	if created != 1 {
		t.Fatalf("created %d rows for one intent", created)
	}
	items, err := servers[1].workspace.ListTaskTurnQueue(ctx, task.ID)
	if err != nil || len(items) != 1 || items[0].ID != id {
		t.Fatalf("queue rows=%d err=%v", len(items), err)
	}
	// A sentinel committed after every response puts an exact bound on notifications.
	if _, err = conn.Exec(ctx, "SELECT pg_notify('tugantry_task_turn_queue','test_barrier')"); err != nil {
		t.Fatal(err)
	}
	notifications := 0
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n.Payload == "test_barrier" {
			break
		}
		if n.Payload == task.ID {
			notifications++
		}
	}
	if notifications != 1 {
		t.Fatalf("got %d queue notifications", notifications)
	}
	if err = servers[0].workspace.EndActiveTaskRun(ctx, task.ID, manualTestRun); err != nil {
		t.Fatal(err)
	}
	outcomes := make(chan error, 2)
	for i, s := range servers {
		go func() {
			item, err := s.workspace.ClaimTaskTurn(ctx, fmt.Sprintf("worker-%d", i), time.Minute)
			if err == nil {
				if item.ID != id {
					outcomes <- fmt.Errorf("claimed unexpected row %q", item.ID)
					return
				}
				s.executeQueuedTaskTurn(ctx, item)
			}
			outcomes <- err
		}()
	}
	claims := 0
	for range 2 {
		if err := <-outcomes; err == nil {
			claims++
		} else if !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
	}
	if claims != 1 || agent.calls.Load() != 1 {
		t.Fatalf("claims=%d agent calls=%d", claims, agent.calls.Load())
	}
	checkQueueResponse(t, queueRequest(ctx, servers[1], cookies[1], "PUT", task.ID, path, payload), 200, "completed")
	if _, err = servers[0].workspace.ClaimTaskTurn(ctx, "after-replay", time.Minute); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("replay left work: %v", err)
	}
}
