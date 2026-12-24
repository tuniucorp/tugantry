package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDevModesRejectedInVAT(t *testing.T) {
	t.Setenv("APP_ENV", "vat")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	if _, e := Load(); e == nil {
		t.Fatal("expected unsafe dev configuration to be rejected")
	}
}

func TestNiuFluxChatConfigurableViaURL(t *testing.T) {
	if (Config{}).NiuFluxChatEnabled() {
		t.Fatal("expected empty NiuFluxURL to disable NiuFlux chat")
	}
	if !(Config{NiuFluxURL: "https://niuflux.example.test/v1"}).NiuFluxChatEnabled() {
		t.Fatal("expected non-empty NiuFluxURL to enable NiuFlux chat")
	}
}

func TestScheduledTaskMinIntervalValidation(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("SCHEDULED_TASK_MIN_INTERVAL", "10m")
	cfg, err := Load()
	if err != nil || cfg.ScheduledTaskMinInterval != 10*time.Minute {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
	t.Setenv("SCHEDULED_TASK_MIN_INTERVAL", "1m")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "SCHEDULED_TASK_MIN_INTERVAL") {
		t.Fatalf("expected invalid cadence rejection, got %v", err)
	}
}

func TestProductionAllowsOptionalWorkersAndRequiresCoreRuntimeState(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "production")
	t.Setenv("AUTH_MODE", "oidc")
	t.Setenv("OIDC_ISSUER", "https://sso.example.test/realms/main")
	t.Setenv("OIDC_CLIENT_SECRET", "client-secret")
	t.Setenv("SESSION_SECRET", strings.Repeat("s", 32))
	t.Setenv("RUNTIME_MODE", "kubernetes")
	t.Setenv("RUNTIME_BRIDGE_TOKEN", strings.Repeat("r", 43))
	t.Setenv("PI_RUNTIME_IMAGE", "runtime:test")
	t.Setenv("CODEX_RUNTIME_IMAGE", "codex-runtime:test")
	t.Setenv("FILE_BROWSER_IMAGE", "filebrowser:test")
	t.Setenv("BROWSER_IMAGE", "browser:test")
	t.Setenv("DATABASE_URL", "postgresql://tugantry:secret@postgres.example.test:5432/tugantry?sslmode=verify-full&sslrootcert=system")
	if _, err := Load(); err != nil {
		t.Fatalf("expected production core deployment without optional workers to load, got %v", err)
	}
}
func TestLocalDevLoads(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	cfg, e := Load()
	if e != nil {
		t.Fatal(e)
	}
	if cfg.RuntimeFilesURL != "http://pi-runtime:8081" {
		t.Fatalf("runtime files URL=%q", cfg.RuntimeFilesURL)
	}
	if cfg.RuntimeIdle != 2*time.Hour {
		t.Fatalf("runtime idle timeout=%s", cfg.RuntimeIdle)
	}
	if cfg.SessionIdle != time.Hour || cfg.SessionAbsolute != 8*time.Hour {
		t.Fatalf("browser session idle=%s absolute=%s", cfg.SessionIdle, cfg.SessionAbsolute)
	}
	if cfg.BrowserIdle != time.Hour || cfg.BrowserMaxLifetime != 24*time.Hour {
		t.Fatalf("browser lifecycle idle=%s max=%s", cfg.BrowserIdle, cfg.BrowserMaxLifetime)
	}
	if cfg.LiteLLMBaseURL != "" || cfg.LiteLLMUserPrefix != "tugantry" || len(cfg.LiteLLMModels) != 0 {
		t.Fatalf("unexpected default LiteLLM config: url=%q prefix=%q models=%v", cfg.LiteLLMBaseURL, cfg.LiteLLMUserPrefix, cfg.LiteLLMModels)
	}
}

func TestPublicAccessRequiresSameRealmPublicOIDCIssuerAlias(t *testing.T) {
	setBase := func(t *testing.T) {
		t.Helper()
		os.Clearenv()
		t.Setenv("APP_ENV", "test")
		t.Setenv("AUTH_MODE", "oidc")
		t.Setenv("OIDC_CLIENT_SECRET", "oidc-secret")
		t.Setenv("SESSION_SECRET", strings.Repeat("s", 32))
		t.Setenv("RUNTIME_MODE", "echo")
		t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
		t.Setenv("PUBLIC_URL", "https://tugantry.internal.test")
		t.Setenv("PUBLIC_ACCESS_URL", "https://tugantry.public.test")
		t.Setenv("OIDC_ISSUER", "https://sso.internal.test/realms/main")
		t.Setenv("OIDC_REQUIRED_ROLE", "tugantry-user")
		t.Setenv("OIDC_PUBLIC_REQUIRED_ROLE", "tugantry-public-user")
	}

	t.Run("missing alias", func(t *testing.T) {
		setBase(t)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OIDC_PUBLIC_ISSUER") {
			t.Fatalf("expected missing public issuer rejection, got %v", err)
		}
	})
	t.Run("different realm", func(t *testing.T) {
		setBase(t)
		t.Setenv("OIDC_PUBLIC_ISSUER", "https://sso.public.test/realms/Other")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "same realm") {
			t.Fatalf("expected cross-realm alias rejection, got %v", err)
		}
	})
	t.Run("same host", func(t *testing.T) {
		setBase(t)
		t.Setenv("OIDC_PUBLIC_ISSUER", "https://sso.internal.test/realms/main")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "same realm") {
			t.Fatalf("expected non-distinct alias rejection, got %v", err)
		}
	})
	t.Run("same realm alias", func(t *testing.T) {
		setBase(t)
		t.Setenv("OIDC_PUBLIC_ISSUER", "https://sso.public.test/realms/main/")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.OIDCPublicIssuer != "https://sso.public.test/realms/main" {
			t.Fatalf("public issuer=%q", cfg.OIDCPublicIssuer)
		}
	})
}

