package config

import (
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"tugantry/backend/internal/attachmentpolicy"
	"tugantry/backend/internal/modelcatalog"
	"tugantry/backend/internal/plugins"
	"tugantry/backend/internal/tencentsearch"
)

type Config struct {
	Environment                      string
	ScheduledTaskMinInterval         time.Duration
	ListenAddr                       string
	PublicURL                        string
	PublicAccessURL                  string
	PublicAccessAliases              []string
	AllowedOrigins                   []string
	FrontendURL                      string
	AuthMode                         string
	AdminUsername                    string
	AdminPassword                    string
	DevPrincipal                     string
	DevAliceDomainUsername           string
	DevAliceEmail                    string
	DevBobDomainUsername             string
	DevBobEmail                      string
	OIDCIssuer                       string
	OIDCPublicIssuer                 string
	OIDCClientID                     string
	OIDCClientSecret                 string
	OIDCRedirectURL                  string
	OIDCRequiredRole                 string
	OIDCPublicRequiredRole           string
	OIDCAdminRole                    string
	OIDCAdminUsers                   []string
	OIDCCAFile                       string
	OIDCInternalAddr                 string
	OIDCDiscoveryURL                 string
	OIDCRequireEmail                 bool
	SessionSecret                    string
	CookieSecure                     bool
	SessionIdle                      time.Duration
	SessionAbsolute                  time.Duration
	RuntimeMode                      string
	RuntimeBridgeURL                 string
	RuntimeBridgeRoutes              string
	RuntimeFilesURL                  string
	RuntimeBridgeToken               string
	RuntimeResourceProfile           string
	RuntimeStorageClass              string
	RequestTimeout                   time.Duration
	KubernetesNamespace              string
	BackendServiceName               string
	InternalBackendURL               string
	PiRuntimeImage                   string
	CodexRuntimeImage                string
	FileBrowserImage                 string
	BrowserImage                     string
	BrowserWorkerURL                 string
	BrowserWorkerToken               string
	BrowserIdle                      time.Duration
	BrowserMaxLifetime               time.Duration
	RuntimeIdle                      time.Duration
	RuntimeStartTimeout              time.Duration
	RuntimeStorageEnabled            bool
	RuntimeRestoreTimeout            time.Duration
	AttachmentPolicyVersion          int
	BridgeSecretName                 string
	ModelSecretName                  string
	LiteLLMBaseURL                   string
	LiteLLMModels                    []string
	CompanyDefaultModel              string
	GoalEvaluationModel              string
	LiteLLMAdminKey                  string
	LiteLLMManageModels              bool
	LiteLLMAPIKey                    string
	DeepSeekAPIKey                   string
	AnthropicAPIKey                  string
	LLMProvider                      string
	AllowPrivateLLMEndpoints         bool
	AllowPrivateIntegrationEndpoints bool
	LiteLLMUserPrefix                string
	RuntimeModelProxy                bool
	ModelProxyMaxUserTurns           int
	ModelProxyDailyBudget            int64
	PreprovisionedBridgeSecret       bool
	DatabasePath                     string
	NavigationBackupPath             string
	DreaminaAdapterURL               string
	DreaminaAdapterToken             string
	DreaminaDailyLimit               int
	NiuFluxURL                       string
	APISIXEgressKey                  string
	TencentWebSearchBaseURL          string
	TencentWebSearchGatewayKey       string
	TencentWebSearchKey              string
	QichachaWorkerURL                string
	QichachaWorkerToken              string
	GCXWorkerURL                     string
	GCXWorkerToken                   string
	ZhihuBaseURL                     string
	ZhihuGatewayKey                  string
	ZhihuAccessSecret                string
	WeComWorkerURL                   string
	WeComWorkerToken                 string
	MiniMaxBaseURL                   string
	MiniMaxGatewayKey                string
	MiniMaxAPIKey                    string
	MiniMaxCredentialVersion         string
	Hunyuan3DBaseURL                 string
	Hunyuan3DGatewayKey              string
	Hunyuan3DAPIKey                  string
	Hunyuan3DCredentialVersion       string
	OCRAdapterURL                    string
	OCRAdapterToken                  string
	MediaWorkerURL                   string
	MediaWorkerToken                 string
	VideoLibraryEnabled              bool
	VideoObjectMode                  string
	VideoObjectRoot                  string
	VideoObjectEndpoint              string
	VideoObjectRegion                string
	VideoObjectBucket                string
	VideoObjectPrefix                string
	VideoObjectAccessKey             string
	VideoObjectSecretKey             string
	VideoObjectPathStyle             bool
	VideoMaxBytes                    int64
	VideoIndexWorkerURL              string
	VideoIndexWorkerToken            string
	VideoIndexTimeout                time.Duration
	VideoASRProvider                 string
	VideoASRTimeout                  time.Duration
	VolcASRAPIKey                    string
	MarkItDownWorkerURL              string
	MarkItDownWorkerToken            string
	ChartWorkerURL                   string
	ChartWorkerToken                 string
	XiaohongshuWorkerURL             string
	XiaohongshuWorkerToken           string
	GiteaURL                         string
	LocalGiteaCredentialFile         string
	EchoFilesRoot                    string
	ASRProvider                      string
	TencentASRAppID                  string
	TencentASRSecretID               string
	TencentASRSecretKey              string
	TencentASREngineModelType        string
	ASRTimeout                       time.Duration
	ASRMaxDuration                   time.Duration
	DingTalkBotClientID              string
	DingTalkWorkerToken              string
	ConnectorEnabled                 bool
	ConnectorTokenKey                string
	ConnectorFRPServerAddr           string
	ConnectorFRPServerPort           int
	ConnectorFRPServerName           string
	ConnectorFRPInternalHost         string
	ConnectorFRPTrustedCAFile        string
	ConnectorFRPPluginToken          string
	ConnectorFRPRemotePortMin        int
	ConnectorFRPRemotePortMax        int
	ConnectorVersion                 string
	ConnectorDownloadsManifestURL    string
	ConnectorMacArm64DownloadURL     string
	ConnectorMacX64DownloadURL       string
	ConnectorWinX64DownloadURL       string
	AndroidVersion                   string
	AndroidDownloadsManifestURL      string
	AndroidDownloadURL               string

	AppBrandName string
	OTelTracesEndpoint string

	ObjectStorageEndpoint          string
	ObjectStorageRegion            string
	ObjectStorageBucket            string
	ObjectStoragePrefix            string
	ObjectStorageAccessKey         string
	ObjectStorageSecretKey         string
	ObjectStoragePathStyle         bool
	ObjectStorageAllowInsecureHTTP bool
	ObjectStorageSSE               bool
	ObjectStorageAutoCreateBucket  bool
	ObjectStorageMaxBytes          int64

	Plugins            *plugins.Registry
}

