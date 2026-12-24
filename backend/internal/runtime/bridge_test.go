package runtime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/plugins"
	"tugantry/backend/internal/workspace"
)

func TestBridgeTaskAttachmentSizeBoundary(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), 15*1024*1024)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-TuGantry-Principal") != "employee" {
			t.Error("attachment identity missing")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			var body struct{ Data string }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			decoded, err := base64.StdEncoding.DecodeString(body.Data)
			if err != nil || !bytes.Equal(decoded, payload) {
				t.Error("attachment upload was truncated")
			}
			_ = json.NewEncoder(w).Encode(Attachment{ID: strings.Repeat("a", 32), Size: int64(len(decoded))})
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		if strings.HasSuffix(r.URL.Path, strings.Repeat("b", 32)) {
			_, _ = w.Write(bytes.Repeat([]byte("a"), 50*1024*1024+1))
		} else {
			_, _ = w.Write(payload)
		}
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", 5*time.Second)
	task := TaskRef{ProjectKey: "aaaa", Key: "bbbb"}
	saved, err := bridge.CreateTaskAttachment(context.Background(), "employee", task, Attachment{Name: "report.txt", MIMEType: "text/plain"}, payload)
	if err != nil || saved.Size != int64(len(payload)) {
		t.Fatalf("upload size=%d err=%v", saved.Size, err)
	}
	content, err := bridge.TaskAttachment(context.Background(), "employee", task, saved.ID, true)
	if err != nil || !bytes.Equal(content.Data, payload) {
		t.Fatalf("download size=%d err=%v", len(content.Data), err)
	}
	if _, err := bridge.TaskAttachment(context.Background(), "employee", task, strings.Repeat("b", 32), true); err == nil {
		t.Fatal("accepted oversized attachment response")
	}
}

func TestBridgeConfiguresProjectFileBrowser(t *testing.T) {
	bridge := NewBridge("http://runtime:8787", "token", time.Second)
	if err := bridge.SetProjectFilesEndpoint("http://127.0.0.1:8081"); err != nil {
		t.Fatal(err)
	}
	if got := bridge.ProjectFilesEndpoint("employee"); got == nil || got.String() != "http://127.0.0.1:8081" {
		t.Fatalf("endpoint=%v", got)
	}
	if err := bridge.SetProjectFilesEndpoint("not-a-url"); err == nil {
		t.Fatal("expected invalid endpoint to be rejected")
	}
}

func TestBridgeDoesNotApplyOrdinaryRequestTimeoutToAgentTurn(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(40 * time.Millisecond)
		if strings.HasSuffix(r.URL.Path, "/v1/prompt") {
			_, _ = w.Write([]byte("{\"type\":\"done\",\"data\":{}}\n"))
			return
		}
		_, _ = w.Write([]byte(`{"projects":[]}`))
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", 10*time.Millisecond)
	if _, err := bridge.List(context.Background(), "employee"); err == nil {
		t.Fatal("expected ordinary Runtime request to use the short request timeout")
	}
	if err := bridge.Prompt(context.Background(), "employee", "wait", func(Event) error { return nil }); err != nil {
		t.Fatalf("Agent Turn unexpectedly used ordinary request timeout: %v", err)
	}
}

func TestBridgeAgentTurnStillHonorsCallerCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(200 * time.Millisecond):
		}
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := bridge.Prompt(ctx, "employee", "wait", func(Event) error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Agent Turn did not honor caller cancellation: %v", err)
	}
}

func TestBridgeAbortDistinguishesCancellingFinishedAndNotRunning(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		want   error
	}{
		{name: "cancelling", status: http.StatusAccepted},
		{name: "finished", status: http.StatusOK, want: ErrTaskRunFinished},
		{name: "not-running", status: http.StatusConflict, want: ErrTaskNotRunning},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get(observability.RunHeader); got != strings.Repeat("a", 32) {
					t.Errorf("run header=%q", got)
				}
				w.WriteHeader(test.status)
			}))
			defer server.Close()
			bridge := NewBridge(server.URL, "local-development-bridge-token", time.Second)
			err := bridge.AbortTask(context.Background(), "employee", TaskRef{
				ProjectKey: "abcd",
				Key:        "ef12",
				LegacyID:   strings.Repeat("b", 32),
				RunID:      strings.Repeat("a", 32),
			})
			if !errors.Is(err, test.want) {
				t.Fatalf("error=%v want=%v", err, test.want)
			}
		})
	}
}