func TestQichachaWorkerConfigurationMustBePairedAndStrong(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("QICHACHA_WORKER_URL", "http://tugantry-qichacha-worker:8805")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "QICHACHA_WORKER_TOKEN") {
		t.Fatalf("expected missing Qichacha worker token rejection, got %v", err)
	}
	t.Setenv("QICHACHA_WORKER_TOKEN", "short")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "at least 32") {
		t.Fatalf("expected weak Qichacha worker token rejection, got %v", err)
	}
	t.Setenv("QICHACHA_WORKER_TOKEN", strings.Repeat("q", 32))
	if _, err := Load(); err != nil {
		t.Fatalf("valid Qichacha worker config rejected: %v", err)
	}
	t.Setenv("QICHACHA_WORKER_TOKEN", strings.Repeat("q", 32)+"\n")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("newline-terminated Qichacha worker config rejected: %v", err)
	}
	if cfg.QichachaWorkerToken != strings.Repeat("q", 32) {
		t.Fatal("Qichacha worker token was not normalized")
	}
}

func TestGCXWorkerConfigurationMustBePairedAndStrong(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("GCX_WORKER_URL", "http://tugantry-gcx-worker:8797")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "GCX_WORKER_TOKEN") {
		t.Fatalf("expected missing GCX worker token rejection, got %v", err)
	}
	t.Setenv("GCX_WORKER_TOKEN", "short")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "at least 32") {
		t.Fatalf("expected weak GCX worker token rejection, got %v", err)
	}
	t.Setenv("GCX_WORKER_TOKEN", strings.Repeat("g", 32)+"\n")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("valid GCX worker config rejected: %v", err)
	}
	if cfg.GCXWorkerToken != strings.Repeat("g", 32) {
		t.Fatal("GCX worker token was not normalized")
	}
}

func TestDirectHTTPIntegrationsAndAPISIXOptInValidation(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected direct integrations to default safely, got %v", err)
	}
	if cfg.ZhihuBaseURL != "https://developer.zhihu.com" || cfg.MiniMaxBaseURL != "https://api.minimaxi.com" || cfg.Hunyuan3DBaseURL != "https://api.ai3d.cloud.tencent.com" {
		t.Fatalf("unexpected default upstream base URLs: %+v", cfg)
	}
	if cfg.MiniMaxCredentialVersion != "dynamic-v1" || cfg.Hunyuan3DCredentialVersion != "dynamic-v1" {
		t.Fatalf("expected default dynamic credential versions: minimax=%q hunyuan=%q", cfg.MiniMaxCredentialVersion, cfg.Hunyuan3DCredentialVersion)
	}

	t.Setenv("ZHIHU_BASE_URL", "http://apisix-gateway.ingress-apisix.svc:9080/egress/zhihu")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ALLOW_PRIVATE_INTEGRATION_ENDPOINTS") {
		t.Fatalf("expected plain HTTP APISIX base URL rejection without opt-in, got %v", err)
	}
	t.Setenv("ALLOW_PRIVATE_INTEGRATION_ENDPOINTS", "true")
	t.Setenv("MINIMAX_BASE_URL", "http://apisix-gateway.ingress-apisix.svc:9080/egress/minimax/")
	t.Setenv("HUNYUAN_3D_BASE_URL", "http://apisix-gateway.ingress-apisix.svc:9080/egress/hunyuan3d")
	t.Setenv("ZHIHU_GATEWAY_KEY", "apisix-gw-key-123456\n")
	secretFile := filepath.Join(t.TempDir(), "minimax.key")
	if err := os.WriteFile(secretFile, []byte("minimax-file-key-12345\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MINIMAX_API_KEY_FILE", secretFile)
	cfg, err = Load()
	if err != nil {
		t.Fatalf("valid APISIX integration config rejected: %v", err)
	}
	if cfg.ZhihuBaseURL != "http://apisix-gateway.ingress-apisix.svc:9080/egress/zhihu" || cfg.MiniMaxBaseURL != "http://apisix-gateway.ingress-apisix.svc:9080/egress/minimax" {
		t.Fatalf("unexpected normalized gateway URLs: zhihu=%q minimax=%q", cfg.ZhihuBaseURL, cfg.MiniMaxBaseURL)
	}
	if cfg.ZhihuGatewayKey != "apisix-gw-key-123456" || cfg.MiniMaxAPIKey != "minimax-file-key-12345" {
		t.Fatalf("secrets were not normalized/loaded properly")
	}

	t.Setenv("MINIMAX_API_KEY", "minimax-inline-key")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "configure only one") {
		t.Fatalf("expected dual secret source rejection, got %v", err)
	}
}

func TestLocalDevDomainIdentityOverrides(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("DEV_ALICE_DOMAIN_USERNAME", "Employee.One")
	t.Setenv("DEV_ALICE_EMAIL", "Employee.One@EXAMPLE.TEST")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DevAliceDomainUsername != "employee.one" || cfg.DevAliceEmail != "employee.one@example.test" {
		t.Fatalf("unexpected Alice domain identity: username=%q email=%q", cfg.DevAliceDomainUsername, cfg.DevAliceEmail)
	}

	t.Setenv("DEV_ALICE_EMAIL", "different@example.test")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "email prefix") {
		t.Fatalf("expected mismatched domain identity rejection, got %v", err)
	}
}

func TestDingTalkWorkerRequiresMatchingIdentityAndToken(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DINGTALK_BOT_CLIENT_ID", "ding-client")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DINGTALK_WORKER_TOKEN") {
		t.Fatalf("expected worker token validation, got %v", err)
	}
	t.Setenv("DINGTALK_WORKER_TOKEN", strings.Repeat("d", 32))
	if cfg, err := Load(); err != nil || cfg.DingTalkWorkerToken == "" {
		t.Fatalf("valid worker config=%+v err=%v", cfg, err)
	}
}

