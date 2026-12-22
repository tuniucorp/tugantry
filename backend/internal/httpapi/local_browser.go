package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"time"

	localbrowseradapter "tugantry/backend/internal/integrations/localbrowser"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

const maxLocalBrowserDownloadBytes = 100 << 20

var connectorTransferIDPattern = regexp.MustCompile(`^tr_[a-f0-9]{32}$`)

var localBrowserOperations = map[string]string{
	"open": "page.open", "snapshot": "page.snapshot", "read": "page.read", "get_url": "page.url", "get_title": "page.title", "tabs": "tabs.list", "select_tab": "tabs.select",
	"click": "element.click", "click_option": "element.click-option", "set_option_state": "element.set-option-state", "dblclick": "element.dblclick", "hover": "element.hover", "focus": "element.focus", "fill": "element.fill", "type": "element.type", "press": "element.press", "check": "element.check", "uncheck": "element.uncheck", "select": "element.select",
	"scroll": "page.scroll", "upload": "file.upload", "download": "file.download", "screenshot": "page.screenshot", "dom_get": "page.dom-get", "cookies_metadata": "cookies.metadata", "cookies_clear": "cookies.clear", "devtools": "debug.devtools",
}

func (s *Server) executeLocalBrowser(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	registeredName := localBrowserOperations[input.BrowserOperation]
	if registeredName == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_local_browser_request"})
		return
	}
	if _, ok := s.integrationRegistry.Resolve("local-browser", registeredName); !ok {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
		return
	}
	eff := s.resolveConnectorConfig(r.Context())
	client := s.localBrowserClient(eff)
	if client == nil || !eff.Enabled {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "local_browser_unavailable"})
		return
	}
	task, err := s.personalLocalComputerTask(r.Context(), input.Principal, input.TaskID)
	if err != nil {
		if errors.Is(err, errLocalComputerSharedTask) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "local_computer_shared_task_forbidden"})
			return
		}
		if errors.Is(err, errLocalComputerPolicyUnavailable) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "local_computer_policy_unavailable"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	request, err := localbrowseradapter.Validate(localbrowseradapter.Request{
		Operation: input.BrowserOperation, URL: input.BrowserURL, Tab: input.BrowserTab, Selector: input.BrowserSelector, RowSelector: input.BrowserRowSelector,
		TargetSelector: input.BrowserTargetSelector, DesiredState: input.BrowserDesiredState,
		CheckedSelector: input.BrowserCheckedSelector, UncheckedSelector: input.BrowserUncheckedSelector, IndeterminateSelector: input.BrowserIndeterminateSelector,
		Ancestors: input.BrowserAncestors, FrameRef: input.BrowserFrameRef, FrameDocument: input.BrowserFrameDocument,
		Text: input.BrowserText, Key: input.BrowserKey,
		Values: input.BrowserValues, Direction: input.BrowserDirection, Pixels: input.BrowserPixels, Files: input.BrowserFiles, Filename: input.BrowserFilename,
		Full: input.BrowserFull, Annotate: input.BrowserAnnotate, Property: input.BrowserProperty,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_local_browser_request"})
		return
	}
	started := time.Now()
	connectorID := ""
	routingMode := ""
	runID := ""
	if taskAdminTaskIDPattern.MatchString(input.RunID) {
		runID = input.RunID
	}
	fail := func(status int, code, stage string) {
		slog.WarnContext(r.Context(), "integration operation failed", "provider", "local-browser", "operation", registeredName, "resource_key", input.Principal, "task_id", input.TaskID, "run_id", runID, "connector_id", connectorID, "browser_routing_mode", routingMode, "error_code", code, "error_stage", stage, "duration_ms", time.Since(started).Milliseconds())
		writeJSON(w, status, map[string]string{"error": code})
	}
	succeeded := func() {
		slog.InfoContext(r.Context(), "integration operation executed", "provider", "local-browser", "operation", registeredName, "resource_key", input.Principal, "task_id", input.TaskID, "run_id", runID, "connector_id", connectorID, "browser_routing_mode", routingMode, "duration_ms", time.Since(started).Milliseconds())
	}
	endpoint, err := s.workspace.ActiveConnectorEndpoint(r.Context(), input.Principal, "browser.chrome")
	if err != nil {
		code := "local_browser_unavailable"
		status := http.StatusServiceUnavailable
		switch {
		case errors.Is(err, workspace.ErrConnectorAmbiguous):
			code, status = "local_browser_connector_ambiguous", http.StatusConflict
		}
		fail(status, code, "endpoint")
		return
	}
	connectorID = endpoint.ConnectorID
	adapterToken := connectorDeriveWithKey(eff.TokenKey, "adapter-token:browser.chrome", endpoint.LeaseID)
	// The resolved task, rather than caller-supplied routing data or a turn/lease ID,
	// identifies the browser pages across successive commands.
	taskScope := connectorDeriveWithKey(eff.TokenKey, "browser-task-v1", input.Principal+"\x00"+connectorID+"\x00"+task.ID)
	reply, err := client.Call(r.Context(), endpoint.RemotePort, adapterToken, taskScope, request)
	routingMode = reply.RoutingMode
	if err != nil {
		code := localbrowseradapter.ErrorCode(err)
		fail(localBrowserErrorStatus(code), code, localbrowseradapter.ErrorStage(err))
		return
	}
	result := reply.Result
	if auditErr := s.workspace.AuditConnectorOperation(r.Context(), input.Principal, endpoint.ConnectorID, registeredName); auditErr != nil {
		slog.WarnContext(r.Context(), "connector operation audit failed", "provider", "local-browser", "operation", registeredName, "resource_key", input.Principal, "task_id", input.TaskID, "connector_id", endpoint.ConnectorID, "error", auditErr)
	}
	if input.BrowserOperation == "download" {
		var download struct {
			Success    bool   `json:"success"`
			TransferID string `json:"transferId"`
			Filename   string `json:"filename"`
			Size       int    `json:"size"`
			SHA256     string `json:"sha256"`
		}
		if json.Unmarshal(result, &download) != nil || !download.Success || download.Filename != request.Filename || download.Size < 1 || download.Size > maxLocalBrowserDownloadBytes || !connectorTransferIDPattern.MatchString(download.TransferID) {
			fail(http.StatusBadGateway, "local_browser_download_invalid", "result")
			return
		}
		succeeded()
		writeJSON(w, http.StatusOK, map[string]any{"operation": input.BrowserOperation, "result": download})
		return
	}
	if input.BrowserOperation == "screenshot" {
		var screenshot struct{ MIMEType, Filename, Data string }
		if json.Unmarshal(result, &screenshot) != nil || screenshot.MIMEType != "image/png" {
			fail(http.StatusBadGateway, "local_browser_screenshot_invalid", "result")
			return
		}
		data, decodeErr := base64.StdEncoding.DecodeString(screenshot.Data)
		metadata, sanitized, attachmentErr := sanitizeImageAttachment(screenshot.Filename, data)
		store, ok := s.agent.(runtime.TaskAttachmentStore)
		if decodeErr != nil || attachmentErr != "" || !ok {
			fail(http.StatusBadGateway, "local_browser_screenshot_invalid", "result")
			return
		}
		attachment, createErr := store.CreateTaskAttachment(r.Context(), input.Principal, runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine}, metadata, sanitized)
		if createErr != nil {
			fail(http.StatusServiceUnavailable, "local_browser_screenshot_unavailable", "artifact")
			return
		}
		attachment.URL = taskAttachmentURL(task.ID, attachment.ID)
		succeeded()
		writeJSON(w, http.StatusOK, map[string]any{"operation": input.BrowserOperation, "result": map[string]any{"attachment": attachment}, "artifacts": []map[string]any{{"version": 1, "kind": "image", "url": attachment.URL, "title": "本机浏览器截图"}}})
		return
	}
	succeeded()
	writeJSON(w, http.StatusOK, map[string]any{"operation": input.BrowserOperation, "result": result})
}

