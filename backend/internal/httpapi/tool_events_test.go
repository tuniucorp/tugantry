package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"tugantry/backend/internal/runtime"
)

func TestArtifactOrderIsOptionalAndValidatedAsAPair(t *testing.T) {
	project := strings.Repeat("a", 32)
	for _, tc := range []struct {
		id      any
		index   any
		ordered bool
	}{
		{"call|item", 0.0, true}, {"call", 1.0, true}, {"bad/id", 0.0, false},
		{nil, 0.0, false}, {"call", nil, false}, {"call", -1.0, false},
		{"call", 1.5, false}, {"call", 65536.0, false}, {"call", "0", false},
	} {
		data := map[string]any{"version": 1.0, "id": project + ":generated/a.csv", "kind": "file",
			"url": "/api/v1/files/files/" + project + "/generated/a.csv", "title": "明细",
			"toolCallId": tc.id, "artifactIndex": tc.index}
		event, ok := clientStreamEvent(runtime.Event{Type: "artifact", Data: data}, "")
		if !ok {
			t.Fatal("valid file lost")
		}
		encoded, err := json.Marshal(event.Data)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		id, hasID := fields["toolCallId"]
		index, hasIndex := fields["artifactIndex"]
		if hasID != tc.ordered || hasIndex != tc.ordered || tc.ordered && (id != tc.id || index != tc.index) {
			t.Errorf("ordering (%v, %v) encoded as %s", tc.id, tc.index, encoded)
		}
	}
}

func TestClientToolEventRedactsAndLimitsUntrustedContent(t *testing.T) {
	long := "Authorization: Bearer secret-value\nAPI_KEY=sk-12345678901234567890\ndevice_code=dreamina-device-secret\n" + strings.Repeat("x", maxToolOutputRunes+100)
	event, ok := clientStreamEvent(runtime.Event{Sequence: 7, Type: "tool_update", Data: map[string]any{
		"id": "call-1", "name": "bash", "summary": "curl --token secret-value", "output": long,
	}}, "")
	if !ok {
		t.Fatal("valid tool event rejected")
	}
	if event.Sequence != 7 {
		t.Fatalf("sequence=%d", event.Sequence)
	}
	data := event.Data.(clientToolEvent)
	if strings.Contains(data.Summary, "secret-value") || strings.Contains(data.Output, "secret-value") || strings.Contains(data.Output, "sk-123") || strings.Contains(data.Output, "dreamina-device-secret") {
		t.Fatalf("secret was not redacted: %+v", data)
	}
	if !data.Truncated {
		t.Fatal("long output must be marked truncated")
	}
}

func TestClientToolEventAcceptsNativeResponsesCompositeCallID(t *testing.T) {
	id := "call_00_ET_nIyFzM0HTWhB3q1xegQt5752|4b1ac766-9a5a-46ee-8d59-3ad8f12b5742"
	for _, event := range []runtime.Event{
		{Type: "tool_start", Data: map[string]any{"id": id, "name": "bash", "summary": "go test ./..."}},
		{Type: "tool_update", Data: map[string]any{"id": id, "name": "bash", "summary": "go test ./...", "output": "running"}},
		{Type: "tool_end", Data: map[string]any{"id": id, "name": "bash", "summary": "go test ./...", "output": "ok", "state": "completed"}},
	} {
		got, ok := clientStreamEvent(event, "")
		if !ok {
			t.Fatalf("native Responses tool event rejected: %+v", event)
		}
		if got.Data.(clientToolEvent).ID != id {
			t.Fatalf("tool call ID changed: %+v", got)
		}
	}
}

func TestFilePublicationFailureVisibleInLiveAndHistory(t *testing.T) {
	event := runtime.Event{Type: "tool_end", Data: map[string]any{
		"id": "publish-761ab2", "name": "project-files", "summary": "缺失.pdf",
		"output": "未找到要发布的文件", "state": "failed",
	}}
	live, liveOK := clientStreamEvent(event, "")
	history, historyOK := clientHistoryEvent(event, "", true)
	if !liveOK || !historyOK {
		t.Fatal("file publication failure must reach both stream and history")
	}
	for _, result := range []runtime.Event{live, history} {
		data := result.Data.(clientToolEvent)
		if data.Summary != "缺失.pdf" || data.Output != "未找到要发布的文件" || data.State != "failed" {
			t.Fatalf("file publication failure lost context: %+v", data)
		}
	}
}

