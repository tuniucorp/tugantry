package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/litellm"
	"tugantry/backend/internal/modelcatalog"
	"tugantry/backend/internal/netguard"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/wecomidentity"
	"tugantry/backend/internal/workspace"
)

var llmModelIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)

var supportedSystemLLMProviders = map[string]bool{
	"deepseek":          true,
	"openai-compatible": true,
	"litellm":           true,
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func initSystemLLMCodec(cfg config.Config) (workspace.SecretCodec, error) {
	if len(cfg.SessionSecret) >= 32 {
		return wecomidentity.NewForChannel(cfg.SessionSecret, "system-llm")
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
	return wecomidentity.NewForChannel(secret, "system-llm")
}

func generateRandomLLMKey() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func loadOrCreateLocalLLMKey(path string) (string, error) {
	if raw, err := os.ReadFile(path); err == nil {
		if secret := strings.TrimSpace(string(raw)); len(secret) >= 32 {
			return secret, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	secret, err := generateRandomLLMKey()
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(secret+"\n"), 0o600); err != nil {
		return "", err
	}
	return secret, nil
}

func defaultLLMProviderFromConfig(cfg config.Config) string {
	if provider := strings.ToLower(strings.TrimSpace(cfg.LLMProvider)); supportedSystemLLMProviders[provider] {
		return provider
	}
	return "deepseek"
}

func defaultLLMBaseURL(cfg config.Config, provider string) string {
	if base := strings.TrimRight(strings.TrimSpace(cfg.LiteLLMBaseURL), "/"); base != "" {
		return base
	}
	return "https://api.deepseek.com/v1"
}

func defaultLLMModels(cfg config.Config, provider, explicitModel string) []string {
	if len(cfg.LiteLLMModels) > 0 {
		out := append([]string(nil), cfg.LiteLLMModels...)
		if explicitModel != "" && !slices.Contains(out, explicitModel) {
			out = append([]string{explicitModel}, out...)
		}
		return out
	}
	if explicitModel != "" && explicitModel != workspace.DefaultModelID {
		return []string{explicitModel}
	}
	return []string{workspace.DefaultModelID}
}

func defaultLLMModelID(cfg config.Config, models []string) string {
	if id := strings.TrimSpace(cfg.CompanyDefaultModel); id != "" && slices.Contains(models, id) {
		return id
	}
	if len(models) > 0 {
		return models[0]
	}
	return workspace.DefaultModelID
}

func (s *Server) managesLiteLLMModels() bool {
	return s.cfg.LiteLLMManageModels && strings.TrimSpace(s.cfg.LiteLLMAdminKey) != ""
}

func sameGatewayEndpoint(a, b string) bool {
	ua, errA := url.Parse(strings.TrimRight(strings.TrimSpace(a), "/"))
	ub, errB := url.Parse(strings.TrimRight(strings.TrimSpace(b), "/"))
	if errA != nil || errB != nil || ua.Host == "" || ub.Host == "" {
		return false
	}
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if strings.EqualFold(u.Scheme, "https") {
			return "443"
		}
		return "80"
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) &&
		strings.EqualFold(ua.Hostname(), ub.Hostname()) &&
		port(ua) == port(ub)
}

func (s *Server) preferredGoalModel(models []string, defaultModel string) string {
	if configured := strings.TrimSpace(s.cfg.GoalEvaluationModel); configured != "" && slices.Contains(models, configured) {
		return configured
	}
	if strings.TrimSpace(defaultModel) != "" && slices.Contains(models, defaultModel) {
		return defaultModel
	}
	if len(models) > 0 {
		return models[0]
	}
	return workspace.DefaultModelID
}

func (s *Server) buildManagedLiteLLMSpecs(cfg workspace.SystemLLMConfig) []litellm.UpstreamModelSpec {
	flashUpstream := strings.TrimSpace(os.Getenv("LITELLM_UPSTREAM_MODEL"))
	specs := make([]litellm.UpstreamModelSpec, 0, len(cfg.Models))
	for _, modelName := range cfg.Models {
		modelName = strings.TrimSpace(modelName)
		if modelName == "" {
			continue
		}
		specs = append(specs, litellm.UpstreamModelSpec{
			ModelName:   modelName,
			TargetModel: litellm.UpstreamModelTarget(cfg.Provider, modelName, flashUpstream),
			APIBase:     cfg.BaseURL,
			APIKey:      cfg.APIKey,
		})
	}
	return specs
}

func inferManagedLLMConfigFromProxyModels(proxyModels []litellm.ProxyModel, cfg config.Config) workspace.SystemLLMConfig {
	seen := map[string]bool{}
	models := make([]string, 0, len(proxyModels))
	for _, row := range proxyModels {
		name := strings.TrimSpace(row.ModelName)
		if name == "" || modelcatalog.IsRetired(name) || seen[name] {
			continue
		}
		seen[name] = true
		models = append(models, name)
	}
	modelID := defaultLLMModelID(cfg, models)
	if len(models) > 0 && !slices.Contains(models, modelID) {
		modelID = models[0]
	}
	provider := "deepseek"
	baseURL := "https://api.deepseek.com/v1"
	var primary *litellm.ProxyModel
	for i := range proxyModels {
		if proxyModels[i].ModelName == modelID {
			primary = &proxyModels[i]
			break
		}
	}
	if primary == nil && len(proxyModels) > 0 {
		primary = &proxyModels[0]
	}
	if primary != nil {
		if strings.HasPrefix(primary.TargetModel, "deepseek/") || strings.Contains(primary.APIBase, "deepseek.com") {
			provider = "deepseek"
			baseURL = firstNonEmpty(primary.APIBase, "https://api.deepseek.com/v1")
		} else if strings.TrimSpace(primary.APIBase) != "" {
			provider = "openai-compatible"
			baseURL = strings.TrimRight(strings.TrimSpace(primary.APIBase), "/")
		} else {
			provider = "litellm"
			baseURL = "https://api.deepseek.com/v1"
		}
	}
	return workspace.SystemLLMConfig{
		Provider: provider,
		BaseURL:  baseURL,
		ModelID:  modelID,
		Models:   models,
	}
}

func (s *Server) applyManagedSystemLLM(cfg workspace.SystemLLMConfig, source string) {
	s.llmMu.Lock()
	s.llmActiveConfig = cfg
	s.llmConfigSource = source
	s.llmActiveModels = append([]string(nil), cfg.Models...)
	s.llmBridgeSynced = false
	s.llmMu.Unlock()

	if s.workspace != nil {
		s.workspace.ConfigurePlatformModels(cfg.ModelID, cfg.Models)
	}
	if client := s.liteLLMClient(); client != nil && !client.IsDirect() {
		client.UpdateModels(cfg.Models, s.preferredGoalModel(cfg.Models, cfg.ModelID))
	}
}

func (s *Server) initSystemLLM() {
	codec, err := initSystemLLMCodec(s.cfg)
	if err != nil {
		panic(fmt.Errorf("initialize system llm codec: %w", err))
	}
	if s.managesLiteLLMModels() {
		envModels := defaultLLMModels(s.cfg, "deepseek", s.cfg.CompanyDefaultModel)
		envModelID := defaultLLMModelID(s.cfg, envModels)

		s.llmMu.Lock()
		s.llmCodec = codec
		s.llmEnvConfigured = false
		s.llmActiveModels = nil
		s.llmConfigSource = "none"
		s.llmActiveConfig = workspace.SystemLLMConfig{
			Provider: "deepseek",
			BaseURL:  "https://api.deepseek.com/v1",
			ModelID:  envModelID,
			Models:   envModels,
		}
		s.llmMu.Unlock()
		if client := s.liteLLMClient(); client != nil && !client.IsDirect() {
			client.UpdateModels(nil, "")
		}

		if s.workspace != nil {
			loadCtx, loadCancel := context.WithTimeout(context.Background(), 5*time.Second)
			saved, found, loadErr := s.workspace.SystemLLMConfig(loadCtx, codec)
			loadCancel()
			if loadErr != nil {
				slog.Warn("load persisted managed system llm settings failed", "error", loadErr)
			} else if found && strings.TrimSpace(saved.APIKey) != "" {
				s.applyManagedSystemLLM(saved, "database")
				syncCtx, syncCancel := context.WithTimeout(context.Background(), 2*time.Second)
				_ = s.ensureBridgeLLMSynced(syncCtx)
				syncCancel()
			}
		}
		return
	}
	envKey := firstNonEmpty(s.cfg.DeepSeekAPIKey, s.cfg.LiteLLMAPIKey, s.cfg.LiteLLMAdminKey, s.cfg.AnthropicAPIKey)
	envProvider := defaultLLMProviderFromConfig(s.cfg)
	envModels := defaultLLMModels(s.cfg, envProvider, s.cfg.CompanyDefaultModel)
	envModelID := defaultLLMModelID(s.cfg, envModels)

	s.llmMu.Lock()
	s.llmCodec = codec
	s.llmEnvConfigured = envKey != ""
	s.llmActiveModels = append([]string(nil), s.cfg.LiteLLMModels...)
	s.llmMu.Unlock()

	if s.workspace != nil && s.cfg.LiteLLMAdminKey == "" {
		loadCtx, loadCancel := context.WithTimeout(context.Background(), 5*time.Second)
		saved, found, err := s.workspace.SystemLLMConfig(loadCtx, codec)
		loadCancel()
		if err != nil {
			slog.Warn("load persisted system llm settings failed", "error", err)
		} else if found && strings.TrimSpace(saved.APIKey) != "" {
			if err := s.applySystemLLM(saved, "database"); err != nil {
				slog.Warn("apply persisted system llm settings failed", "error", err)
			} else {
				syncCtx, syncCancel := context.WithTimeout(context.Background(), time.Second)
				_ = s.ensureBridgeLLMSynced(syncCtx)
				syncCancel()
				return
			}
		}
	}

	s.llmMu.Lock()
	defer s.llmMu.Unlock()
	if envKey != "" {
		apiKeyHint := ""
		if s.cfg.LiteLLMAdminKey == "" {
			apiKeyHint = workspace.MaskAPIKey(envKey)
		}
		s.llmConfigSource = "env"
		s.llmActiveConfig = workspace.SystemLLMConfig{
			Provider:   envProvider,
			BaseURL:    defaultLLMBaseURL(s.cfg, envProvider),
			ModelID:    envModelID,
			Models:     envModels,
			APIKeyHint: apiKeyHint,
		}
		return
	}
	s.llmConfigSource = "none"
	baseURL := defaultLLMBaseURL(s.cfg, envProvider)
	if strings.Contains(baseURL, "deepseek.com") {
		envProvider = "deepseek"
		if len(envModels) == 0 {
			envModels = []string{workspace.DefaultModelID}
			envModelID = workspace.DefaultModelID
		}
	}
	s.llmActiveConfig = workspace.SystemLLMConfig{
		Provider: envProvider,
		BaseURL:  baseURL,
		ModelID:  envModelID,
		Models:   envModels,
	}
}

func (s *Server) applySystemLLM(cfg workspace.SystemLLMConfig, source string) error {
	timeout := min(s.cfg.RequestTimeout, 30*time.Second)
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	directClient, err := litellm.NewDirect(cfg.BaseURL, cfg.APIKey, cfg.Models, timeout)
	if err != nil {
		return err
	}
	directClient.SetAllowPrivateEndpoints(s.cfg.AllowPrivateLLMEndpoints)
	_ = directClient.ConfigureGoalModel(s.preferredGoalModel(cfg.Models, cfg.ModelID))

	s.llmMu.Lock()
	s.liteLLM = directClient
	s.goalEvaluator = directClient
	s.llmActiveConfig = cfg
	s.llmConfigSource = source
	s.llmActiveModels = append([]string(nil), cfg.Models...)
	s.llmBridgeSynced = false
	s.llmMu.Unlock()

	if s.workspace != nil {
		s.workspace.ConfigurePlatformModels(cfg.ModelID, cfg.Models)
	}
	return nil
}

func (s *Server) reconcileManagedLiteLLMState(ctx context.Context) (configured bool, reachable bool) {
	if !s.managesLiteLLMModels() {
		return true, true
	}
	client := s.liteLLMClient()
	if client == nil || client.IsDirect() {
		return false, false
	}
	s.llmMu.RLock()
	codec := s.llmCodec
	currentSource := s.llmConfigSource
	currentCfg := s.llmActiveConfig
	s.llmMu.RUnlock()

	if s.workspace != nil && codec != nil {
		dbCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		saved, found, dbErr := s.workspace.SystemLLMConfig(dbCtx, codec)
		cancel()
		if dbErr == nil && found && strings.TrimSpace(saved.APIKey) != "" {
			if currentSource != "database" || currentCfg.UpdatedAt != saved.UpdatedAt {
				s.applyManagedSystemLLM(saved, "database")
			}
			currentSource = "database"
			currentCfg = saved
		}
	}

	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	proxyModels, err := client.ProxyModels(probeCtx)
	cancel()
	if err != nil {
		return currentSource == "database" && strings.TrimSpace(currentCfg.APIKey) != "", false
	}
	if len(proxyModels) == 0 {
		if currentSource == "database" && strings.TrimSpace(currentCfg.APIKey) != "" {
			syncCtx, syncCancel := context.WithTimeout(ctx, 10*time.Second)
			syncErr := client.SyncModels(syncCtx, s.buildManagedLiteLLMSpecs(currentCfg))
			syncCancel()
			if syncErr != nil {
				slog.WarnContext(ctx, "re-sync persisted models into LiteLLM failed", "error", syncErr)
				return true, false
			}
			s.applyManagedSystemLLM(currentCfg, "database")
			return true, true
		}
		defaultModels := defaultLLMModels(s.cfg, "deepseek", s.cfg.CompanyDefaultModel)
		defaultModelID := defaultLLMModelID(s.cfg, defaultModels)
		s.llmMu.Lock()
		s.llmConfigSource = "none"
		s.llmActiveModels = nil
		s.llmActiveConfig = workspace.SystemLLMConfig{
			Provider: "deepseek",
			BaseURL:  "https://api.deepseek.com/v1",
			ModelID:  defaultModelID,
			Models:   defaultModels,
		}
		s.llmMu.Unlock()
		client.UpdateModels(nil, "")
		return false, true
	}

	if currentSource == "database" && strings.TrimSpace(currentCfg.APIKey) != "" {
		s.llmMu.RLock()
		alreadyApplied := s.llmConfigSource == "database" && s.llmActiveConfig.UpdatedAt == currentCfg.UpdatedAt && len(s.llmActiveModels) > 0
		s.llmMu.RUnlock()
		if !alreadyApplied {
			s.applyManagedSystemLLM(currentCfg, "database")
		}
		_ = s.ensureBridgeLLMSynced(ctx)
		return true, true
	}

	inferred := inferManagedLLMConfigFromProxyModels(proxyModels, s.cfg)
	if len(inferred.Models) == 0 {
		return false, true
	}
	s.llmMu.RLock()
	alreadyEnvApplied := s.llmConfigSource == "env" && s.llmActiveConfig.ModelID == inferred.ModelID && slices.Equal(s.llmActiveModels, inferred.Models)
	s.llmMu.RUnlock()
	if !alreadyEnvApplied {
		s.applyManagedSystemLLM(inferred, "env")
	}
	_ = s.ensureBridgeLLMSynced(ctx)
	return true, true
}

func (s *Server) isManagedLiteLLMConfigured(ctx context.Context) bool {
	if !s.managesLiteLLMModels() {
		return true
	}
	configured, _ := s.reconcileManagedLiteLLMState(ctx)
	return configured
}

func (s *Server) ensureBridgeLLMSynced(ctx context.Context) error {
	configurer, ok := s.agent.(runtime.SystemLLMConfigurer)
	if !ok {
		return nil
	}
	s.llmMu.RLock()
	alreadySynced := s.llmBridgeSynced
	source := s.llmConfigSource
	cfg := s.llmActiveConfig
	s.llmMu.RUnlock()

	if s.managesLiteLLMModels() {
		if alreadySynced || (source != "database" && source != "env") || len(cfg.Models) == 0 {
			return nil
		}
		if s.cfg.RuntimeMode == "bridge" && !s.cfg.RuntimeModelProxy {
			return nil
		}
		if err := configurer.ConfigureSystemLLM(ctx, runtime.SystemLLMConfig{
			Provider: "litellm",
			BaseURL:  s.cfg.LiteLLMBaseURL,
			ModelID:  cfg.ModelID,
			Models:   append([]string(nil), cfg.Models...),
		}); err != nil {
			return err
		}
		s.llmMu.Lock()
		if s.llmActiveConfig.UpdatedAt == cfg.UpdatedAt && s.llmConfigSource == source {
			s.llmBridgeSynced = true
		}
		s.llmMu.Unlock()
		return nil
	}

	if alreadySynced || source != "database" || strings.TrimSpace(cfg.APIKey) == "" {
		return nil
	}
	baseURL := cfg.BaseURL
	apiKey := cfg.APIKey
	if s.cfg.RuntimeModelProxy {
		baseURL = ""
		apiKey = ""
	}
	if err := configurer.ConfigureSystemLLM(ctx, runtime.SystemLLMConfig{
		Provider: cfg.Provider,
		BaseURL:  baseURL,
		ModelID:  cfg.ModelID,
		Models:   append([]string(nil), cfg.Models...),
		APIKey:   apiKey,
	}); err != nil {
		return err
	}
	s.llmMu.Lock()
	if s.llmActiveConfig.UpdatedAt == cfg.UpdatedAt && s.llmConfigSource == "database" {
		s.llmBridgeSynced = true
	}
	s.llmMu.Unlock()
	return nil
}

func (s *Server) liteLLMClient() *litellm.Client {
	s.llmMu.RLock()
	defer s.llmMu.RUnlock()
	return s.liteLLM
}

func (s *Server) goalEvaluatorClient() goalEvaluator {
	s.llmMu.RLock()
	defer s.llmMu.RUnlock()
	return s.goalEvaluator
}

func (s *Server) activeModels() []string {
	s.llmMu.RLock()
	models := s.llmActiveModels
	source := s.llmConfigSource
	s.llmMu.RUnlock()
	if len(models) > 0 {
		return append([]string(nil), models...)
	}
	if s.managesLiteLLMModels() && source == "none" {
		return nil
	}
	return append([]string(nil), s.cfg.LiteLLMModels...)
}

func (s *Server) canConfigureLLM(p auth.Principal) bool {
	return s.isAdminPrincipal(p)
}

func validateSystemLLMBaseURL(raw, provider string, allowPrivate bool) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		if provider == "deepseek" {
			return "https://api.deepseek.com/v1", nil
		}
		return "", errors.New("baseUrl is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("invalid baseUrl")
	}
	if !allowPrivate {
		host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
		if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
			return "", errors.New("private LLM endpoints are not allowed")
		}
		if ip := net.ParseIP(host); ip != nil && netguard.IsPrivateOrSpecialIP(ip) {
			return "", errors.New("private LLM endpoints are not allowed")
		}
	}
	return trimmed, nil
}

