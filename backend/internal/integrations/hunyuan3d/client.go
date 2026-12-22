package hunyuan3d

import (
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

	"tugantry/backend/internal/netguard"
	"tugantry/backend/internal/observability"
)

const (
	DefaultBaseURL       = "https://api.ai3d.cloud.tencent.com"
	defaultMaxConcurrent = 4
	defaultTimeout       = 2 * time.Minute
	maxResponseBytes     = 2 * 1024 * 1024
)

var (
	ErrBusy          = errors.New("hunyuan 3d busy")
	ErrResultUnknown = errors.New("hunyuan 3d result unknown")
	ErrNotAuthorized = errors.New("hunyuan_3d_not_authorized")
)

var (
	opaqueIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	safeTypePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`)
	safeCodePattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
)

type Config struct {
	BaseURL       string
	GatewayKey    string
	EgressKey     string
	APIKey        string
	AllowPrivate  bool
	Timeout       time.Duration
	MaxConcurrent int
}

type Client struct {
	baseURL    *url.URL
	gatewayKey string
	egressKey  string
	apiKey     string
	http       *http.Client
	slots      chan struct{}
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
		baseURL:    parsed,
		gatewayKey: strings.TrimSpace(cfg.GatewayKey),
		egressKey:  strings.TrimSpace(cfg.EgressKey),
		apiKey:     strings.TrimSpace(cfg.APIKey),
		http:       netguard.NewHTTPClient(cfg.AllowPrivate, timeout),
		slots:      make(chan struct{}, maxConcurrent),
	}
}

func (c *Client) Enabled() bool {
	return c != nil && c.baseURL != nil
}

func (c *Client) EnvConfigured() bool {
	return c != nil && (c.apiKey != "" || c.gatewayKey != "")
}

func (c *Client) GatewayConfigured() bool {
	return c != nil && c.gatewayKey != ""
}

type credentialContextKey struct{}

// WithCredential attaches a Backend-resolved Hunyuan 3D API key to ctx.
func WithCredential(ctx context.Context, apiKey string) context.Context {
	return context.WithValue(ctx, credentialContextKey{}, strings.TrimSpace(apiKey))
}

func credentialFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value, _ := ctx.Value(credentialContextKey{}).(string)
	return strings.TrimSpace(value)
}

func (c *Client) Execute(ctx context.Context, _ string, action string, payload any) (json.RawMessage, error) {
	if !c.Enabled() {
		return nil, errors.New("hunyuan 3d unavailable")
	}
	effectiveKey := credentialFromContext(ctx)
	if effectiveKey == "" {
		effectiveKey = c.apiKey
	}
	if effectiveKey == "" && c.gatewayKey == "" {
		return nil, ErrNotAuthorized
	}

	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	default:
		return nil, ErrBusy
	}

	switch action {
	case "model.generate":
		return c.generateModel(ctx, effectiveKey, payload)
	case "model.status":
		return c.queryModel(ctx, effectiveKey, payload)
	default:
		return nil, errors.New("unsupported hunyuan 3d action")
	}
}

type generateRequest struct {
	Mode         string `json:"mode"`
	Prompt       string `json:"prompt"`
	ImageBase64  string `json:"imageBase64"`
	ImageMime    string `json:"imageMime"`
	ImageSHA256  string `json:"imageSha256"`
	ImageName    string `json:"imageName"`
	Model        string `json:"model"`
	GenerateType string `json:"generateType"`
	ResultFormat string `json:"resultFormat"`
	EnablePBR    bool   `json:"enablePbr"`
	FaceCount    int64  `json:"faceCount"`
}

func (c *Client) generateModel(ctx context.Context, apiKey string, payload any) (json.RawMessage, error) {
	var in generateRequest
	if err := decodePayload(payload, &in); err != nil {
		return nil, errors.New("invalid hunyuan 3d payload")
	}
	in.Prompt = strings.TrimSpace(in.Prompt)
	in.ImageBase64 = strings.TrimSpace(in.ImageBase64)
	in.ImageMime = strings.TrimSpace(in.ImageMime)
	if (in.Prompt == "") == (in.ImageBase64 == "") {
		return nil, errors.New("invalid hunyuan 3d input")
	}
	attachmentID, imageSHA256, imageName := "", "", ""
	if in.ImageBase64 != "" {
		attachmentID = "attachment_1"
		imageSHA256 = strings.TrimSpace(in.ImageSHA256)
		if imageSHA256 == "" {
			imageSHA256 = strings.Repeat("0", 64)
		}
		imageName = strings.TrimSpace(in.ImageName)
		if imageName == "" {
			imageName = "input.png"
		}
	}
	validated, _, _, err := Validate(Payload{
		Mode:         in.Mode,
		Prompt:       in.Prompt,
		Model:        in.Model,
		GenerateType: in.GenerateType,
		ResultFormat: in.ResultFormat,
		EnablePBR:    in.EnablePBR,
		FaceCount:    in.FaceCount,
		AttachmentID: attachmentID,
		ImageSHA256:  imageSHA256,
		ImageName:    imageName,
	})
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"EnablePBR":    validated.EnablePBR,
		"Model":        validated.Model,
		"GenerateType": validated.GenerateType,
		"FaceCount":    validated.FaceCount,
	}
	if in.Prompt != "" {
		body["Prompt"] = validated.Prompt
	} else {
		switch in.ImageMime {
		case "image/png", "image/jpeg", "image/webp":
		default:
			return nil, errors.New("invalid hunyuan 3d image mime")
		}
		body["ImageUrl"] = map[string]string{
			"Url": "data:" + in.ImageMime + ";base64," + in.ImageBase64,
		}
	}
	if validated.ResultFormat != "" {
		body["ResultFormat"] = validated.ResultFormat
	}

	raw, err := c.doTencent(ctx, "/v1/ai3d/submit", body, apiKey, true)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Response struct {
			JobId     string `json:"JobId"`
			RequestId string `json:"RequestId"`
			Error     *struct {
				Code string `json:"Code"`
			} `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, ErrResultUnknown
	}
	if parsed.Response.Error != nil {
		return nil, mapTencentError(parsed.Response.Error.Code)
	}
	jobID := strings.TrimSpace(parsed.Response.JobId)
	if !opaqueIDPattern.MatchString(jobID) {
		return nil, ErrResultUnknown
	}
	outMap := map[string]any{
		"jobId":  jobID,
		"mode":   validated.Mode,
		"status": "WAIT",
	}
	if reqID := sanitizeOpaque(parsed.Response.RequestId); reqID != "" {
		outMap["requestId"] = reqID
	}
	out, _ := json.Marshal(outMap)
	return out, nil
}