func TestBridgeSteersTheExpectedActiveRun(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/projects/abcd/tasks/ef12/steer" {
			t.Fatalf("path=%q", r.URL.Path)
		}
		if got := r.Header.Get(observability.RunHeader); got != strings.Repeat("a", 32) {
			t.Fatalf("run header=%q", got)
		}
		var body struct {
			GuidanceID    string   `json:"guidanceId"`
			Message       string   `json:"message"`
			AttachmentIDs []string `json:"attachmentIds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.GuidanceID != strings.Repeat("b", 32) || body.Message != "new direction" || len(body.AttachmentIDs) != 1 || body.AttachmentIDs[0] != strings.Repeat("c", 32) {
			t.Fatalf("body=%+v", body)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "local-development-bridge-token", time.Second)
	err := bridge.SteerTask(context.Background(), "employee", TaskRef{
		ProjectKey: "abcd", Key: "ef12", LegacyID: strings.Repeat("d", 32), RunID: strings.Repeat("a", 32),
		Attachments: []Attachment{{ID: strings.Repeat("c", 32)}},
	}, strings.Repeat("b", 32), "new direction")
	if err != nil {
		t.Fatal(err)
	}
}

func TestBridgeDoesNotApplyOrdinaryRequestTimeoutWhileSteerWaitsForTool(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(40 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "local-development-bridge-token", 10*time.Millisecond)
	err := bridge.SteerTask(context.Background(), "employee", TaskRef{
		ProjectKey: "abcd", Key: "ef12", LegacyID: strings.Repeat("d", 32), RunID: strings.Repeat("a", 32),
	}, strings.Repeat("b", 32), "wait for the command")
	if err != nil {
		t.Fatalf("steer unexpectedly used ordinary request timeout: %v", err)
	}
}

func TestBridgeRoutesEmployeesToIndependentLocalRuntimes(t *testing.T) {
	var aliceRequests, bobRequests int
	alice := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		aliceRequests++
		_, _ = w.Write([]byte(`{"projects":[]}`))
	}))
	defer alice.Close()
	bob := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bobRequests++
		_, _ = w.Write([]byte(`{"projects":[]}`))
	}))
	defer bob.Close()

	bridge := NewBridge(alice.URL, "token", time.Second)
	routes, _ := json.Marshal(map[string]map[string]string{
		"alice-key": {"bridge": alice.URL, "files": "http://127.0.0.1:8181"},
		"bob-key":   {"bridge": bob.URL, "files": "http://127.0.0.1:9181"},
	})
	if err := bridge.ConfigurePrincipalRoutes(string(routes)); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.List(context.Background(), "alice-key"); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.List(context.Background(), "bob-key"); err != nil {
		t.Fatal(err)
	}
	if aliceRequests != 1 || bobRequests != 1 {
		t.Fatalf("alice requests=%d bob requests=%d", aliceRequests, bobRequests)
	}
	if got := bridge.ProjectFilesEndpoint("bob-key"); got == nil || got.String() != "http://127.0.0.1:9181" {
		t.Fatalf("bob files endpoint=%v", got)
	}
}

func TestBridgePrincipalRoutesFailClosedForUnknownPrincipal(t *testing.T) {
	bridge := NewBridge("http://default.invalid", "token", time.Second)
	routes, _ := json.Marshal(map[string]map[string]string{
		"alice-key": {
			"bridge": "http://alice-runtime.invalid",
			"files":  "http://alice-files.invalid",
		},
	})
	if err := bridge.ConfigurePrincipalRoutes(string(routes)); err != nil {
		t.Fatal(err)
	}

	if route := bridge.route("unknown-key"); route.BaseURL != "" || route.files != nil {
		t.Fatalf("unknown principal unexpectedly inherited a runtime route: %#v", route)
	}
}

func TestBridgeFallsBackToLegacyTaskRoute(t *testing.T) {
	legacy := "0123456789abcdef0123456789abcdef"
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		var body struct {
			ActorUsername string `json:"actorUsername"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ActorUsername != "bob" {
			t.Errorf("actor username body=%+v err=%v", body, err)
		}
		if r.Header.Get("X-TuGantry-Disabled-Skills") != "dws,qichacha" {
			t.Errorf("disabled skills header=%q", r.Header.Get("X-TuGantry-Disabled-Skills"))
		}
		if r.URL.Path == "/v1/projects/c024/tasks/a12f/turns" {
			if r.Header.Get("X-TuGantry-Legacy-Task-ID") != legacy {
				t.Error("missing migration header")
			}
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/v1/tasks/a12f/turns" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != "/v1/tasks/"+legacy+"/turns" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{\"type\":\"done\"}\n"))
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	err := bridge.PromptTask(context.Background(), "employee", TaskRef{ProjectKey: "c024", Key: "a12f", LegacyID: legacy, ActorUsername: "bob", DisabledSkills: []string{"dws", "qichacha"}}, "hello", func(Event) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/v1/projects/c024/tasks/a12f/turns", "/v1/tasks/a12f/turns", "/v1/tasks/" + legacy + "/turns"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths=%v", paths)
	}
}

