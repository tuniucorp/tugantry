package ocr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"tugantry/backend/internal/workerhttp"
)

var ErrNotAuthorized = errors.New("tencent_ocr_not_authorized")

const maxResponseBytes = 16 * 1024 * 1024

type Client struct {
	http *workerhttp.Client
}

type Request struct {
	Mode        string `json:"mode"`
	PDFPage     int    `json:"pdfPage,omitempty"`
	ImageBase64 string `json:"imageBase64"`
}

func NewClient(url, token string, timeout time.Duration) *Client {
	return &Client{http: workerhttp.New(url, token, timeout)}
}

func (c *Client) Enabled() bool { return c != nil && c.http.Enabled() }

type Credentials struct {
	SecretID  string
	SecretKey string
	Region    string
}

type credentialsContextKey struct{}

// WithCredentials attaches Backend-resolved Tencent OCR credentials to ctx.
func WithCredentials(ctx context.Context, creds Credentials) context.Context {
	return context.WithValue(ctx, credentialsContextKey{}, Credentials{
		SecretID:  strings.TrimSpace(creds.SecretID),
		SecretKey: strings.TrimSpace(creds.SecretKey),
		Region:    strings.TrimSpace(creds.Region),
	})
}

func credentialsFromContext(ctx context.Context) (Credentials, bool) {
	if ctx == nil {
		return Credentials{}, false
	}
	creds, ok := ctx.Value(credentialsContextKey{}).(Credentials)
	return creds, ok && creds.SecretID != "" && creds.SecretKey != ""
}

func (c *Client) Recognize(ctx context.Context, input Request) (json.RawMessage, error) {
	if c == nil {
		return nil, fmt.Errorf("OCR adapter unavailable")
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	headers := map[string]string{}
	if creds, ok := credentialsFromContext(ctx); ok {
		headers["X-TuGantry-OCR-Secret-Id"] = creds.SecretID
		headers["X-TuGantry-OCR-Secret-Key"] = creds.SecretKey
		if creds.Region != "" {
			headers["X-TuGantry-OCR-Region"] = creds.Region
		}
	}
	body, err := c.http.Post(ctx, workerhttp.PostOptions{
		Path:           "/v1/recognize",
		ContentType:    "application/json",
		Headers:        headers,
		Body:           payload,
		MaxOutputBytes: maxResponseBytes,
		WorkerName:     "OCR adapter",
		ErrForbidden:   ErrNotAuthorized,
		RequireJSON:    true,
	})
	if err != nil {
		return nil, err
	}
	return json.RawMessage(body), nil
}

// WorkerStatus queries an authenticated worker /v1/status endpoint for env readiness.
func (c *Client) WorkerStatus(ctx context.Context) (envConfigured bool, reachable bool) {
	if c == nil {
		return false, false
	}
	return c.http.WorkerStatus(ctx)
}