func TestChannelWorkersRequireStrongSessionSecretOutsideTests(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
	}{
		{
			name: "dingtalk",
			env: map[string]string{
				"DINGTALK_BOT_CLIENT_ID": "ding-client",
				"DINGTALK_WORKER_TOKEN":  strings.Repeat("d", 32),
			},
		},
		{
			name: "wecom",
			env: map[string]string{
				"WECOM_WORKER_URL":   "http://tugantry-wecom-worker:8805",
				"WECOM_WORKER_TOKEN": strings.Repeat("w", 32),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			os.Clearenv()
			t.Setenv("APP_ENV", "local")
			t.Setenv("AUTH_MODE", "builtin")
			t.Setenv("RUNTIME_MODE", "echo")
			t.Setenv("DATABASE_PATH", "/tmp/tugantry-channel-test.db")
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), "SESSION_SECRET") {
				t.Fatalf("expected SESSION_SECRET requirement for %s, got %v", tc.name, err)
			}
			t.Setenv("SESSION_SECRET", strings.Repeat("s", 32))
			if _, err := Load(); err != nil {
				t.Fatalf("expected valid %s config with strong SESSION_SECRET, got %v", tc.name, err)
			}
		})
	}
}

func TestAPISIXEgressKeyAndTencentWebSearchGatewayConfig(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("ALLOW_PRIVATE_INTEGRATION_ENDPOINTS", "false")
	t.Setenv("TENCENT_WEB_SEARCH_BASE_URL", "http://apisix-gateway.ingress-apisix.svc/egress/tencent-web-search")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "TENCENT_WEB_SEARCH_BASE_URL") {
		t.Fatalf("expected HTTP base URL without opt-in to fail, got %v", err)
	}

	t.Setenv("ALLOW_PRIVATE_INTEGRATION_ENDPOINTS", "true")
	t.Setenv("TENCENT_WEB_SEARCH_BASE_URL", "http://apisix-gateway.ingress-apisix.svc/egress/tencent-web-search/")
	egressFile := filepath.Join(t.TempDir(), "egress-key")
	if err := os.WriteFile(egressFile, []byte("egress-secret-123456\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APISIX_EGRESS_KEY_FILE", egressFile)
	t.Setenv("TENCENT_WEB_SEARCH_GATEWAY_KEY", "wsa-gw-secret-123456")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("valid egress config rejected: %v", err)
	}
	if cfg.TencentWebSearchBaseURL != "http://apisix-gateway.ingress-apisix.svc/egress/tencent-web-search" {
		t.Fatalf("unexpected TencentWebSearchBaseURL: %q", cfg.TencentWebSearchBaseURL)
	}
	if cfg.APISIXEgressKey != "egress-secret-123456" || cfg.TencentWebSearchGatewayKey != "wsa-gw-secret-123456" {
		t.Fatalf("unexpected egress/gateway keys: egress=%q gw=%q", cfg.APISIXEgressKey, cfg.TencentWebSearchGatewayKey)
	}

	t.Setenv("APISIX_EGRESS_KEY", "inline-egress-key-123")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "configure only one") {
		t.Fatalf("expected dual APISIX_EGRESS_KEY rejection, got %v", err)
	}
}

func TestTencentASRRequiresCompleteCredentials(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("ASR_PROVIDER", "tencent")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "TENCENT_ASR_APPID") {
		t.Fatalf("expected incomplete ASR configuration to fail, got %v", err)
	}
	t.Setenv("TENCENT_ASR_APPID", "123456")
	t.Setenv("TENCENT_ASR_SECRET_ID", "AKID-example")
	t.Setenv("TENCENT_ASR_SECRET_KEY", "secret")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ASRProvider != "tencent" || cfg.TencentASREngineModelType != "16k_zh" || cfg.ASRMaxDuration != 5*time.Minute {
		t.Fatalf("unexpected ASR config: provider=%q engine=%q max=%s", cfg.ASRProvider, cfg.TencentASREngineModelType, cfg.ASRMaxDuration)
	}
}

func TestOCRAdapterRequiresPairedStrongToken(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("OCR_ADAPTER_URL", "http://ocr-adapter.test")
	t.Setenv("OCR_ADAPTER_TOKEN", "short")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OCR_ADAPTER_TOKEN") {
		t.Fatalf("expected OCR adapter token validation, got %v", err)
	}
	t.Setenv("OCR_ADAPTER_TOKEN", "01234567890123456789012345678901")
	if _, err := Load(); err != nil {
		t.Fatalf("valid OCR adapter config: %v", err)
	}
}

func TestMediaWorkerRequiresPairedStrongToken(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("MEDIA_WORKER_URL", "http://media-worker.test")
	t.Setenv("MEDIA_WORKER_TOKEN", "short")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "MEDIA_WORKER_TOKEN") {
		t.Fatalf("expected media worker token validation, got %v", err)
	}
	t.Setenv("MEDIA_WORKER_TOKEN", "01234567890123456789012345678901")
	if _, err := Load(); err != nil {
		t.Fatalf("valid media worker config: %v", err)
	}
}

func TestVideoLibraryIsFailClosedAndAllowsIsolatedLocalStorage(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("VIDEO_LIBRARY_ENABLED", "true")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "VIDEO_OBJECT_MODE") {
		t.Fatalf("expected incomplete video library rejection, got %v", err)
	}
	t.Setenv("VIDEO_OBJECT_MODE", "local")
	t.Setenv("VIDEO_OBJECT_ROOT", filepath.Join(t.TempDir(), "videos"))
	t.Setenv("VIDEO_INDEX_WORKER_URL", "http://video-index-worker.test")
	t.Setenv("VIDEO_INDEX_WORKER_TOKEN", strings.Repeat("v", 32))
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "VIDEO_ASR_PROVIDER=volc") {
		t.Fatalf("expected video ASR requirement, got %v", err)
	}
	t.Setenv("VIDEO_ASR_PROVIDER", "volc")
	t.Setenv("VOLC_ASR_API_KEY", "short")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "VOLC_ASR_API_KEY") {
		t.Fatalf("expected weak video ASR key rejection, got %v", err)
	}
	t.Setenv("VOLC_ASR_API_KEY", "volc-api-key")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("valid local video library config: %v", err)
	}
	if !cfg.VideoLibraryEnabled || cfg.VideoASRProvider != "volc" || cfg.VideoMaxBytes != 2<<30 || cfg.VideoIndexTimeout != 2*time.Hour || cfg.VideoASRTimeout != 10*time.Minute {
		t.Fatalf("unexpected video defaults: %#v", cfg)
	}
}

