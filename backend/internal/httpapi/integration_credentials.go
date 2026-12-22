package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/gcxpolicy"
	"tugantry/backend/internal/plugins"
	"tugantry/backend/internal/tencentsearch"
	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/videoindex"
	"tugantry/backend/internal/wecomidentity"
	"tugantry/backend/internal/workspace"
)

type integrationProviderSpec struct {
	Provider       string
	SkillIDs       []string
	DisplayName    string
	Eyebrow        string
	Summary        string
	SecurityNote   string
	AuthFields     []plugins.PluginAuthField
	Fields         []string
	SupportsEnvKey bool
}

var supportedIntegrationProviders = map[string]integrationProviderSpec{
	"tencent-web-search": {Provider: "tencent-web-search", SkillIDs: []string{"tencent-web-search"}, DisplayName: "腾讯联网搜索", Fields: []string{"apiKey"}, SupportsEnvKey: true},
	"qichacha":           {Provider: "qichacha", SkillIDs: []string{"qichacha"}, DisplayName: "企查查", Fields: []string{"apiKey"}, SupportsEnvKey: true},
	"zhihu":              {Provider: "zhihu", SkillIDs: []string{"zhihu"}, DisplayName: "知乎", Fields: []string{"accessSecret"}, SupportsEnvKey: true},
	"dreamina":           {Provider: "dreamina", SkillIDs: []string{"dreamina-cli"}, DisplayName: "即梦", Fields: []string{"sessionId"}, SupportsEnvKey: true},
	"minimax":            {Provider: "minimax", SkillIDs: []string{"minimax-h3"}, DisplayName: "MiniMax H3", Fields: []string{"apiKey"}, SupportsEnvKey: true},
	"hunyuan-3d":         {Provider: "hunyuan-3d", SkillIDs: []string{"hunyuan-3d"}, DisplayName: "混元生 3D", Fields: []string{"apiKey"}, SupportsEnvKey: true},
	"tencent-ocr":        {Provider: "tencent-ocr", SkillIDs: []string{"tencent-ocr"}, DisplayName: "腾讯云 OCR", Fields: []string{"secretId", "secretKey", "region"}, SupportsEnvKey: true},
	"volc-ark":           {Provider: "volc-ark", SkillIDs: []string{"image-library", "video-library"}, DisplayName: "火山方舟 Ark（语义图片/视频库）", Fields: []string{"apiKey"}, SupportsEnvKey: true},
	"grafana-gcx":        {Provider: "grafana-gcx", SkillIDs: []string{"grafana-gcx"}, DisplayName: "Grafana (gcx)", Fields: []string{"server", "token", "orgId"}, SupportsEnvKey: true},
}

var ocrRegionPattern = regexp.MustCompile(`^[a-z0-9-]{2,32}$`)

type integrationPayload struct {
	APIKey       string `json:"apiKey,omitempty"`
	AccessSecret string `json:"accessSecret,omitempty"`
	SessionID    string `json:"sessionId,omitempty"`
	SecretID     string `json:"secretId,omitempty"`
	SecretKey    string `json:"secretKey,omitempty"`
	Region       string `json:"region,omitempty"`
	Server       string `json:"server,omitempty"`
	Token        string `json:"token,omitempty"`
	OrgID        string `json:"orgId,omitempty"`
}

type integrationStatusView struct {
	Provider             string                    `json:"provider"`
	DisplayName          string                    `json:"displayName"`
	Eyebrow              string                    `json:"eyebrow,omitempty"`
	Summary              string                    `json:"summary,omitempty"`
	SecurityNote         string                    `json:"securityNote,omitempty"`
	Fields               []plugins.PluginAuthField `json:"fields,omitempty"`
	SkillIDs             []string                  `json:"skillIds"`
	State                string                    `json:"state"`
	EffectiveSource      string   `json:"effectiveSource"`
	WorkerDeployed       bool     `json:"workerDeployed"`
	EnvConfigured        bool     `json:"envConfigured"`
	CanConfigurePlatform bool     `json:"canConfigurePlatform"`
	PlatformConfigured   bool     `json:"platformConfigured"`
	PlatformHint         string   `json:"platformHint,omitempty"`
	PlatformUpdatedBy    string   `json:"platformUpdatedBy,omitempty"`
	PlatformUpdatedAt    string   `json:"platformUpdatedAt,omitempty"`
	PersonalConfigured   bool     `json:"personalConfigured"`
	PersonalHint         string   `json:"personalHint,omitempty"`
	PersonalUpdatedAt    string   `json:"personalUpdatedAt,omitempty"`
	Region               string   `json:"region,omitempty"`
}

