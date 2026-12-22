// Package tencentsearch exposes only Tencent WSA's reviewed SearchPro capability.
package tencentsearch

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"tugantry/backend/internal/integration"
	"tugantry/backend/internal/netguard"
)

const (
	DefaultBaseURL = "https://api.wsa.cloud.tencent.com"
	Endpoint       = DefaultBaseURL + "/Mcp"
)
const maxResponse = 2 << 20

var ErrInvalid = errors.New("invalid_web_search_arguments")
var ErrUnavailable = errors.New("web_search_unavailable")
var ErrBusy = errors.New("web_search_busy")
var ErrUnauthorized = errors.New("web_search_not_authorized")
var ErrUpstream = errors.New("web_search_upstream_failed")
var ErrTimeout = errors.New("web_search_timeout")
var keyPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{20,256}$`)
var sitePattern = regexp.MustCompile(`^(?:[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?\.)+[a-zA-Z]{2,63}$`)
var freshnessPattern = regexp.MustCompile(`^(?:d(?:[1-9]|[12][0-9]|30)|m(?:[1-9]|1[0-2])|y[1-5])$`)

type Input struct {
	Query     string `json:"Query"`
	Site      string `json:"Site,omitempty"`
	Freshness string `json:"Freshness,omitempty"`
}

func Operations() []integration.Operation {
	return []integration.Operation{{Provider: "tencent-web-search", Name: "search", Risk: integration.RiskRead, Transport: integration.TransportMCP, RequiresCredential: true}}
}

func Validate(input Input) (Input, error) {
	input.Query = strings.TrimSpace(input.Query)
	if input.Query == "" || len(input.Query) > 1500 || !utf8.ValidString(input.Query) || strings.ContainsFunc(input.Query, unicode.IsControl) {
		return input, ErrInvalid
	}
	if input.Site != "" && (len(input.Site) > 253 || !sitePattern.MatchString(input.Site)) {
		return input, ErrInvalid
	}
	if input.Freshness != "" && !freshnessPattern.MatchString(input.Freshness) {
		return input, ErrInvalid
	}
	// Standard edition controls its own result count (~5–20). Cnt and Industry
	// are premium-only and deliberately absent from the serialized input.
	return input, nil
}

func ValidKey(key string) bool { return keyPattern.MatchString(key) }

// ParseKey accepts a raw key or Tencent console's two-line export, never
// including the supplied text in an error. Reject duplicate/unknown labels.
func ParseKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if ValidKey(key) {
		return key, nil
	}
	if len(raw) > 4096 {
		return "", ErrUnauthorized
	}
	key = ""
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "API KEY:") && key == "" {
			key = strings.TrimSpace(strings.TrimPrefix(line, "API KEY:"))
		} else if !strings.HasPrefix(line, "KeyName:") {
			return "", ErrUnauthorized
		}
	}
	if !ValidKey(key) {
		return "", ErrUnauthorized
	}
	return key, nil
}

type Config struct {
	BaseURL       string
	GatewayKey    string
	EgressKey     string
	Key           string
	AllowPrivate  bool
	Timeout       time.Duration
	MaxConcurrent int
}

type Client struct {
	baseURL    *url.URL
	endpoint   string
	gatewayKey string
	egressKey  string
	key        string
	http       *http.Client
	slots      chan struct{}
}

func New(key string) *Client {
	return NewWithConfig(Config{Key: key})
}

func NewWithConfig(cfg Config) *Client {
	key := strings.TrimSpace(cfg.Key)
	gatewayKey := strings.TrimSpace(cfg.GatewayKey)
	egressKey := strings.TrimSpace(cfg.EgressKey)
	if key != "" && !ValidKey(key) {
		return nil
	}
	if key == "" && gatewayKey == "" {
		return nil
	}
	parsed := netguard.ParseIntegrationBaseURL(cfg.BaseURL, DefaultBaseURL, cfg.AllowPrivate)
	if parsed == nil {
		return nil
	}
	cloned := *parsed
	cloned.Path = strings.TrimRight(parsed.Path, "/") + "/Mcp"
	cloned.RawQuery = ""
	cloned.Fragment = ""
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	maxConcurrent := cfg.MaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = 2
	}
	return &Client{
		baseURL:    parsed,
		endpoint:   cloned.String(),
		gatewayKey: gatewayKey,
		egressKey:  egressKey,
		key:        key,
		slots:      make(chan struct{}, maxConcurrent),
		http:       netguard.NewHTTPClient(cfg.AllowPrivate, timeout),
	}
}

func (c *Client) Enabled() bool {
	return c != nil && c.baseURL != nil
}

func (c *Client) EnvConfigured() bool {
	return c != nil && (c.key != "" || c.gatewayKey != "")
}

func (c *Client) GatewayConfigured() bool {
	return c != nil && c.gatewayKey != ""
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

func (c *Client) Search(ctx context.Context, input Input) (json.RawMessage, error) {
	input, err := Validate(input)
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, ErrUnavailable
	}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	default:
		return nil, ErrBusy
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Session identifiers are request-local and never returned to the caller.
	init, session, err := c.send(ctx, "", 1, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "tugantry", "version": "1.0.0"}})
	if err != nil {
		return nil, err
	}
	var initialized struct {
		Protocol string `json:"protocolVersion"`
	}
	if json.Unmarshal(init, &initialized) != nil || initialized.Protocol != "2025-06-18" {
		return nil, ErrUpstream
	}
	if _, _, err = c.send(ctx, session, 0, "notifications/initialized", nil); err != nil {
		return nil, err
	}
	result, _, err := c.send(ctx, session, 2, "tools/call", map[string]any{"name": "SearchPro", "arguments": input})
	if err != nil {
		return nil, err
	}
	var envelope struct {
		IsError bool `json:"isError"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
	}
	if json.Unmarshal(result, &envelope) != nil || envelope.IsError || (len(envelope.Content) == 0 && len(envelope.Structured) == 0) {
		return nil, ErrUpstream
	}
	// Do not pass arbitrary MCP resources, tool requests or response headers through.
	texts := []map[string]string{}
	secrets := []string{c.key, c.gatewayKey, c.egressKey}
	for _, item := range envelope.Content {
		if item.Type == "text" {
			texts = append(texts, map[string]string{"type": "text", "text": redactSecrets(item.Text, secrets)})
		}
	}
	body, _ := json.Marshal(map[string]any{"content": texts, "structuredContent": envelope.Structured})
	for _, secret := range secrets {
		if secret != "" {
			body = bytes.ReplaceAll(body, []byte(secret), []byte("[REDACTED]"))
		}
	}
	return json.RawMessage(body), nil
}