func (c *Client) queryModel(ctx context.Context, apiKey string, payload any) (json.RawMessage, error) {
	var in struct {
		JobID string `json:"jobId"`
	}
	if err := decodePayload(payload, &in); err != nil {
		return nil, errors.New("invalid hunyuan 3d status payload")
	}
	jobID := strings.TrimSpace(in.JobID)
	if !opaqueIDPattern.MatchString(jobID) {
		return nil, errors.New("invalid jobId")
	}
	raw, err := c.doTencent(ctx, "/v1/ai3d/query", map[string]string{"JobId": jobID}, apiKey, false)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Response struct {
			Status    string `json:"Status"`
			RequestId string `json:"RequestId"`
			ErrorCode string `json:"ErrorCode"`
			Error     *struct {
				Code string `json:"Code"`
			} `json:"Error"`
			ResultFile3Ds []struct {
				Type            string `json:"Type"`
				Url             string `json:"Url"`
				PreviewImageUrl string `json:"PreviewImageUrl"`
			} `json:"ResultFile3Ds"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, errors.New("invalid hunyuan 3d response")
	}
	if parsed.Response.Error != nil {
		return nil, mapTencentError(parsed.Response.Error.Code)
	}
	status := strings.ToUpper(strings.TrimSpace(parsed.Response.Status))
	switch status {
	case "WAIT", "RUN", "DONE", "FAIL":
	default:
		return nil, errors.New("invalid hunyuan 3d status")
	}
	files := make([]map[string]string, 0)
	if status == "DONE" {
		for _, item := range parsed.Response.ResultFile3Ds {
			fileURL := strings.TrimSpace(item.Url)
			if !validHTTPSURL(fileURL) {
				continue
			}
			fileType := strings.ToUpper(strings.TrimSpace(item.Type))
			if !safeTypePattern.MatchString(fileType) {
				fileType = "FILE"
			}
			entry := map[string]string{
				"type": fileType,
				"url":  fileURL,
			}
			if preview := strings.TrimSpace(item.PreviewImageUrl); validHTTPSURL(preview) {
				entry["previewImageUrl"] = preview
			}
			files = append(files, entry)
		}
	}
	outMap := map[string]any{
		"jobId":  jobID,
		"status": status,
		"files":  files,
	}
	if reqID := sanitizeOpaque(parsed.Response.RequestId); reqID != "" {
		outMap["requestId"] = reqID
	}
	if status == "FAIL" {
		code := strings.TrimSpace(parsed.Response.ErrorCode)
		if !safeCodePattern.MatchString(code) {
			code = "generation_failed"
		}
		outMap["errorCode"] = code
	}
	out, _ := json.Marshal(outMap)
	return out, nil
}

func (c *Client) doTencent(ctx context.Context, relPath string, payload any, apiKey string, unknownOnFault bool) ([]byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	target := c.endpointURL(relPath)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	observability.InjectHTTP(req)
	// Tencent Cloud AI3D uses raw API key in Authorization without a Bearer prefix.
	if apiKey != "" {
		req.Header.Set("Authorization", apiKey)
	}
	if gwKey := netguard.ResolveGatewayAPIKey(c.baseURL, DefaultBaseURL, c.gatewayKey, c.egressKey); gwKey != "" {
		req.Header.Set("apikey", gwKey)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		if unknownOnFault {
			return nil, ErrResultUnknown
		}
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(raw) > maxResponseBytes {
		if unknownOnFault {
			return nil, ErrResultUnknown
		}
		return nil, errors.New("invalid hunyuan 3d response")
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrNotAuthorized
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, ErrBusy
	case resp.StatusCode >= 500:
		if unknownOnFault {
			return nil, ErrResultUnknown
		}
		return nil, errors.New("hunyuan 3d upstream unavailable")
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return nil, errors.New("hunyuan 3d rejected request")
	}
	if !json.Valid(raw) {
		if unknownOnFault {
			return nil, ErrResultUnknown
		}
		return nil, errors.New("invalid hunyuan 3d response")
	}
	return raw, nil
}

func mapTencentError(code string) error {
	switch {
	case strings.Contains(code, "LimitExceeded"):
		return ErrBusy
	case strings.Contains(code, "AuthFailure") || strings.Contains(code, "Unauthorized"):
		return ErrNotAuthorized
	default:
		return errors.New("hunyuan 3d upstream rejected")
	}
}

func (c *Client) endpointURL(relPath string) string {
	cloned := *c.baseURL
	cloned.Path = strings.TrimRight(c.baseURL.Path, "/") + relPath
	cloned.RawQuery = ""
	cloned.Fragment = ""
	return cloned.String()
}

func decodePayload(in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func validHTTPSURL(raw string) bool {
	if raw == "" || len(raw) > 4096 {
		return false
	}
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil
}

func sanitizeOpaque(value string) string {
	trimmed := strings.TrimSpace(value)
	if opaqueIDPattern.MatchString(trimmed) {
		return trimmed
	}
	return ""
}
