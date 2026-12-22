package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

type diagnosticLogBuffer struct {
	sync.Mutex
	bytes.Buffer
}

func TestSCMPreparationDiagnosticCode(t *testing.T) {
	if got := diagnosticTurnCode("scm_pr_preparation_incomplete"); got != "scm_pr_preparation_incomplete" {
		t.Fatalf("preparation failure lost its fixed classification: %s", got)
	}
	if got := diagnosticTurnCode("journal_persist_failed"); got != "journal_persist_failed" {
		t.Fatalf("journal persist failure lost its fixed classification: %s", got)
	}
	if got := diagnosticTurnCode("scm_pr_preparation_incomplete: private detail"); got != "other" {
		t.Fatalf("untrusted detail escaped the allowlist: %s", got)
	}
}

func (b *diagnosticLogBuffer) Write(p []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.Buffer.Write(p)
}
func (b *diagnosticLogBuffer) records(t *testing.T) []map[string]any {
	t.Helper()
	b.Lock()
	defer b.Unlock()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.Buffer.String()), "\n") {
		if line == "" {
			continue
		}
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		records = append(records, r)
	}
	return records
}
func captureTurnLogs(t *testing.T) *diagnosticLogBuffer {
	t.Helper()
	buffer := &diagnosticLogBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(observability.ContextHandler{Handler: slog.NewJSONHandler(buffer, nil)}))
	t.Cleanup(func() { slog.SetDefault(old) })
	return buffer
}

type diagnosticAgent struct {
	*fakeAgent
	interrupted bool
}

func (a *diagnosticAgent) PromptTask(ctx context.Context, owner string, task runtime.TaskRef, _ string, emit func(runtime.Event) error) error {
	a.promptTask = task
	if a.interrupted {
		return runtime.ErrRuntimeStreamInterrupted
	}
	return emit(runtime.Event{Type: "error", Data: map[string]string{"code": "pi_rejected"}})
}
func (a *diagnosticAgent) ResumeTask(ctx context.Context, owner string, task runtime.TaskRef, emit func(runtime.Event) error) error {
	return a.PromptTask(ctx, owner, task, "", emit)
}

func TestTurnDiagnosticsObserveDirectQueuedAndResumedFailures(t *testing.T) {
	for _, source := range []string{"direct", "resume", "queue", "queue_resume", "interrupted"} {
		t.Run(source, func(t *testing.T) {
			logs := captureTurnLogs(t)
			agent := &diagnosticAgent{fakeAgent: &fakeAgent{settings: runtime.ModelSettings{Configured: true}}, interrupted: source == "interrupted"}
			s := devServer(agent)
			defer s.workspace.Close()
			p := localDevPrincipal("employee")
			if err := s.workspace.UpsertDirectoryUser(context.Background(), directoryUser(p)); err != nil {
				t.Fatal(err)
			}
			cookie := loginCookie(t, s)
			projects, err := s.workspace.List(context.Background(), p.ResourceKey)
			if err != nil {
				t.Fatal(err)
			}
			task := projects[0].Tasks[0]
			runID := strings.Repeat("d", 32)
			switch source {
			case "queue", "queue_resume":
				item, err := s.workspace.EnqueueTaskTurn(context.Background(), workspace.TaskTurnQueueItem{TaskID: task.ID, Owner: p.ResourceKey, ActorResource: p.ResourceKey, ActorSubject: p.Subject, ExecutionProfile: "owner_normal", Source: "manual", Message: "private-diagnostic-test"})
				if err != nil {
					t.Fatal(err)
				}
				runID = item.ID
				claimed, err := s.workspace.ClaimTaskTurn(context.Background(), "diagnostic-worker", time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				if source == "queue" {
					s.executeQueuedTaskTurn(context.Background(), claimed)
				} else {
					if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), task.ID, runID, p.Subject, time.Hour); err != nil {
						t.Fatal(err)
					}
					if err = s.workspace.MarkTaskTurnRunning(context.Background(), claimed); err != nil {
						t.Fatal(err)
					}
					s.observeRecoverableTaskTurn(context.Background(), claimed)
				}
				saved, err := s.workspace.TaskTurnQueueItem(context.Background(), task.ID, runID)
				if err != nil || saved.Status != "failed" || saved.ErrorCode != "pi_rejected" {
					t.Fatalf("queue result=%+v error=%v", saved, err)
				}
			default:
				request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/chat/stream", strings.NewReader(`{"taskId":"`+task.ID+`","runId":"`+runID+`","message":"private-diagnostic-test"}`))
				if source == "resume" {
					if _, err = s.workspace.RegisterActiveTaskRun(context.Background(), task.ID, runID, p.Subject, time.Hour); err != nil {
						t.Fatal(err)
					}
					request = httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/tasks/"+task.ID+"/active-run/events?runId="+runID+"&after=0", nil)
				}
				request.Header.Set("Origin", "http://tugantry.test")
				request.Header.Set("Content-Type", "application/json")
				request.AddCookie(cookie)
				response := httptest.NewRecorder()
				s.Handler().ServeHTTP(response, request)
				if response.Code != 200 {
					t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
				}
				if source == "interrupted" {
					if strings.Contains(response.Body.String(), "event: error") || strings.Contains(response.Body.String(), "event: done") {
						t.Fatal("transport interruption changed into a terminal")
					}
					active, err := s.workspace.ActiveTaskRun(context.Background(), task.ID)
					if err != nil || active.RunID != runID {
						t.Fatalf("active=%+v error=%v", active, err)
					}
				} else if !strings.Contains(response.Body.String(), `"code":"pi_rejected"`) {
					t.Fatalf("wire terminal changed: %s", response.Body.String())
				}
			}
			count := 0
			for _, record := range logs.records(t) {
				if record["observation"] == nil || record["run_id"] != runID {
					continue
				}
				count++
				if record["observation"] != source || record["task_id"] != task.ID || record["terminal_type"] != "error" || record["terminal_code"] != "pi_rejected" {
					t.Fatalf("unexpected diagnostic: %+v", record)
				}
				if source == "direct" || source == "queue" {
					if record["trace_id"] == nil || record["trace_id"] == "" {
						t.Fatalf("missing execution trace: %+v", record)
					}
				}
			}
			expected := 1
			if source == "interrupted" {
				expected = 0
			}
			if count != expected {
				t.Fatalf("terminal observations=%d want=%d", count, expected)
			}
		})
	}
}