func redactSecrets(text string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[REDACTED]")
		}
	}
	return text
}

func (c *Client) send(ctx context.Context, session string, id int, method string, params any) (json.RawMessage, string, error) {
	payload := map[string]any{"jsonrpc": "2.0", "method": method}
	if id != 0 {
		payload["id"] = id
	}
	if params != nil {
		payload["params"] = params
	}
	data, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, "", ErrUpstream
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	if gwKey := netguard.ResolveGatewayAPIKey(c.baseURL, DefaultBaseURL, c.gatewayKey, c.egressKey); gwKey != "" {
		req.Header.Set("apikey", gwKey)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if method != "initialize" {
		req.Header.Set("MCP-Protocol-Version", "2025-06-18")
	}
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return nil, "", ErrTimeout
		}
		return nil, "", ErrUpstream
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return nil, "", ErrUnauthorized
	case 429:
		return nil, "", ErrBusy
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, "", ErrUpstream
	}
	next := res.Header.Get("Mcp-Session-Id")
	if len(next) > 512 || strings.ContainsFunc(next, unicode.IsControl) {
		return nil, "", ErrUpstream
	}
	if id == 0 {
		return nil, next, nil
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil || len(body) > maxResponse {
		return nil, "", ErrUpstream
	}
	var result rpcResponse
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		scanner := bufio.NewScanner(bytes.NewReader(body))
		scanner.Buffer(make([]byte, 4096), maxResponse)
		var event strings.Builder
		found := false
		decode := func() {
			var item rpcResponse
			if json.Unmarshal([]byte(event.String()), &item) == nil && item.ID == id {
				result = item
				found = true
			}
			event.Reset()
		}
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				decode()
			} else if strings.HasPrefix(line, "data:") {
				event.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
				event.WriteByte('\n')
			}
		}
		decode()
		if scanner.Err() != nil || !found {
			return nil, "", ErrUpstream
		}
	} else if json.Unmarshal(body, &result) != nil {
		return nil, "", ErrUpstream
	}
	if result.JSONRPC != "2.0" || result.ID != id || (len(result.Error) > 0 && string(result.Error) != "null") || len(result.Result) == 0 || string(result.Result) == "null" {
		return nil, "", ErrUpstream
	}
	return result.Result, next, nil
}