func localBrowserErrorStatus(code string) int {
	switch code {
	case "invalid_local_browser_request":
		return http.StatusBadRequest
	case "local_browser_operation_unsupported", "local_browser_element_not_found", "local_browser_element_ambiguous", "local_browser_selector_invalid", "local_browser_element_not_visible", "local_browser_element_covered", "local_browser_option_state_unverifiable", "local_browser_option_state_not_updated":
		return http.StatusUnprocessableEntity
	case "local_browser_task_scope_required", "local_browser_task_page_unavailable", "local_browser_frame_changed":
		return http.StatusConflict
	case "local_browser_busy":
		return http.StatusTooManyRequests
	case "local_browser_timeout":
		return http.StatusGatewayTimeout
	case "local_browser_unavailable", "local_browser_not_installed", "local_browser_recovery_required":
		return http.StatusServiceUnavailable
	default:
		return http.StatusBadGateway
	}
}

func (s *Server) executeLocalComputerFiles(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	registeredName := "files." + input.FileOperation
	if _, ok := s.integrationRegistry.Resolve("local-computer", registeredName); !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_local_computer_files_request"})
		return
	}
	eff := s.resolveConnectorConfig(r.Context())
	client := s.localBrowserClient(eff)
	if client == nil || !eff.Enabled {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "local_computer_files_unavailable"})
		return
	}
	if _, err := s.personalLocalComputerTask(r.Context(), input.Principal, input.TaskID); err != nil {
		if errors.Is(err, errLocalComputerSharedTask) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "local_computer_shared_task_forbidden"})
			return
		}
		if errors.Is(err, errLocalComputerPolicyUnavailable) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "local_computer_policy_unavailable"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	endpoint, err := s.workspace.ActiveConnectorEndpoint(r.Context(), input.Principal, "computer.files")
	if err != nil {
		if errors.Is(err, workspace.ErrConnectorAmbiguous) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "local_browser_connector_ambiguous"})
		} else {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "local_computer_files_unavailable"})
		}
		return
	}
	adapterToken := connectorDeriveWithKey(eff.TokenKey, "adapter-token:computer.files", endpoint.LeaseID)
	if input.FileOperation == "import" {
		body, length, err := client.OpenFileImport(r.Context(), endpoint.RemotePort, adapterToken, input.TransferID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "local_computer_files_unavailable"})
			return
		}
		defer body.Close()

		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
		w.WriteHeader(http.StatusOK)
		if _, err := io.CopyN(w, body, length); err != nil {
			slog.WarnContext(r.Context(), "connector file import interrupted", "task_id", input.TaskID, "connector_id", endpoint.ConnectorID)
			return
		}
		_ = s.workspace.AuditConnectorOperation(r.Context(), input.Principal, endpoint.ConnectorID, registeredName)
		return
	}
	result, err := client.CallFiles(r.Context(), endpoint.RemotePort, adapterToken, localbrowseradapter.FileRequest{Operation: input.FileOperation, TransferID: input.TransferID, Filename: input.FileName, Data: input.FileData})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "local_computer_files_unavailable"})
		return
	}
	_ = s.workspace.AuditConnectorOperation(r.Context(), input.Principal, endpoint.ConnectorID, registeredName)
	writeJSON(w, http.StatusOK, map[string]any{"operation": input.FileOperation, "result": result})
}
