package minimax

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"tugantry/backend/internal/netguard"
	"tugantry/backend/internal/observability"
)

const (
	DefaultBaseURL       = "https://api.minimaxi.com"
	defaultMaxConcurrent = 4
	defaultTimeout       = 2 * time.Minute
	maxResponseBytes     = 4 * 1024 * 1024
)

var (
	ErrBusy          = errors.New("minimax busy")
	ErrResultUnknown = errors.New("minimax result unknown")
	ErrNotAuthorized = errors.New("minimax_not_authorized")
)

var opaqueIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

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

// WithCredential attaches a Backend-resolved MiniMax API key to ctx.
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
		return nil, errors.New("minimax unavailable")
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
	case "image.generate":
		var img ImagePayload
		if err := decodePayload(payload, &img); err != nil {
			return nil, errors.New("invalid minimax image payload")
		}
		validated, _, _, err := ValidateImage(img)
		if err != nil {
			return nil, err
		}
		return c.generateImage(ctx, effectiveKey, validated)
	case "video.generate":
		var vid VideoPayload
		if err := decodePayload(payload, &vid); err != nil {
			return nil, errors.New("invalid minimax video payload")
		}
		validated, _, _, err := ValidateVideo(vid)
		if err != nil {
			return nil, err
		}
		return c.generateVideo(ctx, effectiveKey, validated)
	case "video.status":
		var query struct {
			TaskID string `json:"taskId"`
		}
		if err := decodePayload(payload, &query); err != nil {
			return nil, errors.New("invalid minimax status payload")
		}
		query.TaskID = strings.TrimSpace(query.TaskID)
		if !opaqueIDPattern.MatchString(query.TaskID) {
			return nil, errors.New("invalid taskId")
		}
		return c.queryVideo(ctx, effectiveKey, query.TaskID)
	default:
		return nil, errors.New("unsupported minimax action")
	}
}

func (c *Client) generateImage(ctx context.Context, apiKey string, input ImagePayload) (json.RawMessage, error) {
	reqBody := map[string]any{
		"model":            "image-01",
		"prompt":           input.Prompt,
		"aspect_ratio":     input.AspectRatio,
		"response_format":  "url",
		"n":                input.Count,
		"prompt_optimizer": input.PromptOptimizer,
	}
	raw, err := c.doJSON(ctx, http.MethodPost, "/v1/image_generation", reqBody, apiKey, true)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		ID   string `json:"id"`
		Data struct {
			ImageURLs []string `json:"image_urls"`
		} `json:"data"`
		Metadata struct {
			SuccessCount any `json:"success_count"`
			FailedCount  any `json:"failed_count"`
		} `json:"metadata"`
		BaseResp *baseResp `json:"base_resp"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, ErrResultUnknown
	}
	if err := checkBaseResp(parsed.BaseResp); err != nil {
		return nil, err
	}
	validURLs := make([]string, 0, len(parsed.Data.ImageURLs))
	for _, candidate := range parsed.Data.ImageURLs {
		candidate = strings.TrimSpace(candidate)
		if !validHTTPSURL(candidate) {
			return nil, errors.New("invalid upstream image url")
		}
		validURLs = append(validURLs, candidate)
	}
	if len(validURLs) == 0 || len(validURLs) > input.Count {
		return nil, errors.New("invalid upstream image count")
	}
	successCount := parseFlexInt(parsed.Metadata.SuccessCount)
	if successCount <= 0 {
		successCount = len(validURLs)
	}
	failedCount := parseFlexInt(parsed.Metadata.FailedCount)
	requestID := sanitizeOpaque(parsed.ID)

	out, _ := json.Marshal(map[string]any{
		"requestId":        requestID,
		"imageCount":       successCount,
		"failedImageCount": failedCount,
		"imageUrls":        validURLs,
	})
	return out, nil
}

func (c *Client) generateVideo(ctx context.Context, apiKey string, input VideoPayload) (json.RawMessage, error) {
	reqBody := map[string]any{
		"model":      "MiniMax-H3",
		"content":    []map[string]string{{"type": "text", "text": input.Prompt}},
		"resolution": input.Resolution,
		"duration":   input.Duration,
		"ratio":      input.Ratio,
	}
	raw, err := c.doJSON(ctx, http.MethodPost, "/v2/video_generation", reqBody, apiKey, true)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		TaskID   string    `json:"task_id"`
		BaseResp *baseResp `json:"base_resp"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, ErrResultUnknown
	}
	if err := checkBaseResp(parsed.BaseResp); err != nil {
		return nil, err
	}
	taskID := strings.TrimSpace(parsed.TaskID)
	if !opaqueIDPattern.MatchString(taskID) {
		return nil, ErrResultUnknown
	}
	out, _ := json.Marshal(map[string]any{
		"taskId": taskID,
		"status": "queued",
	})
	return out, nil
}