func Load() (Config, error) {
	c := Config{
		Environment: env("APP_ENV", "local"), ListenAddr: env("LISTEN_ADDR", ":8080"),
		PublicURL: env("PUBLIC_URL", "http://localhost:3000"), PublicAccessURL: strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_ACCESS_URL")), "/"), FrontendURL: env("FRONTEND_URL", "http://localhost:3000"),
		AuthMode:               env("AUTH_MODE", "oidc"),
		AdminUsername:          strings.ToLower(env("ADMIN_USERNAME", "admin")),
		AdminPassword:          os.Getenv("ADMIN_PASSWORD"),
		DevPrincipal:           env("DEV_PRINCIPAL", "local-developer"),
		DevAliceDomainUsername: strings.ToLower(strings.TrimSpace(os.Getenv("DEV_ALICE_DOMAIN_USERNAME"))),
		DevAliceEmail:          strings.ToLower(strings.TrimSpace(os.Getenv("DEV_ALICE_EMAIL"))),
		DevBobDomainUsername:   strings.ToLower(strings.TrimSpace(os.Getenv("DEV_BOB_DOMAIN_USERNAME"))),
		DevBobEmail:            strings.ToLower(strings.TrimSpace(os.Getenv("DEV_BOB_EMAIL"))),
		OIDCIssuer:             strings.TrimRight(strings.TrimSpace(os.Getenv("OIDC_ISSUER")), "/"),
		OIDCPublicIssuer:       strings.TrimRight(strings.TrimSpace(os.Getenv("OIDC_PUBLIC_ISSUER")), "/"),
		OIDCClientID:           env("OIDC_CLIENT_ID", "tugantry"), OIDCClientSecret: os.Getenv("OIDC_CLIENT_SECRET"),
		OIDCRedirectURL:        env("OIDC_REDIRECT_URL", "http://localhost:3000/api/v1/auth/callback"),
		OIDCRequiredRole:       strings.TrimSpace(os.Getenv("OIDC_REQUIRED_ROLE")),
		OIDCPublicRequiredRole: strings.TrimSpace(os.Getenv("OIDC_PUBLIC_REQUIRED_ROLE")),
		OIDCAdminRole:          strings.TrimSpace(os.Getenv("OIDC_ADMIN_ROLE")),
		OIDCAdminUsers:         envLowerList("OIDC_ADMIN_USERS"),
		OIDCCAFile:             strings.TrimSpace(os.Getenv("OIDC_CA_FILE")),
		OIDCInternalAddr:       strings.TrimSpace(os.Getenv("OIDC_INTERNAL_ADDR")),
		OIDCDiscoveryURL:       strings.TrimRight(strings.TrimSpace(os.Getenv("OIDC_DISCOVERY_URL")), "/"),
		OIDCRequireEmail:       envBool("OIDC_REQUIRE_EMAIL", true),
		SessionSecret:          os.Getenv("SESSION_SECRET"),
		CookieSecure:           envBool("COOKIE_SECURE", true), SessionIdle: envDuration("SESSION_IDLE", time.Hour),
		SessionAbsolute: envDuration("SESSION_ABSOLUTE", 8*time.Hour), RuntimeMode: env("RUNTIME_MODE", "bridge"),
		RuntimeBridgeURL: env("RUNTIME_BRIDGE_URL", "http://pi-runtime:8787"), RuntimeBridgeRoutes: strings.TrimSpace(os.Getenv("RUNTIME_BRIDGE_ROUTES")), RuntimeFilesURL: env("RUNTIME_FILES_URL", "http://pi-runtime:8081"), RuntimeBridgeToken: os.Getenv("RUNTIME_BRIDGE_TOKEN"), RuntimeResourceProfile: env("RUNTIME_RESOURCE_PROFILE", "standard"), RuntimeStorageClass: strings.TrimSpace(os.Getenv("RUNTIME_STORAGE_CLASS")),
		RequestTimeout:      envDuration("REQUEST_TIMEOUT", 5*time.Minute),
		KubernetesNamespace: env("KUBERNETES_NAMESPACE", "tugantry"), BackendServiceName: strings.TrimSpace(env("BACKEND_SERVICE_NAME", "tugantry-backend")), InternalBackendURL: strings.TrimRight(strings.TrimSpace(os.Getenv("TUGANTRY_INTERNAL_BACKEND_URL")), "/"), PiRuntimeImage: os.Getenv("PI_RUNTIME_IMAGE"), CodexRuntimeImage: os.Getenv("CODEX_RUNTIME_IMAGE"), FileBrowserImage: os.Getenv("FILE_BROWSER_IMAGE"), BrowserImage: os.Getenv("BROWSER_IMAGE"),
		BrowserWorkerURL: strings.TrimSpace(os.Getenv("BROWSER_WORKER_URL")), BrowserWorkerToken: os.Getenv("BROWSER_WORKER_TOKEN"), BrowserIdle: envDuration("BROWSER_IDLE_TIMEOUT", time.Hour), BrowserMaxLifetime: envDuration("BROWSER_MAX_LIFETIME", 24*time.Hour),
		RuntimeIdle: envDuration("RUNTIME_IDLE_TIMEOUT", 2*time.Hour), RuntimeStartTimeout: envDuration("RUNTIME_START_TIMEOUT", 3*time.Minute),
		RuntimeStorageEnabled:            envBool("RUNTIME_STORAGE_LIFECYCLE_ENABLED", false),
		RuntimeRestoreTimeout:            envDuration("RUNTIME_STORAGE_RESTORE_TIMEOUT", 30*time.Minute),
		AttachmentPolicyVersion:          envInt("ATTACHMENT_POLICY_VERSION", attachmentpolicy.Current().Version),
		BridgeSecretName:                 env("BRIDGE_SECRET_NAME", "tugantry-backend-secrets"),
		ModelSecretName:                  env("MODEL_SECRET_NAME", "tugantry-model-secrets"),
		LiteLLMBaseURL:                   strings.TrimRight(firstEnv("LITELLM_BASE_URL", "LLM_BASE_URL"), "/"),
		LiteLLMModels:                    firstEnvList("LITELLM_MODELS", "LLM_MODELS"),
		CompanyDefaultModel:              firstEnv("COMPANY_DEFAULT_MODEL", "DEFAULT_MODEL_ID", "LLM_MODEL"),
		GoalEvaluationModel:              os.Getenv("GOAL_EVALUATION_MODEL"),
		LiteLLMAdminKey:                  os.Getenv("LITELLM_ADMIN_KEY"),
		LiteLLMManageModels:              envBool("LITELLM_MANAGE_MODELS", false),
		LiteLLMAPIKey:                    firstEnv("LITELLM_API_KEY", "LLM_API_KEY", "OPENAI_API_KEY"),
		DeepSeekAPIKey:                   strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")),
		AnthropicAPIKey:                  strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")),
		LLMProvider:                      strings.ToLower(strings.TrimSpace(firstEnv("LLM_PROVIDER", "LITELLM_PROVIDER"))),
		AllowPrivateLLMEndpoints:         envBool("ALLOW_PRIVATE_LLM_ENDPOINTS", env("APP_ENV", "local") == "local"),
		AllowPrivateIntegrationEndpoints: envBool("ALLOW_PRIVATE_INTEGRATION_ENDPOINTS", env("APP_ENV", "local") == "local"),
		LiteLLMUserPrefix:                env("LITELLM_USER_PREFIX", "tugantry"),
		RuntimeModelProxy:                envBool("RUNTIME_MODEL_PROXY_ENABLED", false),
		ModelProxyMaxUserTurns:           envInt("MODEL_PROXY_MAX_CONCURRENT_TURNS_PER_USER", 1),
		ModelProxyDailyBudget:            envInt64("MODEL_PROXY_DAILY_TOKEN_BUDGET", 0),
		PreprovisionedBridgeSecret:       envBool("RUNTIME_PREPROVISIONED_BRIDGE_SECRET", false),
		DatabasePath:                     databaseSource(),
		NavigationBackupPath:             strings.TrimSpace(os.Getenv("NAVIGATION_MIGRATION_BACKUP_PATH")),
		DreaminaAdapterURL:               env("DREAMINA_ADAPTER_URL", ""),
		DreaminaAdapterToken:             os.Getenv("DREAMINA_ADAPTER_TOKEN"),
		DreaminaDailyLimit:               envInt("DREAMINA_DAILY_LIMIT", 20),
		NiuFluxURL:                       strings.TrimRight(strings.TrimSpace(os.Getenv("NIUFLUX_URL")), "/"),
		APISIXEgressKey:                  os.Getenv("APISIX_EGRESS_KEY"),
		TencentWebSearchBaseURL:          strings.TrimRight(env("TENCENT_WEB_SEARCH_BASE_URL", "https://api.wsa.cloud.tencent.com"), "/"),
		TencentWebSearchGatewayKey:       os.Getenv("TENCENT_WEB_SEARCH_GATEWAY_KEY"),
		TencentWebSearchKey:              strings.TrimSpace(os.Getenv("TENCENT_WEB_SEARCH_API_KEY")),
		QichachaWorkerURL:                env("QICHACHA_WORKER_URL", ""),
		QichachaWorkerToken:              strings.TrimSpace(os.Getenv("QICHACHA_WORKER_TOKEN")),
		GCXWorkerURL:                     env("GCX_WORKER_URL", ""),
		GCXWorkerToken:                   strings.TrimSpace(os.Getenv("GCX_WORKER_TOKEN")),
		ZhihuBaseURL:                     strings.TrimRight(env("ZHIHU_BASE_URL", "https://developer.zhihu.com"), "/"),
		ZhihuGatewayKey:                  os.Getenv("ZHIHU_GATEWAY_KEY"),
		ZhihuAccessSecret:                os.Getenv("ZHIHU_ACCESS_SECRET"),
		WeComWorkerURL:                   env("WECOM_WORKER_URL", ""),
		WeComWorkerToken:                 strings.TrimSpace(os.Getenv("WECOM_WORKER_TOKEN")),
		MiniMaxBaseURL:                   strings.TrimRight(env("MINIMAX_BASE_URL", "https://api.minimaxi.com"), "/"),
		MiniMaxGatewayKey:                os.Getenv("MINIMAX_GATEWAY_KEY"),
		MiniMaxAPIKey:                    os.Getenv("MINIMAX_API_KEY"),
		MiniMaxCredentialVersion:         strings.TrimSpace(os.Getenv("MINIMAX_CREDENTIAL_VERSION")),
		Hunyuan3DBaseURL:                 strings.TrimRight(env("HUNYUAN_3D_BASE_URL", "https://api.ai3d.cloud.tencent.com"), "/"),
		Hunyuan3DGatewayKey:              os.Getenv("HUNYUAN_3D_GATEWAY_KEY"),
		Hunyuan3DAPIKey:                  os.Getenv("HUNYUAN_3D_API_KEY"),
		Hunyuan3DCredentialVersion:       strings.TrimSpace(os.Getenv("HUNYUAN_3D_CREDENTIAL_VERSION")),
		OCRAdapterURL:                    env("OCR_ADAPTER_URL", ""),
		OCRAdapterToken:                  os.Getenv("OCR_ADAPTER_TOKEN"),
		MediaWorkerURL:                   env("MEDIA_WORKER_URL", ""),
		MediaWorkerToken:                 os.Getenv("MEDIA_WORKER_TOKEN"),
		VideoLibraryEnabled:              envBool("VIDEO_LIBRARY_ENABLED", false),
		VideoObjectMode:                  strings.ToLower(strings.TrimSpace(os.Getenv("VIDEO_OBJECT_MODE"))),
		VideoObjectRoot:                  strings.TrimSpace(os.Getenv("VIDEO_OBJECT_ROOT")),
		VideoObjectEndpoint:              strings.TrimSpace(os.Getenv("VIDEO_OBJECT_ENDPOINT")),
		VideoObjectRegion:                strings.TrimSpace(os.Getenv("VIDEO_OBJECT_REGION")),
		VideoObjectBucket:                strings.TrimSpace(os.Getenv("VIDEO_OBJECT_BUCKET")),
		VideoObjectPrefix:                strings.TrimSpace(os.Getenv("VIDEO_OBJECT_PREFIX")),
		VideoObjectAccessKey:             strings.TrimSpace(os.Getenv("VIDEO_OBJECT_ACCESS_KEY")),
		VideoObjectSecretKey:             os.Getenv("VIDEO_OBJECT_SECRET_KEY"),
		VideoObjectPathStyle:             envBool("VIDEO_OBJECT_PATH_STYLE", false),
		VideoMaxBytes:                    envInt64("VIDEO_MAX_BYTES", 2<<30),
		VideoIndexWorkerURL:              strings.TrimSpace(os.Getenv("VIDEO_INDEX_WORKER_URL")),
		VideoIndexWorkerToken:            os.Getenv("VIDEO_INDEX_WORKER_TOKEN"),
		VideoIndexTimeout:                envDuration("VIDEO_INDEX_TIMEOUT", 2*time.Hour),
		VideoASRProvider:                 strings.ToLower(env("VIDEO_ASR_PROVIDER", "volc")),
		VideoASRTimeout:                  envDuration("VIDEO_ASR_TIMEOUT", 10*time.Minute),
		VolcASRAPIKey:                    strings.TrimSpace(os.Getenv("VOLC_ASR_API_KEY")),
		MarkItDownWorkerURL:              env("MARKITDOWN_WORKER_URL", ""),
		MarkItDownWorkerToken:            os.Getenv("MARKITDOWN_WORKER_TOKEN"),
		ChartWorkerURL:                   env("CHART_WORKER_URL", ""),
		ChartWorkerToken:                 os.Getenv("CHART_WORKER_TOKEN"),
		XiaohongshuWorkerURL:             env("XIAOHONGSHU_WORKER_URL", ""),
		XiaohongshuWorkerToken:           os.Getenv("XIAOHONGSHU_WORKER_TOKEN"),
		GiteaURL:                         strings.TrimRight(strings.TrimSpace(os.Getenv("GITEA_URL")), "/"),
		LocalGiteaCredentialFile:         strings.TrimSpace(os.Getenv("LOCAL_GITEA_CREDENTIAL_FILE")),
		EchoFilesRoot:                    strings.TrimSpace(os.Getenv("ECHO_FILES_ROOT")),
		ASRProvider:                      strings.ToLower(env("ASR_PROVIDER", "disabled")),
		TencentASRAppID:                  strings.TrimSpace(os.Getenv("TENCENT_ASR_APPID")),
		TencentASRSecretID:               strings.TrimSpace(os.Getenv("TENCENT_ASR_SECRET_ID")),
		TencentASRSecretKey:              os.Getenv("TENCENT_ASR_SECRET_KEY"),
		TencentASREngineModelType:        env("TENCENT_ASR_ENGINE_MODEL_TYPE", "16k_zh"),
		ASRTimeout:                       envDuration("ASR_TIMEOUT", 15*time.Second),
		ASRMaxDuration:                   envDuration("ASR_MAX_DURATION", 5*time.Minute),
		DingTalkBotClientID:              strings.TrimSpace(os.Getenv("DINGTALK_BOT_CLIENT_ID")),
		DingTalkWorkerToken:              os.Getenv("DINGTALK_WORKER_TOKEN"),
		ConnectorEnabled:                 envBool("CONNECTOR_ENABLED", false),
		ConnectorTokenKey:                os.Getenv("CONNECTOR_TOKEN_KEY"),
		ConnectorFRPServerAddr:           strings.TrimSpace(os.Getenv("CONNECTOR_FRP_SERVER_ADDR")),
		ConnectorFRPServerPort:           envInt("CONNECTOR_FRP_SERVER_PORT", 7000),
		ConnectorFRPServerName:           strings.TrimSpace(os.Getenv("CONNECTOR_FRP_SERVER_NAME")),
		ConnectorFRPInternalHost:         strings.TrimSpace(os.Getenv("CONNECTOR_FRP_INTERNAL_HOST")),
		ConnectorFRPTrustedCAFile:        strings.TrimSpace(os.Getenv("CONNECTOR_FRP_TRUSTED_CA_FILE")),
		ConnectorFRPPluginToken:          strings.TrimSpace(os.Getenv("CONNECTOR_FRP_PLUGIN_TOKEN")),
		ConnectorFRPRemotePortMin:        envInt("CONNECTOR_FRP_REMOTE_PORT_MIN", 24000),
		ConnectorFRPRemotePortMax:        envInt("CONNECTOR_FRP_REMOTE_PORT_MAX", 24999),
		ConnectorVersion:                 strings.TrimSpace(os.Getenv("CONNECTOR_VERSION")),
		ConnectorDownloadsManifestURL:    strings.TrimSpace(os.Getenv("CONNECTOR_DOWNLOADS_MANIFEST_URL")),
		ConnectorMacArm64DownloadURL:     strings.TrimSpace(os.Getenv("CONNECTOR_MAC_ARM64_DOWNLOAD_URL")),
		ConnectorMacX64DownloadURL:       strings.TrimSpace(os.Getenv("CONNECTOR_MAC_X64_DOWNLOAD_URL")),
		ConnectorWinX64DownloadURL:       strings.TrimSpace(os.Getenv("CONNECTOR_WIN_X64_DOWNLOAD_URL")),
		AndroidVersion:                   strings.TrimSpace(os.Getenv("ANDROID_VERSION")),
		AndroidDownloadsManifestURL:      strings.TrimSpace(os.Getenv("ANDROID_DOWNLOADS_MANIFEST_URL")),
		AndroidDownloadURL:               strings.TrimSpace(os.Getenv("ANDROID_DOWNLOAD_URL")),
		AppBrandName:                     env("APP_BRAND_NAME", env("NEXT_PUBLIC_APP_BRAND_NAME", "TuGantry")),
		OTelTracesEndpoint:               strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")),
		ObjectStorageEndpoint:            strings.TrimRight(strings.TrimSpace(os.Getenv("OBJECT_STORAGE_ENDPOINT")), "/"),
		ObjectStorageRegion:              strings.TrimSpace(env("OBJECT_STORAGE_REGION", "us-east-1")),
		ObjectStorageBucket:              strings.TrimSpace(os.Getenv("OBJECT_STORAGE_BUCKET")),
		ObjectStoragePrefix:              strings.Trim(strings.TrimSpace(os.Getenv("OBJECT_STORAGE_PREFIX")), "/"),
		ObjectStorageAccessKey:           strings.TrimSpace(os.Getenv("OBJECT_STORAGE_ACCESS_KEY")),
		ObjectStorageSecretKey:           os.Getenv("OBJECT_STORAGE_SECRET_KEY"),
		ObjectStoragePathStyle:           envBool("OBJECT_STORAGE_PATH_STYLE", false),
		ObjectStorageAllowInsecureHTTP:   envBool("OBJECT_STORAGE_ALLOW_INSECURE_HTTP", false),
		ObjectStorageSSE:                 envBool("OBJECT_STORAGE_SSE", true),
		ObjectStorageAutoCreateBucket:    envBool("OBJECT_STORAGE_AUTO_CREATE_BUCKET", false),
		ObjectStorageMaxBytes:            envInt64("OBJECT_STORAGE_MAX_BYTES", 50<<20),
	}
	switch env("SCHEDULED_TASK_MIN_INTERVAL", "15m") {
	case "15m":
		c.ScheduledTaskMinInterval = 15 * time.Minute
	case "10m":
		c.ScheduledTaskMinInterval = 10 * time.Minute
	default:
		return Config{}, errors.New("invalid SCHEDULED_TASK_MIN_INTERVAL")
	}
	if explicitModel := firstEnv("DEFAULT_MODEL_ID", "LLM_MODEL"); len(c.LiteLLMModels) == 0 && explicitModel != "" && c.LiteLLMBaseURL != "" {
		c.LiteLLMModels = []string{explicitModel}
	}
	if c.CompanyDefaultModel == "" {
		if len(c.LiteLLMModels) > 0 {
			c.CompanyDefaultModel = c.LiteLLMModels[0]
		} else {
			c.CompanyDefaultModel = modelcatalog.Default()
		}
	}
	c.GoalEvaluationModel = strings.TrimSpace(c.GoalEvaluationModel)
	if c.GoalEvaluationModel == "" {
		c.GoalEvaluationModel = c.CompanyDefaultModel
	}
	c.PublicAccessAliases = envList("PUBLIC_ACCESS_ALIASES")
	if err := c.validatePublicAccessAliases(); err != nil {
		return c, err
	}
	c.AllowedOrigins = envList("ALLOWED_ORIGINS")
	if len(c.AllowedOrigins) == 0 {
		c.AllowedOrigins = []string{c.PublicURL}
		if c.PublicAccessURL != "" {
			c.AllowedOrigins = append(c.AllowedOrigins, c.PublicAccessURL)
			c.AllowedOrigins = append(c.AllowedOrigins, c.PublicAccessAliases...)
		}
	}
	if c.AuthMode != "oidc" && c.AuthMode != "dev" && c.AuthMode != "builtin" {
		return c, fmt.Errorf("unsupported AUTH_MODE %q", c.AuthMode)
	}
	if c.AuthMode == "builtin" {
		if !devDomainUsernamePattern.MatchString(c.AdminUsername) {
			return c, errors.New("ADMIN_USERNAME must be a valid username")
		}
		if c.AdminPassword != "" && (len(c.AdminPassword) < 8 || len(c.AdminPassword) > 256 || strings.ContainsRune(c.AdminPassword, '\x00')) {
			return c, errors.New("ADMIN_PASSWORD must be between 8 and 256 characters")
		}
		if isDeployedEnvironment(c.Environment) && len(c.SessionSecret) < 32 {
			return c, errors.New("SESSION_SECRET must contain at least 32 characters")
		}
	}
	if c.AuthMode == "dev" && c.Environment != "local" && c.Environment != "test" {
		return c, errors.New("AUTH_MODE=dev is only allowed in local or test")
	}
	if c.AuthMode != "dev" && (c.DevAliceDomainUsername != "" || c.DevAliceEmail != "" || c.DevBobDomainUsername != "" || c.DevBobEmail != "") {
		return c, errors.New("DEV_ALICE/BOB domain identity overrides require AUTH_MODE=dev")
	}
	for identity, override := range map[string][2]string{
		"DEV_ALICE": {c.DevAliceDomainUsername, c.DevAliceEmail},
		"DEV_BOB":   {c.DevBobDomainUsername, c.DevBobEmail},
	} {
		username, email := override[0], override[1]
		if (username == "") != (email == "") {
			return c, fmt.Errorf("%s_DOMAIN_USERNAME and %s_EMAIL must be configured together", identity, identity)
		}
		if username != "" && !validDevDomainIdentity(username, email) {
			return c, fmt.Errorf("%s domain identity is invalid or the email prefix does not match the username", identity)
		}
	}
	if c.AuthMode == "oidc" {
		if c.OIDCIssuer == "" {
			return c, errors.New("OIDC_ISSUER is required when AUTH_MODE=oidc")
		}
		if c.OIDCClientSecret == "" {
			return c, errors.New("OIDC_CLIENT_SECRET is required")
		}
		if len(c.SessionSecret) < 32 {
			return c, errors.New("SESSION_SECRET must contain at least 32 characters")
		}
		if c.PublicAccessURL != "" && (!validHTTPSOrigin(c.PublicAccessURL) || c.OIDCPublicRequiredRole == "" || c.OIDCPublicRequiredRole == c.OIDCRequiredRole) {
			return c, errors.New("PUBLIC_ACCESS_URL requires an HTTPS origin and a distinct OIDC_PUBLIC_REQUIRED_ROLE")
		}
		if c.PublicAccessURL != "" && !validOIDCIssuerAlias(c.OIDCIssuer, c.OIDCPublicIssuer) {
			return c, errors.New("PUBLIC_ACCESS_URL requires OIDC_PUBLIC_ISSUER to be an HTTPS alias for the same realm as OIDC_ISSUER")
		}
		if c.OIDCCAFile != "" && !validConnectorCAFile(c.OIDCCAFile) {
			return c, errors.New("OIDC_CA_FILE must reference an existing PEM certificate file without private keys")
		}
		if c.OIDCInternalAddr != "" && !validHostPort(c.OIDCInternalAddr) {
			return c, errors.New("OIDC_INTERNAL_ADDR must be a valid host:port")
		}
		if c.OIDCDiscoveryURL != "" {
			parsed, err := url.Parse(c.OIDCDiscoveryURL)
			if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
				return c, errors.New("OIDC_DISCOVERY_URL must be an HTTP(S) URL without credentials, query, or fragment")
			}
		}
	}
	if c.RuntimeMode != "echo" && c.RuntimeMode != "bridge" && c.RuntimeMode != "kubernetes" {
		return c, fmt.Errorf("unsupported RUNTIME_MODE %q", c.RuntimeMode)
	}
	if c.RuntimeResourceProfile != "standard" && c.RuntimeResourceProfile != "compact" {
		return c, fmt.Errorf("unsupported RUNTIME_RESOURCE_PROFILE %q", c.RuntimeResourceProfile)
	}
	if c.RuntimeMode == "echo" && c.Environment != "local" && c.Environment != "test" {
		return c, errors.New("RUNTIME_MODE=echo is only allowed in local or test")
	}
	if (c.DingTalkBotClientID == "") != (c.DingTalkWorkerToken == "") {
		return c, errors.New("DINGTALK_BOT_CLIENT_ID and DINGTALK_WORKER_TOKEN must be configured together")
	}
	if c.DingTalkWorkerToken != "" && len(c.DingTalkWorkerToken) < 32 {
		return c, errors.New("DINGTALK_WORKER_TOKEN must contain at least 32 characters")
	}
	if c.Environment != "test" && (c.DingTalkWorkerToken != "" || c.WeComWorkerToken != "") && len(c.SessionSecret) < 32 {
		return c, errors.New("SESSION_SECRET must contain at least 32 characters when DingTalk or WeCom worker integration is enabled")
	}
	if c.RuntimeMode == "bridge" && c.RuntimeBridgeToken == "" {
		return c, errors.New("RUNTIME_BRIDGE_TOKEN is required")
	}
	if c.LocalGiteaCredentialFile != "" && (c.Environment != "local" || c.RuntimeMode != "bridge" || !filepath.IsAbs(c.LocalGiteaCredentialFile)) {
		return c, errors.New("LOCAL_GITEA_CREDENTIAL_FILE requires local bridge mode and an absolute path")
	}
	if c.RuntimeMode == "kubernetes" && (c.RuntimeBridgeToken == "" || c.PiRuntimeImage == "" || c.CodexRuntimeImage == "" || c.FileBrowserImage == "" || c.BrowserImage == "") {
		return c, errors.New("kubernetes runtime requires RUNTIME_BRIDGE_TOKEN, PI_RUNTIME_IMAGE, CODEX_RUNTIME_IMAGE, FILE_BROWSER_IMAGE, and BROWSER_IMAGE")
	}
	if !backendServiceNamePattern.MatchString(c.BackendServiceName) {
		return c, errors.New("BACKEND_SERVICE_NAME must be a valid DNS label")
	}
	if (c.OCRAdapterURL == "") != (c.OCRAdapterToken == "") || (c.OCRAdapterURL != "" && len(c.OCRAdapterToken) < 32) {
		return c, errors.New("OCR_ADAPTER_URL and an OCR_ADAPTER_TOKEN of at least 32 characters must be configured together")
	}
	if (c.MediaWorkerURL == "") != (c.MediaWorkerToken == "") || (c.MediaWorkerURL != "" && len(c.MediaWorkerToken) < 32) {
		return c, errors.New("MEDIA_WORKER_URL and a MEDIA_WORKER_TOKEN of at least 32 characters must be configured together")
	}
	if c.VideoLibraryEnabled || os.Getenv("NIUFLUX_ENABLED") == "true" {
		if c.VideoObjectMode != "local" && c.VideoObjectMode != "s3" {
			return c, errors.New("enabled video library or NiuFlux requires VIDEO_OBJECT_MODE=local or s3")
		}
		if c.VideoObjectMode == "local" {
			if !filepath.IsAbs(c.VideoObjectRoot) || (isDeployedEnvironment(c.Environment) && c.Environment != "local") {
				return c, errors.New("local video object storage requires an absolute root and is not allowed in deployed environments")
			}
		} else if !validHTTPSURL(c.VideoObjectEndpoint) || c.VideoObjectRegion == "" || c.VideoObjectBucket == "" || c.VideoObjectAccessKey == "" || c.VideoObjectSecretKey == "" {
			return c, errors.New("S3 video object storage configuration is incomplete or insecure")
		}
	}
	if c.VideoLibraryEnabled {
		if c.VideoMaxBytes < 1<<20 || c.VideoMaxBytes > 20<<30 || c.VideoIndexTimeout < time.Minute || c.VideoIndexTimeout > 12*time.Hour || c.VideoASRTimeout < time.Minute || c.VideoASRTimeout > 30*time.Minute {
			return c, errors.New("video library size or timeout limit is invalid")
		}
		if c.VideoASRProvider != "volc" || len(c.VolcASRAPIKey) < 8 {
			return c, errors.New("enabled video library requires VIDEO_ASR_PROVIDER=volc and VOLC_ASR_API_KEY")
		}
		if c.VideoIndexWorkerURL == "" || len(c.VideoIndexWorkerToken) < 32 {
			return c, errors.New("enabled video library requires VIDEO_INDEX_WORKER_URL and a strong VIDEO_INDEX_WORKER_TOKEN")
		}
	}
	if (c.MarkItDownWorkerURL == "") != (c.MarkItDownWorkerToken == "") || (c.MarkItDownWorkerURL != "" && len(c.MarkItDownWorkerToken) < 32) {
		return c, errors.New("MARKITDOWN_WORKER_URL and a MARKITDOWN_WORKER_TOKEN of at least 32 characters must be configured together")
	}
	if (c.ChartWorkerURL == "") != (c.ChartWorkerToken == "") || (c.ChartWorkerURL != "" && len(c.ChartWorkerToken) < 32) {
		return c, errors.New("CHART_WORKER_URL and a CHART_WORKER_TOKEN of at least 32 characters must be configured together")
	}
	if (c.XiaohongshuWorkerURL == "") != (c.XiaohongshuWorkerToken == "") || (c.XiaohongshuWorkerURL != "" && len(c.XiaohongshuWorkerToken) < 32) {
		return c, errors.New("XIAOHONGSHU_WORKER_URL and a XIAOHONGSHU_WORKER_TOKEN of at least 32 characters must be configured together")
	}
	if !validIntegrationBaseURL(c.MiniMaxBaseURL, c.AllowPrivateIntegrationEndpoints) {
		return c, errors.New("MINIMAX_BASE_URL must use https (or http only when ALLOW_PRIVATE_INTEGRATION_ENDPOINTS=true)")
	}
	if !validIntegrationBaseURL(c.TencentWebSearchBaseURL, c.AllowPrivateIntegrationEndpoints) {
		return c, errors.New("TENCENT_WEB_SEARCH_BASE_URL must use https (or http only when ALLOW_PRIVATE_INTEGRATION_ENDPOINTS=true)")
	}
	if c.MiniMaxCredentialVersion == "" {
		c.MiniMaxCredentialVersion = "dynamic-v1"
	}
	if !validIntegrationBaseURL(c.Hunyuan3DBaseURL, c.AllowPrivateIntegrationEndpoints) {
		return c, errors.New("HUNYUAN_3D_BASE_URL must use https (or http only when ALLOW_PRIVATE_INTEGRATION_ENDPOINTS=true)")
	}
	if c.Hunyuan3DCredentialVersion == "" {
		c.Hunyuan3DCredentialVersion = "dynamic-v1"
	}
	if (c.QichachaWorkerURL == "") != (c.QichachaWorkerToken == "") || (c.QichachaWorkerURL != "" && len(c.QichachaWorkerToken) < 32) {
		return c, errors.New("QICHACHA_WORKER_URL and a QICHACHA_WORKER_TOKEN of at least 32 characters must be configured together")
	}
	if (c.GCXWorkerURL == "") != (c.GCXWorkerToken == "") || (c.GCXWorkerURL != "" && len(c.GCXWorkerToken) < 32) {
		return c, errors.New("GCX_WORKER_URL and a GCX_WORKER_TOKEN of at least 32 characters must be configured together")
	}
	if !validIntegrationBaseURL(c.ZhihuBaseURL, c.AllowPrivateIntegrationEndpoints) {
		return c, errors.New("ZHIHU_BASE_URL must use https (or http only when ALLOW_PRIVATE_INTEGRATION_ENDPOINTS=true)")
	}
	if (c.WeComWorkerURL == "") != (c.WeComWorkerToken == "") || (c.WeComWorkerURL != "" && len(c.WeComWorkerToken) < 32) {
		return c, errors.New("WECOM_WORKER_URL and a WECOM_WORKER_TOKEN of at least 32 characters must be configured together")
	}
	if (c.DreaminaAdapterURL == "") != (c.DreaminaAdapterToken == "") || (c.DreaminaAdapterURL != "" && len(c.DreaminaAdapterToken) < 32) {
		return c, errors.New("DREAMINA_ADAPTER_URL and a DREAMINA_ADAPTER_TOKEN of at least 32 characters must be configured together")
	}
	if c.BrowserIdle < time.Minute || c.BrowserMaxLifetime < c.BrowserIdle || c.BrowserMaxLifetime > 24*time.Hour {
		return c, errors.New("browser lifecycle limits are invalid")
	}
	if c.BrowserWorkerURL != "" && len(c.BrowserWorkerToken) < 32 {
		return c, errors.New("BROWSER_WORKER_TOKEN must contain at least 32 characters when BROWSER_WORKER_URL is set")
	}
	if c.Environment != "test" && c.DatabasePath == "" {
		return c, errors.New("DATABASE_URL or DATABASE_PATH is required outside tests")
	}
	if c.RuntimeMode == "kubernetes" && c.DatabasePath == "" {
		return c, errors.New("kubernetes runtime requires DATABASE_URL for shared PostgreSQL")
	}
	if isMemoryDatabase(c.DatabasePath) && (c.Environment != "test" || c.RuntimeMode == "kubernetes") {
		return c, errors.New("in-memory SQLite is only allowed in non-kubernetes tests")
	}
	if c.RuntimeMode == "kubernetes" && !isPostgresDatabase(c.DatabasePath) {
		return c, errors.New("kubernetes runtime requires a PostgreSQL DATABASE_URL")
	}
	if c.RuntimeMode == "kubernetes" {
		if c.Environment == "production" && !envBool("PG_RELAX_SSL", false) {
			if !isSecurePostgresDatabase(c.DatabasePath) {
				return c, errors.New("kubernetes PostgreSQL DATABASE_URL requires credentials and sslmode=verify-full")
			}
		} else if !hasPostgresCredentials(c.DatabasePath) {
			return c, errors.New("kubernetes PostgreSQL DATABASE_URL requires credentials")
		}
	}
	if isDeployedEnvironment(c.Environment) && !isPostgresDatabase(c.DatabasePath) && (c.NavigationBackupPath == "" || !filepath.IsAbs(c.NavigationBackupPath) || c.NavigationBackupPath == c.DatabasePath) {
		return c, errors.New("deployed environments require a distinct absolute NAVIGATION_MIGRATION_BACKUP_PATH on persistent storage")
	}
	if c.DreaminaDailyLimit < 1 || c.DreaminaDailyLimit > 1000 {
		return c, errors.New("DREAMINA_DAILY_LIMIT must be between 1 and 1000")
	}
	if _, ok := attachmentpolicy.ForVersion(c.AttachmentPolicyVersion); !ok {
		return c, fmt.Errorf("unsupported ATTACHMENT_POLICY_VERSION %d", c.AttachmentPolicyVersion)
	}
	if len(c.LiteLLMModels) > 0 {
		if !liteLLMConfigUserPrefixPattern.MatchString(c.LiteLLMUserPrefix) {
			return c, errors.New("LITELLM_USER_PREFIX must be a lowercase DNS label up to 48 characters")
		}
		if c.LiteLLMBaseURL != "" || c.RuntimeMode != "echo" || c.LiteLLMAdminKey != "" {
			gateway, err := url.Parse(c.LiteLLMBaseURL)
			schemeOK := err == nil && (gateway.Scheme == "https" || (gateway.Scheme == "http" && c.AllowPrivateLLMEndpoints))
			if !schemeOK || gateway.Host == "" || gateway.User != nil || gateway.RawQuery != "" || gateway.Fragment != "" {
				return c, errors.New("LITELLM_BASE_URL must be an HTTP(S) endpoint without credentials, query, or fragment")
			}
		}
		for _, model := range c.LiteLLMModels {
			if !modelIDPattern.MatchString(model) {
				return c, errors.New("LITELLM_MODELS contains an invalid model alias")
			}
			if modelcatalog.IsRetired(model) {
				return c, errors.New("LITELLM_MODELS contains an unsupported model")
			}
		}
		if isDeployedEnvironment(c.Environment) {
			if c.LiteLLMAdminKey != "" && len(c.LiteLLMAdminKey) < 16 {
				return c, errors.New("LITELLM_ADMIN_KEY must contain at least 16 characters")
			}
			for _, direct := range []struct {
				name  string
				value string
			}{
				{name: "LITELLM_API_KEY / LLM_API_KEY", value: c.LiteLLMAPIKey},
				{name: "DEEPSEEK_API_KEY", value: c.DeepSeekAPIKey},
				{name: "ANTHROPIC_API_KEY", value: c.AnthropicAPIKey},
			} {
				if direct.value != "" && len(direct.value) < 8 {
					return c, fmt.Errorf("%s must contain at least 8 characters", direct.name)
				}
			}
		}
		if err := modelcatalog.ValidateConfiguredSelection(c.LiteLLMModels, c.CompanyDefaultModel, c.GoalEvaluationModel); err != nil {
			return c, err
		}
	}
	if !modelIDPattern.MatchString(c.CompanyDefaultModel) || !modelcatalog.AllowedOrConfigured(c.CompanyDefaultModel, append(modelcatalog.IDs(), c.LiteLLMModels...)) {
		return c, errors.New("unsupported company default model")
	}
	goal, ok := modelcatalog.Resolve(c.GoalEvaluationModel, append(modelcatalog.IDs(), c.LiteLLMModels...))
	if !ok || !goal.GoalEvaluation {
		return c, errors.New("unsupported goal evaluation model")
	}
	if !liteLLMUserPrefixPattern.MatchString(c.LiteLLMUserPrefix) {
		return c, errors.New("LITELLM_USER_PREFIX must be a lowercase DNS-style label")
	}
	if c.ASRProvider != "disabled" && c.ASRProvider != "tencent" {
		return c, fmt.Errorf("unsupported ASR_PROVIDER %q", c.ASRProvider)
	}
	if c.ASRProvider == "tencent" && (c.TencentASRAppID == "" || c.TencentASRSecretID == "" || c.TencentASRSecretKey == "") {
		return c, errors.New("ASR_PROVIDER=tencent requires TENCENT_ASR_APPID, TENCENT_ASR_SECRET_ID, and TENCENT_ASR_SECRET_KEY")
	}
	if c.ASRTimeout < 3*time.Second || c.ASRTimeout > time.Minute {
		return c, errors.New("ASR_TIMEOUT must be between 3s and 1m")
	}
	if c.ASRMaxDuration < time.Minute || c.ASRMaxDuration > 30*time.Minute {
		return c, errors.New("ASR_MAX_DURATION must be between 1m and 30m")
	}
	if file := os.Getenv("TENCENT_WEB_SEARCH_API_KEY_FILE"); file != "" {
		if c.TencentWebSearchKey != "" {
			return c, errors.New("configure only one Tencent web search credential source")
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			return c, errors.New("cannot read Tencent web search credential file")
		}
		c.TencentWebSearchKey, err = tencentsearch.ParseKey(string(raw))
		if err != nil {
			return c, errors.New("Tencent web search credential file has invalid format")
		}
	}
	if c.TencentWebSearchKey != "" && !tencentsearch.ValidKey(c.TencentWebSearchKey) {
		return c, errors.New("TENCENT_WEB_SEARCH_API_KEY has invalid format")
	}
	for _, spec := range []struct {
		target      *string
		envName     string
		fileEnvName string
	}{
		{&c.APISIXEgressKey, "APISIX_EGRESS_KEY", "APISIX_EGRESS_KEY_FILE"},
		{&c.TencentWebSearchGatewayKey, "TENCENT_WEB_SEARCH_GATEWAY_KEY", "TENCENT_WEB_SEARCH_GATEWAY_KEY_FILE"},
		{&c.ZhihuAccessSecret, "ZHIHU_ACCESS_SECRET", "ZHIHU_ACCESS_SECRET_FILE"},
		{&c.ZhihuGatewayKey, "ZHIHU_GATEWAY_KEY", "ZHIHU_GATEWAY_KEY_FILE"},
		{&c.MiniMaxAPIKey, "MINIMAX_API_KEY", "MINIMAX_API_KEY_FILE"},
		{&c.MiniMaxGatewayKey, "MINIMAX_GATEWAY_KEY", "MINIMAX_GATEWAY_KEY_FILE"},
		{&c.Hunyuan3DAPIKey, "HUNYUAN_3D_API_KEY", "HUNYUAN_3D_API_KEY_FILE"},
		{&c.Hunyuan3DGatewayKey, "HUNYUAN_3D_GATEWAY_KEY", "HUNYUAN_3D_GATEWAY_KEY_FILE"},
		{&c.ObjectStorageAccessKey, "OBJECT_STORAGE_ACCESS_KEY", "OBJECT_STORAGE_ACCESS_KEY_FILE"},
		{&c.ObjectStorageSecretKey, "OBJECT_STORAGE_SECRET_KEY", "OBJECT_STORAGE_SECRET_KEY_FILE"},
	} {
		loaded, err := loadOptionalEnvSecret(*spec.target, spec.envName, spec.fileEnvName)
		if err != nil {
			return c, err
		}
		*spec.target = loaded
	}
	if c.ObjectStorageConfigured() {
		parsed, err := url.Parse(c.ObjectStorageEndpoint)
		if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return c, errors.New("OBJECT_STORAGE_ENDPOINT must be a valid URL without credentials or query")
		}
		if parsed.Scheme != "https" && !(parsed.Scheme == "http" && c.ObjectStorageAllowInsecureHTTP && !isDeployedEnvironment(c.Environment)) {
			return c, errors.New("OBJECT_STORAGE_ENDPOINT must use https in deployed environments")
		}
		if c.ObjectStorageRegion == "" || c.ObjectStorageBucket == "" || c.ObjectStorageAccessKey == "" || c.ObjectStorageSecretKey == "" {
			return c, errors.New("OBJECT_STORAGE_REGION, OBJECT_STORAGE_BUCKET, OBJECT_STORAGE_ACCESS_KEY, and OBJECT_STORAGE_SECRET_KEY are required when OBJECT_STORAGE_ENDPOINT is set")
		}
		if c.ObjectStorageMaxBytes <= 0 || c.ObjectStorageMaxBytes > 512<<20 {
			return c, errors.New("OBJECT_STORAGE_MAX_BYTES must be between 1 byte and 512MiB")
		}
	}
	if c.ModelProxyMaxUserTurns < 1 || c.ModelProxyMaxUserTurns > 16 {
		return c, errors.New("MODEL_PROXY_MAX_CONCURRENT_TURNS_PER_USER must be between 1 and 16")
	}
	if c.ModelProxyDailyBudget < 0 {
		return c, errors.New("MODEL_PROXY_DAILY_TOKEN_BUDGET must be >= 0")
	}
	if c.RuntimeModelProxy && strings.TrimSpace(c.RuntimeBridgeToken) == "" {
		return c, errors.New("RUNTIME_BRIDGE_TOKEN is required when RUNTIME_MODEL_PROXY_ENABLED=true")
	}
	if c.PreprovisionedBridgeSecret {
		if !c.RuntimeModelProxy {
			return c, errors.New("RUNTIME_PREPROVISIONED_BRIDGE_SECRET requires RUNTIME_MODEL_PROXY_ENABLED=true")
		}
		if strings.TrimSpace(c.BridgeSecretName) == "" {
			return c, errors.New("RUNTIME_PREPROVISIONED_BRIDGE_SECRET requires BRIDGE_SECRET_NAME")
		}
	}
	if c.ConnectorDownloadsManifestURL != "" && !validDownloadsManifestURL(c.ConnectorDownloadsManifestURL) {
		return c, errors.New("CONNECTOR_DOWNLOADS_MANIFEST_URL must be a valid HTTP(S) URL without credentials, query, or fragment")
	}
	if c.AndroidDownloadsManifestURL != "" && !validDownloadsManifestURL(c.AndroidDownloadsManifestURL) {
		return c, errors.New("ANDROID_DOWNLOADS_MANIFEST_URL must be a valid HTTP(S) URL without credentials, query, or fragment")
	}
	if c.ConnectorEnabled && (len(c.ConnectorTokenKey) < 32 || len(c.ConnectorFRPPluginToken) < 32 || !validConnectorHost(c.ConnectorFRPServerAddr) || !validConnectorHost(c.ConnectorFRPServerName) || !validConnectorHost(c.ConnectorFRPInternalHost) || !validConnectorCAFile(c.ConnectorFRPTrustedCAFile) || c.ConnectorFRPServerPort < 1 || c.ConnectorFRPServerPort > 65535 || c.ConnectorFRPRemotePortMin < 1024 || c.ConnectorFRPRemotePortMax > 65535 || c.ConnectorFRPRemotePortMin > c.ConnectorFRPRemotePortMax || c.ConnectorFRPRemotePortMax-c.ConnectorFRPRemotePortMin > 9999) {
		return c, errors.New("enabled Connector requires strong token keys, a valid FRP host and a bounded remote port range")
	}
	if !c.ConnectorEnabled {
		if (c.ConnectorFRPServerAddr != "" && !validConnectorHost(c.ConnectorFRPServerAddr)) ||
			(c.ConnectorFRPServerName != "" && !validConnectorHost(c.ConnectorFRPServerName)) ||
			(c.ConnectorFRPInternalHost != "" && !validConnectorHost(c.ConnectorFRPInternalHost)) ||
			(c.ConnectorFRPTrustedCAFile != "" && !validConnectorCAFile(c.ConnectorFRPTrustedCAFile)) ||
			c.ConnectorFRPServerPort < 1 || c.ConnectorFRPServerPort > 65535 ||
			c.ConnectorFRPRemotePortMin < 1024 || c.ConnectorFRPRemotePortMax > 65535 ||
			c.ConnectorFRPRemotePortMin > c.ConnectorFRPRemotePortMax || c.ConnectorFRPRemotePortMax-c.ConnectorFRPRemotePortMin > 9999 {
			return c, errors.New("Connector FRP configuration contains invalid host, CA, port, or range")
		}
	}
	pluginRegistry, pluginErr := plugins.LoadFromEnv(nil, os.Getenv)
	if pluginErr != nil {
		return c, pluginErr
	}
	if err := rejectTemplatePlaceholderSecrets(c); err != nil {
		return c, err
	}
	c.Plugins = pluginRegistry
	return c, nil
}

