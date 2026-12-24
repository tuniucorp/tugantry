package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/httpapi"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func main() {
	slog.SetDefault(slog.New(observability.ContextHandler{
		Handler: slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}),
	}))
	cfg, err := config.Load()
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}
	ctx := context.Background()
	shutdownTracing := func(context.Context) error { return nil }
	if shutdown, traceErr := observability.SetupTracing(ctx, "tugantry-backend"); traceErr != nil {
		slog.Warn("disable OpenTelemetry tracing after initialization failure", "error", traceErr)
	} else {
		shutdownTracing = shutdown
	}
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := shutdownTracing(shutdown); err != nil {
			slog.Warn("flush OpenTelemetry tracing", "error", err)
		}
	}()
	store, err := workspace.Open(cfg.DatabasePath)
	if err != nil {
		slog.Error("initialize workspace database", "error", err)
		os.Exit(1)
	}
	defer store.Close()
	if err = store.BackupIfMissing(ctx, cfg.NavigationBackupPath); err != nil {
		slog.Error("backup navigation migration source", "error", err)
		os.Exit(1)
	}
	if cfg.AuthMode == "builtin" && cfg.AdminPassword != "" {
		if err = store.EnsureBuiltinAdmin(ctx, cfg.AdminUsername, cfg.AdminPassword, cfg.AdminUsername, ""); err != nil {
			slog.Error("initialize builtin admin user", "error", err)
			os.Exit(1)
		}
	}
	var oidcClient *auth.OIDC
	var publicOIDCClient *auth.OIDC
	publicAliasClients := map[string]*auth.OIDC{}
	oidcOpts := auth.OIDCClientOptions{
		CAFile:          cfg.OIDCCAFile,
		InternalAddr:    cfg.OIDCInternalAddr,
		DiscoveryURL:    cfg.OIDCDiscoveryURL,
		AllowEmptyEmail: !cfg.OIDCRequireEmail,
	}
	if cfg.AuthMode == "oidc" {
		oidcClient, err = initOIDCWithRetry(ctx, 90*time.Second, func() (*auth.OIDC, error) {
			return auth.NewOIDCWithOptions(ctx, cfg.OIDCIssuer, cfg.OIDCClientID, cfg.OIDCClientSecret, cfg.OIDCRedirectURL, cfg.OIDCRequiredRole, cfg.OIDCIssuer, oidcOpts)
		})
		if err != nil {
			slog.Error("initialize OIDC", "error", err)
			os.Exit(1)
		}
		if cfg.PublicAccessURL != "" {
			publicOIDCClient, err = initOIDCWithRetry(ctx, 90*time.Second, func() (*auth.OIDC, error) {
				return auth.NewOIDCWithOptions(ctx, cfg.OIDCPublicIssuer, cfg.OIDCClientID, cfg.OIDCClientSecret, cfg.PublicAccessURL+"/api/v1/auth/callback", cfg.OIDCPublicRequiredRole, cfg.OIDCIssuer, oidcOpts)
			})
			if err != nil {
				slog.Error("initialize public access OIDC", "error", err)
				os.Exit(1)
			}
		}
		for _, origin := range cfg.PublicAccessAliases {
			client, aliasErr := initOIDCWithRetry(ctx, 90*time.Second, func() (*auth.OIDC, error) {
				return auth.NewOIDCWithOptions(ctx, cfg.OIDCPublicIssuer, cfg.OIDCClientID, cfg.OIDCClientSecret, origin+"/api/v1/auth/callback", cfg.OIDCPublicRequiredRole, cfg.OIDCIssuer, oidcOpts)
			})
			if aliasErr != nil {
				slog.Error("initialize public alias OIDC", "error", aliasErr)
				os.Exit(1)
			}
			publicAliasClients[origin] = client
		}
	}

	echo, err := runtime.NewEcho(cfg.EchoFilesRoot, cfg.RuntimeFilesURL)
	if err != nil {
		slog.Error("initialize echo runtime", "error", err)
		os.Exit(1)
	}
	var agent runtime.Agent = echo
	switch cfg.RuntimeMode {
	case "bridge":
		bridge := runtime.NewBridge(cfg.RuntimeBridgeURL, cfg.RuntimeBridgeToken, cfg.RequestTimeout)
		if cfg.Environment == "local" && cfg.AuthMode == "dev" {
			bridge.SetRuntimePrincipal(auth.ResourceKey("dev", cfg.DevPrincipal))
		} else if cfg.AuthMode == "builtin" {
			bridge.SetRuntimePrincipal(auth.ResourceKey("builtin", cfg.AdminUsername))
			bridge.SetAllowMultiPrincipal(true)
		} else if cfg.AuthMode == "oidc" {
			bridge.SetAllowMultiPrincipal(true)
		}
		if cfg.BrowserWorkerURL != "" {
			if err = bridge.SetBrowserWorkerEndpoint(cfg.BrowserWorkerURL, cfg.BrowserWorkerToken); err != nil {
				slog.Error("initialize local browser worker", "error", err)
				os.Exit(1)
			}
		}
		if cfg.XiaohongshuWorkerURL != "" {
			if err = bridge.SetXiaohongshuWorkerEndpoint(cfg.XiaohongshuWorkerURL, cfg.XiaohongshuWorkerToken); err != nil {
				slog.Error("initialize local xiaohongshu worker", "error", err)
				os.Exit(1)
			}
		}
		if cfg.QichachaWorkerURL != "" {
			if err = bridge.SetQichachaWorkerEndpoint(cfg.QichachaWorkerURL, cfg.QichachaWorkerToken); err != nil {
				slog.Error("initialize local qichacha worker", "error", err)
				os.Exit(1)
			}
		}
		if cfg.GCXWorkerURL != "" {
			if err = bridge.SetGCXWorkerEndpoint(cfg.GCXWorkerURL, cfg.GCXWorkerToken); err != nil {
				slog.Error("initialize local gcx worker", "error", err)
				os.Exit(1)
			}
		}
		if cfg.WeComWorkerURL != "" {
			if err = bridge.SetWeComWorkerEndpoint(cfg.WeComWorkerURL, cfg.WeComWorkerToken); err != nil {
				slog.Error("initialize local WeCom worker", "error", err)
				os.Exit(1)
			}
		}
		if err = bridge.SetProjectFilesEndpoint(cfg.RuntimeFilesURL); err != nil {
			slog.Error("initialize project file browser endpoint", "error", err)
			os.Exit(1)
		}
		if cfg.RuntimeBridgeRoutes != "" {
			if err = bridge.ConfigurePrincipalRoutes(cfg.RuntimeBridgeRoutes); err != nil {
				slog.Error("initialize local employee runtime routes", "error", err)
				os.Exit(1)
			}
		}
		if cfg.LocalGiteaCredentialFile != "" {
			if err = bridge.SetLocalGiteaCredentialFile(cfg.LocalGiteaCredentialFile); err != nil {
				slog.Error("initialize local Gitea authorization", "error", err)
				os.Exit(1)
			}
		}
		if cfg.Plugins != nil && cfg.Plugins.Count() > 0 {
			internalBackend := cfg.InternalBackendURL
			if internalBackend == "" {
				if strings.Contains(cfg.RuntimeBridgeURL, "://runtime:") || strings.Contains(cfg.RuntimeBridgeURL, "://runtime/") {
					internalBackend = "http://backend:8080"
				} else if strings.HasPrefix(cfg.ListenAddr, ":") {
					internalBackend = "http://127.0.0.1" + cfg.ListenAddr
				}
			}
			bridge.SetPlugins(cfg.Plugins, internalBackend)
		}
		agent = bridge
	case "kubernetes":
		svcHost := cfg.BackendServiceName
		if svcHost == "" {
			svcHost = "tugantry-backend"
		}
		svcBase := "http://" + svcHost + "." + cfg.KubernetesNamespace + ".svc:8080"
		agent, err = runtime.NewKubernetes(runtime.KubernetesConfig{
			Namespace: cfg.KubernetesNamespace, BackendServiceName: svcHost, Environment: cfg.Environment,
			PiImage: cfg.PiRuntimeImage, CodexImage: cfg.CodexRuntimeImage, FileBrowserImage: cfg.FileBrowserImage, BrowserImage: cfg.BrowserImage,
			BridgeToken: cfg.RuntimeBridgeToken, BridgeSecret: cfg.BridgeSecretName, ModelSecret: cfg.ModelSecretName,
			LLMProvider: cfg.LLMProvider, DirectSystemLLM: cfg.LiteLLMAdminKey == "", RuntimeModelProxy: cfg.RuntimeModelProxy, PreprovisionedBridgeSecret: cfg.PreprovisionedBridgeSecret,
			LiteLLMBaseURL: cfg.LiteLLMBaseURL, LiteLLMModels: cfg.LiteLLMModels, CompanyDefaultModel: cfg.CompanyDefaultModel,
			DreaminaBackendURL:  svcBase + "/internal/v1/dreamina/execute",
			BrowserBackendURL:   svcBase + "/internal/v1/browser/execute",
			TaskAdminBackendURL: svcBase + "/internal/v1/task-admin/execute",
			GiteaGitURL:         svcBase + "/internal/v1/gitea/git",
			XiaohongshuWorkerURL: cfg.XiaohongshuWorkerURL, XiaohongshuWorkerToken: cfg.XiaohongshuWorkerToken,
			QichachaWorkerURL: cfg.QichachaWorkerURL, QichachaWorkerToken: cfg.QichachaWorkerToken,
			GCXWorkerURL: cfg.GCXWorkerURL, GCXWorkerToken: cfg.GCXWorkerToken,
			WeComWorkerURL: cfg.WeComWorkerURL, WeComWorkerToken: cfg.WeComWorkerToken,
			NiuFluxChatEnabled: cfg.NiuFluxChatEnabled(),
			StorageLifecycleEnabled: cfg.RuntimeStorageEnabled, StorageClass: cfg.RuntimeStorageClass, StorageRestoreTimeout: cfg.RuntimeRestoreTimeout,
			ResourceProfile: cfg.RuntimeResourceProfile, OTelTracesEndpoint: cfg.OTelTracesEndpoint,
			Idle: cfg.RuntimeIdle, StartTimeout: cfg.RuntimeStartTimeout, RequestTimeout: cfg.RequestTimeout,
			BrowserIdle: cfg.BrowserIdle, BrowserMaxLifetime: cfg.BrowserMaxLifetime,
			Coordinator: store, Plugins: cfg.Plugins,
		})
		if err != nil {
			slog.Error("initialize Kubernetes runtime", "error", err)
			os.Exit(1)
		}
	}
	api := httpapi.New(cfg, oidcClient, agent, store)
	background, cancelBackground := context.WithCancel(ctx)
	defer cancelBackground()
	if k8sAgent, ok := agent.(*runtime.Kubernetes); ok {
		k8sAgent.StartInformers(background)
	}
	api.StartVideoJobs(background)
	api.StartImageJobs(background)
	api.StartFluxJobs(background)
	api.StartTurnQueue(background)
	api.StartScheduledTasks(background)
	api.StartBackgroundWakeups(background)
	api.UsePublicOIDC(publicOIDCClient)
	api.UsePublicAliasOIDC(publicAliasClients)
	var sharedSessions *auth.SQLStore
	if strings.HasPrefix(cfg.DatabasePath, "postgres://") || strings.HasPrefix(cfg.DatabasePath, "postgresql://") {
		sharedSessions, err = auth.OpenSQLStore(cfg.DatabasePath, cfg.SessionSecret, cfg.SessionIdle, cfg.SessionAbsolute)
		if err != nil {
			slog.Error("initialize shared browser sessions", "error", err)
			os.Exit(1)
		}
		defer sharedSessions.Close()
		api.UseSessionStore(sharedSessions)
		if oidcClient != nil {
			oidcClient.UseLoginFlowStore(sharedSessions)
		}
		if publicOIDCClient != nil {
			publicOIDCClient.UseLoginFlowStore(sharedSessions)
		}
		for _, client := range publicAliasClients {
			client.UseLoginFlowStore(sharedSessions)
		}
	}
	srv := &http.Server{Addr: cfg.ListenAddr, Handler: api.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		slog.Info("TuGantry backend listening", "addr", cfg.ListenAddr, "auth", cfg.AuthMode, "runtime", cfg.RuntimeMode)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server failed", "error", err)
			os.Exit(1)
		}
	}()
	stop, _ := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	<-stop.Done()
	cancelBackground()
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
}

func initOIDCWithRetry(ctx context.Context, budget time.Duration, fn func() (*auth.OIDC, error)) (*auth.OIDC, error) {
	deadline := time.Now().Add(budget)
	for attempt := 1; ; attempt++ {
		client, err := fn()
		if err == nil || time.Now().After(deadline) {
			return client, err
		}
		slog.Warn("OIDC provider not ready yet; retrying", "attempt", attempt, "error", err)
		timer := time.NewTimer(3 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
