// Package modelproxy provides a stateless, raw-byte SSE reverse proxy that
// keeps all LLM/LiteLLM API keys inside Backend memory while Runtime Pods
// authenticate strictly with their RuntimeBridgeToken and ResourceKey.
package modelproxy

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/litellm"
)

const (
	HeaderRuntimeToken = "X-TuGantry-Runtime-Token"
	HeaderPrincipal    = "X-TuGantry-Principal"
)

var allowedInferencePaths = map[string]bool{
	"/responses":        true,
	"/chat/completions": true,
	"/completions":      true,
	"/messages":         true,
	"/embeddings":       true,
}

type SessionLookup interface {
	FindResource(resource string) (auth.Principal, bool)
}

type CredentialProvider interface {
	LiteLLMCredential(ctx context.Context, resourceKey string) (litellm.Credential, bool, error)
}

type BudgetTracker interface {
	DailyModelProxyTokens(ctx context.Context, scopeKind, scopeID, usageDay string) (int64, error)
	AddDailyModelProxyTokens(ctx context.Context, scopeKind, scopeID, usageDay string, tokens int64) (int64, error)
}

// TargetResolution returns the validated upstream base URL and Bearer API key
// for a single proxied inference request.
type TargetResolution struct {
	UpstreamBaseURL *url.URL
	APIKey          string
	UseXAPIKey      bool
}

type TargetResolver func(ctx context.Context, resourceKey, modelID string) (TargetResolution, int, string)

type Config struct {
	UpstreamBaseURL      string
	RuntimeBridgeToken   string
	StaticAPIKey         string
	AllowedModels        []string
	DynamicAllowedModels func() []string
	UserPrefix           string
	MaxConcurrentPerUser int
	DailyTokenBudget     int64
	Sessions             SessionLookup
	Credentials          CredentialProvider
	BudgetTracker        BudgetTracker
	ValidateToken        func(resourceKey, token string) bool
	ResolveTarget        TargetResolver
	Transport            http.RoundTripper
	Now                  func() time.Time
}

// Proxy is a stateless, raw-byte SSE reverse proxy mounted at
// /internal/v1/model-proxy/{path...}. Runtime Pods authenticate with the
// shared RuntimeBridgeToken and their ResourceKey, never holding LiteLLM keys.
type Proxy struct {
	upstream             *url.URL
	runtimeToken         string
	staticAPIKey         string
	allowedModels        map[string]bool
	dynamicAllowedModels func() []string
	userPrefix           string
	maxConcurrentPerUser int
	dailyTokenBudget     int64
	sessions             SessionLookup
	credentials          CredentialProvider
	budget               BudgetTracker
	validateToken        func(resourceKey, token string) bool
	resolveTarget        TargetResolver
	now                  func() time.Time
	transport            http.RoundTripper

	activeMu     sync.Mutex
	activeByUser map[string]int
}

const maxModelRequestInspectBytes = 16 << 20

