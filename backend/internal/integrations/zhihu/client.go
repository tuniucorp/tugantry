package zhihu

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"tugantry/backend/internal/netguard"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/zhihupolicy"
)

const (
	DefaultBaseURL       = "https://developer.zhihu.com"
	defaultMaxConcurrent = 4
	defaultTimeout       = 45 * time.Second
	maxOutputBytes       = 4 * 1024 * 1024
	maxResponseBytes     = 4 * 1024 * 1024
)

var (
	ErrBusy                = errors.New("zhihu_busy")
	ErrNotAuthorized       = errors.New("zhihu_not_authorized")
	ErrOperationNotEnabled = errors.New("zhihu_operation_not_enabled")
	ErrInvalidInput        = errors.New("zhihu_invalid_input")
)

var (
	sessionIDPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
	bearerSecretPattern = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{4,}`)
	kvSecretPattern     = regexp.MustCompile(`(?i)\b(access[_-]?secret|api[_-]?key|apikey|authorization|secret|token)\s*([:=])\s*["']?[^"'\s,}]{4,}["']?`)
)

type serviceSpec struct {
	name     string
	path     string
	protocol string
}

var services = map[string]serviceSpec{
	"search-zhihu":  {name: "zhihu_search", path: "zhihu_search", protocol: "sse"},
	"search-global": {name: "global_search", path: "global_search", protocol: "sse"},
	"hot":           {name: "hot_list", path: "hot_list", protocol: "sse"},
	"answer":        {name: "zhida", path: "zhida", protocol: "stream"},
}

type Config struct {
	BaseURL       string
	GatewayKey    string
	EgressKey     string
	AccessSecret  string
	AllowPrivate  bool
	Timeout       time.Duration
	MaxConcurrent int
}

type Client struct {
	baseURL      *url.URL
	gatewayKey   string
	egressKey    string
	accessSecret string
	timeout      time.Duration
	http         *http.Client
	slots        chan struct{}
}

func New(cfg Config) *Client {
	parsed := netguard.ParseIntegrationBaseURL(cfg.BaseURL, DefaultBaseURL, cfg.AllowPrivate)
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	maxConcurrent := cfg.MaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = defaultMaxConcurrent
	}
	return &Client{
		baseURL:      parsed,
		gatewayKey:   strings.TrimSpace(cfg.GatewayKey),
		egressKey:    strings.TrimSpace(cfg.EgressKey),
		accessSecret: strings.TrimSpace(cfg.AccessSecret),
		timeout:      timeout,
		http:         netguard.NewHTTPClient(cfg.AllowPrivate, timeout),
		slots:        make(chan struct{}, maxConcurrent),
	}
}

func (c *Client) Enabled() bool {
	return c != nil && c.baseURL != nil
}

func (c *Client) EnvConfigured() bool {
	return c != nil && (c.accessSecret != "" || c.gatewayKey != "")
}

func (c *Client) GatewayConfigured() bool {
	return c != nil && c.gatewayKey != ""
}

type credentialContextKey struct{}

// WithCredential attaches a Backend-resolved Zhihu Access Secret to ctx.
func WithCredential(ctx context.Context, accessSecret string) context.Context {
	return context.WithValue(ctx, credentialContextKey{}, strings.TrimSpace(accessSecret))
}

func credentialFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(credentialContextKey{}).(string)
	return strings.TrimSpace(value)
}

func (c *Client) Execute(ctx context.Context, argv []string) (string, error) {
	if !c.Enabled() {
		return "", errors.New("zhihu unavailable")
	}
	operation, err := zhihupolicy.ValidateArgv(argv)
	if err != nil {
		if errors.Is(err, zhihupolicy.ErrOperationNotEnabled) {
			return "", ErrOperationNotEnabled
		}
		return "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	spec, ok := services[operation]
	if !ok {
		return "", ErrOperationNotEnabled
	}
	input, err := normalizeOperationInput(operation, argv[2])
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	secret := credentialFromContext(ctx)
	if secret == "" {
		secret = c.accessSecret
	}
	if secret == "" && c.gatewayKey == "" {
		return "", ErrNotAuthorized
	}

	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	default:
		return "", ErrBusy
	}

	callCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	var result json.RawMessage
	switch spec.protocol {
	case "sse":
		result, err = c.callSSE(callCtx, spec, input, secret)
	case "stream":
		result, err = c.callStream(callCtx, spec, input, secret)
	default:
		return "", ErrOperationNotEnabled
	}
	if err != nil {
		return "", err
	}
	out := string(result) + "\n"
	if len(out) > maxOutputBytes {
		return "", errors.New("zhihu output exceeds size limit")
	}
	return redactOutput(out, secret, c.gatewayKey, c.egressKey), nil
}

func normalizeOperationInput(operation, rawJSON string) (map[string]any, error) {
	input := map[string]any{}
	if strings.TrimSpace(rawJSON) != "" {
		if err := json.Unmarshal([]byte(rawJSON), &input); err != nil {
			return nil, err
		}
	}
	switch operation {
	case "hot":
		if _, exists := input["limit"]; !exists {
			input["limit"] = 30
		}
	case "search-zhihu":
		if _, exists := input["count"]; !exists {
			input["count"] = 10
		}
	case "search-global":
		if _, exists := input["count"]; !exists {
			input["count"] = 10
		}
		if _, exists := input["search_db"]; !exists {
			input["search_db"] = "all"
		}
	case "answer":
		if _, exists := input["model"]; !exists {
			input["model"] = "zhida-fast-1p5"
		}
	}
	return input, nil
}

type sseEvent struct {
	event string
	data  string
}

type rpcResponse struct {
	ID     any             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func (c *Client) callSSE(ctx context.Context, svc serviceSpec, input map[string]any, secret string) (json.RawMessage, error) {
	sseURL := c.endpointURL(fmt.Sprintf("/api/mcp/%s/v1/sse", svc.path), "")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sseURL, nil)
	if err != nil {
		return nil, err
	}
	observability.InjectHTTP(req)
	c.applyAuthHeaders(req, secret)
	req.Header.Set("Accept", "text/event-stream")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("zhihu upstream request failed")
	}
	defer resp.Body.Close()
	if err := mapHTTPStatus(resp.StatusCode, "mcp_sse"); err != nil {
		return nil, err
	}

	endpointCh := make(chan string, 1)
	rpcCh := make(chan rpcResponse, 16)
	errCh := make(chan error, 1)
	go readSSEEvents(io.LimitReader(resp.Body, maxResponseBytes), endpointCh, rpcCh, errCh)

	var rawEndpoint string
	select {
	case rawEndpoint = <-endpointCh:
	case err := <-errCh:
		if err == nil {
			err = errors.New("mcp_stream_closed")
		}
		return nil, err
	case <-ctx.Done():
		return nil, errors.New("mcp_timeout")
	}

	postURL, err := c.resolveSSEEndpoint(svc, rawEndpoint)
	if err != nil {
		return nil, err
	}

	initBody := rpcRequest(1, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "tugantry", "version": "1.0.0"},
	})
	inlineInit, _, err := c.postJSON(ctx, postURL, initBody, secret, "")
	if err != nil {
		return nil, err
	}
	if _, err := awaitRPCResponse(ctx, 1, inlineInit, rpcCh, errCh); err != nil {
		return nil, err
	}

	notifyBody := map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}
	if _, _, err := c.postJSON(ctx, postURL, notifyBody, secret, ""); err != nil {
		return nil, err
	}

	callBody := rpcRequest(2, "tools/call", map[string]any{
		"name":      svc.name,
		"arguments": input,
	})
	inlineCall, _, err := c.postJSON(ctx, postURL, callBody, secret, "")
	if err != nil {
		return nil, err
	}
	return awaitRPCResponse(ctx, 2, inlineCall, rpcCh, errCh)
}

func (c *Client) callStream(ctx context.Context, svc serviceSpec, input map[string]any, secret string) (json.RawMessage, error) {
	streamURL := c.endpointURL(fmt.Sprintf("/api/mcp/%s/v1/stream", svc.path), "")
	initBody := rpcRequest(1, "initialize", map[string]any{
		"protocolVersion": "2025-03-26",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "tugantry", "version": "1.0.0"},
	})
	initResp, headers, err := c.postJSON(ctx, streamURL, initBody, secret, "")
	if err != nil {
		return nil, err
	}
	if _, err := extractRPCResult(initResp, 1); err != nil {
		return nil, err
	}

	sessionID := strings.TrimSpace(headers.Get("mcp-session-id"))
	if sessionID != "" && !sessionIDPattern.MatchString(sessionID) {
		return nil, errors.New("invalid mcp session identifier")
	}

	notifyBody := map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}
	if _, _, err := c.postJSON(ctx, streamURL, notifyBody, secret, sessionID); err != nil {
		return nil, err
	}

	callBody := rpcRequest(2, "tools/call", map[string]any{
		"name":      svc.name,
		"arguments": input,
	})
	callResp, _, err := c.postJSON(ctx, streamURL, callBody, secret, sessionID)
	if err != nil {
		return nil, err
	}
	return extractRPCResult(callResp, 2)
}

func (c *Client) applyAuthHeaders(req *http.Request, secret string) {
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if gwKey := netguard.ResolveGatewayAPIKey(c.baseURL, DefaultBaseURL, c.gatewayKey, c.egressKey); gwKey != "" {
		req.Header.Set("apikey", gwKey)
	}
}

func (c *Client) endpointURL(relPath, rawQuery string) string {
	cloned := *c.baseURL
	prefix := strings.TrimRight(c.baseURL.Path, "/")
	cloned.Path = prefix + relPath
	cloned.RawQuery = rawQuery
	cloned.Fragment = ""
	return cloned.String()
}

func (c *Client) resolveSSEEndpoint(svc serviceSpec, raw string) (string, error) {
	ref, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || ref.User != nil || ref.Fragment != "" {
		return "", errors.New("invalid_mcp_endpoint")
	}
	expectedSuffix := fmt.Sprintf("/api/mcp/%s/v1/message", svc.path)
	basePrefix := strings.TrimRight(c.baseURL.Path, "/")
	if ref.Host != "" {
		upstreamDefault, _ := url.Parse(DefaultBaseURL)
		allowedHost := ref.Host == c.baseURL.Host || (upstreamDefault != nil && ref.Host == upstreamDefault.Host)
		allowedScheme := ref.Scheme == c.baseURL.Scheme || ref.Scheme == "https"
		if !allowedHost || !allowedScheme {
			return "", errors.New("invalid_mcp_endpoint")
		}
	}
	if ref.Path != expectedSuffix && (basePrefix == "" || ref.Path != basePrefix+expectedSuffix) {
		return "", errors.New("invalid_mcp_endpoint")
	}
	if ref.RawQuery != "" {
		values, err := url.ParseQuery(ref.RawQuery)
		if err != nil || len(values) != 1 {
			return "", errors.New("invalid_mcp_endpoint")
		}
		sessions := values["sessionId"]
		if len(sessions) != 1 || !sessionIDPattern.MatchString(sessions[0]) {
			return "", errors.New("invalid_mcp_endpoint")
		}
	}
	return c.endpointURL(expectedSuffix, ref.RawQuery), nil
}

func (c *Client) postJSON(ctx context.Context, targetURL string, payload any, secret, sessionID string) ([]rpcResponse, http.Header, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	observability.InjectHTTP(req)
	c.applyAuthHeaders(req, secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sessionID != "" {
		req.Header.Set("mcp-session-id", sessionID)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, errors.New("zhihu upstream request failed")
	}
	defer resp.Body.Close()
	if err := mapHTTPStatus(resp.StatusCode, "mcp_post"); err != nil {
		return nil, nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(raw) > maxResponseBytes {
		return nil, nil, errors.New("invalid zhihu upstream response")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, resp.Header, nil
	}
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(contentType, "text/event-stream") || bytes.HasPrefix(raw, []byte("event:")) || bytes.HasPrefix(raw, []byte("data:")) {
		return parseSSEPayloads(raw), resp.Header, nil
	}
	var one rpcResponse
	if err := json.Unmarshal(raw, &one); err != nil {
		return nil, resp.Header, errors.New("invalid zhihu upstream response")
	}
	return []rpcResponse{one}, resp.Header, nil
}

func mapHTTPStatus(code int, prefix string) error {
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return ErrNotAuthorized
	case code == http.StatusTooManyRequests:
		return ErrBusy
	case code < 200 || code >= 300:
		return fmt.Errorf("%s_%d", prefix, code)
	default:
		return nil
	}
}

func rpcRequest(id int, method string, params any) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
}

func matchesRPCID(raw any, target int) bool {
	if num, ok := raw.(float64); ok {
		return int(num) == target
	}
	return false
}

func extractRPCResult(responses []rpcResponse, id int) (json.RawMessage, error) {
	for _, msg := range responses {
		if !matchesRPCID(msg.ID, id) {
			continue
		}
		if len(msg.Error) > 0 && string(bytes.TrimSpace(msg.Error)) != "null" {
			return nil, errors.New("mcp_tool_error")
		}
		if len(msg.Result) > 0 && string(bytes.TrimSpace(msg.Result)) != "null" {
			return msg.Result, nil
		}
		encoded, _ := json.Marshal(msg)
		return encoded, nil
	}
	return nil, errors.New("missing mcp response")
}

func awaitRPCResponse(ctx context.Context, id int, inline []rpcResponse, rpcCh <-chan rpcResponse, errCh <-chan error) (json.RawMessage, error) {
	if len(inline) > 0 {
		if result, err := extractRPCResult(inline, id); err == nil || err.Error() == "mcp_tool_error" {
			return result, err
		}
	}
	for {
		select {
		case msg := <-rpcCh:
			if !matchesRPCID(msg.ID, id) {
				continue
			}
			if len(msg.Error) > 0 && string(bytes.TrimSpace(msg.Error)) != "null" {
				return nil, errors.New("mcp_tool_error")
			}
			if len(msg.Result) > 0 && string(bytes.TrimSpace(msg.Result)) != "null" {
				return msg.Result, nil
			}
			encoded, _ := json.Marshal(msg)
			return encoded, nil
		case err := <-errCh:
			if err == nil {
				err = errors.New("mcp_stream_closed")
			}
			return nil, err
		case <-ctx.Done():
			return nil, errors.New("mcp_timeout")
		}
	}
}

func parseSSEPayloads(raw []byte) []rpcResponse {
	var events []rpcResponse
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var dataLines []string
	flush := func() {
		if len(dataLines) == 0 {
			return
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = nil
		var msg rpcResponse
		if json.Unmarshal([]byte(payload), &msg) == nil {
			events = append(events, msg)
		}
	}
	for _, line := range lines {
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	flush()
	return events
}

func readSSEEvents(r io.Reader, endpointCh chan<- string, rpcCh chan<- rpcResponse, errCh chan<- error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxResponseBytes)
	var eventName string
	var dataLines []string
	endpointSent := false
	flush := func() {
		if len(dataLines) == 0 {
			eventName = ""
			return
		}
		data := strings.Join(dataLines, "\n")
		name := eventName
		if name == "" {
			name = "message"
		}
		eventName = ""
		dataLines = nil
		if name == "endpoint" && !endpointSent {
			endpointSent = true
			endpointCh <- data
			return
		}
		var msg rpcResponse
		if json.Unmarshal([]byte(data), &msg) == nil {
			rpcCh <- msg
		}
	}
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	flush()
	if err := scanner.Err(); err != nil {
		errCh <- err
		return
	}
	errCh <- errors.New("mcp_stream_closed")
}

func redactOutput(text string, candidates ...string) string {
	for _, candidate := range candidates {
		if candidate != "" {
			text = strings.ReplaceAll(text, candidate, "[REDACTED]")
		}
	}
	text = bearerSecretPattern.ReplaceAllString(text, "Bearer [REDACTED]")
	text = kvSecretPattern.ReplaceAllString(text, `$1$2[REDACTED]`)
	return text
}