func rejectTemplatePlaceholderSecrets(c Config) error {
	if !isDeployedEnvironment(c.Environment) {
		return nil
	}
	placeholders := map[string]struct{}{
		"tugantry-local-dev-session-secret-replace-in-production-32bytes": {},
		"replace-with-at-least-32-chars-random-session-secret":           {},
		"tugantry-local-bridge-token-replace-in-production":               {},
		"replace-with-at-least-32-chars-random-bridge-token":             {},
		"replace-with-strong-admin-password":                             {},
		"replace-with-at-least-32-chars-random-frp-token":                {},
		"replace-with-your-oidc-client-secret":                           {},
		"replace-with-your-llm-api-key":                                  {},
		"replace-with-at-least-32-chars-random-dingtalk-worker-token":    {},
		"replace-with-at-least-32-chars-random-wecom-worker-token":       {},
		"replace-with-your-dingtalk-client-id":                           {},
	}
	for name, val := range map[string]string{
		"SESSION_SECRET":             c.SessionSecret,
		"RUNTIME_BRIDGE_TOKEN":       c.RuntimeBridgeToken,
		"ADMIN_PASSWORD":             c.AdminPassword,
		"CONNECTOR_FRP_PLUGIN_TOKEN": c.ConnectorFRPPluginToken,
		"OIDC_CLIENT_SECRET":         c.OIDCClientSecret,
		"LLM_API_KEY":                c.LiteLLMAPIKey,
		"DEEPSEEK_API_KEY":           c.DeepSeekAPIKey,
		"ANTHROPIC_API_KEY":          c.AnthropicAPIKey,
		"DINGTALK_WORKER_TOKEN":      c.DingTalkWorkerToken,
		"DINGTALK_BOT_CLIENT_ID":     c.DingTalkBotClientID,
		"WECOM_WORKER_TOKEN":         c.WeComWorkerToken,
	} {
		if _, isPlaceholder := placeholders[strings.TrimSpace(val)]; isPlaceholder {
			return fmt.Errorf("%s must replace template placeholder value in %s environment", name, c.Environment)
		}
	}
	if strings.Contains(c.DatabasePath, "replace-postgres-password") {
		return fmt.Errorf("DATABASE_URL must replace template placeholder password in %s environment", c.Environment)
	}
	return nil
}