func TestBridgeHistoryFallsBackToLegacyTaskRoute(t *testing.T) {
	legacy := "fedcba9876543210fedcba9876543210"
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("X-TuGantry-Domain-Username") != "bob" || r.Header.Get("X-TuGantry-Owner-Username") != "alice" {
			t.Fatalf("identity headers actor=%q owner=%q", r.Header.Get("X-TuGantry-Domain-Username"), r.Header.Get("X-TuGantry-Owner-Username"))
		}
		if r.URL.Path == "/v1/projects/0a19/tasks/b341/history" || r.URL.Path == "/v1/tasks/b341/history" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"turns":[]}`))
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	ctx := observability.WithCorrelation(context.Background(), observability.Correlation{Username: "bob"})
	if _, err := bridge.TaskHistory(ctx, "employee", TaskRef{ProjectKey: "0a19", Key: "b341", LegacyID: legacy, OwnerUsername: "alice"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"/v1/projects/0a19/tasks/b341/history", "/v1/tasks/b341/history", "/v1/tasks/" + legacy + "/history"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths=%v", paths)
	}
}

func TestBridgeHistoryMapsRuntimeEngineMismatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"runtime_engine_mismatch","engine":"codex"}`))
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	_, err := bridge.TaskHistory(context.Background(), "employee", TaskRef{ProjectKey: "0a19", Key: "b341", Engine: "codex"})
	if !errors.Is(err, ErrRuntimeEngineMismatch) {
		t.Fatalf("err=%v, want ErrRuntimeEngineMismatch", err)
	}
}

func TestBridgeHistoryPaginatesOldRuntimeResponsesDuringRollout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "6" {
			t.Fatalf("query=%s", r.URL.RawQuery)
		}
		turns := make([]HistoryTurn, 14)
		for index := range turns {
			turns[index].ID = fmt.Sprintf("turn-%02d", index+1)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(HistoryPage{Turns: turns})
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	page, err := bridge.TaskHistory(context.Background(), "employee", TaskRef{ProjectKey: "0a19", Key: "b341", HistoryPaginated: true})
	if err != nil || len(page.Turns) != HistoryPageSize || page.Turns[0].ID != "turn-09" || !page.HasMore {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestBridgeHistoryV2RejectsLegacyEmptyAndForwardsDetail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("format") != "cursor-v2" {
			t.Errorf("format = %q", q.Get("format"))
		}
		if q.Get("detail") == "1" {
			if q.Get("before") != "detail+cursor" {
				t.Errorf("detail cursor = %q", q.Get("before"))
			}
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"history_snapshot_expired"}`))
			return
		}
		_, _ = w.Write([]byte(`{"turns":[]}`))
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	task := TaskRef{ProjectKey: "0a19", Key: "b341", Engine: "pi", HistoryPaginated: true, HistoryFormat: 2}
	if _, err := bridge.TaskHistory(context.Background(), "employee", task); !errors.Is(err, ErrHistoryRuntimeUpdateRequired) {
		t.Fatalf("legacy runtime error = %v", err)
	}
	task.HistoryDetail, task.HistoryBefore = true, "detail+cursor"
	if _, err := bridge.TaskHistory(context.Background(), "employee", task); !errors.Is(err, ErrHistorySnapshotChanged) {
		t.Fatalf("expired detail error = %v", err)
	}
}

func TestBridgeRuntimeEngineControllerUsesActualRuntime(t *testing.T) {
	active := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"engine":"pi","active":%d,"queued":0}`, active)
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	engine, err := bridge.RuntimeEngine(context.Background(), "employee")
	if err != nil || engine != "pi" {
		t.Fatalf("engine=%q err=%v", engine, err)
	}
	if err = bridge.SwitchRuntimeEngine(context.Background(), "employee", "pi"); err != nil {
		t.Fatalf("switch to current engine: %v", err)
	}
	if err = bridge.SwitchRuntimeEngine(context.Background(), "employee", "codex"); !errors.Is(err, ErrRuntimeEngineMismatch) {
		t.Fatalf("switch mismatch err=%v", err)
	}
	active = 1
	if err = bridge.SwitchRuntimeEngine(context.Background(), "employee", "pi"); !errors.Is(err, ErrRuntimeBusy) {
		t.Fatalf("busy switch err=%v", err)
	}
}

