package xhsworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"tugantry/backend/internal/observability"
)

const MaxResponseBytes = 4 * 1024 * 1024

var ErrBusy = errors.New("xiaohongshu worker busy")
var ErrNotAuthorized = errors.New("xiaohongshu authorization required")
var ErrInvalidAuthorization = errors.New("xiaohongshu authorization invalid")
var ErrAuthorizationNotFound = errors.New("xiaohongshu authorization not found")
var ErrVerificationChanged = errors.New("xiaohongshu verification changed")
var attemptIDPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

func ValidAttemptID(value string) bool { return attemptIDPattern.MatchString(value) }

type Client struct {
	url, token string
	http       *http.Client
}

type AuthStatus struct {
	SMSDispatch     *SMSDispatch     `json:"smsDispatch,omitempty"`
	AttemptID       string           `json:"attemptId,omitempty"`
	AuthorizationID string           `json:"authorizationId,omitempty"`
	State           string           `json:"state"`
	QRImage         string           `json:"qrImage,omitempty"`
	ExpiresAt       string           `json:"expiresAt,omitempty"`
	Error           string           `json:"error,omitempty"`
	Stage           string           `json:"stage,omitempty"`
	Bundle          string           `json:"bundle,omitempty"`
	Diagnostics     *AuthDiagnostics `json:"diagnostics,omitempty"`
}

// AuthDiagnostics is private Worker metadata. Never embed it in a browser DTO.
type AuthDiagnostics struct {
	Endpoint      string `json:"endpoint,omitempty"`
	HTTPStatus    *int   `json:"httpStatus,omitempty"`
	UpstreamCode  *int   `json:"upstreamCode,omitempty"`
	ExceptionType string `json:"exceptionType,omitempty"`
}

// Invalid optional metadata must not break compatibility with an older Worker
// or become an unbounded string in logs. Validate independently of Node/Python.
func (d *AuthDiagnostics) UnmarshalJSON(data []byte) error {
	*d = AuthDiagnostics{}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return nil
	}
	var endpoint, kind string
	_ = json.Unmarshal(fields["endpoint"], &endpoint)
	_ = json.Unmarshal(fields["exceptionType"], &kind)
	switch endpoint {
	case "qrcode_create", "qrcode_userinfo", "qrcode_status":
		d.Endpoint = endpoint
	}
	switch kind {
	case "BrowserQrLoginUnavailable", "NeedVerifyError", "SignatureError", "IpBlockedError", "XhsApiError", "TimeoutError", "AuthFailure", "ValueError", "TypeError", "KeyError", "unknown":
		d.ExceptionType = kind
	}
	var status int
	if json.Unmarshal(fields["httpStatus"], &status) == nil && status >= 100 && status <= 599 {
		d.HTTPStatus = &status
	}
	var code *int
	if json.Unmarshal(fields["upstreamCode"], &code) == nil && code != nil && *code >= -999_999_999 && *code <= 999_999_999 {
		d.UpstreamCode = code
	}
	return nil
}

type Attachment struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Base64 string `json:"base64"`
}

type ExecuteRequest struct {
	Principal   string       `json:"principal"`
	Bundle      string       `json:"bundle,omitempty"`
	Argv        []string     `json:"argv"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

type ExecuteResult struct {
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

func NewClient(url, token string, timeout time.Duration) *Client {
	return &Client{url: strings.TrimRight(url, "/"), token: token, http: &http.Client{Timeout: timeout}}
}

func (c *Client) Enabled() bool { return c != nil && c.url != "" && len(c.token) >= 32 }

func (c *Client) StartAuth(ctx context.Context, principal string) (AuthStatus, error) {
	return c.auth(ctx, "/v1/auth/start", principal, "")
}

func (c *Client) AuthStatus(ctx context.Context, principal, bundle string) (AuthStatus, error) {
	return c.auth(ctx, "/v1/auth/status", principal, bundle)
}

func (c *Client) AckAuth(ctx context.Context, principal, attemptID string, retainBundle bool) (AuthStatus, error) {
	var result AuthStatus
	if !ValidAttemptID(attemptID) {
		return result, fmt.Errorf("invalid xiaohongshu authorization attempt")
	}
	err := c.post(ctx, "/v1/auth/ack", map[string]any{
		"principal":    principal,
		"attemptId":    attemptID,
		"retainBundle": retainBundle,
	}, &result)
	return result, err
}

func (c *Client) auth(ctx context.Context, path, principal, bundle string) (AuthStatus, error) {
	var result AuthStatus
	err := c.post(ctx, path, map[string]string{"principal": principal, "bundle": bundle}, &result)
	return result, err
}

func (c *Client) Execute(ctx context.Context, input ExecuteRequest) (ExecuteResult, error) {
	var result ExecuteResult
	err := c.post(ctx, "/v1/execute", input, &result)
	return result, err
}

func (c *Client) post(ctx context.Context, path string, input, output any) error {
	if !c.Enabled() {
		return fmt.Errorf("xiaohongshu worker unavailable")
	}
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	observability.InjectHTTP(req)
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return ErrBusy
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure)
		switch failure.Error {
		case "verification_changed", "verification_unavailable":
			return ErrVerificationChanged
		case "authorization_not_found":
			return ErrAuthorizationNotFound
		case "not_authorized":
			return ErrNotAuthorized
		case "invalid_bundle":
			return ErrInvalidAuthorization
		}
		return fmt.Errorf("xiaohongshu worker request failed with status %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, MaxResponseBytes+1)).Decode(output)
}