func validOIDCIssuerAlias(canonical, alias string) bool {
	canonicalURL, canonicalErr := url.Parse(strings.TrimRight(strings.TrimSpace(canonical), "/"))
	aliasURL, aliasErr := url.Parse(strings.TrimRight(strings.TrimSpace(alias), "/"))
	if canonicalErr != nil || aliasErr != nil || canonicalURL.Scheme != "https" || aliasURL.Scheme != "https" ||
		canonicalURL.Host == "" || aliasURL.Host == "" || canonicalURL.User != nil || aliasURL.User != nil ||
		canonicalURL.RawQuery != "" || aliasURL.RawQuery != "" || canonicalURL.Fragment != "" || aliasURL.Fragment != "" {
		return false
	}
	canonicalPath := strings.TrimRight(canonicalURL.EscapedPath(), "/")
	aliasPath := strings.TrimRight(aliasURL.EscapedPath(), "/")
	return strings.HasPrefix(canonicalPath, "/realms/") && canonicalPath == aliasPath && !strings.EqualFold(canonicalURL.Host, aliasURL.Host)
}

func validHTTPSURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil
}

func validIntegrationBaseURL(raw string, allowPrivate bool) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	return parsed.Scheme == "https" || (parsed.Scheme == "http" && allowPrivate)
}