type workerStatusCacheEntry struct {
	envConfigured bool
	reachable     bool
	expiresAt     time.Time
}

type workerStatusCache struct {
	mu      sync.Mutex
	entries map[string]workerStatusCacheEntry
}

func initIntegrationCodec(cfg config.Config) (workspace.SecretCodec, error) {
	if len(cfg.SessionSecret) >= 32 {
		return wecomidentity.NewForChannel(cfg.SessionSecret, "integration-credentials")
	}
	var secret string
	var err error
	if cfg.Environment != "test" && cfg.DatabasePath != "" && cfg.DatabasePath != ":memory:" && !strings.HasPrefix(cfg.DatabasePath, "file:") {
		secret, err = loadOrCreateLocalLLMKey(filepath.Join(filepath.Dir(cfg.DatabasePath), ".tugantry-llm.key"))
	} else {
		secret, err = generateRandomLLMKey()
	}
	if err != nil {
		return nil, err
	}
	return wecomidentity.NewForChannel(secret, "integration-credentials")
}

func (s *Server) initIntegrationCredentials() {
	codec, err := initIntegrationCodec(s.cfg)
	if err != nil {
		slog.Warn("initialize integration credential codec failed", "error", err)
	}
	s.integrationCodec = codec
	s.tencentSearchClients = make(map[string]*tencentsearch.Client)
	s.workerStatus = &workerStatusCache{entries: make(map[string]workerStatusCacheEntry)}
}

func hasUnsafeSecretChars(value string) bool {
	return strings.ContainsFunc(value, unicode.IsControl)
}

func (s *Server) lookupIntegrationSpec(provider string) (integrationProviderSpec, *plugins.Entry, bool) {
	if spec, ok := supportedIntegrationProviders[provider]; ok {
		return spec, nil, true
	}
	if !strings.HasPrefix(provider, "plugin:") || s.plugins == nil {
		return integrationProviderSpec{}, nil, false
	}
	pluginID := strings.TrimPrefix(provider, "plugin:")
	entry, ok := s.plugins.Lookup(pluginID)
	if !ok || entry.Spec.Auth == nil {
		return integrationProviderSpec{}, nil, false
	}
	fieldKeys := make([]string, 0, len(entry.Spec.Auth.Fields))
	for _, f := range entry.Spec.Auth.Fields {
		fieldKeys = append(fieldKeys, f.Key)
	}
	return integrationProviderSpec{
		Provider:       entry.ProviderID(),
		SkillIDs:       []string{entry.Spec.ID},
		DisplayName:    entry.Spec.Auth.DisplayName,
		Eyebrow:        entry.Spec.Auth.Eyebrow,
		Summary:        entry.Spec.Auth.Summary,
		SecurityNote:   entry.Spec.Auth.SecurityNote,
		AuthFields:     entry.Spec.Auth.Fields,
		Fields:         fieldKeys,
		SupportsEnvKey: entry.Spec.Auth.CredentialEnv != "",
	}, &entry, true
}

func validateAndEncodePluginPayload(fields []plugins.PluginAuthField, in map[string]string) (string, string, error) {
	cleaned := make(map[string]string, len(fields))
	var hintSource string
	for _, f := range fields {
		val := strings.TrimSpace(in[f.Key])
		if len(val) > 4096 || hasUnsafeSecretChars(val) {
			return "", "", errors.New("invalid_integration_credentials")
		}
		if f.Required != nil && *f.Required {
			minLen := 4
			if f.Type == "text" {
				minLen = 1
			}
			if len(val) < minLen {
				return "", "", errors.New("invalid_integration_credentials")
			}
		}
		if val != "" {
			cleaned[f.Key] = val
			if hintSource == "" && f.Type != "text" {
				hintSource = val
			}
		}
	}
	if len(cleaned) == 0 {
		return "", "", errors.New("invalid_integration_credentials")
	}
	if hintSource == "" {
		for _, f := range fields {
			if val := cleaned[f.Key]; val != "" {
				hintSource = val
				break
			}
		}
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return "", "", errors.New("invalid_integration_credentials")
	}
	return string(encoded), workspace.MaskAPIKey(hintSource), nil
}