func (c *Client) queryVideo(ctx context.Context, apiKey, taskID string) (json.RawMessage, error) {
	raw, err := c.doJSON(ctx, http.MethodGet, "/v2/query/video_generation/"+url.PathEscape(taskID), nil, apiKey, false)
	if err != nil {
		return nil, err
	}
	type taskPayload struct {
		ID       string `json:"id"`
		TaskID   string `json:"task_id"`
		Status   string `json:"status"`
		TaskType string `json:"task_type"`
		Content  *struct {
			URL string `json:"url"`
		} `json:"content"`
		FileURL     string `json:"file_url"`
		VideoURL    string `json:"video_url"`
		DownloadURL string `json:"download_url"`
		Resolution  string `json:"resolution"`
		Duration    int    `json:"duration"`
		Ratio       string `json:"ratio"`
		Usage       *struct {
			TotalSeconds      int `json:"total_seconds"`
			InputSeconds      int `json:"input_seconds"`
			OutputSeconds     int `json:"output_seconds"`
			InputImageCount   int `json:"input_image_count"`
			InputAudioSeconds int `json:"input_audio_seconds"`
			TotalTokens       int `json:"total_tokens"`
			PromptTokens      int `json:"prompt_tokens"`
			CompletionTokens  int `json:"completion_tokens"`
		} `json:"usage"`
	}
	var parsed struct {
		Task     *taskPayload `json:"task"`
		BaseResp *baseResp    `json:"base_resp"`
		taskPayload
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, errors.New("invalid minimax response")
	}
	if err := checkBaseResp(parsed.BaseResp); err != nil {
		return nil, err
	}
	task := parsed.Task
	if task == nil {
		task = &parsed.taskPayload
	}
	resolvedID := sanitizeOpaque(firstNonEmpty(task.ID, task.TaskID, taskID))
	if resolvedID == "" {
		resolvedID = taskID
	}
	status := normalizeVideoStatus(task.Status)
	if status == "" {
		return nil, errors.New("invalid minimax status")
	}
	result := map[string]any{
		"taskId": resolvedID,
		"status": status,
	}
	if v := strings.TrimSpace(task.Resolution); v != "" {
		result["resolution"] = v
	}
	if task.Duration > 0 {
		result["duration"] = task.Duration
	}
	if v := strings.TrimSpace(task.Ratio); v != "" {
		result["ratio"] = v
	}
	if v := strings.TrimSpace(task.TaskType); v != "" {
		result["taskType"] = v
	}
	if status == "succeeded" {
		contentURL := ""
		if task.Content != nil {
			contentURL = task.Content.URL
		}
		downloadURL := strings.TrimSpace(firstNonEmpty(contentURL, task.DownloadURL, task.FileURL, task.VideoURL))
		if !validHTTPSURL(downloadURL) {
			return nil, errors.New("invalid upstream video url")
		}
		result["downloadUrl"] = downloadURL
		result["filename"] = "minimax-h3.mp4"
	}
	if task.Usage != nil {
		result["usage"] = map[string]int{
			"totalSeconds":      task.Usage.TotalSeconds,
			"inputSeconds":      task.Usage.InputSeconds,
			"outputSeconds":     task.Usage.OutputSeconds,
			"inputImageCount":   task.Usage.InputImageCount,
			"inputAudioSeconds": task.Usage.InputAudioSeconds,
			"totalTokens":       task.Usage.TotalTokens,
			"promptTokens":      task.Usage.PromptTokens,
			"completionTokens":  task.Usage.CompletionTokens,
		}
	}
	out, _ := json.Marshal(result)
	return out, nil
}

type baseResp struct {
	StatusCode int    `json:"status_code"`
	StatusMsg  string `json:"status_msg"`
}

func checkBaseResp(resp *baseResp) error {
	if resp == nil || resp.StatusCode == 0 {
		return nil
	}
	switch resp.StatusCode {
	case 1004, 2049:
		return ErrNotAuthorized
	case 1002, 1039:
		return ErrBusy
	default:
		return errors.New("minimax rejected request")
	}
}

func (c *Client) doJSON(ctx context.Context, method, relPath string, payload any, apiKey string, unknownOnFault bool) ([]byte, error) {
	var bodyReader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(encoded)
	}
	target := c.endpointURL(relPath)
	req, err := http.NewRequestWithContext(ctx, method, target, bodyReader)
	if err != nil {
		return nil, err
	}
	observability.InjectHTTP(req)
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if gwKey := netguard.ResolveGatewayAPIKey(c.baseURL, DefaultBaseURL, c.gatewayKey, c.egressKey); gwKey != "" {
		req.Header.Set("apikey", gwKey)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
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
		return nil, errors.New("invalid minimax response")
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
		return nil, errors.New("minimax upstream unavailable")
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return nil, errors.New("minimax rejected request")
	}
	if !json.Valid(raw) {
		if unknownOnFault {
			return nil, ErrResultUnknown
		}
		return nil, errors.New("invalid minimax response")
	}
	return raw, nil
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

func normalizeVideoStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "queued", "queueing", "preparing":
		return "queued"
	case "processing", "running":
		return "processing"
	case "succeeded", "success":
		return "succeeded"
	case "failed", "fail", "error":
		return "failed"
	default:
		return ""
	}
}

func parseFlexInt(v any) int {
	switch typed := v.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(typed))
		if err == nil {
			return n
		}
	}
	return 0
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