func loadOptionalEnvSecret(value, envName, fileEnvName string) (string, error) {
	if file := strings.TrimSpace(os.Getenv(fileEnvName)); file != "" {
		if value != "" {
			return "", fmt.Errorf("configure only one of %s or %s", envName, fileEnvName)
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("cannot read %s", fileEnvName)
		}
		value = string(raw)
	}
	value = strings.TrimSpace(value)
	if value != "" && !validSecretToken(value) {
		return "", fmt.Errorf("%s has invalid format", envName)
	}
	return value, nil
}

func validHTTPSOrigin(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil && parsed.Path == "" && parsed.RawQuery == "" && parsed.Fragment == ""
}

func validSecretToken(token string) bool {
	return len(token) >= 8 && len(token) <= 4096 && strings.TrimSpace(token) == token && !strings.ContainsAny(token, "\r\n\x00")
}

var liteLLMConfigUserPrefixPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
var backendServiceNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

func isDeployedEnvironment(environment string) bool {
	return environment != "local" && environment != "test"
}

var devDomainUsernamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func validDevDomainIdentity(username, email string) bool {
	if !devDomainUsernamePattern.MatchString(username) || len(email) > 254 {
		return false
	}
	at := strings.IndexByte(email, '@')
	return at > 0 && at == strings.LastIndexByte(email, '@') && at < len(email)-1 && email[:at] == username
}