func TestClientToolEventRejectsMalformedIdentityAndEndState(t *testing.T) {
	for _, event := range []runtime.Event{
		{Type: "tool_start", Data: map[string]any{"id": "../../bad", "name": "bash"}},
		{Type: "tool_start", Data: map[string]any{"id": "call-1||item-1", "name": "bash"}},
		{Type: "tool_start", Data: map[string]any{"id": "call-1|../item-1", "name": "bash"}},
		{Type: "tool_end", Data: map[string]any{"id": "call-1", "name": "bash", "state": "unknown"}},
		{Type: "tool_start", Data: map[string]string{"id": "call-1", "name": "bash"}},
	} {
		if _, ok := clientStreamEvent(event, ""); ok {
			t.Fatalf("malformed event accepted: %+v", event)
		}
	}
}

func TestClientStreamEventLeavesNonToolEventsUntouched(t *testing.T) {
	original := runtime.Event{Type: "text_delta", Data: "hello"}
	got, ok := clientStreamEvent(original, "")
	if !ok || got.Type != original.Type || got.Data != original.Data {
		t.Fatalf("event changed: %+v", got)
	}
}

func TestClientStreamEventValidatesTurnActor(t *testing.T) {
	event, ok := clientStreamEvent(runtime.Event{Type: "turn_actor", Data: map[string]string{"username": "alice"}}, "")
	if !ok || event.Type != "turn_actor" {
		t.Fatalf("valid turn actor rejected: %+v", event)
	}
	if _, ok = clientStreamEvent(runtime.Event{Type: "turn_actor", Data: map[string]string{"username": "<script>"}}, ""); ok {
		t.Fatal("malformed turn actor accepted")
	}
}

func TestClientStreamEventValidatesUserGuidance(t *testing.T) {
	event, ok := clientStreamEvent(runtime.Event{Sequence: 8, Type: "user_guidance", Data: map[string]any{
		"id": "guidance-1", "message": "保留 sk-example-not-a-real-token 并\x00继续", "actorUsername": "alice", "createdAt": "2026-08-08T08:00:00Z",
	}}, "")
	if !ok || event.Type != "user_guidance" {
		t.Fatalf("valid guidance rejected: %+v", event)
	}
	data, _ := event.Data.(map[string]string)
	if data["message"] != "保留 sk-example-not-a-real-token 并继续" || data["actorUsername"] != "alice" {
		t.Fatalf("guidance data=%+v", data)
	}
	for _, invalid := range []runtime.Event{
		{Type: "user_guidance", Data: map[string]any{"id": "../bad", "message": "继续"}},
		{Type: "user_guidance", Data: map[string]any{"id": "guidance-1", "message": ""}},
		{Type: "user_guidance", Data: map[string]any{"id": "guidance-1", "message": "继续", "actorUsername": "<script>"}},
		{Type: "user_guidance", Data: map[string]any{"id": "guidance-1", "message": "继续", "createdAt": "not-a-time"}},
	} {
		if _, accepted := clientStreamEvent(invalid, ""); accepted {
			t.Fatalf("invalid guidance accepted: %+v", invalid)
		}
	}
}

func TestClientStreamEventValidatesResumableTurnStart(t *testing.T) {
	event, ok := clientStreamEvent(runtime.Event{Sequence: 1, Type: "turn_started", Data: map[string]any{
		"message": "继续执行\n这个请求", "actorUsername": "alice",
	}}, "")
	if !ok || event.Sequence != 1 || event.Data.(map[string]string)["message"] != "继续执行\n这个请求" {
		t.Fatalf("valid turn start rejected: %+v", event)
	}
	if _, ok = clientStreamEvent(runtime.Event{Type: "turn_started", Data: map[string]any{"message": "request", "actorUsername": "<script>"}}, ""); ok {
		t.Fatal("malformed turn start actor accepted")
	}
}