func validateAndEncodeIntegrationPayload(provider string, in map[string]string) (string, string, error) {
	switch provider {
	case "tencent-web-search":
		key, err := tencentsearch.ParseKey(in["apiKey"])
		if err != nil {
			return "", "", errors.New("invalid_integration_credentials")
		}
		encoded, _ := json.Marshal(integrationPayload{APIKey: key})
		return string(encoded), workspace.MaskAPIKey(key), nil
	case "qichacha", "minimax", "hunyuan-3d", "volc-ark":
		key := strings.TrimSpace(in["apiKey"])
		if len(key) < 8 || len(key) > 4096 || hasUnsafeSecretChars(key) {
			return "", "", errors.New("invalid_integration_credentials")
		}
		encoded, _ := json.Marshal(integrationPayload{APIKey: key})
		return string(encoded), workspace.MaskAPIKey(key), nil
	case "zhihu":
		secret := strings.TrimSpace(in["accessSecret"])
		if len(secret) < 8 || len(secret) > 4096 || hasUnsafeSecretChars(secret) {
			return "", "", errors.New("invalid_integration_credentials")
		}
		encoded, _ := json.Marshal(integrationPayload{AccessSecret: secret})
		return string(encoded), workspace.MaskAPIKey(secret), nil
	case "dreamina":
		sessionID := strings.TrimSpace(in["sessionId"])
		if len(sessionID) < 8 || len(sessionID) > 4096 || hasUnsafeSecretChars(sessionID) || strings.ContainsAny(sessionID, " \t") {
			return "", "", errors.New("invalid_integration_credentials")
		}
		encoded, _ := json.Marshal(integrationPayload{SessionID: sessionID})
		return string(encoded), workspace.MaskAPIKey(sessionID), nil
	case "tencent-ocr":
		secretID := strings.TrimSpace(in["secretId"])
		secretKey := strings.TrimSpace(in["secretKey"])
		region := strings.TrimSpace(in["region"])
		if region == "" {
			region = "ap-guangzhou"
		}
		if len(secretID) < 8 || len(secretID) > 512 || hasUnsafeSecretChars(secretID) || strings.ContainsAny(secretID, " \t") ||
			len(secretKey) < 8 || len(secretKey) > 512 || hasUnsafeSecretChars(secretKey) ||
			!ocrRegionPattern.MatchString(region) {
			return "", "", errors.New("invalid_integration_credentials")
		}
		encoded, _ := json.Marshal(integrationPayload{SecretID: secretID, SecretKey: secretKey, Region: region})
		return string(encoded), workspace.MaskAPIKey(secretID) + " (" + region + ")", nil
	case "grafana-gcx":
		serverURL, okServer := gcxpolicy.ValidServerURL(in["server"])
		token, okToken := gcxpolicy.ValidToken(in["token"])
		orgID, okOrg := gcxpolicy.ValidOrgID(in["orgId"])
		if !okServer || !okToken || !okOrg {
			return "", "", errors.New("invalid_integration_credentials")
		}
		encoded, _ := json.Marshal(integrationPayload{Server: serverURL, Token: token, OrgID: orgID})
		return string(encoded), serverURL + " (" + workspace.MaskAPIKey(token) + ")", nil
	default:
		return "", "", errors.New("unsupported_integration_provider")
	}
}

