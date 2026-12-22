package localbrowser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"tugantry/backend/internal/integration"
)

const (
	TaskScopeHeader   = "X-TuGantry-Browser-Task"
	RoutingModeHeader = "X-TuGantry-Browser-Mode"
	TaskRoutingMode   = "task-v1"
	maxResponseBytes  = 32 << 20
)

type Reply struct {
	Result      json.RawMessage
	RoutingMode string
}

// File payloads use Base64; leave room for 100 MiB plus the JSON envelope.
const maxFileResponseBytes = 140 << 20

var (
	ErrUnavailable       = errors.New("local browser unavailable")
	ErrInvalid           = errors.New("invalid local browser request")
	tabPattern           = regexp.MustCompile(`^t[1-9][0-9]{0,3}$`)
	frameRefPattern      = regexp.MustCompile(`^@e[1-9][0-9]{0,15}$`)
	frameDocumentPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type Request struct {
	Operation             string   `json:"operation"`
	URL                   string   `json:"url,omitempty"`
	Tab                   string   `json:"tab,omitempty"`
	Selector              string   `json:"selector,omitempty"`
	RowSelector           string   `json:"rowSelector,omitempty"`
	TargetSelector        string   `json:"targetSelector,omitempty"`
	DesiredState          string   `json:"desiredState,omitempty"`
	CheckedSelector       string   `json:"checkedSelector,omitempty"`
	UncheckedSelector     string   `json:"uncheckedSelector,omitempty"`
	IndeterminateSelector string   `json:"indeterminateSelector,omitempty"`
	Ancestors             []string `json:"ancestors,omitempty"`
	FrameRef              string   `json:"frameRef,omitempty"`
	FrameDocument         string   `json:"frameDocument,omitempty"`
	Text                  string   `json:"text,omitempty"`
	Key                   string   `json:"key,omitempty"`
	Values                []string `json:"values,omitempty"`
	Direction             string   `json:"direction,omitempty"`
	Pixels                int      `json:"pixels,omitempty"`
	Files                 []string `json:"files,omitempty"`
	Filename              string   `json:"filename,omitempty"`
	Full                  bool     `json:"full,omitempty"`
	Annotate              bool     `json:"annotate,omitempty"`
	Property              string   `json:"property,omitempty"`
}

type Client struct {
	host string
	http *http.Client
}

func New(host string, client *http.Client) (*Client, error) {
	host = strings.TrimSpace(host)
	if host == "" || strings.ContainsAny(host, "/:@[]") {
		return nil, errors.New("invalid local browser connector host")
	}
	if client == nil {
		client = http.DefaultClient
	}
	return &Client{host: host, http: client}, nil
}

func Operations() []integration.Operation {
	readNames := []string{"page.open", "page.snapshot", "page.read", "page.url", "page.title", "page.screenshot", "page.dom-get", "tabs.list", "tabs.select", "cookies.metadata", "debug.devtools"}
	writeNames := []string{"element.click", "element.click-option", "element.set-option-state", "element.dblclick", "element.hover", "element.focus", "element.fill", "element.type", "element.press", "element.check", "element.uncheck", "element.select", "page.scroll", "file.upload", "file.download", "cookies.clear"}
	names := append(readNames, writeNames...)
	result := make([]integration.Operation, 0, len(names))
	for _, name := range names {
		risk := integration.RiskRead
		if slices.Contains(writeNames, name) {
			risk = integration.RiskWrite
		}
		result = append(result, integration.Operation{Provider: "local-browser", Name: name, Risk: risk, Transport: integration.TransportHTTP, ProviderAuthorizes: true})
	}
	for _, name := range []string{"files.list", "files.import", "files.export", "files.remove"} {
		risk := integration.RiskRead
		if name != "files.list" {
			risk = integration.RiskWrite
		}
		result = append(result, integration.Operation{Provider: "local-computer", Name: name, Risk: risk, Transport: integration.TransportHTTP, ProviderAuthorizes: true})
	}
	return result
}

func Validate(input Request) (Request, error) {
	input.Operation = strings.TrimSpace(input.Operation)
	switch input.Operation {
	case "open":
		if input.RowSelector != "" {
			return Request{}, ErrInvalid
		}
		parsed, err := url.ParseRequestURI(strings.TrimSpace(input.URL))
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.User != nil || localOnlyHost(parsed.Hostname()) || len(input.URL) > 2048 || input.Tab != "" {
			return Request{}, ErrInvalid
		}
		input.URL = parsed.String()
	case "select_tab":
		input.Tab = strings.TrimSpace(input.Tab)
		if !tabPattern.MatchString(input.Tab) || input.URL != "" {
			return Request{}, ErrInvalid
		}
	case "click_option":
		if !optionArgument(input.Selector, 512) || !optionArgument(input.RowSelector, 512) ||
			!optionArgument(input.Text, 256) || !validOptionalOptionCSS(input.TargetSelector) ||
			!validAncestors(input.Ancestors) || !validFrameScope(input.FrameRef, input.FrameDocument) ||
			hasUnexpected(input, "selector", "rowSelector", "text", "targetSelector", "ancestors", "frameRef", "frameDocument") {
			return Request{}, ErrInvalid
		}
	case "set_option_state":
		if !optionArgument(input.Selector, 512) || !optionArgument(input.RowSelector, 512) ||
			!optionArgument(input.Text, 256) ||
			(input.DesiredState != "checked" && input.DesiredState != "unchecked") ||
			!validOptionalOptionCSS(input.TargetSelector) ||
			!validOptionalOptionCSS(input.CheckedSelector) ||
			!validOptionalOptionCSS(input.UncheckedSelector) ||
			!validOptionalOptionCSS(input.IndeterminateSelector) ||
			!validAncestors(input.Ancestors) ||
			!validFrameScope(input.FrameRef, input.FrameDocument) ||
			hasUnexpected(input, "selector", "rowSelector", "text", "desiredState", "targetSelector", "checkedSelector", "uncheckedSelector", "indeterminateSelector", "ancestors", "frameRef", "frameDocument") {
			return Request{}, ErrInvalid
		}
	case "click":
		if !validSelector(input.Selector) || !validFrameScope(input.FrameRef, input.FrameDocument) || hasUnexpected(input, "selector", "frameRef", "frameDocument") {
			return Request{}, ErrInvalid
		}
	case "dblclick", "hover", "focus", "check", "uncheck":
		if !validSelector(input.Selector) || hasUnexpected(input, "selector") {
			return Request{}, ErrInvalid
		}
	case "fill", "type":
		if !validSelector(input.Selector) || len(input.Text) > 16<<10 || strings.ContainsRune(input.Text, 0) || hasUnexpected(input, "selector", "text") {
			return Request{}, ErrInvalid
		}
	case "press":
		if matched, _ := regexp.MatchString(`^[A-Za-z0-9+_-]{1,64}$`, input.Key); !matched || hasUnexpected(input, "key") {
			return Request{}, ErrInvalid
		}
	case "select":
		if !validSelector(input.Selector) || !validStrings(input.Values, 20, 256, false) || hasUnexpected(input, "selector", "values") {
			return Request{}, ErrInvalid
		}
	case "scroll":
		if !slices.Contains([]string{"up", "down", "left", "right"}, input.Direction) || input.Pixels < 1 || input.Pixels > 10000 || (input.Selector != "" && !validSelector(input.Selector)) || !validFrameScope(input.FrameRef, input.FrameDocument) || hasUnexpected(input, "direction", "pixels", "selector", "frameRef", "frameDocument") {
			return Request{}, ErrInvalid
		}
	case "upload":
		if !validSelector(input.Selector) || !validStrings(input.Files, 4, 35, false) || hasUnexpected(input, "selector", "files") {
			return Request{}, ErrInvalid
		}
		for _, id := range input.Files {
			if !validTransferID(id) {
				return Request{}, ErrInvalid
			}
		}
	case "download":
		if !validSelector(input.Selector) || !validFilename(input.Filename) || hasUnexpected(input, "selector", "filename") {
			return Request{}, ErrInvalid
		}
	case "screenshot":
		if hasUnexpected(input, "full", "annotate") {
			return Request{}, ErrInvalid
		}
	case "dom_get":
		if !validSelector(input.Selector) || !slices.Contains([]string{"scroll_position", "count", "text", "html", "value", "href", "visible_text"}, input.Property) || !validFrameScope(input.FrameRef, input.FrameDocument) || hasUnexpected(input, "selector", "property", "frameRef", "frameDocument") {
			return Request{}, ErrInvalid
		}
	case "snapshot", "read", "get_url", "get_title", "tabs", "cookies_metadata", "cookies_clear", "devtools":
		if hasUnexpected(input) {
			return Request{}, ErrInvalid
		}
	default:
		return Request{}, ErrInvalid
	}
	return input, nil
}

func validTransferID(value string) bool {
	if len(value) != 35 || !strings.HasPrefix(value, "tr_") {
		return false
	}
	for _, c := range value[3:] {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

type FileRequest struct {
	Operation  string `json:"operation"`
	TransferID string `json:"transferId,omitempty"`
	Filename   string `json:"filename,omitempty"`
	Data       string `json:"data,omitempty"`
}

// CallFiles returns metadata for the file operations without a file body.
func (c *Client) CallFiles(ctx context.Context, port int, adapterToken string, input FileRequest) (json.RawMessage, error) {
	if input.Operation == "import" {
		return nil, ErrInvalid
	}
	response, err := c.openFilesResponse(ctx, port, adapterToken, input)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(response.Body, maxFileResponseBytes+1))
	if err != nil || len(raw) > maxFileResponseBytes {
		return nil, ErrUnavailable
	}
	var envelope struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &envelope) != nil || !envelope.OK {
		return nil, ErrUnavailable
	}
	return envelope.Result, nil
}

// OpenFileImport streams the successful connector result in the existing
// task-admin envelope. The adapter sends ok followed by result with an exact
// Content-Length. Runtime still verifies the complete file before writing it.
func (c *Client) OpenFileImport(ctx context.Context, port int, adapterToken, transferID string) (io.ReadCloser, int64, error) {
	const prefixLimit = 4 << 10
	const taskAdminPrefix = `{"operation":"import","result":{`

	response, err := c.openFilesResponse(ctx, port, adapterToken, FileRequest{Operation: "import", TransferID: transferID})
	if err != nil {
		return nil, 0, err
	}
	if response.ContentLength <= 0 || response.ContentLength > maxFileResponseBytes {
		response.Body.Close()
		return nil, 0, ErrUnavailable
	}

	prefix := json.NewDecoder(io.LimitReader(response.Body, prefixLimit))
	for _, want := range []json.Token{json.Delim('{'), "ok", true, "result", json.Delim('{')} {
		token, err := prefix.Token()
		if err != nil || token != want {
			response.Body.Close()
			return nil, 0, ErrUnavailable
		}
	}
	remaining := response.ContentLength - prefix.InputOffset()
	if remaining < 2 { // closing braces of result and the envelope
		response.Body.Close()
		return nil, 0, ErrUnavailable
	}
	payload := io.LimitReader(io.MultiReader(prefix.Buffered(), response.Body), remaining)
	result := struct {
		io.Reader
		io.Closer
	}{
		Reader: io.MultiReader(strings.NewReader(taskAdminPrefix), payload),
		Closer: response.Body,
	}
	return result, int64(len(taskAdminPrefix)) + remaining, nil
}

func (c *Client) openFilesResponse(ctx context.Context, port int, adapterToken string, input FileRequest) (*http.Response, error) {
	if port < 1024 || port > 65535 || len(adapterToken) < 32 {
		return nil, ErrUnavailable
	}
	if !slices.Contains([]string{"list", "import", "export", "remove"}, input.Operation) {
		return nil, ErrInvalid
	}
	if (input.Operation == "import" || input.Operation == "remove") && !validTransferID(input.TransferID) {
		return nil, ErrInvalid
	}
	if input.Operation == "export" && (!validFilename(input.Filename) || input.Data == "") {
		return nil, ErrInvalid
	}
	body, _ := json.Marshal(input)
	endpoint := "http://" + net.JoinHostPort(c.host, strconv.Itoa(port)) + "/v1/files"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, ErrUnavailable
	}
	request.Header.Set("Authorization", "Bearer "+adapterToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return nil, ErrUnavailable
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, ErrUnavailable
	}
	return response, nil
}