func TestClientStreamEventValidatesArtifactAgainstCurrentTask(t *testing.T) {
	taskID := strings.Repeat("a", 32)
	artifactID := strings.Repeat("b", 32)
	event, ok := clientStreamEvent(runtime.Event{Sequence: 9, Type: "artifact", Data: map[string]any{
		"version": float64(1), "id": artifactID, "kind": "interactive-chart",
		"url": "/api/v1/tasks/" + taskID + "/charts/" + artifactID, "title": "月度\n趋势",
	}}, taskID)
	if !ok || event.Data.(clientArtifactEvent).Title != "月度\n趋势" {
		t.Fatalf("valid artifact rejected: %+v", event)
	}
	for _, data := range []map[string]any{
		{"version": float64(1), "id": artifactID, "kind": "interactive-chart", "url": "/api/v1/tasks/" + strings.Repeat("c", 32) + "/charts/" + artifactID, "title": "趋势"},
		{"version": float64(1), "id": artifactID, "kind": "html", "url": "/api/v1/tasks/" + taskID + "/charts/" + artifactID, "title": "趋势"},
		{"version": float64(1), "id": artifactID, "kind": "image", "url": "/api/v1/tasks/" + taskID + "/charts/" + artifactID, "title": "趋势"},
	} {
		if _, accepted := clientStreamEvent(runtime.Event{Type: "artifact", Data: data}, taskID); accepted {
			t.Fatalf("invalid artifact accepted: %+v", data)
		}
	}
}

func TestClientStreamEventAcceptsOnlyProtectedProjectFiles(t *testing.T) {
	taskID := strings.Repeat("a", 32)
	projectID := strings.Repeat("b", 32)
	path := "generated/local-computer/4200/abcdef123456/detail.csv"
	url := "/api/v1/files/files/" + projectID + "/" + path
	event, ok := clientStreamEvent(runtime.Event{Type: "artifact", Data: map[string]any{
		"version": float64(1), "id": projectID + ":" + path, "kind": "file", "url": url, "title": "直播.csv",
	}}, taskID)
	if !ok || event.Data.(clientArtifactEvent).URL != url {
		t.Fatalf("valid project file rejected: %+v", event)
	}
	imagePath := "generated/minimax/" + strings.Repeat("c", 32) + "/minimax-image-1.jpg"
	imageURL := "/api/v1/files/files/" + projectID + "/" + imagePath
	imageEvent, ok := clientStreamEvent(runtime.Event{Type: "artifact", Data: map[string]any{
		"version": float64(1), "id": projectID + ":" + imagePath, "kind": "image", "url": imageURL, "title": "MiniMax 图片",
	}}, taskID)
	if !ok || imageEvent.Data.(clientArtifactEvent).Kind != "image" || imageEvent.Data.(clientArtifactEvent).URL != imageURL {
		t.Fatalf("valid generated project image rejected: %+v", imageEvent)
	}
	for _, invalidURL := range []string{
		"/api/v1/files/" + projectID + "/downloads/detail.csv",
		"/api/v1/files/" + projectID + "/generated/../secret",
		"https://example.com/api/v1/files/" + projectID + "/" + path,
	} {
		if _, accepted := clientStreamEvent(runtime.Event{Type: "artifact", Data: map[string]any{
			"version": float64(1), "id": projectID + ":" + path, "kind": "file", "url": invalidURL, "title": "bad",
		}}, taskID); accepted {
			t.Fatalf("invalid project file accepted: %s", invalidURL)
		}
	}
}

func TestFileCardKeepsOnlyABoundOriginalName(t *testing.T) {
	project, task := strings.Repeat("a", 32), strings.Repeat("b", 32)
	relative := "generated/artifacts/" + task + "/artifact--n-a61f112a137bd74e-0123456789abcdef.docx"
	source := "/api/v1/files/files/" + project + "/" + relative
	original := "福建线路（修订版·交付版）.docx"
	for _, tc := range []struct {
		name any
		want string
	}{{original, original}, {nil, ""}, {123, ""}, {"其他.docx", ""}} {
		data := map[string]any{"version": 1.0, "id": project + ":" + relative, "kind": "file", "url": source,
			"title": "交付版", "downloadName": tc.name}
		event, accepted := clientStreamEvent(runtime.Event{Type: "artifact", Data: data}, task)
		if !accepted {
			t.Fatal("lost a valid card")
		}
		card := event.Data.(clientArtifactEvent)
		if card.URL != source || card.Title != "交付版" || card.DownloadName != tc.want {
			t.Fatalf("unexpected card for %v: %+v", tc.name, card)
		}
	}
}