func TestBridgeAppendsMemberMessageToOwnerTask(t *testing.T) {
	legacy := "fedcba9876543210fedcba9876543210"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/projects/0a19/tasks/b341/member-messages" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-TuGantry-Principal") != "employee" || r.Header.Get("X-TuGantry-Legacy-Task-ID") != legacy {
			t.Error("missing bridge authorization or task identity")
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["actorUsername"] != "bob" || body["message"] != "@alice 请确认" {
			t.Fatalf("body=%v err=%v", body, err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"chat-1","kind":"chat","message":"@alice 请确认","actorUsername":"bob","createdAt":"2026-07-19T08:00:00Z"}`))
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	saved, err := bridge.AppendTaskMemberMessage(context.Background(), "employee", TaskRef{ProjectKey: "0a19", Key: "b341", LegacyID: legacy}, "bob", "@alice 请确认")
	if err != nil || saved.Kind != "chat" || saved.ActorUsername != "bob" {
		t.Fatalf("saved=%+v err=%v", saved, err)
	}
}

func TestBridgeArchivesAndRestoresProjectTask(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-TuGantry-Principal") != "employee" {
			t.Error("missing bridge authorization")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	ref := TaskRef{ProjectKey: "0a19", Key: "b341", LegacyID: "fedcba9876543210fedcba9876543210"}
	if err := bridge.ArchiveTask(context.Background(), "employee", ref); err != nil {
		t.Fatal(err)
	}
	if err := bridge.RestoreTask(context.Background(), "employee", ref); err != nil {
		t.Fatal(err)
	}
	want := []string{"/v1/projects/0a19/tasks/b341/archive", "/v1/projects/0a19/tasks/b341/restore"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths=%v", paths)
	}
}

func TestBridgeMigratesAndReadsEmployeeNavigation(t *testing.T) {
	var migrated workspace.NavigationSnapshot
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-TuGantry-Principal") != "employee-a" {
			t.Fatalf("missing employee runtime authorization")
		}
		switch r.URL.Path {
		case "/v1/navigation/migrate":
			if err := json.NewDecoder(r.Body).Decode(&migrated); err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(`{"schemaVersion":3,"integrity":"ok","projects":1,"tasks":0,"archivedTasks":0}`))
		case "/v1/navigation":
			_, _ = w.Write([]byte(`{"projects":[{"id":"11111111111111111111111111111111","key":"abcd","name":"项目","hasBBT2Repository":true,"tasks":[{"id":"22222222222222222222222222222222","key":"1234","projectId":"11111111111111111111111111111111","projectKey":"abcd","name":"任务","createdAt":"now"}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	snapshot := workspace.NavigationSnapshot{Version: 3, Projects: []workspace.NavigationProject{{ID: "1", Key: "abcd", Name: "seed"}}}
	if err := bridge.MigrateNavigation(context.Background(), "employee-a", snapshot); err != nil {
		t.Fatal(err)
	}
	projects, err := bridge.List(context.Background(), "employee-a")
	if err != nil {
		t.Fatal(err)
	}
	if migrated.Version != 3 || len(projects) != 1 || projects[0].Key != "abcd" || !projects[0].HasBBT2Repository || projects[0].Tasks[0].Key != "1234" || projects[0].Tasks[0].ModelID != workspace.DefaultModelID {
		t.Fatalf("migrated=%+v projects=%+v", migrated, projects)
	}
}

func TestBridgeCreatesCodexTask(t *testing.T) {
	var body map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/navigation/projects/"+strings.Repeat("1", 32)+"/tasks" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(`{"id":"22222222222222222222222222222222","key":"1234","projectId":"11111111111111111111111111111111","projectKey":"abcd","name":"代码任务","engine":"codex","modelId":"deepseek-flash","createdAt":"now"}`))
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	task, err := bridge.CreateTaskWithRuntime(context.Background(), "employee", strings.Repeat("1", 32), "代码任务", "codex", "deepseek-flash")
	if err != nil || task.Engine != "codex" || task.ModelID != "deepseek-flash" || body["engine"] != "codex" || body["modelId"] != "deepseek-flash" {
		t.Fatalf("task=%+v body=%v err=%v", task, body, err)
	}
}

func TestBridgeRejectsModelSwitchWhileTaskIsBusy(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/v1/navigation/tasks/"+strings.Repeat("2", 32)+"/model" {
			t.Fatalf("method=%s path=%s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"task_busy"}`))
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	if _, err := bridge.SetTaskModel(context.Background(), "employee", strings.Repeat("2", 32), "deepseek-flash"); !errors.Is(err, ErrRuntimeBusy) {
		t.Fatalf("err=%v", err)
	}
}

func TestBridgeUpdatesTaskReasoningEffort(t *testing.T) {
	var body map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/v1/navigation/tasks/"+strings.Repeat("2", 32)+"/reasoning" {
			t.Fatalf("method=%s path=%s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(`{"id":"22222222222222222222222222222222","key":"1234","projectId":"11111111111111111111111111111111","projectKey":"abcd","name":"任务","engine":"pi","modelId":"deepseek-flash","reasoningEffort":"medium","createdAt":"now"}`))
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	task, err := bridge.SetTaskReasoning(context.Background(), "employee", strings.Repeat("2", 32), "medium")
	if err != nil || task.ReasoningEffort != "medium" || body["reasoningEffort"] != "medium" {
		t.Fatalf("task=%+v body=%v err=%v", task, body, err)
	}
}

func TestBridgeCreatesProjectWithSelectedEngine(t *testing.T) {
	var body map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/navigation/projects" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(`{"id":"11111111111111111111111111111111","key":"abcd","name":"代码项目","tasks":[{"id":"22222222222222222222222222222222","key":"1234","projectId":"11111111111111111111111111111111","projectKey":"abcd","name":"任务 1","engine":"codex","createdAt":"now"}]}`))
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	project, err := bridge.CreateProjectWithEngine(context.Background(), "employee", "代码项目", "codex")
	if err != nil || len(project.Tasks) != 1 || project.Tasks[0].Engine != "codex" || body["engine"] != "codex" {
		t.Fatalf("project=%+v body=%v err=%v", project, body, err)
	}
}

func TestBridgeMarksLatestTurnReplacement(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	err := bridge.ReplaceLatestTask(context.Background(), "employee", TaskRef{ProjectKey: "0a19", Key: "b341"}, "edited", func(Event) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if body["replaceLatest"] != true || body["message"] != "edited" {
		t.Fatalf("body=%v", body)
	}
}

func TestBridgeResumesIndependentTurnFromStableSequence(t *testing.T) {
	runID := strings.Repeat("a", 32)
	traceID := strings.Repeat("1", 32)
	taskID := "task-id"
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		if r.Header.Get("X-Trace-ID") != traceID || r.Header.Get("X-TuGantry-Task-ID") != taskID || r.Header.Get("X-TuGantry-Run-ID") != runID || r.Header.Get("X-TuGantry-Domain-Username") != "employee.one" {
			t.Fatalf("missing correlation headers: trace=%q task=%q run=%q username=%q", r.Header.Get("X-Trace-ID"), r.Header.Get("X-TuGantry-Task-ID"), r.Header.Get("X-TuGantry-Run-ID"), r.Header.Get("X-TuGantry-Domain-Username"))
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects/0a19/tasks/b341/turns":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["traceId"] != traceID || body["runId"] != runID || body["message"] != "resume me" {
				t.Fatalf("body=%v", body)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"runId":"` + runID + `","state":"running"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/0a19/tasks/b341/turns/"+runID+"/events":
			if r.URL.Query().Get("after") != "2" {
				t.Fatalf("after=%q", r.URL.Query().Get("after"))
			}
			time.Sleep(40 * time.Millisecond)
			w.Header().Set("Content-Type", "application/x-ndjson")
			_, _ = w.Write([]byte("{\"seq\":3,\"type\":\"text_delta\",\"data\":\"tail\"}\n{\"seq\":4,\"type\":\"done\",\"data\":{\"reason\":\"complete\"},\"terminal\":true}\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", 10*time.Millisecond)
	var events []Event
	ctx := observability.WithCorrelation(context.Background(), observability.Correlation{Username: "employee.one"})
	err := bridge.PromptTask(ctx, "employee", TaskRef{
		ProjectKey: "0a19", Key: "b341", LegacyID: taskID, TraceID: traceID, RunID: runID, AfterSequence: 2,
	}, "resume me", func(event Event) error {
		events = append(events, event)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Type != "stream_capability" || events[1].Sequence != 3 || events[1].Data != "tail" || events[2].Sequence != 4 || events[2].Type != "done" {
		t.Fatalf("events=%+v", events)
	}
	if len(paths) != 2 {
		t.Fatalf("paths=%v", paths)
	}
}

func TestBridgeSubscribesToExistingTurnWithoutSubmittingAgain(t *testing.T) {
	runID := strings.Repeat("b", 32)
	traceID := strings.Repeat("2", 32)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet || r.URL.Path != "/v1/projects/0a19/tasks/b341/turns/"+runID+"/events" || r.URL.Query().Get("after") != "6" {
			t.Fatalf("request=%s %s", r.Method, r.URL.RequestURI())
		}
		if r.Header.Get("X-Trace-ID") != traceID || r.Header.Get("X-TuGantry-Task-ID") != "task-id" || r.Header.Get("X-TuGantry-Run-ID") != runID {
			t.Fatalf("missing resume correlation headers")
		}
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte("{\"seq\":7,\"type\":\"text_delta\",\"data\":\"tail\"}\n{\"seq\":8,\"type\":\"done\",\"data\":{\"reason\":\"complete\"},\"terminal\":true}\n"))
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", 10*time.Millisecond)
	var events []Event
	err := bridge.ResumeTask(context.Background(), "employee", TaskRef{
		ProjectKey: "0a19", Key: "b341", LegacyID: "task-id", TraceID: traceID, RunID: runID, AfterSequence: 6,
	}, func(event Event) error {
		events = append(events, event)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 || len(events) != 3 || events[0].Type != "stream_capability" || events[1].Sequence != 7 || events[2].Type != "done" {
		t.Fatalf("requests=%d events=%+v", requests, events)
	}
}

func TestBridgeReadsAuthenticatedSkillCatalog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/skills" || r.URL.Query().Get("modelId") != "deepseek-flash" || r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-TuGantry-Principal") != "employee" {
			t.Fatalf("unexpected skill request path=%s auth=%s principal=%s", r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-TuGantry-Principal"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"skills":[{"id":"qichacha","name":"企查查","version":"1.0.0","versionSource":"skill","description":"企业信息查询","availability":"所有已支持模型","enabled":true}]}`))
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	skills, err := bridge.Skills(context.Background(), "employee", "deepseek-flash")
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 1 || skills[0].ID != "qichacha" || skills[0].Version != "1.0.0" || skills[0].VersionSource != "skill" || !skills[0].Enabled {
		t.Fatalf("skills=%+v", skills)
	}
}

func TestBridgeReadsAuthenticatedWorkspaceUsage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/workspace/usage" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-TuGantry-Principal") != "employee" {
			t.Fatalf("unexpected usage request path=%s method=%s principal=%s", r.URL.Path, r.Method, r.Header.Get("X-TuGantry-Principal"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"usedBytes":805306368,"developmentCacheBytes":536870912,"totalBytes":10737418240}`))
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	usage, err := bridge.WorkspaceUsage(context.Background(), "employee")
	if err != nil {
		t.Fatal(err)
	}
	if usage.UsedBytes != 805306368 || usage.DevelopmentCacheBytes != 536870912 || usage.TotalBytes != 10737418240 {
		t.Fatalf("usage=%+v", usage)
	}
}

func TestBridgeClearsAuthenticatedDevelopmentCache(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/workspace/development-cache/clear" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer token" || r.Header.Get("X-TuGantry-Principal") != "employee" {
			t.Fatalf("unexpected clear request path=%s method=%s principal=%s", r.URL.Path, r.Method, r.Header.Get("X-TuGantry-Principal"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"usedBytes":268435456,"developmentCacheBytes":0,"totalBytes":10737418240}`))
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	usage, err := bridge.ClearDevelopmentCache(context.Background(), "employee")
	if err != nil {
		t.Fatal(err)
	}
	if usage.UsedBytes != 268435456 || usage.DevelopmentCacheBytes != 0 {
		t.Fatalf("usage=%+v", usage)
	}
}

func TestBridgeMapsBusyDevelopmentCacheCleanup(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusConflict) }))
	defer server.Close()

	_, err := NewBridge(server.URL, "token", time.Second).ClearDevelopmentCache(context.Background(), "employee")
	if !errors.Is(err, ErrRuntimeBusy) {
		t.Fatalf("clear error=%v", err)
	}
}

func TestBridgeStartsAuthenticatedXiaohongshuQrAuthorization(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/start" || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer 01234567890123456789012345678901" {
			t.Fatalf("unexpected xiaohongshu request path=%s method=%s", r.URL.Path, r.Method)
		}
		var input map[string]string
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input["principal"] != "employee" {
			t.Fatalf("unexpected worker input: %+v err=%v", input, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"pending","qrImage":"data:image/png;base64,YWJjZA==","bundle":"must-not-return"}`))
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "token", time.Second)
	if err := bridge.SetXiaohongshuWorkerEndpoint(server.URL, "01234567890123456789012345678901"); err != nil {
		t.Fatal(err)
	}
	status, err := bridge.StartXiaohongshuAuthorization(context.Background(), "employee")
	if err != nil || status.State != "pending" || status.QRImage == "" {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

func TestBridgeResolvesDingTalkStaffEmailThroughOwnerRuntime(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/dingtalk/staff-email" || r.Method != http.MethodPost ||
			r.Header.Get("Authorization") != "Bearer token" ||
			r.Header.Get("X-TuGantry-Principal") != "owner-resource-key" {
			t.Fatalf("unexpected request path=%s method=%s principal=%s", r.URL.Path, r.Method, r.Header.Get("X-TuGantry-Principal"))
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["staffId"] != "012932135720154911" {
			t.Fatalf("body=%+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"email":"employee@example.com"}`))
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	email, err := bridge.DingTalkStaffEmail(context.Background(), "owner-resource-key", "012932135720154911")
	if err != nil || email != "employee@example.com" {
		t.Fatalf("email=%q err=%v", email, err)
	}
}

func TestBridgeSnapshotsDingTalkAuthorizationThroughInternalOwnerRoute(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/dingtalk/auth/snapshot" || r.Method != http.MethodPost ||
			r.Header.Get("Authorization") != "Bearer token" ||
			r.Header.Get("X-TuGantry-Principal") != "owner-resource-key" {
			t.Fatalf("unexpected snapshot request path=%s method=%s principal=%s", r.URL.Path, r.Method, r.Header.Get("X-TuGantry-Principal"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"authorized","bundle":"YWJjZA=="}`))
	}))
	defer server.Close()

	status, err := NewBridge(server.URL, "token", time.Second).SnapshotDingTalkAuthorization(context.Background(), "owner-resource-key")
	if err != nil || status.State != "authorized" || status.Bundle != "YWJjZA==" {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

func TestBridgeRejectsMalformedDingTalkAuthorizationSnapshots(t *testing.T) {
	for _, response := range []string{
		`{"state":"authorized"}`,
		`{"state":"not_authorized","bundle":"YWJjZA=="}`,
		`{"state":"pending"}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(response))
		}))
		_, err := NewBridge(server.URL, "token", time.Second).SnapshotDingTalkAuthorization(context.Background(), "owner-resource-key")
		server.Close()
		if err == nil {
			t.Fatalf("response %s was accepted", response)
		}
	}
}

func TestNotificationMetadataReadDoesNotLoadPersonalModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || (r.URL.Path != "/v1/navigation/tasks/task-1" && r.URL.Path != "/v1/navigation/projects/project-1") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-token" || r.Header.Get("X-TuGantry-Principal") != "alice" {
			t.Error("missing owner authentication")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"task-1","name":"显示名称"}`))
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "test-token", time.Second)
	_, err := bridge.ResolveNotificationTask(context.Background(), "alice", "task-1")
	if err != nil {
		t.Fatal(err)
	}
	name, err := bridge.ResolveNotificationProjectName(context.Background(), "alice", "project-1")
	if err != nil || name != "显示名称" {
		t.Fatalf("project name=%q err=%v", name, err)
	}
}

func TestNotificationProjectReadFailureDoesNotReturnName(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{http.StatusNotFound, `{"name":"unavailable"}`},
		{http.StatusForbidden, `{"name":"unauthorized"}`},
		{http.StatusOK, `{"name":"partial",`},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		name, err := NewBridge(server.URL, "test-token", time.Second).ResolveNotificationProjectName(context.Background(), "alice", "project-1")
		server.Close()
		if name != "" || err == nil {
			t.Fatalf("status=%d name=%q err=%v", tc.status, name, err)
		}
	}
}

func TestBridgeSkillsDistinguishesInvalidModelFromUnsupportedOpenAIModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("modelId") {
		case "bogus-model", "gpt-6.2-astra":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_model_id"}`))
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()

	bridge := NewBridge(server.URL, "token", time.Second)
	if _, err := bridge.Skills(context.Background(), "employee", "bogus-model"); !errors.Is(err, ErrInvalidModelID) || errors.Is(err, ErrPersonalModelUnsupported) {
		t.Fatalf("bogus model err=%v, want ErrInvalidModelID", err)
	}
	if _, err := bridge.Skills(context.Background(), "employee", "gpt-6.2-astra"); !errors.Is(err, ErrPersonalModelUnsupported) {
		t.Fatalf("openai unsupported err=%v, want ErrPersonalModelUnsupported", err)
	}
	if _, err := bridge.Skills(context.Background(), "employee", "unavailable-model"); err == nil || errors.Is(err, ErrInvalidModelID) || errors.Is(err, ErrPersonalModelUnsupported) {
		t.Fatalf("503 err=%v, want transport status error", err)
	}
}