func New(cfg Config) (*Proxy, error) {
	var base *url.URL
	if strings.TrimSpace(cfg.UpstreamBaseURL) != "" {
		parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(cfg.UpstreamBaseURL), "/"))
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil {
			return nil, errors.New("invalid model proxy upstream URL")
		}
		base = parsed
	}
	if cfg.ResolveTarget == nil && base == nil {
		return nil, errors.New("model proxy upstream URL or resolver is required")
	}
	if strings.TrimSpace(cfg.RuntimeBridgeToken) == "" && cfg.ValidateToken == nil {
		return nil, errors.New("model proxy runtime bridge token is required")
	}
	if cfg.Sessions == nil {
		return nil, errors.New("model proxy sessions provider is required")
	}
	staticKey := strings.TrimSpace(cfg.StaticAPIKey)
	if cfg.ResolveTarget == nil && staticKey == "" && cfg.Credentials == nil {
		return nil, errors.New("model proxy requires StaticAPIKey, Credentials, or ResolveTarget")
	}
	allowed := map[string]bool{}
	for _, m := range cfg.AllowedModels {
		if trimmed := strings.TrimSpace(m); trimmed != "" {
			allowed[trimmed] = true
		}
	}
	maxConcurrent := cfg.MaxConcurrentPerUser
	if maxConcurrent <= 0 {
		maxConcurrent = 1
	}
	tracker := cfg.BudgetTracker
	if tracker == nil {
		tracker = NewMemoryBudgetTracker()
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	transport := cfg.Transport
	if transport == nil {
		baseTransport, ok := http.DefaultTransport.(*http.Transport)
		if ok {
			cloned := baseTransport.Clone()
			cloned.DisableCompression = true
			transport = cloned
		} else {
			transport = http.DefaultTransport
		}
	}
	return &Proxy{
		upstream:             base,
		runtimeToken:         cfg.RuntimeBridgeToken,
		staticAPIKey:         staticKey,
		allowedModels:        allowed,
		dynamicAllowedModels: cfg.DynamicAllowedModels,
		userPrefix:           strings.TrimSpace(cfg.UserPrefix),
		maxConcurrentPerUser: maxConcurrent,
		dailyTokenBudget:     cfg.DailyTokenBudget,
		sessions:             cfg.Sessions,
		credentials:          cfg.Credentials,
		budget:               tracker,
		validateToken:        cfg.ValidateToken,
		resolveTarget:        cfg.ResolveTarget,
		now:                  nowFn,
		transport:            transport,
		activeByUser:         map[string]int{},
	}, nil
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeProxyError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	presented := r.Header.Get(HeaderRuntimeToken)
	if p.validateToken == nil && !p.validRuntimeToken(presented) {
		writeProxyError(w, http.StatusUnauthorized, "invalid_runtime_token")
		return
	}
	if p.validateToken != nil && strings.TrimSpace(presented) == "" {
		writeProxyError(w, http.StatusUnauthorized, "invalid_runtime_token")
		return
	}
	subPath, ok := sanitizeModelSubPath(r.URL.Path)
	if !ok {
		writeProxyError(w, http.StatusForbidden, "model_proxy_path_forbidden")
		return
	}
	resourceKey := strings.TrimSpace(r.Header.Get(HeaderPrincipal))
	if resourceKey == "" {
		if p.validateToken != nil && p.runtimeToken != "" && !p.validRuntimeToken(presented) {
			writeProxyError(w, http.StatusUnauthorized, "invalid_runtime_token")
			return
		}
		writeProxyError(w, http.StatusBadRequest, "missing_runtime_principal")
		return
	}
	if p.validateToken != nil && !p.validateToken(resourceKey, presented) {
		writeProxyError(w, http.StatusUnauthorized, "invalid_runtime_token")
		return
	}
	principal, active := p.sessions.FindResource(resourceKey)
	if !active || principal.ResourceKey != resourceKey {
		writeProxyError(w, http.StatusUnauthorized, "session_inactive")
		return
	}

	var modelID string
	bodyBytes, readErr := io.ReadAll(io.LimitReader(r.Body, maxModelRequestInspectBytes+1))
	if readErr != nil {
		writeProxyError(w, http.StatusBadRequest, "invalid_model_request_body")
		return
	}
	if len(bodyBytes) > maxModelRequestInspectBytes {
		writeProxyError(w, http.StatusRequestEntityTooLarge, "model_request_too_large")
		return
	}
	var payload struct {
		Model string `json:"model"`
	}
	modelsRestricted, allowedModel := p.isModelAllowed(modelID)
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		if modelsRestricted {
			writeProxyError(w, http.StatusBadRequest, "model_required")
			return
		}
	} else {
		modelID = strings.TrimSpace(payload.Model)
	}
	if modelsRestricted {
		if modelID == "" {
			writeProxyError(w, http.StatusBadRequest, "model_required")
			return
		}
		if _, allowed := p.isModelAllowed(modelID); !allowed {
			writeProxyError(w, http.StatusForbidden, "model_not_allowed")
			return
		}
	}
	_ = allowedModel
	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	r.ContentLength = int64(len(bodyBytes))

	target, keyStatus, keyErrCode := p.resolveTargetForRequest(r.Context(), resourceKey, modelID)
	if keyErrCode != "" {
		writeProxyError(w, keyStatus, keyErrCode)
		return
	}

	if !p.acquireUserSlot(resourceKey) {
		writeProxyError(w, http.StatusTooManyRequests, "user_concurrency_limit_exceeded")
		return
	}
	defer p.releaseUserSlot(resourceKey)

	usageDay := shanghaiDay(p.now())
	if p.dailyTokenBudget > 0 {
		used, budgetErr := p.budget.DailyModelProxyTokens(r.Context(), "user", resourceKey, usageDay)
		if budgetErr != nil {
			writeProxyError(w, http.StatusServiceUnavailable, "daily_budget_unavailable")
			return
		}
		if used >= p.dailyTokenBudget {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":       "daily_token_budget_exceeded",
				"dailyBudget": p.dailyTokenBudget,
				"tokensUsed":  used,
			})
			return
		}
	}

	targetURL := *target.UpstreamBaseURL
	basePath := strings.TrimRight(targetURL.Path, "/")
	if strings.HasSuffix(basePath, "/v1") && strings.HasPrefix(subPath, "/v1/") {
		subPath = strings.TrimPrefix(subPath, "/v1")
	}
	targetURL.Path = basePath + subPath
	targetURL.RawQuery = r.URL.RawQuery

	attributionUser := resourceKey
	if p.userPrefix != "" {
		attributionUser = p.userPrefix + "-" + resourceKey
	}
	rp := &httputil.ReverseProxy{
		Transport:     p.transport,
		FlushInterval: -1,
		Director: func(out *http.Request) {
			out.URL.Scheme = targetURL.Scheme
			out.URL.Host = targetURL.Host
			out.URL.Path = targetURL.Path
			out.URL.RawPath = ""
			out.URL.RawQuery = targetURL.RawQuery
			out.Host = targetURL.Host

			out.Header.Del("Authorization")
			out.Header.Del("X-Api-Key")
			out.Header.Del("Cookie")
			out.Header.Del(HeaderRuntimeToken)
			out.Header.Del(HeaderPrincipal)
			out.Header.Del("Accept-Encoding")

			if target.UseXAPIKey {
				out.Header.Set("x-api-key", target.APIKey)
			} else {
				out.Header.Set("Authorization", "Bearer "+target.APIKey)
			}
			out.Header.Set("X-TuGantry-User", attributionUser)
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, _ error) {
			writeProxyError(rw, http.StatusBadGateway, "model_upstream_unavailable")
		},
	}

	observer := newUsageObserverWriter(w)
	rp.ServeHTTP(observer, r)
	observer.Finalize()

	if observer.observedTokens > 0 {
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
		defer cancel()
		_, _ = p.budget.AddDailyModelProxyTokens(recordCtx, "user", resourceKey, usageDay, observer.observedTokens)
	}
}