func TestAutomationArtifactEventUsesBearerProtectedRoute(t *testing.T) {
	taskID := strings.Repeat("a", 32)
	artifactID := strings.Repeat("b", 32)
	event, ok := clientStreamEvent(runtime.Event{Type: "artifact", Data: map[string]any{
		"version": float64(1), "id": artifactID, "kind": "image",
		"url": "/api/v1/tasks/" + taskID + "/attachments/" + artifactID, "title": "result",
	}}, taskID)
	if !ok {
		t.Fatal("artifact was rejected")
	}
	event = automationArtifactEvent(event)
	artifact, ok := event.Data.(clientArtifactEvent)
	if !ok || artifact.URL != "/api/v1/automation/tasks/"+taskID+"/attachments/"+artifactID {
		t.Fatalf("unexpected automation artifact: %#v", event.Data)
	}
}

func TestFluxChatArtifactIsScopedToTaskAndKind(t *testing.T) {
	task, id := strings.Repeat("a", 32), strings.Repeat("b", 32)
	for _, tc := range []struct {
		kind, url string
		allowed   bool
	}{
		{"generated-media", fluxCardPath(task, id), true},
		{"generated-media", fluxCardPath(strings.Repeat("c", 32), id), false},
		{"image", fluxCardPath(task, id), false},
		{"generated-media", "https://example.invalid" + fluxCardPath(task, id), false},
		{"generated-media", fluxCardPath(task, id) + "/content", false},
	} {
		ev := runtime.Event{Type: "artifact", Data: map[string]any{"version": 1.0, "id": id, "kind": tc.kind, "title": "作品", "url": tc.url}}
		if _, ok := clientStreamEvent(ev, task); ok != tc.allowed {
			t.Errorf("%s %s allowed=%v", tc.kind, tc.url, ok)
		}
	}
}

func TestPiRequestSizeTerminalPassesLiveAndHistory(t *testing.T) {
	data := map[string]any{"code": "pi_rejected", "reason": "model_request_too_large", "source": "upstream", "requestBytes": 50649117, "limitBytes": 50331648, "retryable": false}
	event := runtime.Event{Type: "error", Data: data}
	live, okLive := clientStreamEvent(event, "")
	history, okHistory := clientHistoryEvent(event, "", true)
	want, _ := json.Marshal(data)
	for _, result := range []runtime.Event{live, history} {
		got, err := json.Marshal(result.Data)
		if !okLive || !okHistory || err != nil || result.Type != "error" || string(got) != string(want) {
			t.Fatalf("size rejection did not survive projection: %#v", result)
		}
	}
}

func TestProcessFoldedEventValidation(t *testing.T) {
	valid := runtime.Event{Sequence: 42, Type: "process_folded", Data: map[string]any{"reason": "process_window"}}
	got, ok := clientStreamEvent(valid, "")
	if !ok || got.Sequence != 42 || got.Type != "process_folded" {
		t.Fatalf("valid process_folded was rejected: ok=%v got=%#v", ok, got)
	}
	payload, ok := got.Data.(map[string]string)
	if !ok || payload["reason"] != "process_window" {
		t.Fatalf("unexpected process_folded payload: %#v", got.Data)
	}

	for _, invalid := range []runtime.Event{
		{Sequence: 0, Type: "process_folded", Data: map[string]any{"reason": "process_window"}},
		{Sequence: 42, Type: "process_folded", Data: map[string]any{"reason": "unknown"}},
		{Sequence: 42, Type: "process_folded", Data: map[string]any{"reason": "process_window", "extra": "leak"}},
		{Sequence: 42, Type: "process_folded", Data: "process_window"},
	} {
		if _, accepted := clientStreamEvent(invalid, ""); accepted {
			t.Fatalf("invalid process_folded accepted: %#v", invalid)
		}
	}
}