func TestNiuFluxRequiresStorageWithoutVideoLibrary(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("NIUFLUX_ENABLED", "true")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "VIDEO_OBJECT_MODE") {
		t.Fatalf("expected missing NiuFlux storage rejection, got %v", err)
	}
	t.Setenv("VIDEO_OBJECT_MODE", "local")
	t.Setenv("VIDEO_OBJECT_ROOT", "relative/path")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "absolute root") {
		t.Fatalf("expected relative NiuFlux storage rejection, got %v", err)
	}
	t.Setenv("VIDEO_OBJECT_ROOT", t.TempDir())
	cfg, err := Load()
	if err != nil {
		t.Fatalf("NiuFlux storage with video library disabled: %v", err)
	}
	if cfg.VideoLibraryEnabled || cfg.VideoIndexWorkerURL != "" || cfg.VolcASRAPIKey != "" {
		t.Fatal("NiuFlux storage required video analysis configuration")
	}
	t.Setenv("VIDEO_OBJECT_MODE", "s3")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "S3 video object storage") {
		t.Fatalf("expected incomplete NiuFlux S3 storage rejection, got %v", err)
	}
	t.Setenv("VIDEO_OBJECT_ENDPOINT", "https://objects.test")
	t.Setenv("VIDEO_OBJECT_REGION", "test-region")
	t.Setenv("VIDEO_OBJECT_BUCKET", "test-bucket")
	t.Setenv("VIDEO_OBJECT_ACCESS_KEY", "test-access-key")
	t.Setenv("VIDEO_OBJECT_SECRET_KEY", "test-secret-key")
	if _, err = Load(); err != nil {
		t.Fatalf("NiuFlux S3 storage with video library disabled: %v", err)
	}
	t.Setenv("VIDEO_OBJECT_ENDPOINT", "http://objects.test")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "incomplete or insecure") {
		t.Fatalf("expected insecure NiuFlux S3 storage rejection, got %v", err)
	}
	for _, disabled := range []string{"", "false", "TRUE", "1"} {
		t.Setenv("NIUFLUX_ENABLED", disabled)
		if _, err = Load(); err != nil {
			t.Fatalf("disabled NiuFlux %q unexpectedly required storage: %v", disabled, err)
		}
	}
}

func TestDocumentAndXiaohongshuWorkersRequirePairedStrongTokens(t *testing.T) {
	for _, worker := range []string{"MARKITDOWN", "XIAOHONGSHU"} {
		t.Run(worker, func(t *testing.T) {
			os.Clearenv()
			t.Setenv("APP_ENV", "test")
			t.Setenv("AUTH_MODE", "dev")
			t.Setenv("RUNTIME_MODE", "echo")
			t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
			t.Setenv(worker+"_WORKER_URL", "http://worker.test")
			t.Setenv(worker+"_WORKER_TOKEN", "short")
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), worker+"_WORKER_TOKEN") {
				t.Fatalf("expected %s worker token validation, got %v", worker, err)
			}
			t.Setenv(worker+"_WORKER_TOKEN", "01234567890123456789012345678901")
			if _, err := Load(); err != nil {
				t.Fatalf("valid %s worker config: %v", worker, err)
			}
		})
	}
}

func TestLiteLLMRequiresReviewedHTTPSModels(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("LITELLM_BASE_URL", "https://litellm.example/v1")
	t.Setenv("LITELLM_MODELS", "deepseek-flash")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.LiteLLMModels, ",") != "deepseek-flash" {
		t.Fatalf("models=%v", cfg.LiteLLMModels)
	}
	if cfg.LiteLLMUserPrefix != "tugantry" {
		t.Fatalf("user prefix=%q", cfg.LiteLLMUserPrefix)
	}
	for _, retiredModel := range []string{"deepseek-v4-pro", "kimi-k3", "claude-fable-5", "glm-5.2"} {
		t.Setenv("LITELLM_MODELS", retiredModel)
		if _, err = Load(); err == nil || !strings.Contains(err.Error(), "unsupported model") {
			t.Fatalf("expected retired model %q rejection, got %v", retiredModel, err)
		}
	}
	t.Setenv("LITELLM_MODELS", "deepseek-flash")
	t.Setenv("COMPANY_DEFAULT_MODEL", "deepseek-flash")
	t.Setenv("GOAL_EVALUATION_MODEL", "deepseek-flash")
	t.Setenv("LITELLM_USER_PREFIX", "tugantry-a")
	if cfg, err = Load(); err != nil || cfg.LiteLLMUserPrefix != "tugantry-a" {
		t.Fatalf("valid environment prefix=%q err=%v", cfg.LiteLLMUserPrefix, err)
	}
	t.Setenv("LITELLM_USER_PREFIX", "TuGantry_A")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "LITELLM_USER_PREFIX") {
		t.Fatalf("expected invalid LiteLLM user prefix rejection, got %v", err)
	}
	t.Setenv("LITELLM_USER_PREFIX", "tugantry")
	t.Setenv("LITELLM_BASE_URL", "http://litellm.example/v1")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "LITELLM_BASE_URL") {
		t.Fatalf("expected insecure LiteLLM endpoint rejection, got %v", err)
	}
	t.Setenv("LITELLM_BASE_URL", "https://litellm.example/v1")
	t.Setenv("LITELLM_USER_PREFIX", "TuGantry B")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "LITELLM_USER_PREFIX") {
		t.Fatalf("expected invalid LiteLLM user prefix rejection, got %v", err)
	}
}