func normalizeValidatedModels(provider, modelID string, rawModels []string) (string, []string, error) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		if len(rawModels) > 0 {
			modelID = strings.TrimSpace(rawModels[0])
		} else {
			modelID = workspace.DefaultModelID
		}
	}
	if modelID == "" || modelcatalog.IsRetired(modelID) || !llmModelIDPattern.MatchString(modelID) {
		return "", nil, errors.New("invalid modelId")
	}
	candidates := rawModels
	if len(candidates) == 0 {
		candidates = []string{modelID}
	}
	seen := map[string]bool{modelID: true}
	models := []string{modelID}
	for _, candidate := range candidates {
		id := strings.TrimSpace(candidate)
		if id == "" {
			continue
		}
		if modelcatalog.IsRetired(id) || !llmModelIDPattern.MatchString(id) {
			return "", nil, errors.New("invalid model id in models list")
		}
		if !seen[id] {
			seen[id] = true
			models = append(models, id)
		}
	}
	return modelID, models, nil
}

func (s *Server) getLLMSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)

	managedMode := s.managesLiteLLMModels()
	managedConfigured := false
	if managedMode {
		managedConfigured, _ = s.reconcileManagedLiteLLMState(r.Context())
	}

	s.llmMu.RLock()
	source := s.llmConfigSource
	cfg := s.llmActiveConfig
	s.llmMu.RUnlock()

	if source == "" {
		source = "none"
	}
	configured := source == "database" || source == "env"
	managedByProxy := s.cfg.LiteLLMAdminKey != "" && !managedMode
	maskedAPIKey := cfg.APIKeyHint
	if managedMode {
		configured = managedConfigured
		managedByProxy = false
	} else if managedByProxy {
		maskedAPIKey = ""
		configured = true
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":     configured,
		"source":         source,
		"managedByProxy": managedByProxy,
		"runtimeMode":    s.cfg.RuntimeMode,
		"canConfigure":   s.canConfigureLLM(p),
		"provider":       cfg.Provider,
		"baseUrl":        cfg.BaseURL,
		"modelId":        cfg.ModelID,
		"models":         append([]string(nil), cfg.Models...),
		"maskedApiKey":   maskedAPIKey,
		"updatedBy":      cfg.UpdatedBy,
		"updatedAt":      cfg.UpdatedAt,
	})
}

