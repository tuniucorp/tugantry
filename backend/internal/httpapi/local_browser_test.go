package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	localbrowseradapter "tugantry/backend/internal/integrations/localbrowser"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/workspace"
)

func testConnectorDerive(s *Server, label, value string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return connectorDeriveWithKey(s.resolveConnectorConfig(ctx).TokenKey, label, value)
}

func TestLocalBrowserRebindsRuntimeTaskToOwnedConnector(t *testing.T) {
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(observability.ContextHandler{Handler: slog.NewJSONHandler(&logs, nil)}))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })
	agent := &fakeAgent{}
	s := devServer(agent)
	principal := localDevPrincipal("alice")
	_ = loginCookieAs(t, s, "alice")
	_ = loginCookieAs(t, s, "bob")
	project, err := s.workspace.CreateProject(context.Background(), principal.ResourceKey, "本机浏览器")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.ConnectorEnabled = true
	s.cfg.ConnectorTokenKey = "connector-token-key-012345678901234567890"

	leaseID := "lease_local_browser_test"
	expectedToken := testConnectorDerive(s, "adapter-token:browser.chrome", leaseID)
	expectedScope := ""
	scopedAdapter := false
	var pngData bytes.Buffer
	imageData := image.NewRGBA(image.Rect(0, 0, 2, 2))
	imageData.Set(0, 0, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	if err = png.Encode(&pngData, imageData); err != nil {
		t.Fatal(err)
	}
	adapterCalls := 0
	forcedFailure := ""
	forcedInvalid := false
	adapter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		adapterCalls++
		if got := r.Header.Get(localbrowseradapter.TaskScopeHeader); got != expectedScope {
			t.Errorf("adapter did not receive the resolved task scope")
		}
		if scopedAdapter {
			w.Header().Set(localbrowseradapter.RoutingModeHeader, localbrowseradapter.TaskRoutingMode)
		}
		if forcedFailure != "" {
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": forcedFailure})
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+expectedToken || r.URL.Path != "/v1/browser" {
			t.Fatalf("path=%s authorization=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		requestBody, _ := io.ReadAll(r.Body)
		var browserRequest map[string]any
		_ = json.Unmarshal(requestBody, &browserRequest)
		if bytes.Contains(requestBody, []byte(expectedScope)) {
			t.Error("task routing data present in operation payload")
		}
		w.Header().Set("Content-Type", "application/json")
		if forcedInvalid {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"success": true}})
			return
		}
		if browserRequest["operation"] == "click_option" {
			if browserRequest["selector"] != "@e2" || browserRequest["rowSelector"] != ".row" || browserRequest["text"] != "完整名称" {
				t.Fatal("adapter received incorrect panel, row or label")
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"success":true,"data":{"clicked":true}}}`))
			return
		}
		if browserRequest["operation"] == "set_option_state" {
			if browserRequest["selector"] != ".combo-p" || browserRequest["rowSelector"] != ".tree-node" ||
				browserRequest["text"] != "收团款" || browserRequest["desiredState"] != "checked" ||
				browserRequest["targetSelector"] != ".tree-checkbox" || browserRequest["frameRef"] != "@e12" {
				t.Fatalf("adapter received incorrect set_option_state payload: %+v", browserRequest)
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"success":true,"data":{"clicked":true,"changed":true,"before":"unchecked","after":"checked","stateVerified":true,"panelClosedAfterClick":false,"checkedCount":1,"checkedLabels":["收团款"],"checkedTruncated":false}}}`))
			return
		}
		if browserRequest["operation"] == "screenshot" {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"mimeType":"image/png","filename":"local-browser-screenshot.png","data":"` + base64.StdEncoding.EncodeToString(pngData.Bytes()) + `"}}`))
			return
		}
		if browserRequest["operation"] == "download" {
			data := []byte("order_id,amount\n123,45\n")
			digest := sha256.Sum256(data)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"success": true, "transferId": "tr_0123456789abcdef0123456789abcdef", "filename": browserRequest["filename"], "size": len(data), "sha256": fmt.Sprintf("%x", digest)}})
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"success":true,"data":{"url":"https://oa.example.internal/"}}}`))
	}))
	defer adapter.Close()
	port, _ := strconv.Atoi(strings.TrimPrefix(adapter.URL, "http://127.0.0.1:"))
	s.localBrowser, err = localbrowseradapter.New("127.0.0.1", adapter.Client())
	if err != nil {
		t.Fatal(err)
	}

	deviceHash, userHash := strings.Repeat("a", 64), strings.Repeat("b", 64)
	authz, err := s.workspace.CreateConnectorDeviceAuthorization(context.Background(), deviceHash, userHash, "Alice Mac", "darwin", time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.workspace.ApproveConnectorDeviceAuthorization(context.Background(), userHash, principal.ResourceKey, principal.DisplayName); err != nil {
		t.Fatal(err)
	}
	connector, err := s.workspace.ConsumeConnectorDeviceAuthorization(context.Background(), deviceHash, strings.Repeat("c", 64))
	if err != nil || connector.ID != authz.ConnectorID {
		t.Fatalf("connector=%+v err=%v", connector, err)
	}
	if _, err = s.workspace.EnsureConnectorEndpoint(context.Background(), connector.ID, "browser.chrome", workspace.ConnectorProxyName(connector.ID, "browser.chrome"), port, port); err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.CreateConnectorLease(context.Background(), connector, leaseID, strings.Repeat("d", 64), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err = s.workspace.MarkConnectorHeartbeat(context.Background(), connector.ID); err != nil {
		t.Fatal(err)
	}

	expectedScope = testConnectorDerive(s, "browser-task-v1", principal.ResourceKey+"\x00"+connector.ID+"\x00"+project.Tasks[0].ID)
	runID := strings.Repeat("d", 32)
	body := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","runId":"` + runID + `","action":"local_browser","browserOperation":"get_url"}`
	request := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	request.Header.Set(localbrowseradapter.TaskScopeHeader, strings.Repeat("A", 43))
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "oa.example.internal") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}

	if lastLocalBrowserLog(t, &logs)["browser_routing_mode"] != "legacy" {
		t.Fatal("missing legacy browser mode")
	}

	// A lease rotation retains the same task route. A second owned task gets
	// a different route on that same device.
	scopedAdapter = true
	leaseID = "lease_local_browser_renewed"
	if err = s.workspace.CreateConnectorLease(context.Background(), connector, leaseID, strings.Repeat("e", 64), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	expectedToken = testConnectorDerive(s, "adapter-token:browser.chrome", leaseID)
	renewedRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(body))
	renewedRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	renewedResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(renewedResponse, renewedRequest)
	if renewedResponse.Code != http.StatusOK || lastLocalBrowserLog(t, &logs)["browser_routing_mode"] != localbrowseradapter.TaskRoutingMode {
		t.Fatalf("scoped adapter status=%d", renewedResponse.Code)
	}

	optionBody := strings.Replace(body, `"browserOperation":"get_url"`, `"browserOperation":"click_option","browserSelector":"@e2","browserRowSelector":".row","browserText":"完整名称"`, 1)
	optionRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(optionBody))
	optionRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	optionResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(optionResponse, optionRequest)
	if optionResponse.Code != http.StatusOK || !strings.Contains(optionResponse.Body.String(), `"clicked":true`) {
		t.Fatalf("option status=%d body=%s", optionResponse.Code, optionResponse.Body.String())
	}

	stateBody := strings.Replace(body, `"browserOperation":"get_url"`, `"browserOperation":"set_option_state","browserSelector":".combo-p","browserRowSelector":".tree-node","browserText":"收团款","browserDesiredState":"checked","browserTargetSelector":".tree-checkbox","browserCheckedSelector":".tree-checkbox1","browserUncheckedSelector":".tree-checkbox0","browserFrameRef":"@e12"`, 1)
	stateRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(stateBody))
	stateRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	stateResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(stateResponse, stateRequest)
	if stateResponse.Code != http.StatusOK || !strings.Contains(stateResponse.Body.String(), `"stateVerified":true`) {
		t.Fatalf("set_option_state status=%d body=%s", stateResponse.Code, stateResponse.Body.String())
	}

	otherProject, err := s.workspace.CreateProject(context.Background(), principal.ResourceKey, "另一个本机任务")
	if err != nil {
		t.Fatal(err)
	}
	originalScope := expectedScope
	expectedScope = testConnectorDerive(s, "browser-task-v1", principal.ResourceKey+"\x00"+connector.ID+"\x00"+otherProject.Tasks[0].ID)
	if expectedScope == originalScope {
		t.Fatal("different tasks received the same browser scope")
	}
	otherRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(strings.Replace(body, project.Tasks[0].ID, otherProject.Tasks[0].ID, 1)))
	otherRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	otherResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(otherResponse, otherRequest)
	if otherResponse.Code != http.StatusOK {
		t.Fatalf("second task status=%d", otherResponse.Code)
	}
	expectedScope = originalScope

	screenshotBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","action":"local_browser","browserOperation":"screenshot","browserFull":true}`
	screenshotRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(screenshotBody))
	screenshotRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	screenshotResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(screenshotResponse, screenshotRequest)
	if screenshotResponse.Code != http.StatusOK || !strings.Contains(screenshotResponse.Body.String(), `"artifacts"`) || !strings.Contains(screenshotResponse.Body.String(), `/attachments/11111111111111111111111111111111`) || len(agent.attachments) != 1 {
		t.Fatalf("status=%d body=%s attachments=%d", screenshotResponse.Code, screenshotResponse.Body.String(), len(agent.attachments))
	}

	downloadBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","action":"local_browser","browserOperation":"download","browserSelector":"@e5","browserFilename":"orders.csv"}`
	downloadRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(downloadBody))
	downloadRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	downloadResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(downloadResponse, downloadRequest)
	if downloadResponse.Code != http.StatusOK || !strings.Contains(downloadResponse.Body.String(), `"filename":"orders.csv"`) || !strings.Contains(downloadResponse.Body.String(), `"sha256"`) || !strings.Contains(downloadResponse.Body.String(), `"transferId"`) || strings.Contains(downloadResponse.Body.String(), `"data"`) || strings.Contains(downloadResponse.Body.String(), "browser-files") {
		t.Fatalf("status=%d body=%s", downloadResponse.Code, downloadResponse.Body.String())
	}

	failures := []struct {
		upstream, code string
		status         int
	}{
		{"browser_element_not_found", "local_browser_element_not_found", http.StatusUnprocessableEntity},
		{"browser_element_not_visible", "local_browser_element_not_visible", http.StatusUnprocessableEntity},
		{"browser_element_covered", "local_browser_element_covered", http.StatusUnprocessableEntity},
		{"browser_output_too_large", "local_browser_output_too_large", http.StatusBadGateway},
		{"timeout", "local_browser_timeout", http.StatusGatewayTimeout},
		{"browser_operation_unsupported", "local_browser_operation_unsupported", http.StatusUnprocessableEntity},
		{"browser_busy", "local_browser_busy", http.StatusTooManyRequests},
		{"browser_task_scope_required", "local_browser_task_scope_required", http.StatusConflict},
		{"browser_task_page_unavailable", "local_browser_task_page_unavailable", http.StatusConflict},
		{"browser_recovery_required", "local_browser_recovery_required", http.StatusServiceUnavailable},
		{"browser_selector_invalid", "local_browser_selector_invalid", http.StatusUnprocessableEntity},
		{"browser_frame_changed", "local_browser_frame_changed", http.StatusConflict},
		{"browser_option_state_unverifiable", "local_browser_option_state_unverifiable", http.StatusUnprocessableEntity},
		{"browser_option_state_not_updated", "local_browser_option_state_not_updated", http.StatusUnprocessableEntity},
		{"private-selector-secret", "local_browser_command_failed", http.StatusBadGateway},
	}
	for _, tc := range failures {
		forcedFailure = tc.upstream
		failedRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(body))
		failedRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
		failedRequest.Header.Set(observability.TraceHeader, runID)
		failedResponse := httptest.NewRecorder()
		s.Handler().ServeHTTP(failedResponse, failedRequest)
		var result map[string]string
		_ = json.Unmarshal(failedResponse.Body.Bytes(), &result)
		if failedResponse.Code != tc.status || result["error"] != tc.code || strings.Contains(failedResponse.Body.String(), "secret") {
			t.Fatalf("status=%d body=%s", failedResponse.Code, failedResponse.Body.String())
		}
		last := lastLocalBrowserLog(t, &logs)
		if last["error_code"] != tc.code || last["error_stage"] != "connector_response" || last["run_id"] != runID || last["trace_id"] != runID || last["task_id"] != project.Tasks[0].ID || last["duration_ms"] == nil {
			t.Fatalf("failure metadata=%v", last)
		}
	}
	forcedFailure = ""
	forcedInvalid = true
	for _, tc := range []struct{ body, code string }{{screenshotBody, "local_browser_screenshot_invalid"}, {downloadBody, "local_browser_download_invalid"}} {
		badRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(tc.body))
		badRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
		badResponse := httptest.NewRecorder()
		s.Handler().ServeHTTP(badResponse, badRequest)
		if badResponse.Code != http.StatusBadGateway || !strings.Contains(badResponse.Body.String(), tc.code) {
			t.Fatalf("invalid result: %d %s", badResponse.Code, badResponse.Body.String())
		}
		last := lastLocalBrowserLog(t, &logs)
		if last["msg"] != "integration operation failed" || last["error_code"] != tc.code || last["error_stage"] != "result" {
			t.Fatalf("invalid result was logged as success: %v", last)
		}
	}
	forcedInvalid = false
	if strings.Contains(logs.String(), "private-selector-secret") || strings.Contains(logs.String(), expectedToken) || strings.Contains(logs.String(), expectedScope) {
		t.Fatal("browser logs leaked upstream data or credential")
	}

	owner := directoryUser(principal)
	bob := directoryUser(localDevPrincipal("bob"))
	if _, err = s.workspace.ShareTask(context.Background(), owner, project, project.Tasks[0], bob); err != nil {
		t.Fatal(err)
	}
	sharedBrowserRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(body))
	sharedBrowserRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	sharedBrowserResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(sharedBrowserResponse, sharedBrowserRequest)
	if sharedBrowserResponse.Code != http.StatusForbidden || !strings.Contains(sharedBrowserResponse.Body.String(), `"local_computer_shared_task_forbidden"`) {
		t.Fatalf("shared browser status=%d body=%s", sharedBrowserResponse.Code, sharedBrowserResponse.Body.String())
	}
	filesBody := `{"principal":"` + principal.ResourceKey + `","taskId":"` + project.Tasks[0].ID + `","action":"local_computer_files","fileOperation":"list"}`
	sharedFilesRequest := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(filesBody))
	sharedFilesRequest.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	sharedFilesResponse := httptest.NewRecorder()
	s.Handler().ServeHTTP(sharedFilesResponse, sharedFilesRequest)
	if sharedFilesResponse.Code != http.StatusForbidden || !strings.Contains(sharedFilesResponse.Body.String(), `"local_computer_shared_task_forbidden"`) {
		t.Fatalf("shared files status=%d body=%s", sharedFilesResponse.Code, sharedFilesResponse.Body.String())
	}
	if adapterCalls != 7+len(failures)+2 {
		t.Fatalf("shared task reached connector adapter: calls=%d", adapterCalls)
	}
}