func TestTurnDiagnosticsExplicitAbortKeepsAcknowledgementSemantics(t *testing.T) {
	logs := captureTurnLogs(t)
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	defer s.workspace.Close()
	p := localDevPrincipal("employee")
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), p.ResourceKey)
	if err != nil {
		t.Fatal(err)
	}
	task := projects[0].Tasks[0]
	runID := strings.Repeat("e", 32)
	if _, err := s.workspace.RegisterActiveTaskRun(context.Background(), task.ID, runID, p.Subject, time.Hour); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+task.ID+"/abort", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != 202 {
		t.Fatalf("status=%d", response.Code)
	}
	if active, err := s.workspace.ActiveTaskRun(context.Background(), task.ID); err != nil || active.RunID != runID {
		t.Fatal("cancellation prematurely cleared active run")
	}
	for _, record := range logs.records(t) {
		if record["msg"] == "agent turn cancellation request" && record["run_id"] == runID {
			if record["cancellation_source"] != "explicit_abort_request" || record["result"] != "requested" {
				t.Fatalf("wrong origin: %+v", record)
			}
			return
		}
	}
	t.Fatal("missing cancellation diagnostic")
}

type brokenDiagnosticHandler struct{ slog.Handler }

func (brokenDiagnosticHandler) Handle(context.Context, slog.Record) error {
	panic("private-logger-error")
}

func TestTurnDiagnosticsAreBoundedAndLoggingPanicsAreIsolated(t *testing.T) {
	logs := captureTurnLogs(t)
	ctx := observability.WithCorrelation(context.Background(), observability.Correlation{RunID: strings.Repeat("f", 32)})
	var observation turnTerminalObservation
	observation.observe(runtime.Event{Type: "error", Data: map[string]any{"code": "private-arbitrary-code"}})
	observation.log(ctx, "test observation", "direct")
	if records := logs.records(t); len(records) != 1 || records[0]["terminal_code"] != "other" {
		t.Fatalf("records=%+v", records)
	}
	old := slog.Default()
	slog.SetDefault(slog.New(brokenDiagnosticHandler{Handler: old.Handler()}))
	defer slog.SetDefault(old)
	observation.log(ctx, "test observation", "resume")
	logTurnAbortResult(ctx, runtime.TaskRef{}, "shared_run_guard", errors.New("private-upstream-error"))
}
