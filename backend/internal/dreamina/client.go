package dreamina

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"tugantry/backend/internal/observability"
)

type Client struct {
	url, token string
	http       *http.Client
}
type Result struct {
	Status int
	Body   []byte
}

func NewClient(url, token string, timeout time.Duration) *Client {
	return &Client{url: strings.TrimRight(url, "/"), token: token, http: &http.Client{Timeout: timeout}}
}

func (c *Client) Enabled() bool { return c != nil && c.url != "" && len(c.token) >= 32 }

type sessionContextKey struct{}

// WithSessionID attaches a Backend-resolved Dreamina session ID to ctx.
func WithSessionID(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, strings.TrimSpace(sessionID))
}

func sessionIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(sessionContextKey{}).(string)
	return strings.TrimSpace(value)
}

func (c *Client) Execute(ctx context.Context, requestID string, argv []string) (Result, error) {
	if !c.Enabled() {
		return Result{}, fmt.Errorf("dreamina adapter unavailable")
	}
	payload, _ := json.Marshal(map[string]any{"requestId": requestID, "argv": argv})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/v1/execute", bytes.NewReader(payload))
	if err != nil {
		return Result{}, err
	}
	observability.InjectHTTP(req)
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	if sessionID := sessionIDFromContext(ctx); sessionID != "" {
		req.Header.Set("X-TuGantry-Dreamina-Session", sessionID)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024+1))
	if err != nil {
		return Result{}, err
	}
	if len(body) > 1024*1024 {
		return Result{}, fmt.Errorf("dreamina adapter response too large")
	}
	return Result{Status: resp.StatusCode, Body: body}, nil
}

// WorkerStatus queries an authenticated worker /v1/status endpoint for env readiness.
func (c *Client) WorkerStatus(ctx context.Context) (envConfigured bool, reachable bool) {
	if !c.Enabled() {
		return false, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"/v1/status", nil)
	if err != nil {
		return false, false
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return false, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, false
	}
	var status struct {
		EnvConfigured bool `json:"envConfigured"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&status)
	return status.EnvConfigured, true
}