func isMemoryDatabase(path string) bool {
	path = strings.ToLower(strings.TrimSpace(path))
	return path == ":memory:" || strings.Contains(path, "mode=memory")
}

func databaseSource() string {
	if value := strings.TrimSpace(os.Getenv("DATABASE_URL")); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("DATABASE_PATH"))
}

func isPostgresDatabase(source string) bool {
	parsed, err := url.Parse(strings.TrimSpace(source))
	return err == nil && (parsed.Scheme == "postgres" || parsed.Scheme == "postgresql") && parsed.Host != "" && strings.Trim(parsed.Path, "/") != ""
}

func hasPostgresCredentials(source string) bool {
	parsed, err := url.Parse(strings.TrimSpace(source))
	if err != nil || parsed.User == nil || parsed.User.Username() == "" {
		return false
	}
	password, present := parsed.User.Password()
	return present && password != ""
}

func isSecurePostgresDatabase(source string) bool {
	parsed, err := url.Parse(strings.TrimSpace(source))
	if !hasPostgresCredentials(source) || err != nil {
		return false
	}
	return parsed.Query().Get("sslmode") == "verify-full"
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func firstEnvList(keys ...string) []string {
	for _, k := range keys {
		if list := envList(k); len(list) > 0 {
			return list
		}
	}
	return nil
}

func env(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

func envBool(k string, d bool) bool {
	v := os.Getenv(k)
	if v == "" {
		return d
	}
	b, e := strconv.ParseBool(v)
	if e != nil {
		return d
	}
	return b
}
func envDuration(k string, d time.Duration) time.Duration {
	v := os.Getenv(k)
	if v == "" {
		return d
	}
	x, e := time.ParseDuration(v)
	if e != nil {
		return d
	}
	return x
}
func envInt(k string, d int) int {
	v := os.Getenv(k)
	if v == "" {
		return d
	}
	x, e := strconv.Atoi(v)
	if e != nil {
		return d
	}
	return x
}
func envInt64(k string, d int64) int64 {
	v := os.Getenv(k)
	if v == "" {
		return d
	}
	x, e := strconv.ParseInt(v, 10, 64)
	if e != nil {
		return d
	}
	return x
}

var modelIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,159}$`)
var liteLLMUserPrefixPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$`)
var connectorHostPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