func (s *Server) probeWorkerEnvConfigured(ctx context.Context, provider string) (workerDeployed bool, envConfigured bool) {
	switch provider {
	case "tencent-web-search":
		return true, tencentsearch.ValidKey(s.cfg.TencentWebSearchKey) || (s.tencentSearch != nil && s.tencentSearch.EnvConfigured())
	case "qichacha":
		if strings.TrimSpace(s.cfg.QichachaWorkerURL) == "" || len(strings.TrimSpace(s.cfg.QichachaWorkerToken)) < 32 {
			return false, false
		}
		envConf, _ := s.cachedWorkerStatus(ctx, provider, func(probeCtx context.Context) (bool, bool) {
			return toolworker.NewClient(s.cfg.QichachaWorkerURL, s.cfg.QichachaWorkerToken, 1500*time.Millisecond).WorkerStatus(probeCtx)
		})
		return true, envConf
	case "zhihu":
		return s.zhihu != nil && s.zhihu.Enabled(), s.zhihu != nil && s.zhihu.EnvConfigured()
	case "dreamina":
		if !s.dreamina.Enabled() {
			return false, false
		}
		envConf, _ := s.cachedWorkerStatus(ctx, provider, s.dreamina.WorkerStatus)
		return true, envConf
	case "minimax":
		return s.minimax != nil && s.minimax.Enabled(), s.minimax != nil && s.minimax.EnvConfigured()
	case "hunyuan-3d":
		return s.hunyuan3d != nil && s.hunyuan3d.Enabled(), s.hunyuan3d != nil && s.hunyuan3d.EnvConfigured()
	case "tencent-ocr":
		if !s.ocr.Enabled() {
			return false, false
		}
		envConf, _ := s.cachedWorkerStatus(ctx, provider, s.ocr.WorkerStatus)
		return true, envConf
	case "volc-ark":
		if !s.cfg.VideoLibraryEnabled || s.videoObjects == nil || s.imageAnalyzer == nil {
			return false, false
		}
		if client, ok := s.imageAnalyzer.(interface {
			WorkerStatus(context.Context) (bool, bool)
		}); ok {
			envConf, _ := s.cachedWorkerStatus(ctx, provider, client.WorkerStatus)
			return true, envConf
		}
		return true, false
	case "grafana-gcx":
		if strings.TrimSpace(s.cfg.GCXWorkerURL) == "" || len(strings.TrimSpace(s.cfg.GCXWorkerToken)) < 32 {
			return false, false
		}
		envConf, _ := s.cachedWorkerStatus(ctx, provider, func(probeCtx context.Context) (bool, bool) {
			return toolworker.NewClient(s.cfg.GCXWorkerURL, s.cfg.GCXWorkerToken, 1500*time.Millisecond).WorkerStatus(probeCtx)
		})
		return true, envConf
	default:
		if strings.HasPrefix(provider, "plugin:") && s.plugins != nil {
			entry, ok := s.plugins.Lookup(strings.TrimPrefix(provider, "plugin:"))
			if !ok || entry.Client == nil || !entry.Client.Enabled() {
				return false, false
			}
			if len(entry.EnvCredentialMap()) > 0 {
				return true, true
			}
			envConf, _ := s.cachedWorkerStatus(ctx, provider, entry.Client.WorkerStatus)
			return true, envConf
		}
		return false, false
	}
}

func (s *Server) cachedWorkerStatus(ctx context.Context, provider string, probe func(context.Context) (bool, bool)) (bool, bool) {
	if s.workerStatus == nil {
		probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		defer cancel()
		return probe(probeCtx)
	}
	now := time.Now()
	s.workerStatus.mu.Lock()
	entry, ok := s.workerStatus.entries[provider]
	s.workerStatus.mu.Unlock()
	if ok && now.Before(entry.expiresAt) {
		return entry.envConfigured, entry.reachable
	}
	probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	envConfigured, reachable := probe(probeCtx)
	s.workerStatus.mu.Lock()
	s.workerStatus.entries[provider] = workerStatusCacheEntry{
		envConfigured: envConfigured,
		reachable:     reachable,
		expiresAt:     now.Add(10 * time.Second),
	}
	s.workerStatus.mu.Unlock()
	return envConfigured, reachable
}