func (p *Proxy) resolveTargetForRequest(ctx context.Context, resourceKey, modelID string) (TargetResolution, int, string) {
	if p.resolveTarget != nil {
		res, status, errCode := p.resolveTarget(ctx, resourceKey, modelID)
		if errCode != "" {
			return TargetResolution{}, status, errCode
		}
		if res.UpstreamBaseURL == nil || strings.TrimSpace(res.APIKey) == "" {
			return TargetResolution{}, http.StatusForbidden, "model_credential_not_ready"
		}
		return res, 0, ""
	}
	key, status, errCode := p.resolveKey(ctx, resourceKey)
	if errCode != "" {
		return TargetResolution{}, status, errCode
	}
	return TargetResolution{UpstreamBaseURL: p.upstream, APIKey: key}, 0, ""
}

func (p *Proxy) resolveKey(ctx context.Context, resourceKey string) (string, int, string) {
	if p.credentials != nil {
		cred, found, err := p.credentials.LiteLLMCredential(ctx, resourceKey)
		if err != nil {
			return "", http.StatusServiceUnavailable, "model_credential_unavailable"
		}
		if found {
			if !cred.Ready || strings.TrimSpace(cred.Key) == "" {
				return "", http.StatusForbidden, "model_credential_not_ready"
			}
			if p.userPrefix != "" && !strings.HasPrefix(cred.UserID, p.userPrefix+"-") {
				return "", http.StatusForbidden, "model_credential_prefix_mismatch"
			}
			return cred.Key, 0, ""
		}
	}
	if p.staticAPIKey != "" {
		return p.staticAPIKey, 0, ""
	}
	return "", http.StatusForbidden, "model_credential_not_ready"
}