func TestLocalBridgeAcceptsAbsoluteGiteaCredentialFile(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "bridge")
	t.Setenv("RUNTIME_BRIDGE_TOKEN", strings.Repeat("b", 32))
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	giteaFile := filepath.Join(t.TempDir(), "gitea", "credential.json")
	t.Setenv("LOCAL_GITEA_CREDENTIAL_FILE", giteaFile)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LocalGiteaCredentialFile != giteaFile {
		t.Fatalf("Gitea credential file=%q", cfg.LocalGiteaCredentialFile)
	}
}

func TestKubernetesReleaseDoesNotRequireModel(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "kubernetes")
	t.Setenv("RUNTIME_BRIDGE_TOKEN", "01234567890123456789012345678901")
	t.Setenv("PI_RUNTIME_IMAGE", "runtime:test")
	t.Setenv("CODEX_RUNTIME_IMAGE", "codex-runtime:test")
	t.Setenv("FILE_BROWSER_IMAGE", "filebrowser:test")
	t.Setenv("BROWSER_IMAGE", "browser:test")
	t.Setenv("DATABASE_URL", "postgresql://tugantry:secret@postgres.example.test:5432/tugantry?sslmode=verify-full&sslrootcert=system")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
}

func TestKubernetesReleaseRequiresPersistentDatabasePath(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "kubernetes")
	t.Setenv("RUNTIME_BRIDGE_TOKEN", "01234567890123456789012345678901")
	t.Setenv("PI_RUNTIME_IMAGE", "runtime:test")
	t.Setenv("CODEX_RUNTIME_IMAGE", "codex-runtime:test")
	t.Setenv("FILE_BROWSER_IMAGE", "filebrowser:test")
	t.Setenv("BROWSER_IMAGE", "browser:test")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("expected missing shared database URL to be rejected, got %v", err)
	}
}

func TestKubernetesReleaseRejectsMemoryDatabase(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "kubernetes")
	t.Setenv("RUNTIME_BRIDGE_TOKEN", "01234567890123456789012345678901")
	t.Setenv("PI_RUNTIME_IMAGE", "runtime:test")
	t.Setenv("CODEX_RUNTIME_IMAGE", "codex-runtime:test")
	t.Setenv("FILE_BROWSER_IMAGE", "filebrowser:test")
	t.Setenv("BROWSER_IMAGE", "browser:test")
	t.Setenv("DATABASE_PATH", "file:tugantry?mode=memory&cache=shared")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "in-memory SQLite") {
		t.Fatalf("expected SQLite database to be rejected, got %v", err)
	}
}

func TestKubernetesReleaseRejectsRelativeDatabasePath(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "kubernetes")
	t.Setenv("RUNTIME_BRIDGE_TOKEN", "01234567890123456789012345678901")
	t.Setenv("PI_RUNTIME_IMAGE", "runtime:test")
	t.Setenv("CODEX_RUNTIME_IMAGE", "codex-runtime:test")
	t.Setenv("FILE_BROWSER_IMAGE", "filebrowser:test")
	t.Setenv("BROWSER_IMAGE", "browser:test")
	t.Setenv("DATABASE_PATH", "tugantry.db")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Fatalf("expected non-PostgreSQL database to be rejected, got %v", err)
	}
}

func TestKubernetesProductionRejectsInsecurePostgres(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "production")
	t.Setenv("AUTH_MODE", "builtin")
	t.Setenv("SESSION_SECRET", strings.Repeat("s", 32))
	t.Setenv("RUNTIME_MODE", "kubernetes")
	t.Setenv("RUNTIME_BRIDGE_TOKEN", "01234567890123456789012345678901")
	t.Setenv("PI_RUNTIME_IMAGE", "runtime:test")
	t.Setenv("CODEX_RUNTIME_IMAGE", "codex-runtime:test")
	t.Setenv("FILE_BROWSER_IMAGE", "filebrowser:test")
	t.Setenv("BROWSER_IMAGE", "browser:test")
	t.Setenv("DATABASE_URL", "postgresql://tugantry:secret@postgres.example.test:5432/tugantry?sslmode=disable")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "sslmode=verify-full") {
		t.Fatalf("expected insecure PostgreSQL URL to be rejected in production, got %v", err)
	}
	t.Setenv("APP_ENV", "test")
	if _, err := Load(); err != nil {
		t.Fatalf("expected relaxed PG SSL outside strict production, got %v", err)
	}
}

func TestBuiltinAuthAndGenericLLMEndpoints(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "builtin")
	t.Setenv("RUNTIME_MODE", "bridge")
	t.Setenv("RUNTIME_BRIDGE_TOKEN", strings.Repeat("b", 32))
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("LLM_BASE_URL", "http://ollama:11434/v1")
	t.Setenv("LLM_API_KEY", "sk-local-ollama")
	t.Setenv("LLM_MODELS", "deepseek-chat,qwen2.5:72b")
	t.Setenv("DEFAULT_MODEL_ID", "deepseek-chat")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected local builtin + custom LLM to load, got %v", err)
	}
	if cfg.CompanyDefaultModel != "deepseek-chat" || len(cfg.LiteLLMModels) != 2 || !cfg.AllowPrivateLLMEndpoints {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
	t.Setenv("APP_ENV", "production")
	t.Setenv("SESSION_SECRET", strings.Repeat("s", 32))
	t.Setenv("RUNTIME_MODE", "kubernetes")
	t.Setenv("PI_RUNTIME_IMAGE", "runtime:test")
	t.Setenv("CODEX_RUNTIME_IMAGE", "codex-runtime:test")
	t.Setenv("FILE_BROWSER_IMAGE", "filebrowser:test")
	t.Setenv("BROWSER_IMAGE", "browser:test")
	t.Setenv("DATABASE_URL", "postgresql://tugantry:secret@postgres.example.test:5432/tugantry?sslmode=verify-full&sslrootcert=system")
	t.Setenv("ALLOW_PRIVATE_LLM_ENDPOINTS", "true")
	if _, err = Load(); err != nil {
		t.Fatalf("expected prod with explicit direct API key & ALLOW_PRIVATE_LLM_ENDPOINTS to load, got %v", err)
	}
}