func lastLocalBrowserLog(t *testing.T, logs *bytes.Buffer) map[string]any {
	t.Helper()
	lines := bytes.Split(bytes.TrimSpace(logs.Bytes()), []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var record map[string]any
		if json.Unmarshal(lines[i], &record) == nil && record["provider"] == "local-browser" && (record["msg"] == "integration operation failed" || record["msg"] == "integration operation executed") {
			return record
		}
	}
	t.Fatal("missing browser operation log")
	return nil
}

func TestDisableLocalComputerSkillsIsIdempotent(t *testing.T) {
	disabled := disableLocalComputerSkills([]string{"local-computer", "office-documents"})
	if strings.Join(disabled, ",") != "local-computer,office-documents" {
		t.Fatalf("disabled=%v", disabled)
	}
}

func TestLocalComputerImportRetainsRuntimeEnvelopeAndRejectsTruncatedTransfer(t *testing.T) {
	s := devServer(&fakeAgent{})
	principal := localDevPrincipal("alice")
	_ = loginCookieAs(t, s, "alice")
	ctx := context.Background()
	project, err := s.workspace.CreateProject(ctx, principal.ResourceKey, "文件导入")
	if err != nil {
		t.Fatal(err)
	}

	s.cfg.ConnectorEnabled = true
	s.cfg.ConnectorTokenKey = "connector-token-key-012345678901234567890"
	const leaseID = "lease_local_computer_import"
	const transferID = "tr_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const shortTransferID = "tr_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const result = `{"data":"YWJj","transfer":{"filename":"sample.txt","size":3}}`
	const adapterResponse = `{"ok":true,"result":` + result + `}`
	adapterToken := testConnectorDerive(s, "adapter-token:computer.files", leaseID)
	adapter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/files" || r.Header.Get("Authorization") != "Bearer "+adapterToken {
			t.Error("unexpected file adapter request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var request localbrowseradapter.FileRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Operation != "import" {
			t.Errorf("unexpected file adapter operation: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(adapterResponse)))
		if request.TransferID == shortTransferID {
			_, _ = io.WriteString(w, adapterResponse[:len(adapterResponse)-6])
			return
		}
		if request.TransferID != transferID {
			t.Error("file adapter received an unexpected transfer")
		}
		_, _ = io.WriteString(w, adapterResponse)
	}))
	defer adapter.Close()

	port, err := strconv.Atoi(strings.TrimPrefix(adapter.URL, "http://127.0.0.1:"))
	if err != nil {
		t.Fatal(err)
	}
	s.localBrowser, err = localbrowseradapter.New("127.0.0.1", adapter.Client())
	if err != nil {
		t.Fatal(err)
	}
	deviceHash, userHash := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if _, err := s.workspace.CreateConnectorDeviceAuthorization(ctx, deviceHash, userHash, "Alice Mac", "darwin", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.workspace.ApproveConnectorDeviceAuthorization(ctx, userHash, principal.ResourceKey, principal.DisplayName); err != nil {
		t.Fatal(err)
	}
	connector, err := s.workspace.ConsumeConnectorDeviceAuthorization(ctx, deviceHash, strings.Repeat("c", 64))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.workspace.EnsureConnectorEndpoint(ctx, connector.ID, "computer.files", workspace.ConnectorProxyName(connector.ID, "computer.files"), port, port); err != nil {
		t.Fatal(err)
	}
	if err := s.workspace.CreateConnectorLease(ctx, connector, leaseID, strings.Repeat("d", 64), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.workspace.MarkConnectorHeartbeat(ctx, connector.ID); err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(s.Handler())
	defer server.Close()
	for _, tc := range []struct {
		id       string
		readFail bool
	}{
		{id: transferID},
		{id: shortTransferID, readFail: true},
	} {
		input, err := json.Marshal(taskAdminInput{
			Principal: principal.ResourceKey, TaskID: project.Tasks[0].ID, Action: "local_computer_files",
			FileOperation: "import", TransferID: tc.id,
		})
		if err != nil {
			t.Fatal(err)
		}
		request, err := http.NewRequest(http.MethodPost, server.URL+"/internal/v1/task-admin/execute", bytes.NewReader(input))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
		request.Header.Set("Content-Type", "application/json")
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(response.Body)
		response.Body.Close()
		const want = `{"operation":"import","result":` + result + `}`
		if response.StatusCode != http.StatusOK || response.ContentLength != int64(len(want)) {
			t.Fatalf("status=%d length=%d body=%s", response.StatusCode, response.ContentLength, body)
		}
		if tc.readFail {
			if readErr != io.ErrUnexpectedEOF || json.Valid(body) {
				t.Fatalf("truncated transfer error=%v body=%s", readErr, body)
			}
		} else if readErr != nil || string(body) != want {
			t.Fatalf("complete transfer error=%v body=%s", readErr, body)
		}
	}
}