func (p *Proxy) validRuntimeToken(presented string) bool {
	if p.runtimeToken == "" || presented == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(presented), []byte(p.runtimeToken)) == 1
}

func (p *Proxy) isModelAllowed(modelID string) (bool, bool) {
	if p.dynamicAllowedModels != nil {
		models := p.dynamicAllowedModels()
		if len(models) == 0 {
			return false, true
		}
		for _, candidate := range models {
			if strings.TrimSpace(candidate) == modelID {
				return true, true
			}
		}
		return true, false
	}
	if len(p.allowedModels) == 0 {
		return false, true
	}
	return true, p.allowedModels[modelID]
}

func (p *Proxy) acquireUserSlot(resourceKey string) bool {
	p.activeMu.Lock()
	defer p.activeMu.Unlock()
	if p.activeByUser[resourceKey] >= p.maxConcurrentPerUser {
		return false
	}
	p.activeByUser[resourceKey]++
	return true
}

func (p *Proxy) releaseUserSlot(resourceKey string) {
	p.activeMu.Lock()
	defer p.activeMu.Unlock()
	if p.activeByUser[resourceKey] <= 1 {
		delete(p.activeByUser, resourceKey)
		return
	}
	p.activeByUser[resourceKey]--
}

func sanitizeModelSubPath(rawPath string) (string, bool) {
	const prefix = "/internal/v1/model-proxy"
	if !strings.HasPrefix(rawPath, prefix) {
		return "", false
	}
	rest := strings.TrimPrefix(rawPath, prefix)
	if rest == "" || strings.Contains(rest, "..") || strings.ContainsAny(rest, "\\\x00\r\n") {
		return "", false
	}
	cleaned := path.Clean("/" + rest)
	normalized := strings.TrimPrefix(cleaned, "/v1")
	if !allowedInferencePaths[normalized] {
		return "", false
	}
	return cleaned, true
}

func shanghaiDay(now time.Time) string {
	loc := time.FixedZone("Asia/Shanghai", 8*60*60)
	return now.In(loc).Format("2006-01-02")
}

func writeProxyError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

// usageObserverWriter transparently passes every byte and Flush call to the
// underlying ResponseWriter while passively recording token usage for daily
// budget enforcement.
type usageObserverWriter struct {
	w              http.ResponseWriter
	flusher        http.Flusher
	lineBuf        bytes.Buffer
	observedTokens int64
}

const maxObservedLineBytes = 1 << 20

func newUsageObserverWriter(w http.ResponseWriter) *usageObserverWriter {
	flusher, _ := w.(http.Flusher)
	return &usageObserverWriter{w: w, flusher: flusher}
}

func (o *usageObserverWriter) Header() http.Header        { return o.w.Header() }
func (o *usageObserverWriter) WriteHeader(statusCode int) { o.w.WriteHeader(statusCode) }
func (o *usageObserverWriter) Flush() {
	if o.flusher != nil {
		o.flusher.Flush()
	}
}