func optionArgument(value string, maxBytes int) bool {
	return len(value) <= maxBytes && strings.TrimSpace(value) != "" && strings.IndexFunc(value, unicode.IsControl) < 0
}

func validOptionalOptionCSS(value string) bool {
	return value == "" || optionArgument(value, 512)
}

func validAncestors(values []string) bool {
	if len(values) == 0 {
		return true
	}
	if len(values) > 6 {
		return false
	}
	for _, value := range values {
		if !optionArgument(value, 256) {
			return false
		}
	}
	return true
}

func validFrameScope(frameRef, frameDoc string) bool {
	if frameRef == "" {
		return frameDoc == ""
	}
	if !frameRefPattern.MatchString(frameRef) {
		return false
	}
	return frameDoc == "" || frameDocumentPattern.MatchString(frameDoc)
}

func validSelector(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= 512 && !strings.ContainsAny(value, "\x00\r\n")
}

func validFilename(value string) bool {
	if value == "" || strings.HasPrefix(value, ".") || len(value) > 120 || value != path.Base(value) {
		return false
	}
	for _, character := range value {
		if character < 0x20 || character == 0x7f || character == '\\' {
			return false
		}
	}
	return true
}

func validStrings(values []string, maxItems, maxLength int, filenames bool) bool {
	if len(values) < 1 || len(values) > maxItems {
		return false
	}
	for _, value := range values {
		if value == "" || len(value) > maxLength || strings.ContainsAny(value, "\x00\r\n") || filenames && !validFilename(value) {
			return false
		}
	}
	return true
}