func TestRuntimeResourceProfileValidation(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "test")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("RUNTIME_RESOURCE_PROFILE", "oversized")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "RUNTIME_RESOURCE_PROFILE") {
		t.Fatalf("expected invalid resource profile to fail closed, got %v", err)
	}
}

func TestPublicAccessAliasValidation(t *testing.T) {
	base := Config{PublicURL: "https://internal.test", PublicAccessURL: "https://public.test"}
	for _, origin := range []string{"https://*.new.test", "http://new.test", "https://new.test/path", "https://user:pass@new.test", "https://new.test?x=1", "https://public.test", "https://internal.test"} {
		c := base
		c.PublicAccessAliases = []string{origin}
		if c.validatePublicAccessAliases() == nil {
			t.Fatalf("accepted alias %q", origin)
		}
	}
	base.PublicAccessAliases = []string{"https://tugantry.example.test", "https://www.tugantry.example.test"}
	if err := base.validatePublicAccessAliases(); err != nil {
		t.Fatal(err)
	}
	base.PublicAccessURL = ""
	if base.validatePublicAccessAliases() == nil {
		t.Fatal("alias without public policy accepted")
	}
}

func TestEchoModeAllowsModelsWithoutLiteLLMBaseURL(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("LITELLM_MODELS", "deepseek-flash")
	if _, err := Load(); err != nil {
		t.Fatalf("expected echo mode without LITELLM_BASE_URL to load, got %v", err)
	}
	t.Setenv("RUNTIME_MODE", "bridge")
	t.Setenv("RUNTIME_BRIDGE_TOKEN", strings.Repeat("b", 32))
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "LITELLM_BASE_URL") {
		t.Fatalf("expected bridge mode without LITELLM_BASE_URL to fail closed, got %v", err)
	}
}

func TestAttachmentPolicyVersionConfig(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	cfg, err := Load()
	if err != nil || cfg.AttachmentPolicyVersion != 4 {
		t.Fatalf("expected default ATTACHMENT_POLICY_VERSION=4, got version=%d err=%v", cfg.AttachmentPolicyVersion, err)
	}
	t.Setenv("ATTACHMENT_POLICY_VERSION", "1")
	if cfg, err = Load(); err != nil || cfg.AttachmentPolicyVersion != 1 {
		t.Fatalf("expected ATTACHMENT_POLICY_VERSION=1, got version=%d err=%v", cfg.AttachmentPolicyVersion, err)
	}
	t.Setenv("ATTACHMENT_POLICY_VERSION", "99")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "ATTACHMENT_POLICY_VERSION") {
		t.Fatalf("expected unsupported ATTACHMENT_POLICY_VERSION to be rejected, got %v", err)
	}
}

func TestBackendServiceNameConfig(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	cfg, err := Load()
	if err != nil || cfg.BackendServiceName != "tugantry-backend" {
		t.Fatalf("expected default BACKEND_SERVICE_NAME=tugantry-backend, got %q err=%v", cfg.BackendServiceName, err)
	}
	t.Setenv("BACKEND_SERVICE_NAME", "custom-backend")
	if cfg, err = Load(); err != nil || cfg.BackendServiceName != "custom-backend" {
		t.Fatalf("expected custom BACKEND_SERVICE_NAME, got %q err=%v", cfg.BackendServiceName, err)
	}
	t.Setenv("BACKEND_SERVICE_NAME", "Invalid_Name")
	if _, err = Load(); err == nil || !strings.Contains(err.Error(), "BACKEND_SERVICE_NAME") {
		t.Fatalf("expected invalid BACKEND_SERVICE_NAME to fail, got %v", err)
	}
}

func TestDeployedEnvironmentRejectsTemplatePlaceholderSecrets(t *testing.T) {
	baseEnv := func(t *testing.T) {
		os.Clearenv()
		t.Setenv("APP_ENV", "production")
		t.Setenv("AUTH_MODE", "builtin")
		t.Setenv("SESSION_SECRET", strings.Repeat("s", 32))
		t.Setenv("RUNTIME_MODE", "kubernetes")
		t.Setenv("RUNTIME_BRIDGE_TOKEN", strings.Repeat("r", 32))
		t.Setenv("PI_RUNTIME_IMAGE", "runtime:test")
		t.Setenv("CODEX_RUNTIME_IMAGE", "codex-runtime:test")
		t.Setenv("FILE_BROWSER_IMAGE", "filebrowser:test")
		t.Setenv("BROWSER_IMAGE", "browser:test")
		t.Setenv("DATABASE_URL", "postgresql://tugantry:strongpass@postgres.example.test:5432/tugantry?sslmode=verify-full&sslrootcert=system")
	}

	cases := []struct {
		name  string
		key   string
		value string
		want  string
	}{
		{name: "session placeholder", key: "SESSION_SECRET", value: "replace-with-at-least-32-chars-random-session-secret", want: "SESSION_SECRET"},
		{name: "compose session placeholder", key: "SESSION_SECRET", value: "tugantry-local-dev-session-secret-replace-in-production-32bytes", want: "SESSION_SECRET"},
		{name: "bridge placeholder", key: "RUNTIME_BRIDGE_TOKEN", value: "tugantry-local-bridge-token-replace-in-production", want: "RUNTIME_BRIDGE_TOKEN"},
		{name: "admin password placeholder", key: "ADMIN_PASSWORD", value: "replace-with-strong-admin-password", want: "ADMIN_PASSWORD"},
		{name: "postgres password placeholder", key: "DATABASE_URL", value: "postgresql://tugantry:replace-postgres-password@postgres.example.test:5432/tugantry?sslmode=verify-full&sslrootcert=system", want: "DATABASE_URL"},
		{name: "llm key placeholder", key: "DEEPSEEK_API_KEY", value: "replace-with-your-llm-api-key", want: "DEEPSEEK_API_KEY"},
		{name: "dingtalk worker token placeholder", key: "DINGTALK_WORKER_TOKEN", value: "replace-with-at-least-32-chars-random-dingtalk-worker-token", want: "DINGTALK_WORKER_TOKEN"},
		{name: "wecom worker token placeholder", key: "WECOM_WORKER_TOKEN", value: "replace-with-at-least-32-chars-random-wecom-worker-token", want: "WECOM_WORKER_TOKEN"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			baseEnv(t)
			if tc.key == "DINGTALK_WORKER_TOKEN" {
				t.Setenv("DINGTALK_BOT_CLIENT_ID", "ding-real-app-id")
			}
			if tc.key == "WECOM_WORKER_TOKEN" {
				t.Setenv("WECOM_WORKER_URL", "http://tugantry-wecom-worker:8805")
			}
			t.Setenv(tc.key, tc.value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %s placeholder to be rejected, got %v", tc.key, err)
			}
		})
	}
}