func (o *usageObserverWriter) Write(p []byte) (int, error) {
	n, err := o.w.Write(p)
	if n > 0 {
		o.observe(p[:n])
	}
	return n, err
}

func (o *usageObserverWriter) observe(chunk []byte) {
	for len(chunk) > 0 {
		idx := bytes.IndexByte(chunk, '\n')
		if idx < 0 {
			if o.lineBuf.Len()+len(chunk) <= maxObservedLineBytes {
				_, _ = o.lineBuf.Write(chunk)
			} else {
				o.lineBuf.Reset()
			}
			return
		}
		part := chunk[:idx]
		chunk = chunk[idx+1:]
		if o.lineBuf.Len()+len(part) <= maxObservedLineBytes {
			_, _ = o.lineBuf.Write(part)
			o.inspectLine(o.lineBuf.Bytes())
		}
		o.lineBuf.Reset()
	}
}

func (o *usageObserverWriter) Finalize() {
	if o.lineBuf.Len() > 0 {
		o.inspectLine(o.lineBuf.Bytes())
		o.lineBuf.Reset()
	}
}

func (o *usageObserverWriter) inspectLine(line []byte) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return
	}
	if bytes.HasPrefix(trimmed, []byte("data:")) {
		trimmed = bytes.TrimSpace(bytes.TrimPrefix(trimmed, []byte("data:")))
	}
	if len(trimmed) == 0 || trimmed[0] != '{' || !bytes.Contains(trimmed, []byte(`"usage"`)) {
		return
	}
	if tokens := extractTotalTokens(trimmed); tokens > o.observedTokens {
		o.observedTokens = tokens
	}
}

func extractTotalTokens(raw []byte) int64 {
	var envelope struct {
		Usage *struct {
			TotalTokens      int64 `json:"total_tokens"`
			InputTokens      int64 `json:"input_tokens"`
			OutputTokens     int64 `json:"output_tokens"`
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
		Response *struct {
			Usage *struct {
				TotalTokens      int64 `json:"total_tokens"`
				InputTokens      int64 `json:"input_tokens"`
				OutputTokens     int64 `json:"output_tokens"`
				PromptTokens     int64 `json:"prompt_tokens"`
				CompletionTokens int64 `json:"completion_tokens"`
			} `json:"usage"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return 0
	}
	calc := func(total, in, out, prompt, comp int64) int64 {
		if total > 0 {
			return total
		}
		if in+out > 0 {
			return in + out
		}
		if prompt+comp > 0 {
			return prompt + comp
		}
		return 0
	}
	if envelope.Response != nil && envelope.Response.Usage != nil {
		u := envelope.Response.Usage
		if t := calc(u.TotalTokens, u.InputTokens, u.OutputTokens, u.PromptTokens, u.CompletionTokens); t > 0 {
			return t
		}
	}
	if envelope.Usage != nil {
		u := envelope.Usage
		return calc(u.TotalTokens, u.InputTokens, u.OutputTokens, u.PromptTokens, u.CompletionTokens)
	}
	return 0
}

type MemoryBudgetTracker struct {
	mu     sync.Mutex
	totals map[string]int64
}

func NewMemoryBudgetTracker() *MemoryBudgetTracker {
	return &MemoryBudgetTracker{totals: map[string]int64{}}
}

func (m *MemoryBudgetTracker) key(scopeKind, scopeID, day string) string {
	return scopeKind + "|" + scopeID + "|" + day
}

func (m *MemoryBudgetTracker) DailyModelProxyTokens(_ context.Context, scopeKind, scopeID, usageDay string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.totals[m.key(scopeKind, scopeID, usageDay)], nil
}

func (m *MemoryBudgetTracker) AddDailyModelProxyTokens(_ context.Context, scopeKind, scopeID, usageDay string, tokens int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.key(scopeKind, scopeID, usageDay)
	m.totals[k] += tokens
	return m.totals[k], nil
}