func ValidConnectorHost(host string) bool {
	if host == "" || len(host) > 253 || strings.ContainsAny(host, "/:@?#[]\\\r\n\x00") {
		return false
	}
	return net.ParseIP(host) != nil || connectorHostPattern.MatchString(host)
}

func validConnectorHost(host string) bool {
	return ValidConnectorHost(host)
}

func ValidConnectorCAPEM(pem []byte) bool {
	if len(pem) == 0 || len(pem) > 64<<10 || strings.Contains(string(pem), "PRIVATE KEY") {
		return false
	}
	pool := x509.NewCertPool()
	return pool.AppendCertsFromPEM(pem)
}

func validConnectorCAFile(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	pem, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return ValidConnectorCAPEM(pem)
}

func envList(k string) []string {
	seen := map[string]bool{}
	var values []string
	for _, value := range strings.Split(os.Getenv(k), ",") {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			values = append(values, value)
		}
	}
	return values
}

func envLowerList(k string) []string {
	seen := map[string]bool{}
	var values []string
	for _, value := range strings.Split(os.Getenv(k), ",") {
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" && !seen[value] {
			seen[value] = true
			values = append(values, value)
		}
	}
	return values
}

func validHostPort(raw string) bool {
	host, portText, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil || !ValidConnectorHost(host) {
		return false
	}
	port, err := strconv.Atoi(portText)
	return err == nil && port >= 1 && port <= 65535
}

func validDownloadsManifestURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" && parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == ""
}

// Aliases are exact trusted public origins, never wildcard or caller-supplied hosts.
func (c Config) validatePublicAccessAliases() error {
	if len(c.PublicAccessAliases) > 5 {
		return errors.New("too many PUBLIC_ACCESS_ALIASES")
	}
	seen := map[string]bool{strings.ToLower(c.PublicURL): true, strings.ToLower(c.PublicAccessURL): true}
	for _, origin := range c.PublicAccessAliases {
		if c.PublicAccessURL == "" || !validHTTPSOrigin(origin) || strings.Contains(origin, "*") || seen[strings.ToLower(origin)] {
			return errors.New("PUBLIC_ACCESS_ALIASES requires distinct HTTPS origins and PUBLIC_ACCESS_URL")
		}
		seen[strings.ToLower(origin)] = true
	}
	return nil
}

// NiuFluxChatEnabled reports whether NiuFlux image/video/TTS generation is configured.
func (c Config) NiuFluxChatEnabled() bool {
	return c.NiuFluxURL != ""
}

// ObjectStorageConfigured reports whether generic S3/OSS artifact storage is enabled.
func (c Config) ObjectStorageConfigured() bool {
	return strings.TrimSpace(c.ObjectStorageEndpoint) != ""
}