func TestDeployedAllowsOnboardingWithoutInitialLLMKeyWhileRejectingShortKeys(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "production")
	t.Setenv("AUTH_MODE", "builtin")
	t.Setenv("SESSION_SECRET", strings.Repeat("s", 32))
	t.Setenv("RUNTIME_MODE", "kubernetes")
	t.Setenv("RUNTIME_BRIDGE_TOKEN", strings.Repeat("b", 32))
	t.Setenv("PI_RUNTIME_IMAGE", "runtime:test")
	t.Setenv("CODEX_RUNTIME_IMAGE", "codex-runtime:test")
	t.Setenv("FILE_BROWSER_IMAGE", "filebrowser:test")
	t.Setenv("BROWSER_IMAGE", "browser:test")
	t.Setenv("DATABASE_URL", "postgresql://tugantry:secret@postgres.example.test:5432/tugantry?sslmode=disable")
	t.Setenv("PG_RELAX_SSL", "true")
	t.Setenv("LLM_PROVIDER", "deepseek")
	t.Setenv("LLM_BASE_URL", "https://api.deepseek.com/v1")
	t.Setenv("LLM_MODEL", "deepseek-flash")
	t.Setenv("LITELLM_MODELS", "deepseek-flash")
	if _, err := Load(); err != nil {
		t.Fatalf("expected production deployment to allow initial UI onboarding without static LLM keys, got %v", err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "short")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DEEPSEEK_API_KEY") {
		t.Fatalf("expected short DEEPSEEK_API_KEY to be rejected, got %v", err)
	}
}

func TestOIDCAdminAndTLSOptionValidation(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IsCA:         true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	setOIDCBase := func(t *testing.T) {
		t.Helper()
		os.Clearenv()
		t.Setenv("APP_ENV", "production")
		t.Setenv("AUTH_MODE", "oidc")
		t.Setenv("OIDC_ISSUER", "https://sso.example.test/realms/main")
		t.Setenv("OIDC_CLIENT_SECRET", "client-secret")
		t.Setenv("SESSION_SECRET", strings.Repeat("s", 32))
		t.Setenv("RUNTIME_MODE", "kubernetes")
		t.Setenv("RUNTIME_BRIDGE_TOKEN", strings.Repeat("r", 43))
		t.Setenv("PI_RUNTIME_IMAGE", "runtime:test")
		t.Setenv("CODEX_RUNTIME_IMAGE", "codex-runtime:test")
		t.Setenv("FILE_BROWSER_IMAGE", "filebrowser:test")
		t.Setenv("BROWSER_IMAGE", "browser:test")
		t.Setenv("DATABASE_URL", "postgresql://tugantry:secret@postgres.example.test:5432/tugantry?sslmode=verify-full&sslrootcert=system")
	}

	setOIDCBase(t)
	t.Setenv("OIDC_ADMIN_ROLE", "tugantry-admin")
	t.Setenv("OIDC_ADMIN_USERS", " Alice@example.com , bob, alice@example.com ")
	t.Setenv("OIDC_CA_FILE", caPath)
	t.Setenv("OIDC_INTERNAL_ADDR", "apisix-gateway.ingress-apisix.svc:443")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected valid OIDC admin and TLS config, got %v", err)
	}
	if cfg.OIDCAdminRole != "tugantry-admin" || len(cfg.OIDCAdminUsers) != 2 || cfg.OIDCAdminUsers[0] != "alice@example.com" || cfg.OIDCAdminUsers[1] != "bob" {
		t.Fatalf("unexpected OIDC admin config: role=%q users=%v", cfg.OIDCAdminRole, cfg.OIDCAdminUsers)
	}
	if cfg.OIDCCAFile != caPath || cfg.OIDCInternalAddr != "apisix-gateway.ingress-apisix.svc:443" {
		t.Fatalf("unexpected OIDC transport config: ca=%q addr=%q", cfg.OIDCCAFile, cfg.OIDCInternalAddr)
	}

	setOIDCBase(t)
	t.Setenv("OIDC_CA_FILE", filepath.Join(t.TempDir(), "missing.crt"))
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OIDC_CA_FILE") {
		t.Fatalf("expected missing OIDC_CA_FILE to fail, got %v", err)
	}

	setOIDCBase(t)
	t.Setenv("OIDC_INTERNAL_ADDR", "not-a-host-port")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OIDC_INTERNAL_ADDR") {
		t.Fatalf("expected invalid OIDC_INTERNAL_ADDR to fail, got %v", err)
	}
}