func hasUnexpected(input Request, allowed ...string) bool {
	set := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		set[name] = true
	}
	return (!set["rowSelector"] && input.RowSelector != "") ||
		(!set["targetSelector"] && input.TargetSelector != "") ||
		(!set["desiredState"] && input.DesiredState != "") ||
		(!set["checkedSelector"] && input.CheckedSelector != "") ||
		(!set["uncheckedSelector"] && input.UncheckedSelector != "") ||
		(!set["indeterminateSelector"] && input.IndeterminateSelector != "") ||
		(!set["ancestors"] && len(input.Ancestors) != 0) ||
		(!set["frameRef"] && input.FrameRef != "") ||
		(!set["frameDocument"] && input.FrameDocument != "") ||
		(!set["url"] && input.URL != "") || (!set["tab"] && input.Tab != "") || (!set["selector"] && input.Selector != "") || (!set["text"] && input.Text != "") || (!set["key"] && input.Key != "") || (!set["values"] && len(input.Values) != 0) || (!set["direction"] && input.Direction != "") || (!set["pixels"] && input.Pixels != 0) || (!set["files"] && len(input.Files) != 0) || (!set["filename"] && input.Filename != "") || (!set["full"] && input.Full) || (!set["annotate"] && input.Annotate) || (!set["property"] && input.Property != "")
}

func localOnlyHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "0.0.0.0" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified())
}

func (c *Client) Call(ctx context.Context, port int, adapterToken, taskScope string, input Request) (Reply, error) {
	var reply Reply
	if port < 1024 || port > 65535 || len(adapterToken) < 32 {
		return reply, ErrUnavailable
	}
	if len(taskScope) != 43 {
		return reply, ErrInvalid
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(taskScope); err != nil {
		return reply, ErrInvalid
	}
	input, err := Validate(input)
	if err != nil {
		return reply, err
	}
	body, _ := json.Marshal(requestPayload(input))
	endpoint := "http://" + net.JoinHostPort(c.host, strconv.Itoa(port)) + "/v1/browser"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return reply, ErrUnavailable
	}
	request.Header.Set("Authorization", "Bearer "+adapterToken)
	request.Header.Set(TaskScopeHeader, taskScope)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		return reply, browserTransportFailure(err)
	}
	defer response.Body.Close()
	reply.RoutingMode = "legacy"
	if response.Header.Get(RoutingModeHeader) == TaskRoutingMode {
		reply.RoutingMode = TaskRoutingMode
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return reply, browserTransportFailure(err)
	}
	if len(raw) > maxResponseBytes {
		return reply, browserFailure("browser_output_too_large")
	}
	// Authentication and admission failures remain identifiable even when the
	// connector or tunnel returns a non-JSON error page.
	switch response.StatusCode {
	case http.StatusBadRequest:
		// Older adapters reject new properties and scoped scroll before executing them.
		var rejection struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &rejection) == nil {
			unsupportedRead := input.Operation == "dom_get" && rejection.Error == "invalid_browser_property" &&
				slices.Contains([]string{"visible_text", "count", "scroll_position"}, input.Property)
			unsupportedScroll := input.Operation == "scroll" && input.Selector != "" && rejection.Error == "invalid_browser_request"
			unsupportedOptionOrFrame := rejection.Error == "invalid_browser_request" &&
				(input.Operation == "click_option" || input.Operation == "set_option_state" || input.FrameRef != "")
			if unsupportedRead || unsupportedScroll || unsupportedOptionOrFrame {
				return reply, browserFailure("browser_operation_unsupported")
			}
		}
		return reply, ErrInvalid
	case http.StatusUnauthorized, http.StatusForbidden:
		return reply, browserFailure("browser_authorization_failed")
	case http.StatusTooManyRequests:
		return reply, browserFailure("browser_busy")
	}
	var envelope *struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope == nil {
		return reply, browserFailure("invalid_browser_response")
	}
	if response.StatusCode != http.StatusOK || !envelope.OK {
		if response.StatusCode == http.StatusOK && envelope.Error == "" {
			return reply, browserFailure("invalid_browser_response")
		}
		return reply, browserFailure(envelope.Error)
	}
	if len(envelope.Result) == 0 || string(envelope.Result) == "null" {
		return reply, browserFailure("invalid_browser_response")
	}
	var resultState struct {
		Success *bool  `json:"success"`
		Error   string `json:"error"`
		Cleared bool   `json:"cleared"`
		Opened  bool   `json:"opened"`
	}
	if json.Unmarshal(envelope.Result, &resultState) != nil {
		return reply, browserFailure("invalid_browser_response")
	}
	if resultState.Success != nil && !*resultState.Success {
		return reply, browserFailure(resultState.Error)
	}
	// These operations return their own metadata instead of agent-browser's
	// success envelope. All other operations must explicitly report success.
	if resultState.Success == nil && !slices.Contains([]string{"screenshot", "cookies_clear", "devtools"}, input.Operation) {
		return reply, browserFailure("invalid_browser_response")
	}
	if input.Operation == "cookies_clear" && !resultState.Cleared || input.Operation == "devtools" && !resultState.Opened {
		return reply, browserFailure("invalid_browser_response")
	}
	if input.Operation == "click_option" {
		var receipt struct {
			Data struct {
				Clicked bool `json:"clicked"`
			} `json:"data"`
		}
		if json.Unmarshal(envelope.Result, &receipt) != nil || !receipt.Data.Clicked {
			return reply, browserFailure("invalid_browser_response")
		}
	}
	if input.Operation == "set_option_state" {
		var receipt struct {
			Data struct {
				Clicked               *bool    `json:"clicked"`
				Changed               *bool    `json:"changed"`
				Before                string   `json:"before"`
				After                 string   `json:"after"`
				StateVerified         *bool    `json:"stateVerified"`
				PanelClosedAfterClick *bool    `json:"panelClosedAfterClick"`
				CheckedCount          *uint64  `json:"checkedCount"`
				CheckedLabels         []string `json:"checkedLabels"`
				CheckedTruncated      *bool    `json:"checkedTruncated"`
			} `json:"data"`
		}
		if json.Unmarshal(envelope.Result, &receipt) != nil ||
			receipt.Data.Clicked == nil || receipt.Data.Changed == nil ||
			receipt.Data.StateVerified == nil || receipt.Data.PanelClosedAfterClick == nil ||
			receipt.Data.CheckedCount == nil || *receipt.Data.CheckedCount > 9007199254740991 ||
			receipt.Data.CheckedLabels == nil || receipt.Data.CheckedTruncated == nil ||
			!slices.Contains([]string{"checked", "unchecked", "indeterminate"}, receipt.Data.Before) ||
			!slices.Contains([]string{"checked", "unchecked", "indeterminate", "unknown"}, receipt.Data.After) {
			return reply, browserFailure("invalid_browser_response")
		}
	}
	if input.Operation == "dom_get" && input.Property == "visible_text" {
		var data struct {
			Data struct {
				VisibleText *string `json:"visible_text"`
			} `json:"data"`
		}
		if json.Unmarshal(envelope.Result, &data) != nil || data.Data.VisibleText == nil {
			return reply, browserFailure("invalid_browser_response")
		}
	}
	if input.Operation == "dom_get" && input.Property == "count" {
		var data struct {
			Data struct {
				Count *uint64 `json:"count"`
			} `json:"data"`
		}
		if json.Unmarshal(envelope.Result, &data) != nil || data.Data.Count == nil ||
			*data.Data.Count > 9007199254740991 {
			return reply, browserFailure("invalid_browser_response")
		}
	}
	if input.Operation == "dom_get" && input.Property == "scroll_position" {
		var data struct {
			Data struct {
				Position map[string]*float64 `json:"scroll_position"`
			} `json:"data"`
		}
		if json.Unmarshal(envelope.Result, &data) != nil || len(data.Data.Position) != 2 {
			return reply, browserFailure("invalid_browser_response")
		}
		for _, key := range []string{"x", "y"} {
			value, present := data.Data.Position[key]
			if !present || value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || math.Abs(*value) > 9007199254740991 {
				return reply, browserFailure("invalid_browser_response")
			}
		}
	}
	reply.Result = envelope.Result
	return reply, nil
}

