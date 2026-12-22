package toolworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"tugantry/backend/internal/observability"
)

const MaxResponseBytes = 8 * 1024 * 1024

var ErrBusy = errors.New("tool worker busy")
var ErrUnavailable = errors.New("tool worker unavailable")

var workerErrorCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,95}$`)

// WorkerError preserves only the bounded, machine-readable error code returned
// by a trusted worker. Response details are intentionally discarded because
// they may contain upstream credentials or business data.
type WorkerError struct {
	StatusCode int
	Code       string
}

func (e *WorkerError) Error() string {
	return fmt.Sprintf("tool worker request failed with status %d", e.StatusCode)
}

func ErrorCode(err error) string {
	var workerErr *WorkerError
	if errors.As(err, &workerErr) {
		return workerErr.Code
	}
	return ""
}

func ErrorStatusCode(err error) int {
	var workerErr *WorkerError
	if errors.As(err, &workerErr) {
		return workerErr.StatusCode
	}
	return 0
}

type Request struct {
	Principal   string            `json:"principal"`
	Argv        []string          `json:"argv"`
	Environment map[string]string `json:"environment,omitempty"`
}

type FilePayload struct {
	Name       string `json:"name"`
	SHA256     string `json:"sha256"`
	DataBase64 string `json:"dataBase64"`
	StageID    string `json:"stageId,omitempty"`
}

// FileRequest is reserved for reviewed Backend-to-Worker operations. Keeping
// it separate from Request makes Runtime-facing JSON decoders reject file
// content before command policy evaluation.
type FileRequest struct {
	Principal string      `json:"principal"`
	Argv      []string    `json:"argv"`
	File      FilePayload `json:"file"`
}

type Result struct {
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

type Client struct {
	url, token string
	http       *http.Client
}

func NewClient(url, token string, timeout time.Duration) *Client {
	return &Client{
		url:   strings.TrimRight(url, "/"),
		token: token,
		http:  &http.Client{Timeout: timeout},
	}
}

func (c *Client) Enabled() bool {
	return c != nil && c.url != "" && len(c.token) >= 32
}

type credentialContextKey struct{}
type pluginCredentialsContextKey struct{}
type actorContextKey struct{}
type delegatedTokenContextKey struct{}

// ActorContext identifies the verified end-user on trusted server-to-worker requests.
type ActorContext struct {
	Username string
	Email    string
	Subject  string
}

// WithCredential attaches a Backend-resolved upstream credential to ctx.
// Untrusted HTTP callers cannot forge Go context values.
func WithCredential(ctx context.Context, credential string) context.Context {
	return context.WithValue(ctx, credentialContextKey{}, strings.TrimSpace(credential))
}

// WithPluginCredentials attaches a Backend-resolved JSON credential bundle (and optional
// primary scalar credential) to ctx for delivery to an external plugin worker.
func WithPluginCredentials(ctx context.Context, credentialsJSON, primarySecret string) context.Context {
	trimmedJSON := strings.TrimSpace(credentialsJSON)
	if trimmedJSON != "" {
		ctx = context.WithValue(ctx, pluginCredentialsContextKey{}, trimmedJSON)
	}
	if strings.TrimSpace(primarySecret) != "" && credentialFromContext(ctx) == "" {
		ctx = WithCredential(ctx, primarySecret)
	}
	return ctx
}

// WithActorContext attaches trusted Backend-resolved actor identity metadata to ctx.
func WithActorContext(ctx context.Context, actor ActorContext) context.Context {
	cleaned := ActorContext{
		Username: strings.TrimSpace(actor.Username),
		Email:    strings.TrimSpace(actor.Email),
		Subject:  strings.TrimSpace(actor.Subject),
	}
	if cleaned.Username == "" && cleaned.Email == "" && cleaned.Subject == "" {
		return ctx
	}
	return context.WithValue(ctx, actorContextKey{}, cleaned)
}

// WithDelegatedToken attaches a short-lived audience-scoped OIDC token to ctx.
func WithDelegatedToken(ctx context.Context, token string) context.Context {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, delegatedTokenContextKey{}, trimmed)
}

func actorFromContext(ctx context.Context) ActorContext {
	if ctx == nil {
		return ActorContext{}
	}
	value, _ := ctx.Value(actorContextKey{}).(ActorContext)
	return value
}

func delegatedTokenFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(delegatedTokenContextKey{}).(string)
	return strings.TrimSpace(value)
}

func credentialFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(credentialContextKey{}).(string)
	return strings.TrimSpace(value)
}

func pluginCredentialsFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(pluginCredentialsContextKey{}).(string)
	return strings.TrimSpace(value)
}

func (c *Client) Execute(ctx context.Context, input Request) (Result, error) {
	return c.execute(ctx, input)
}

func (c *Client) ExecuteFile(ctx context.Context, input FileRequest) (Result, error) {
	return c.execute(ctx, input)
}

func (c *Client) execute(ctx context.Context, input any) (Result, error) {
	var result Result
	if !c.Enabled() {
		return result, ErrUnavailable
	}
	body, err := json.Marshal(input)
	if err != nil {
		return result, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/v1/execute", bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	// The budget is derived exclusively from the authenticated Backend context,
	// never from a Runtime/model JSON field or an incoming HTTP header.
	if file, ok := input.(FileRequest); ok && len(file.Argv) >= 3 && strings.Join(file.Argv[:2], " ") == "tugantry file" {
		budgetMs := int64(50000)
		if deadline, hasDeadline := ctx.Deadline(); hasDeadline {
			budgetMs = min(budgetMs, time.Until(deadline).Milliseconds()-5000)
		}
		if budgetMs <= 0 {
			return result, &WorkerError{StatusCode: http.StatusGatewayTimeout, Code: "wecom_media_upload_failed"}
		}
		req.Header.Set("X-TuGantry-Wecom-Budget-Ms", strconv.FormatInt(budgetMs, 10))
	}
	observability.InjectHTTP(req)
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	if cred := credentialFromContext(ctx); cred != "" {
		req.Header.Set("X-TuGantry-Upstream-Credential", cred)
	}
	if credsJSON := pluginCredentialsFromContext(ctx); credsJSON != "" {
		req.Header.Set("X-TuGantry-Plugin-Credentials", credsJSON)
	}
	if actor := actorFromContext(ctx); actor.Username != "" || actor.Email != "" || actor.Subject != "" {
		if actor.Username != "" {
			req.Header.Set("X-TuGantry-Actor-Username", actor.Username)
		}
		if actor.Email != "" {
			req.Header.Set("X-TuGantry-Actor-Email", actor.Email)
		}
		if actor.Subject != "" {
			req.Header.Set("X-TuGantry-Actor-Subject", actor.Subject)
		}
	}
	if delegated := delegatedTokenFromContext(ctx); delegated != "" {
		req.Header.Set("X-TuGantry-Delegated-Token", delegated)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return result, ErrBusy
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure)
		if !workerErrorCodePattern.MatchString(failure.Error) {
			failure.Error = ""
		}
		return result, &WorkerError{StatusCode: resp.StatusCode, Code: failure.Error}
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, MaxResponseBytes+1)).Decode(&result); err != nil {
		return result, fmt.Errorf("decode tool worker response: %w", err)
	}
	return result, nil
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
	var payload struct {
		EnvConfigured bool `json:"envConfigured"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&payload)
	return payload.EnvConfigured, true
}