func TestObjectStorageValidation(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("OBJECT_STORAGE_ENDPOINT", "http://minio:9000")
	t.Setenv("OBJECT_STORAGE_BUCKET", "tugantry-artifacts")
	t.Setenv("OBJECT_STORAGE_ACCESS_KEY", "minioadmin")
	t.Setenv("OBJECT_STORAGE_SECRET_KEY", "minioadmin123")
	t.Setenv("OBJECT_STORAGE_ALLOW_INSECURE_HTTP", "true")
	cfg, err := Load()
	if err != nil || !cfg.ObjectStorageConfigured() {
		t.Fatalf("expected local HTTP MinIO config to load, got cfg=%+v err=%v", cfg, err)
	}

	t.Setenv("APP_ENV", "production")
	t.Setenv("AUTH_MODE", "builtin")
	t.Setenv("SESSION_SECRET", strings.Repeat("s", 32))
	t.Setenv("RUNTIME_MODE", "kubernetes")
	t.Setenv("RUNTIME_BRIDGE_TOKEN", strings.Repeat("b", 32))
	t.Setenv("PI_RUNTIME_IMAGE", "runtime:test")
	t.Setenv("CODEX_RUNTIME_IMAGE", "codex-runtime:test")
	t.Setenv("FILE_BROWSER_IMAGE", "filebrowser:test")
	t.Setenv("BROWSER_IMAGE", "browser:test")
	t.Setenv("DATABASE_URL", "postgresql://tugantry:secret@postgres.example.test:5432/tugantry?sslmode=verify-full")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OBJECT_STORAGE_ENDPOINT") {
		t.Fatalf("expected HTTP object storage to be rejected in production, got %v", err)
	}
}

func TestModelProxyValidation(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("RUNTIME_MODEL_PROXY_ENABLED", "true")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "RUNTIME_BRIDGE_TOKEN") {
		t.Fatalf("expected empty RUNTIME_BRIDGE_TOKEN to be rejected when model proxy enabled, got %v", err)
	}

	t.Setenv("RUNTIME_BRIDGE_TOKEN", strings.Repeat("b", 32))
	t.Setenv("MODEL_PROXY_MAX_CONCURRENT_TURNS_PER_USER", "0")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "MODEL_PROXY_MAX_CONCURRENT_TURNS_PER_USER") {
		t.Fatalf("expected out-of-range concurrency to be rejected, got %v", err)
	}

	t.Setenv("MODEL_PROXY_MAX_CONCURRENT_TURNS_PER_USER", "2")
	t.Setenv("MODEL_PROXY_DAILY_TOKEN_BUDGET", "-5")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "MODEL_PROXY_DAILY_TOKEN_BUDGET") {
		t.Fatalf("expected negative daily budget to be rejected, got %v", err)
	}

	t.Setenv("MODEL_PROXY_DAILY_TOKEN_BUDGET", "50000")
	cfg, err := Load()
	if err != nil || !cfg.RuntimeModelProxy || cfg.ModelProxyMaxUserTurns != 2 || cfg.ModelProxyDailyBudget != 50000 {
		t.Fatalf("expected valid model proxy config, got cfg=%+v err=%v", cfg, err)
	}
}

func TestOIDCDiscoveryURLAndPreprovisionedBridgeSecretValidation(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("RUNTIME_BRIDGE_TOKEN", strings.Repeat("b", 32))
	t.Setenv("RUNTIME_PREPROVISIONED_BRIDGE_SECRET", "true")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "RUNTIME_MODEL_PROXY_ENABLED") {
		t.Fatalf("expected preprovisioned secret to require model proxy mode, got %v", err)
	}

	t.Setenv("RUNTIME_MODEL_PROXY_ENABLED", "true")
	t.Setenv("BRIDGE_SECRET_NAME", "vault-synced-secret")
	t.Setenv("AUTH_MODE", "oidc")
	t.Setenv("SESSION_SECRET", strings.Repeat("s", 32))
	t.Setenv("OIDC_ISSUER", "https://sso.example.test/realms/tugantry")
	t.Setenv("OIDC_CLIENT_SECRET", "oidc-secret-123456")
	t.Setenv("OIDC_REDIRECT_URL", "https://tugantry.example.test/api/v1/auth/callback")
	t.Setenv("OIDC_DISCOVERY_URL", "ftp://bad-scheme.example.test")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "OIDC_DISCOVERY_URL") {
		t.Fatalf("expected non-HTTP(S) OIDC_DISCOVERY_URL to be rejected, got %v", err)
	}

	t.Setenv("OIDC_DISCOVERY_URL", "http://keycloak.tugantry.svc:8080/realms/tugantry")
	t.Setenv("OIDC_REQUIRE_EMAIL", "false")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected split-horizon OIDC + secret-free config to load, got %v", err)
	}
	if cfg.OIDCDiscoveryURL != "http://keycloak.tugantry.svc:8080/realms/tugantry" || cfg.OIDCRequireEmail || !cfg.PreprovisionedBridgeSecret {
		t.Fatalf("unexpected loaded config: %+v", cfg)
	}
}

func TestAndroidDownloadsManifestURLValidation(t *testing.T) {
	os.Clearenv()
	t.Setenv("APP_ENV", "local")
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "tugantry.db"))
	t.Setenv("ANDROID_DOWNLOADS_MANIFEST_URL", "ftp://bad-scheme.example.test/manifest.json")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ANDROID_DOWNLOADS_MANIFEST_URL") {
		t.Fatalf("expected invalid ANDROID_DOWNLOADS_MANIFEST_URL to be rejected, got %v", err)
	}

	t.Setenv("ANDROID_DOWNLOADS_MANIFEST_URL", "http://tugantry-android-downloads:8080/downloads/android/manifest.json")
	t.Setenv("ANDROID_DOWNLOAD_URL", "/downloads/android/TuGantry-Android-0.2.0.apk")
	t.Setenv("ANDROID_VERSION", "0.2.0")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected valid Android downloads config to load, got %v", err)
	}
	if cfg.AndroidVersion != "0.2.0" || cfg.AndroidDownloadsManifestURL != "http://tugantry-android-downloads:8080/downloads/android/manifest.json" || cfg.AndroidDownloadURL != "/downloads/android/TuGantry-Android-0.2.0.apk" {
		t.Fatalf("unexpected Android config: %+v", cfg)
	}
}