func (s *Server) buildIntegrationStatusView(ctx context.Context, p auth.Principal, spec integrationProviderSpec, meta workspace.IntegrationCredentialMeta) integrationStatusView {
	workerDeployed, envConfigured := s.probeWorkerEnvConfigured(ctx, spec.Provider)
	effectiveSource := "none"
	state := "not_authorized"
	if meta.PersonalConfigured {
		effectiveSource = "personal"
		state = "authorized"
	} else if meta.PlatformConfigured {
		effectiveSource = "platform"
		state = "authorized"
	} else if envConfigured {
		effectiveSource = "env"
		state = "authorized"
	}
	if !workerDeployed {
		state = "unavailable"
	}
	view := integrationStatusView{
		Provider:             spec.Provider,
		DisplayName:          spec.DisplayName,
		Eyebrow:              spec.Eyebrow,
		Summary:              spec.Summary,
		SecurityNote:         spec.SecurityNote,
		Fields:               spec.AuthFields,
		SkillIDs:             append([]string(nil), spec.SkillIDs...),
		State:                state,
		EffectiveSource:      effectiveSource,
		WorkerDeployed:       workerDeployed,
		EnvConfigured:        envConfigured,
		CanConfigurePlatform: s.canConfigureLLM(p),
		PlatformConfigured:   meta.PlatformConfigured,
		PlatformHint:         meta.PlatformHint,
		PlatformUpdatedBy:    meta.PlatformUpdatedBy,
		PlatformUpdatedAt:    meta.PlatformUpdatedAt,
		PersonalConfigured:   meta.PersonalConfigured,
		PersonalHint:         meta.PersonalHint,
		PersonalUpdatedAt:    meta.PersonalUpdatedAt,
	}
	return view
}

func (s *Server) listIntegrationSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	metaMap, err := s.workspace.ListIntegrationCredentialMeta(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_settings_unavailable"})
		return
	}
	order := []string{"tencent-web-search", "qichacha", "zhihu", "grafana-gcx", "dreamina", "minimax", "hunyuan-3d", "tencent-ocr", "volc-ark"}
	items := make([]integrationStatusView, 0, len(order))
	for _, provider := range order {
		spec := supportedIntegrationProviders[provider]
		items = append(items, s.buildIntegrationStatusView(r.Context(), p, spec, metaMap[provider]))
	}
	if s.plugins != nil {
		for _, entry := range s.plugins.ActiveEntries() {
			if entry.Spec.Auth == nil {
				continue
			}
			spec, _, ok := s.lookupIntegrationSpec(entry.ProviderID())
			if !ok {
				continue
			}
			items = append(items, s.buildIntegrationStatusView(r.Context(), p, spec, metaMap[spec.Provider]))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"integrations": items})
}

func (s *Server) readEmployeeMiniMaxUsage(ctx context.Context, resourceKey string) workspace.MiniMaxUsage {
	usage, err := s.workspace.MiniMaxUsage(ctx, resourceKey)
	if err != nil {
		slog.ErrorContext(ctx, "read employee MiniMax usage failed", "error", err, "resource_key", resourceKey)
		return workspace.MiniMaxUsage{}
	}
	return usage
}

func (s *Server) miniMaxUsage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	p := r.Context().Value(principalKey).(auth.Principal)
	writeJSON(w, http.StatusOK, s.readEmployeeMiniMaxUsage(r.Context(), p.ResourceKey))
}

func (s *Server) getIntegrationSetting(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	provider := strings.TrimSpace(r.PathValue("provider"))
	spec, _, ok := s.lookupIntegrationSpec(provider)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unsupported_integration_provider"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	metaMap, err := s.workspace.ListIntegrationCredentialMeta(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_settings_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, s.buildIntegrationStatusView(r.Context(), p, spec, metaMap[provider]))
}