func TestBridgePluginSyncAndTokens(t *testing.T) {
	var syncedBody struct {
		Plugins          []plugins.RuntimePluginSpec `json:"plugins"`
		PluginBackendURL string                      `json:"pluginBackendUrl"`
		Principal        string                      `json:"principal"`
		Tokens           map[string]string           `json:"tokens"`
	}
	var syncCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/plugins" && r.Method == http.MethodPost {
			syncCalls++
			if err := json.NewDecoder(r.Body).Decode(&syncedBody); err != nil {
				t.Fatalf("decode /v1/plugins: %v", err)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "count": len(syncedBody.Plugins)})
			return
		}
		if r.URL.Path == "/v1/skills" && r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{"skills": []Skill{{ID: "erp-sync", Name: "ERP Sync"}}})
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	reg, err := plugins.LoadJSON([]byte(`[{
		"id": "erp-sync",
		"cli": "erp",
		"name": "ERP Sync",
		"description": "Query ERP",
		"workerUrl": "http://erp-worker:8899/v1/execute",
		"workerTokenEnv": "ERP_TOK",
		"skillMarkdown": "---\nname: erp-sync\ndescription: Query ERP\n---\n\nRun erp."
	}]`), nil, func(k string) string {
		if k == "ERP_TOK" {
			return strings.Repeat("w", 32)
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	bridgeSecret := "bridge-secret-0123456789abcdefgh"
	bridge := NewBridge(server.URL, bridgeSecret, time.Second)
	bridge.SetPlugins(reg, "http://backend:8080")

	skills, err := bridge.Skills(context.Background(), "dev-alice", "deepseek-flash")
	if err != nil || len(skills) != 1 || skills[0].ID != "erp-sync" {
		t.Fatalf("Skills failed: skills=%+v err=%v", skills, err)
	}
	if syncCalls != 1 || len(syncedBody.Plugins) != 1 || syncedBody.Plugins[0].ID != "erp-sync" || syncedBody.PluginBackendURL != "http://backend:8080/internal/v1/plugins" {
		t.Fatalf("unexpected /v1/plugins sync payload: calls=%d body=%+v", syncCalls, syncedBody)
	}
	if !plugins.VerifyRuntimeToken(bridgeSecret, "dev-alice", "erp-sync", syncedBody.Tokens["erp-sync"]) {
		t.Fatalf("expected valid principal-scoped plugin token in sync body")
	}

	// Second call for the same principal reuses cached sync state.
	if _, err := bridge.Skills(context.Background(), "dev-alice", "deepseek-flash"); err != nil {
		t.Fatal(err)
	}
	if syncCalls != 1 {
		t.Fatalf("expected cached plugin sync for same principal, got %d calls", syncCalls)
	}
}

func TestBridgeAllowMultiPrincipalAuthenticatesNonPrimaryUsers(t *testing.T) {
	token := strings.Repeat("b", 32)
	bridge := NewBridge("http://127.0.0.1:8787", token, time.Second)
	bridge.SetRuntimePrincipal("primary-user-1234")

	// Default stays fail-closed for non-primary principals.
	if bridge.AuthenticateWeComRuntime(context.Background(), "second-user-5678", token) {
		t.Fatal("expected single-principal bridge to reject non-primary principal")
	}

	bridge.SetAllowMultiPrincipal(true)
	if !bridge.AuthenticateWeComRuntime(context.Background(), "second-user-5678", token) {
		t.Fatal("expected multi-principal bridge to authenticate valid non-primary principal")
	}
	if bridge.AuthenticateWeComRuntime(context.Background(), "", token) {
		t.Fatal("expected multi-principal bridge to reject empty principal")
	}
	if bridge.AuthenticateWeComRuntime(context.Background(), "bad principal!", token) {
		t.Fatal("expected multi-principal bridge to reject malformed principal")
	}
	if bridge.AuthenticateWeComRuntime(context.Background(), "second-user-5678", strings.Repeat("x", 32)) {
		t.Fatal("expected multi-principal bridge to reject wrong token")
	}
}