func (s *Server) putLLMSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	if !s.canConfigureLLM(p) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin_required"})
		return
	}
	managedMode := s.managesLiteLLMModels()
	if s.cfg.LiteLLMAdminKey != "" && !managedMode {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "managed_by_litellm_proxy"})
		return
	}
	if s.workspace == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "llm_settings_unavailable"})
		return
	}

	var in struct {
		Provider string   `json:"provider"`
		BaseURL  string   `json:"baseUrl"`
		ModelID  string   `json:"modelId"`
		Models   []string `json:"models"`
		APIKey   string   `json:"apiKey"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_llm_settings"})
		return
	}
	provider := strings.ToLower(strings.TrimSpace(in.Provider))
	if provider == "" {
		provider = "deepseek"
	}
	if !supportedSystemLLMProviders[provider] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_llm_provider"})
		return
	}
	baseURL, err := validateSystemLLMBaseURL(in.BaseURL, provider, s.cfg.AllowPrivateLLMEndpoints)
	if err != nil {
		code := "invalid_base_url"
		if strings.Contains(err.Error(), "private") {
			code = "private_endpoint_not_allowed"
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
		return
	}
	if managedMode && sameGatewayEndpoint(baseURL, s.cfg.LiteLLMBaseURL) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_base_url"})
		return
	}
	modelID, models, err := normalizeValidatedModels(provider, in.ModelID, in.Models)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_model_id"})
		return
	}
	apiKey := strings.TrimSpace(in.APIKey)
	if apiKey != "" && (len(apiKey) < 8 || len(apiKey) > 4096 || strings.ContainsAny(apiKey, "\r\n\x00")) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_api_key"})
		return
	}

	s.llmMu.RLock()
	codec := s.llmCodec
	s.llmMu.RUnlock()

	if managedMode {
		effectiveKey := apiKey
		if effectiveKey == "" {
			existingCfg, found, loadErr := s.workspace.SystemLLMConfig(r.Context(), codec)
			if loadErr == nil && found && strings.TrimSpace(existingCfg.APIKey) != "" {
				effectiveKey = existingCfg.APIKey
			}
		}
		if effectiveKey == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "api_key_required"})
			return
		}
		candidate := workspace.SystemLLMConfig{
			Provider:  provider,
			BaseURL:   baseURL,
			ModelID:   modelID,
			Models:    models,
			APIKey:    effectiveKey,
			UpdatedBy: directoryUser(p).Username,
		}
		syncCtx, syncCancel := context.WithTimeout(r.Context(), 10*time.Second)
		syncErr := s.liteLLMClient().SyncModels(syncCtx, s.buildManagedLiteLLMSpecs(candidate))
		syncCancel()
		if syncErr != nil {
			slog.WarnContext(r.Context(), "sync models into LiteLLM gateway failed", "error", syncErr)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "litellm_sync_failed"})
			return
		}
	}

	saved, err := s.workspace.SaveSystemLLMConfig(r.Context(), codec, workspace.SystemLLMConfig{
		Provider:  provider,
		BaseURL:   baseURL,
		ModelID:   modelID,
		Models:    models,
		APIKey:    apiKey,
		UpdatedBy: directoryUser(p).Username,
	})
	if err != nil {
		if strings.Contains(err.Error(), "apiKey is required") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "api_key_required"})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "save_llm_settings_failed"})
		return
	}
	if managedMode {
		s.applyManagedSystemLLM(saved, "database")
	} else if err := s.applySystemLLM(saved, "database"); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_llm_settings"})
		return
	}

	runtimeSynced := true
	if managedMode {
		if err := s.reconcileRuntimeCredential(r.Context(), p); err != nil {
			runtimeSynced = false
			slog.WarnContext(r.Context(), "provision admin LiteLLM credential after onboarding failed", "error", err)
		}
	}
	if _, ok := s.agent.(runtime.SystemLLMConfigurer); ok {
		syncCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		syncErr := s.ensureBridgeLLMSynced(syncCtx)
		cancel()
		if syncErr != nil {
			runtimeSynced = false
			slog.WarnContext(r.Context(), "push system llm settings to runtime failed", "error", syncErr)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"configured":     true,
		"source":         "database",
		"managedByProxy": false,
		"runtimeMode":    s.cfg.RuntimeMode,
		"canConfigure":   s.canConfigureLLM(p),
		"runtimeSynced":  runtimeSynced,
		"provider":       saved.Provider,
		"baseUrl":        saved.BaseURL,
		"modelId":        saved.ModelID,
		"models":         saved.Models,
		"maskedApiKey":   saved.APIKeyHint,
		"updatedBy":      saved.UpdatedBy,
		"updatedAt":      saved.UpdatedAt,
	})
}