func (s *Server) putIntegrationSetting(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	provider := strings.TrimSpace(r.PathValue("provider"))
	spec, pluginEntry, ok := s.lookupIntegrationSpec(provider)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unsupported_integration_provider"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024+1))
	if err != nil || len(body) > 16*1024 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_credentials"})
		return
	}
	var raw map[string]string
	if json.Unmarshal(body, &raw) != nil || raw == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_credentials"})
		return
	}
	scopeName := strings.TrimSpace(raw["scope"])
	if scopeName == "" {
		scopeName = "personal"
	}
	var dbScope string
	switch scopeName {
	case "platform":
		if !s.canConfigureLLM(p) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin_required"})
			return
		}
		dbScope = workspace.IntegrationScopePlatform
	case "personal":
		dbScope = workspace.IntegrationUserScope(p.ResourceKey)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_scope"})
		return
	}
	var payloadJSON, hint string
	if pluginEntry != nil {
		payloadJSON, hint, err = validateAndEncodePluginPayload(pluginEntry.Spec.Auth.Fields, raw)
	} else {
		payloadJSON, hint, err = validateAndEncodeIntegrationPayload(provider, raw)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	updatedBy := p.Username
	if updatedBy == "" {
		updatedBy = p.DisplayName
	}
	if _, err := s.workspace.SaveIntegrationCredential(r.Context(), s.integrationCodec, workspace.IntegrationCredential{
		Provider:    provider,
		Scope:       dbScope,
		PayloadJSON: payloadJSON,
		Hint:        hint,
		UpdatedBy:   updatedBy,
	}); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_settings_unavailable"})
		return
	}
	metaMap, err := s.workspace.ListIntegrationCredentialMeta(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_settings_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, s.buildIntegrationStatusView(r.Context(), p, spec, metaMap[provider]))
}

func (s *Server) deleteIntegrationSetting(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	provider := strings.TrimSpace(r.PathValue("provider"))
	spec, _, ok := s.lookupIntegrationSpec(provider)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unsupported_integration_provider"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	scopeName := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scopeName == "" {
		scopeName = "personal"
	}
	var dbScope string
	switch scopeName {
	case "platform":
		if !s.canConfigureLLM(p) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin_required"})
			return
		}
		dbScope = workspace.IntegrationScopePlatform
	case "personal":
		dbScope = workspace.IntegrationUserScope(p.ResourceKey)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_scope"})
		return
	}
	if err := s.workspace.DeleteIntegrationCredential(r.Context(), provider, dbScope); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_settings_unavailable"})
		return
	}
	metaMap, err := s.workspace.ListIntegrationCredentialMeta(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_settings_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, s.buildIntegrationStatusView(r.Context(), p, spec, metaMap[provider]))
}

func (s *Server) resolveIntegrationPayload(ctx context.Context, principal, provider string) (integrationPayload, string, string, bool) {
	if s.workspace == nil || s.integrationCodec == nil {
		return integrationPayload{}, "none", "", false
	}
	cred, source, found, err := s.workspace.ResolveIntegrationCredential(ctx, s.integrationCodec, provider, principal)
	if err != nil || !found {
		return integrationPayload{}, "none", "", false
	}
	var payload integrationPayload
	if json.Unmarshal([]byte(cred.PayloadJSON), &payload) != nil {
		return integrationPayload{}, "none", "", false
	}
	return payload, source, source + ":" + cred.Fingerprint, true
}

func (s *Server) tencentSearchClientForKey(key string) *tencentsearch.Client {
	if !tencentsearch.ValidKey(key) {
		return nil
	}
	sum := sha256.Sum256([]byte(key))
	digest := hex.EncodeToString(sum[:])
	s.tencentSearchMu.Lock()
	defer s.tencentSearchMu.Unlock()
	if s.tencentSearchClients == nil {
		s.tencentSearchClients = make(map[string]*tencentsearch.Client)
	}
	if existing, ok := s.tencentSearchClients[digest]; ok {
		return existing
	}
	client := tencentsearch.NewWithConfig(tencentsearch.Config{
		BaseURL:      s.cfg.TencentWebSearchBaseURL,
		GatewayKey:   s.cfg.TencentWebSearchGatewayKey,
		EgressKey:    s.cfg.APISIXEgressKey,
		Key:          key,
		AllowPrivate: s.cfg.AllowPrivateIntegrationEndpoints,
	})
	if client != nil {
		if len(s.tencentSearchClients) >= 64 {
			clear(s.tencentSearchClients)
		}
		s.tencentSearchClients[digest] = client
	}
	return client
}

func (s *Server) volcArkContext(ctx context.Context, owner string) context.Context {
	if payload, _, _, found := s.resolveIntegrationPayload(ctx, owner, "volc-ark"); found && payload.APIKey != "" {
		return videoindex.WithArkAPIKey(ctx, payload.APIKey)
	}
	return ctx
}