func requestPayload(input Request) map[string]any {
	result := map[string]any{"operation": input.Operation}
	for key, value := range map[string]string{
		"url":                   input.URL,
		"tab":                   input.Tab,
		"selector":              input.Selector,
		"rowSelector":           input.RowSelector,
		"targetSelector":        input.TargetSelector,
		"desiredState":          input.DesiredState,
		"checkedSelector":       input.CheckedSelector,
		"uncheckedSelector":     input.UncheckedSelector,
		"indeterminateSelector": input.IndeterminateSelector,
		"frameRef":              input.FrameRef,
		"frameDocument":         input.FrameDocument,
		"text":                  input.Text,
		"key":                   input.Key,
		"direction":             input.Direction,
		"filename":              input.Filename,
		"property":              input.Property,
	} {
		if value != "" || (key == "text" && (input.Operation == "fill" || input.Operation == "type")) {
			result[key] = value
		}
	}
	if len(input.Ancestors) > 0 {
		result["ancestors"] = input.Ancestors
	}
	if len(input.Values) > 0 {
		result["values"] = input.Values
	}
	if input.Pixels > 0 {
		result["pixels"] = input.Pixels
	}
	if len(input.Files) > 0 {
		result["files"] = input.Files
	}
	if input.Operation == "screenshot" {
		result["full"], result["annotate"] = input.Full, input.Annotate
	}
	return result
}
