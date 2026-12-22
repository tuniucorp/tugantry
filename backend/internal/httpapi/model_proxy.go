package httpapi

import (
	"context"
	"crypto/subtle"
	"net/http"
	"net/url"
	"strings"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/litellm"
	"tugantry/backend/internal/modelproxy"
	"tugantry/backend/internal/netguard"
	"tugantry/backend/internal/runtime"
)

type serverSessionLookup struct {
	s *Server
}

func (l serverSessionLookup) FindResource(resource string) (auth.Principal, bool) {
	if l.s == nil || l.s.sessions == nil {
		return auth.Principal{}, false
	}
	return l.s.sessions.FindResource(resource)
}

func (s *Server) initModelProxy() {
	if !s.cfg.RuntimeModelProxy || strings.TrimSpace(s.cfg.RuntimeBridgeToken) == "" {
		return
	}
	var tracker modelproxy.BudgetTracker
	if s.workspace != nil {
		tracker = s.workspace
	}
	transport := netguard.NewTransport(s.cfg.AllowPrivateLLMEndpoints)
	transport.DisableCompression = true

	proxy, err := modelproxy.New(modelproxy.Config{
		RuntimeBridgeToken:   s.cfg.RuntimeBridgeToken,
		UserPrefix:           s.cfg.LiteLLMUserPrefix,
		MaxConcurrentPerUser: s.cfg.ModelProxyMaxUserTurns,
		DailyTokenBudget:     s.cfg.ModelProxyDailyBudget,
		DynamicAllowedModels: s.activeModels,
		Sessions:             serverSessionLookup{s: s},
		BudgetTracker:        tracker,
		ValidateToken:        s.validModelProxyRuntimeToken,
		ResolveTarget:        s.resolveModelProxyTarget,
		Transport:            transport,
	})
	if err != nil {
		panic(err)
	}
	s.modelProxy = proxy
}

func (s *Server) handleModelProxy(w http.ResponseWriter, r *http.Request) {
	if s.modelProxy == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "model_proxy_disabled"})
		return
	}
	s.modelProxy.ServeHTTP(w, r)
}

func (s *Server) validModelProxyRuntimeToken(resourceKey, presented string) bool {
	if strings.TrimSpace(presented) == "" || strings.TrimSpace(s.cfg.RuntimeBridgeToken) == "" {
		return false
	}
	if s.cfg.RuntimeMode == "kubernetes" && !s.cfg.PreprovisionedBridgeSecret {
		expected := runtime.EmployeeBridgeToken(s.cfg.RuntimeBridgeToken, resourceKey)
		return expected != "" && subtle.ConstantTimeCompare([]byte(presented), []byte(expected)) == 1
	}
	return subtle.ConstantTimeCompare([]byte(presented), []byte(s.cfg.RuntimeBridgeToken)) == 1
}

func (s *Server) resolveModelProxyTarget(ctx context.Context, resourceKey, _ string) (modelproxy.TargetResolution, int, string) {
	if strings.TrimSpace(s.cfg.LiteLLMAdminKey) != "" {
		return s.resolveManagedLiteLLMTarget(ctx, resourceKey)
	}
	return s.resolveDirectSystemLLMTarget()
}

func (s *Server) resolveManagedLiteLLMTarget(ctx context.Context, resourceKey string) (modelproxy.TargetResolution, int, string) {
	parsed, ok := parseProxyUpstreamURL(s.cfg.LiteLLMBaseURL, s.cfg.AllowPrivateLLMEndpoints)
	if !ok {
		return modelproxy.TargetResolution{}, http.StatusServiceUnavailable, "model_upstream_unconfigured"
	}
	if credStore, isStore := s.agent.(litellm.CredentialStore); isStore {
		cred, found, err := credStore.LiteLLMCredential(ctx, resourceKey)
		if err != nil {
			return modelproxy.TargetResolution{}, http.StatusServiceUnavailable, "model_credential_unavailable"
		}
		if !found || !cred.Ready || strings.TrimSpace(cred.Key) == "" {
			return modelproxy.TargetResolution{}, http.StatusForbidden, "model_credential_not_ready"
		}
		if s.cfg.LiteLLMUserPrefix != "" && !strings.HasPrefix(cred.UserID, s.cfg.LiteLLMUserPrefix+"-") {
			return modelproxy.TargetResolution{}, http.StatusForbidden, "model_credential_prefix_mismatch"
		}
		return modelproxy.TargetResolution{
			UpstreamBaseURL: parsed,
			APIKey:          strings.TrimSpace(cred.Key),
		}, 0, ""
	}
	key := strings.TrimSpace(s.cfg.LiteLLMAPIKey)
	if key == "" {
		return modelproxy.TargetResolution{}, http.StatusForbidden, "model_credential_not_ready"
	}
	return modelproxy.TargetResolution{
		UpstreamBaseURL: parsed,
		APIKey:          key,
	}, 0, ""
}

func (s *Server) resolveDirectSystemLLMTarget() (modelproxy.TargetResolution, int, string) {
	s.llmMu.RLock()
	source := s.llmConfigSource
	activeCfg := s.llmActiveConfig
	s.llmMu.RUnlock()

	provider := strings.ToLower(strings.TrimSpace(activeCfg.Provider))
	if provider == "" {
		provider = defaultLLMProviderFromConfig(s.cfg)
	}
	baseURL := strings.TrimRight(strings.TrimSpace(activeCfg.BaseURL), "/")
	apiKey := strings.TrimSpace(activeCfg.APIKey)

	if source == "env" || (source != "database" && apiKey == "") {
		switch provider {
		case "anthropic":
			apiKey = firstNonEmpty(s.cfg.AnthropicAPIKey, s.cfg.LiteLLMAPIKey, s.cfg.DeepSeekAPIKey)
			if baseURL == "" || (strings.TrimSpace(s.cfg.LiteLLMBaseURL) == "" && strings.Contains(baseURL, "deepseek.com")) {
				baseURL = "https://api.anthropic.com"
			}
		case "deepseek":
			apiKey = firstNonEmpty(s.cfg.DeepSeekAPIKey, s.cfg.LiteLLMAPIKey, s.cfg.AnthropicAPIKey)
		default:
			apiKey = firstNonEmpty(s.cfg.LiteLLMAPIKey, s.cfg.DeepSeekAPIKey, s.cfg.AnthropicAPIKey)
		}
		if baseURL == "" {
			baseURL = defaultLLMBaseURL(s.cfg, provider)
		}
	}
	if strings.TrimSpace(apiKey) == "" || baseURL == "" {
		return modelproxy.TargetResolution{}, http.StatusForbidden, "model_credential_not_ready"
	}
	parsed, ok := parseProxyUpstreamURL(baseURL, s.cfg.AllowPrivateLLMEndpoints)
	if !ok {
		return modelproxy.TargetResolution{}, http.StatusServiceUnavailable, "model_upstream_unconfigured"
	}
	return modelproxy.TargetResolution{
		UpstreamBaseURL: parsed,
		APIKey:          apiKey,
		UseXAPIKey:      provider == "anthropic",
	}, 0, ""
}

func parseProxyUpstreamURL(raw string, allowPrivate bool) (*url.URL, bool) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return nil, false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, false
	}
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && allowPrivate) {
		return nil, false
	}
	return parsed, true
}
