// Package workerhttp provides shared HTTP client helpers for isolated tool
// workers and adapters authenticated via short-lived or platform bearer tokens.
package workerhttp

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

// Client sends authenticated requests to an isolated worker service.
type Client struct {
	url   string
	token string
	http  *http.Client
}

// New constructs a Worker HTTP client with trimmed base URL and timeout.
func New(url, token string, timeout time.Duration) *Client {
	return &Client{
		url:   strings.TrimRight(url, "/"),
		token: token,
		http:  &http.Client{Timeout: timeout},
	}
}

// Enabled reports whether both endpoint URL and strong bearer token are configured.
func (c *Client) Enabled() bool {
	return c != nil && c.url != "" && len(c.token) >= 32
}

// PostOptions parameterizes a bounded POST call to a worker endpoint.
type PostOptions struct {
	Path           string
	ContentType    string
	Headers        map[string]string
	Body           []byte
	MaxOutputBytes int
	WorkerName     string
	ErrBusy        error
	ErrForbidden   error
	RequireJSON    bool
}

// Post executes an authenticated HTTP POST with OpenTelemetry trace propagation
// and bounded response reading.
func (c *Client) Post(ctx context.Context, opts PostOptions) ([]byte, error) {
	body, _, err := c.PostRaw(ctx, opts)
	return body, err
}

// PostRaw executes an authenticated HTTP POST and returns both the bounded
// response body and the response Content-Type header.
func (c *Client) PostRaw(ctx context.Context, opts PostOptions) ([]byte, string, error) {
	if !c.Enabled() {
		return nil, "", fmt.Errorf("%s unavailable", opts.WorkerName)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+opts.Path, bytes.NewReader(opts.Body))
	if err != nil {
		return nil, "", err
	}
	observability.InjectHTTP(req)
	req.Header.Set("Authorization", "Bearer "+c.token)
	if opts.ContentType != "" {
		req.Header.Set("Content-Type", opts.ContentType)
	}
	for k, v := range opts.Headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(opts.MaxOutputBytes)+1))
	if err != nil {
		return nil, "", err
	}
	if len(body) > opts.MaxOutputBytes {
		return nil, "", fmt.Errorf("%s response too large", opts.WorkerName)
	}
	if resp.StatusCode == http.StatusTooManyRequests && opts.ErrBusy != nil {
		return nil, "", opts.ErrBusy
	}
	if resp.StatusCode == http.StatusForbidden && opts.ErrForbidden != nil {
		return nil, "", opts.ErrForbidden
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("%s request failed with status %d", opts.WorkerName, resp.StatusCode)
	}
	if opts.RequireJSON && !json.Valid(body) {
		return nil, "", fmt.Errorf("%s request failed with status %d", opts.WorkerName, resp.StatusCode)
	}
	return body, resp.Header.Get("Content-Type"), nil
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
