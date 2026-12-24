package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"tugantry/backend/internal/asr"
	"tugantry/backend/internal/attachmentpolicy"
	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/chart"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/contextlock"
	"tugantry/backend/internal/dingtalkbot"
	"tugantry/backend/internal/dreamina"
	"tugantry/backend/internal/integration"
	hunyuan3dadapter "tugantry/backend/internal/integrations/hunyuan3d"
	imagelibraryadapter "tugantry/backend/internal/integrations/imagelibrary"
	localbrowseradapter "tugantry/backend/internal/integrations/localbrowser"
	minimaxadapter "tugantry/backend/internal/integrations/minimax"
	scheduledtaskadapter "tugantry/backend/internal/integrations/scheduledtask"
	videolibraryadapter "tugantry/backend/internal/integrations/videolibrary"
	wecomadapter "tugantry/backend/internal/integrations/wecom"
	zhihuadapter "tugantry/backend/internal/integrations/zhihu"
	"tugantry/backend/internal/litellm"
	"tugantry/backend/internal/markitdown"
	"tugantry/backend/internal/media"
	"tugantry/backend/internal/modelcatalog"
	"tugantry/backend/internal/modelproxy"
	"tugantry/backend/internal/niuflux"
	"tugantry/backend/internal/objectstore"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/ocr"
	"tugantry/backend/internal/plugins"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/tencentsearch"
	"tugantry/backend/internal/videoindex"
	"tugantry/backend/internal/videoobjects"
	"tugantry/backend/internal/wecomidentity"
	"tugantry/backend/internal/workspace"
	"tugantry/backend/internal/xhsworker"

	"go.opentelemetry.io/otel/attribute"
)

type ctxKey int

const principalKey ctxKey = 1
const sessionIDKey ctxKey = 2

var domainUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var deepSeekModels = func() map[string]bool {
	m := map[string]bool{}
	for _, id := range modelcatalog.IDs() {
		m[id] = true
	}
	return m
}()
var internalDeepSeekModels = map[string]bool{"deepseek-v4-flash": true}

const fileBrowserPreviewPrincipal = "tugantry-preview-reader"

var fileBrowserPreviewClient = &http.Client{
	Timeout:   5 * time.Second,
	Transport: &http.Transport{Proxy: nil},
}

var skillCLIs = map[string]string{
	"wecom-cli": "wecom-cli", "dws": "dws", "xiaohongshu-cli": "xhs", "dreamina-cli": "dreamina", "minimax-h3": "minimax", "hunyuan-3d": "hunyuan-3d", "video-library": "video-library", "image-library": "image-library",
	"markitdown": "markitdown", "flint-chart": "flint-chart", "mermaid-diagrams": "TuGantry", "playwright-cli": "playwright-cli",
	"local-computer":      "local-computer",
	"local-browser":       "local-browser",
	"scheduled-task":      "scheduled-task",
	"background-task":     "background-task",
	"readonly-subagent":   "readonly-subagent",
	"tencent-ocr":         "tencent-ocr",
	"grafana-gcx":         "gcx",
	"bind-dingtalk-group": "TuGantry",
}

type goalEvaluator interface {
	EvaluateGoal(context.Context, litellm.CredentialStore, string, string, string, int) (litellm.GoalEvaluation, error)
}

type Server struct {
	cfg                   config.Config
	sessions              auth.SessionManager
	oidc                  *auth.OIDC
	publicOIDC            *auth.OIDC
	publicAliasOIDC       map[string]*auth.OIDC
	niuFluxDelegate       auth.TokenDelegate
	pluginDelegate        func(context.Context, auth.Principal, *oauth2.Token, auth.DelegationPolicy) (*oauth2.Token, auth.DelegatedToken, error)
	agent                 runtime.Agent
	mux                   *http.ServeMux
	workspace             *workspace.Store
	llmMu                 sync.RWMutex
	llmCodec              workspace.SecretCodec
	llmEnvConfigured      bool
	llmConfigSource       string
	llmActiveConfig       workspace.SystemLLMConfig
	llmActiveModels       []string
	llmBridgeSynced       bool
	liteLLM               *litellm.Client
	goalEvaluator         goalEvaluator
	dreamina              *dreamina.Client
	ocr                   *ocr.Client
	media                 *media.Client
	mediaSlots            chan struct{}
	skillTransferSlots    chan struct{}
	attachmentAdmission   *attachmentAdmission
	attachmentImageSlots  chan struct{}
	videoObjects          videoobjects.Store
	objectStore           objectstore.Store
	modelProxy            *modelproxy.Proxy
	videoAnalyzer         videoindex.Analyzer
	imageAnalyzer         videoindex.ImageAnalyzer
	videoSpeech           asr.FileProvider
	videoWorkerID         string
	mediaIndexSlots       chan struct{}
	markitdown            *markitdown.Client
	markitdownSlots       chan struct{}
	chart                 *chart.Client
	chartSlots            chan struct{}
	speech                asr.Provider
	navMu                 sync.Mutex
	navLocks              map[string]*contextlock.Mutex
	navReady              map[string]bool
	shareMu               sync.Mutex
	sharedMu              sync.Mutex
	sharedRuns            map[string]map[string]context.CancelFunc
	turnQueueWake         chan struct{}
	wakeupTimerWake       chan struct{}
	scmHTTPClient         *http.Client
	giteaBaseURL          string
	integrationRegistry   *integration.Registry
	integrationCodec      workspace.SecretCodec
	tencentSearchMu       sync.Mutex
	tencentSearchClients  map[string]*tencentsearch.Client
	workerStatus          *workerStatusCache
	minimax               *minimaxadapter.Client
	hunyuan3d             *hunyuan3dadapter.Client
	zhihu                 *zhihuadapter.Client
	tencentSearch         *tencentsearch.Client
	localBrowserMu        sync.RWMutex
	localBrowser          *localbrowseradapter.Client
	localBrowserHost      string
	weComIdentityCodec    *wecomidentity.Codec
	dingTalkIdentityCodec *wecomidentity.Codec
	directoryCacheMu      sync.RWMutex
	directoryUsers        map[string]workspace.DirectoryUser
	plugins               *plugins.Registry
}

func (s *Server) brandName() string {
	if s != nil {
		if name := strings.TrimSpace(s.cfg.AppBrandName); name != "" {
			return name
		}
	}
	return "TuGantry"
}

func New(cfg config.Config, oidcClient *auth.OIDC, agent runtime.Agent, stores ...*workspace.Store) *Server {
	if cfg.CompanyDefaultModel == "" {
		cfg.CompanyDefaultModel = workspace.DefaultModelID
	}
	if len(cfg.AllowedOrigins) == 0 {
		cfg.AllowedOrigins = []string{cfg.PublicURL}
		if cfg.PublicAccessURL != "" {
			cfg.AllowedOrigins = append(cfg.AllowedOrigins, cfg.PublicAccessURL)
			cfg.AllowedOrigins = append(cfg.AllowedOrigins, cfg.PublicAccessAliases...)
		}
	}
	var store *workspace.Store
	if len(stores) > 0 {
		store = stores[0]
	} else {
		var err error
		store, err = workspace.Open(":memory:")
		if err != nil {
			panic(err)
		}
	}

	store.ConfigurePlatformModels(cfg.CompanyDefaultModel, cfg.LiteLLMModels)
	if echoAgent, ok := agent.(*runtime.Echo); ok && cfg.AttachmentPolicyVersion > 0 {
		echoAgent.SetAttachmentPolicyVersion(cfg.AttachmentPolicyVersion)
	}
	if configurable, ok := agent.(interface {
		ConfigurePersonalModelResolver(func(context.Context, string) (string, string, error))
	}); ok {
		configurable.ConfigurePersonalModelResolver(store.PersonalModelSettings)
	}
	var speech asr.Provider
	if cfg.ASRProvider == "tencent" {
		speech = asr.NewTencent(asr.TencentConfig{AppID: cfg.TencentASRAppID, SecretID: cfg.TencentASRSecretID, SecretKey: cfg.TencentASRSecretKey, EngineModelType: cfg.TencentASREngineModelType, Timeout: cfg.ASRTimeout})
	}
	operations := append([]integration.Operation(nil), giteaIssueOperations()...)
	operations = append(operations, giteaReviewOperations()...)
	operations = append(operations, tencentsearch.Operations()...)
	operations = append(operations, niuflux.Operations()...)
	operations = append(operations, minimaxadapter.Operations()...)
	operations = append(operations, hunyuan3dadapter.Operations()...)
	operations = append(operations, wecomadapter.Operations()...)
	operations = append(operations, videolibraryadapter.Operations()...)
	operations = append(operations, imagelibraryadapter.Operations()...)
	operations = append(operations, scheduledtaskadapter.Operations()...)
	operations = append(operations, localbrowseradapter.Operations()...)
	registry, err := integration.NewRegistry(operations...)
	if err != nil {
		panic(err)
	}
	pluginReg := cfg.Plugins
	if pluginReg == nil {
		pluginReg = plugins.Empty()
	}
	for _, entry := range pluginReg.ActiveEntries() {
		if !entry.Spec.RequiresConfirmation {
			continue
		}
		serviceLabel := entry.Spec.Name
		cmdName := entry.Spec.CLI
		summaryTitle := "确认执行外部插件操作？"
		if entry.Spec.Confirmation != nil {
			if entry.Spec.Confirmation.ServiceLabel != "" {
				serviceLabel = entry.Spec.Confirmation.ServiceLabel
			}
			if entry.Spec.Confirmation.CommandName != "" {
				cmdName = entry.Spec.Confirmation.CommandName
			}
			if entry.Spec.Confirmation.SummaryTitle != "" {
				summaryTitle = entry.Spec.Confirmation.SummaryTitle
			}
		}
		if err := registry.Register(integration.Operation{
			Provider:             entry.ProviderID(),
			Name:                 "execute",
			Risk:                 integration.RiskWrite,
			Transport:            integration.TransportWorkerRPC,
			RequiresCredential:   entry.Spec.Auth != nil,
			RequiresConfirmation: true,
			Confirmation: &integration.ConfirmationPresentation{
				Title:           summaryTitle,
				RiskDescription: fmt.Sprintf("即将调用 %s（%s）执行受确认保护的操作。", serviceLabel, cmdName),
				ConfirmLabel:    "确认执行",
				RejectLabel:     "拒绝",
			},
		}); err != nil {
			panic(err)
		}
	}
	s := &Server{
		cfg:                  cfg,
		plugins:              pluginReg,
		sessions:             auth.NewStore(cfg.SessionIdle, cfg.SessionAbsolute),
		oidc:                 oidcClient,
		agent:                agent,
		mux:                  http.NewServeMux(),
		workspace:            store,
		dreamina:             dreamina.NewClient(cfg.DreaminaAdapterURL, cfg.DreaminaAdapterToken, cfg.RequestTimeout),
		ocr:                  ocr.NewClient(cfg.OCRAdapterURL, cfg.OCRAdapterToken, cfg.RequestTimeout),
		media:                media.NewClient(cfg.MediaWorkerURL, cfg.MediaWorkerToken, cfg.RequestTimeout),
		mediaSlots:           make(chan struct{}, 2),
		skillTransferSlots:   make(chan struct{}, 2),
		attachmentAdmission:  newAttachmentAdmission(5, 2, 2),
		attachmentImageSlots: make(chan struct{}, 1),
		mediaIndexSlots:      make(chan struct{}, 1),
		markitdown:           markitdown.NewClient(cfg.MarkItDownWorkerURL, cfg.MarkItDownWorkerToken, cfg.RequestTimeout),
		markitdownSlots:      make(chan struct{}, 1),
		chart:                chart.NewClient(cfg.ChartWorkerURL, cfg.ChartWorkerToken, cfg.RequestTimeout),
		chartSlots:           make(chan struct{}, 2),
		speech:               speech,
		navReady:             map[string]bool{},
		sharedRuns:           map[string]map[string]context.CancelFunc{},
		turnQueueWake:        make(chan struct{}, 1),
		wakeupTimerWake:      make(chan struct{}, 1),
		scmHTTPClient:        &http.Client{Timeout: min(cfg.RequestTimeout, 20*time.Second), CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
		giteaBaseURL:         strings.TrimRight(strings.TrimSpace(cfg.GiteaURL), "/"),
		integrationRegistry:  registry,
		zhihu: zhihuadapter.New(zhihuadapter.Config{
			BaseURL:      cfg.ZhihuBaseURL,
			GatewayKey:   cfg.ZhihuGatewayKey,
			EgressKey:    cfg.APISIXEgressKey,
			AccessSecret: cfg.ZhihuAccessSecret,
			AllowPrivate: cfg.AllowPrivateIntegrationEndpoints,
			Timeout:      min(cfg.RequestTimeout, 2*time.Minute),
		}),
		minimax: minimaxadapter.New(minimaxadapter.Config{
			BaseURL:      cfg.MiniMaxBaseURL,
			GatewayKey:   cfg.MiniMaxGatewayKey,
			EgressKey:    cfg.APISIXEgressKey,
			APIKey:       cfg.MiniMaxAPIKey,
			AllowPrivate: cfg.AllowPrivateIntegrationEndpoints,
			Timeout:      min(cfg.RequestTimeout, 2*time.Minute),
		}),
		hunyuan3d: hunyuan3dadapter.New(hunyuan3dadapter.Config{
			BaseURL:      cfg.Hunyuan3DBaseURL,
			GatewayKey:   cfg.Hunyuan3DGatewayKey,
			EgressKey:    cfg.APISIXEgressKey,
			APIKey:       cfg.Hunyuan3DAPIKey,
			AllowPrivate: cfg.AllowPrivateIntegrationEndpoints,
			Timeout:      min(cfg.RequestTimeout, 2*time.Minute),
		}),
	}
	s.tencentSearch = tencentsearch.NewWithConfig(tencentsearch.Config{
		BaseURL:      cfg.TencentWebSearchBaseURL,
		GatewayKey:   cfg.TencentWebSearchGatewayKey,
		EgressKey:    cfg.APISIXEgressKey,
		Key:          cfg.TencentWebSearchKey,
		AllowPrivate: cfg.AllowPrivateIntegrationEndpoints,
	})
	if cfg.ConnectorEnabled && cfg.ConnectorFRPInternalHost != "" {
		s.localBrowser, err = localbrowseradapter.New(cfg.ConnectorFRPInternalHost, &http.Client{Timeout: min(cfg.RequestTimeout, 40*time.Second), Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }})
		if err != nil {
			panic(err)
		}
		s.localBrowserHost = cfg.ConnectorFRPInternalHost
	}
	if cfg.WeComWorkerToken != "" {
		s.weComIdentityCodec, err = wecomidentity.New(cfg.SessionSecret)
		if err != nil {
			panic(err)
		}
	}
	if cfg.DingTalkWorkerToken != "" {
		s.dingTalkIdentityCodec, err = wecomidentity.NewForChannel(cfg.SessionSecret, "dingtalk")
		if err != nil {
			panic(err)
		}
	}
	if cfg.VideoLibraryEnabled || os.Getenv("NIUFLUX_ENABLED") == "true" {
		if cfg.VideoObjectMode == "local" {
			s.videoObjects, err = videoobjects.NewLocal(cfg.VideoObjectRoot)
		} else {
			s.videoObjects, err = videoobjects.NewS3(context.Background(), videoobjects.S3Config{Endpoint: cfg.VideoObjectEndpoint, Region: cfg.VideoObjectRegion, Bucket: cfg.VideoObjectBucket, Prefix: cfg.VideoObjectPrefix, AccessKey: cfg.VideoObjectAccessKey, SecretKey: cfg.VideoObjectSecretKey, PathStyle: cfg.VideoObjectPathStyle})
		}
		if err != nil {
			panic(err)
		}
	}
	if cfg.ObjectStorageConfigured() {
		objStore, objErr := objectstore.NewS3(context.Background(), objectstore.S3Config{
			Endpoint:             cfg.ObjectStorageEndpoint,
			Region:               cfg.ObjectStorageRegion,
			Bucket:               cfg.ObjectStorageBucket,
			Prefix:               cfg.ObjectStoragePrefix,
			AccessKey:            cfg.ObjectStorageAccessKey,
			SecretKey:            cfg.ObjectStorageSecretKey,
			PathStyle:            cfg.ObjectStoragePathStyle,
			AllowInsecureHTTP:    cfg.ObjectStorageAllowInsecureHTTP && (cfg.Environment == "local" || cfg.Environment == "test"),
			ServerSideEncryption: cfg.ObjectStorageSSE,
			AutoCreateBucket:     cfg.ObjectStorageAutoCreateBucket && (cfg.Environment == "local" || cfg.Environment == "test"),
		})
		if objErr != nil {
			panic(objErr)
		}
		s.objectStore = objStore
	}
	if cfg.VideoLibraryEnabled {
		indexClient := videoindex.New(cfg.VideoIndexWorkerURL, cfg.VideoIndexWorkerToken, cfg.VideoIndexTimeout)
		s.videoAnalyzer = indexClient
		s.imageAnalyzer = indexClient
		s.videoSpeech = asr.NewVolcFile(cfg.VolcASRAPIKey, cfg.VideoASRTimeout)
		workerID := make([]byte, 8)
		if _, err = rand.Read(workerID); err != nil {
			panic(err)
		}
		s.videoWorkerID = hex.EncodeToString(workerID)
	}
	if oidcClient != nil {
		s.niuFluxDelegate = func(ctx context.Context, p auth.Principal, source *oauth2.Token) (*oauth2.Token, auth.DelegatedToken, error) {
			client := s.oidc
			if p.Issuer != "" && p.Issuer != s.oidc.Issuer() {
				if s.publicOIDC == nil || p.Issuer != s.publicOIDC.Issuer() {
					return nil, auth.DelegatedToken{}, errors.New("OIDC session issuer is not configured")
				}
				client = s.publicOIDC
			}
			return client.DelegateWithPolicy(ctx, p, source, auth.DelegationPolicy{Scope: "niuflux-api-audience", Audience: "niuflux-api", AuthorizedParty: cfg.OIDCClientID, RequiredClientRole: "niuflux-generate-own", MaxLifetime: 10 * time.Minute, RequireFreshSource: true})
		}
		s.pluginDelegate = func(ctx context.Context, p auth.Principal, source *oauth2.Token, policy auth.DelegationPolicy) (*oauth2.Token, auth.DelegatedToken, error) {
			client := s.oidc
			if p.Issuer != "" && p.Issuer != s.oidc.Issuer() {
				if s.publicOIDC == nil || p.Issuer != s.publicOIDC.Issuer() {
					return nil, auth.DelegatedToken{}, errors.New("OIDC session issuer is not configured")
				}
				client = s.publicOIDC
			}
			return client.DelegateWithPolicy(ctx, p, source, policy)
		}
	}
	if cfg.LiteLLMAdminKey != "" {
		client, err := litellm.New(cfg.LiteLLMBaseURL, cfg.LiteLLMAdminKey, cfg.LiteLLMUserPrefix, cfg.LiteLLMModels, min(cfg.RequestTimeout, 30*time.Second))
		if err != nil {
			panic(err)
		}
		client.SetAllowPrivateEndpoints(cfg.AllowPrivateLLMEndpoints)
		s.liteLLM = client
		if err := client.ConfigureGoalModel(cfg.GoalEvaluationModel); err != nil {
			panic(err)
		}
		s.goalEvaluator = client
	} else {
		directKey := cfg.LiteLLMAPIKey
		if directKey == "" {
			directKey = cfg.DeepSeekAPIKey
		}
		if directKey != "" && cfg.LiteLLMBaseURL != "" && len(cfg.LiteLLMModels) > 0 {
			client, err := litellm.NewDirect(cfg.LiteLLMBaseURL, directKey, cfg.LiteLLMModels, min(cfg.RequestTimeout, 30*time.Second))
			if err != nil {
				panic(err)
			}
			client.SetAllowPrivateEndpoints(cfg.AllowPrivateLLMEndpoints)
			s.liteLLM = client
			if err := client.ConfigureGoalModel(cfg.GoalEvaluationModel); err != nil {
				panic(err)
			}
			s.goalEvaluator = client
		}
	}
	if cfg.AuthMode == "dev" {
		for _, username := range []string{"alice", "bob"} {
			p := localDevPrincipalForConfig(cfg, username)
			if err := s.ensureDirectoryUser(context.Background(), directoryUser(p)); err != nil {
				panic(err)
			}
		}
	}
	s.initSystemLLM()
	s.initModelProxy()
	s.initIntegrationCredentials()
	s.routes()
	return s
}

func (s *Server) UsePublicOIDC(client *auth.OIDC) {
	s.publicOIDC = client
}

// Called during startup with clients constructed from validated configuration.
func (s *Server) UsePublicAliasOIDC(clients map[string]*auth.OIDC) {
	s.publicAliasOIDC = clients
}

func (s *Server) UseSessionStore(store auth.SessionManager) {
	if store != nil {
		s.sessions = store
	}
}

func (s *Server) trackSharedRun(ctx context.Context, runKey string, cancel context.CancelFunc, resume bool) (func(bool), error) {
	ttl := 2*s.cfg.RequestTimeout + time.Minute
	var generation string
	var err error
	if resume {
		generation, err = s.workspace.JoinSharedRun(ctx, runKey, ttl)
		if errors.Is(err, workspace.ErrSharedRunActive) {
			generation, err = s.workspace.RegisterSharedRun(ctx, runKey, ttl)
		}
	} else {
		generation, err = s.workspace.RegisterSharedRun(ctx, runKey, ttl)
	}
	if err != nil {
		return nil, err
	}
	localIDBytes := make([]byte, 8)
	if _, err = rand.Read(localIDBytes); err != nil {
		return nil, err
	}
	localID := hex.EncodeToString(localIDBytes)
	s.sharedMu.Lock()
	if s.sharedRuns[runKey] == nil {
		s.sharedRuns[runKey] = map[string]context.CancelFunc{}
	}
	s.sharedRuns[runKey][localID] = cancel
	s.sharedMu.Unlock()
	watchCtx, stopWatch := context.WithCancel(ctx)
	cancelSignals := s.workspace.WatchSharedRunCancel(watchCtx, runKey)
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		nextRenewal := time.Now().Add(30 * time.Second)
		checkCancel := func() bool {
			requested, pollErr := s.workspace.SharedRunCancelRequested(watchCtx, runKey, generation)
			if pollErr == nil && requested {
				cancel()
				return true
			}
			return false
		}
		for {
			select {
			case <-watchCtx.Done():
				return
			case _, ok := <-cancelSignals:
				if !ok {
					cancelSignals = nil
					continue
				}
				if checkCancel() {
					return
				}
			case <-ticker.C:
				if !time.Now().Before(nextRenewal) {
					renewCtx, stop := context.WithTimeout(watchCtx, 5*time.Second)
					err := s.workspace.RenewSharedRun(renewCtx, runKey, generation, ttl)
					stop()
					if err != nil {
						if watchCtx.Err() != nil {
							return
						}
						cancel()
						return
					}
					nextRenewal = time.Now().Add(30 * time.Second)
				}
				if checkCancel() {
					return
				}
			}
		}
	}()
	var once sync.Once
	return func(completed bool) {
		once.Do(func() {
			stopWatch()
			s.sharedMu.Lock()
			delete(s.sharedRuns[runKey], localID)
			if len(s.sharedRuns[runKey]) == 0 {
				delete(s.sharedRuns, runKey)
			}
			s.sharedMu.Unlock()
			if completed {
				cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cleanupCancel()
				_ = s.workspace.EndSharedRun(cleanupCtx, runKey, generation)
			}
		})
	}, nil
}

func (s *Server) cancelSharedRun(ctx context.Context, runKey string) {
	if err := s.workspace.RequestSharedRunCancel(ctx, runKey); err != nil {
		slog.WarnContext(ctx, "request shared task cancellation failed", "error", err)
	}
	s.sharedMu.Lock()
	var cancels []context.CancelFunc
	for key, subscribers := range s.sharedRuns {
		if key == runKey || strings.HasPrefix(key, runKey+"/") {
			for _, cancel := range subscribers {
				cancels = append(cancels, cancel)
			}
		}
	}
	s.sharedMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (s *Server) acquireBackendLease(ctx context.Context, local *sync.Mutex, name string) (func(), error) {
	local.Lock()
	holder, err := s.workspace.AcquireControlLease(ctx, "backend/"+name, s.cfg.RequestTimeout+time.Minute)
	if err != nil {
		local.Unlock()
		return nil, err
	}
	return func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.workspace.ReleaseControlLease(releaseCtx, "backend/"+name, holder)
		local.Unlock()
	}, nil
}

func localDevPrincipal(username string) auth.Principal {
	username = strings.ToLower(strings.TrimSpace(username))
	display := map[string]string{"alice": "Alice", "bob": "Bob"}[username]
	if display == "" {
		display = "Local Developer"
	}
	return auth.Principal{
		Subject: username, ResourceKey: auth.ResourceKey("dev", username), Username: username,
		DisplayName: display, Email: username + "@local.invalid", Roles: nil,
	}
}

func localDevPrincipalForConfig(cfg config.Config, username string) auth.Principal {
	p := localDevPrincipal(username)
	switch username {
	case "alice":
		if cfg.DevAliceDomainUsername != "" {
			p.Username, p.Email = cfg.DevAliceDomainUsername, cfg.DevAliceEmail
		}
	case "bob":
		if cfg.DevBobDomainUsername != "" {
			p.Username, p.Email = cfg.DevBobDomainUsername, cfg.DevBobEmail
		}
	}
	return p
}

func (s *Server) Handler() http.Handler {
	return requestID(recoverer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.publicFileBrowserRequest(r) && (r.URL.Path == "/api/v1/files" || strings.HasPrefix(r.URL.Path, "/api/v1/files/")) {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "public_file_browser_disabled"})
			return
		}
		s.mux.ServeHTTP(w, r)
	})))
}

func (s *Server) ProcessDingTalkMessage(ctx context.Context, message dingtalkbot.Message) (string, error) {
	return s.ProcessDingTalkMessageStream(ctx, message, nil)
}

func (s *Server) resolveDingTalkGroupActor(ctx context.Context, ownerResourceKey string, message dingtalkbot.Message) (workspace.DirectoryUser, string, error) {
	if s.dingTalkIdentityCodec != nil && message.SenderCorpID != "" {
		lookup := s.dingTalkIdentityCodec.Lookup(message.SenderCorpID, message.SenderStaffID)
		if paired, err := s.workspace.DingTalkOwnerByLookup(ctx, lookup); err == nil {
			return paired, "", nil
		}
	}
	directory, ok := s.agent.(runtime.DingTalkStaffDirectory)
	if !ok {
		return workspace.DirectoryUser{}, "暂时无法验证你的钉钉身份，请稍后再试。", errors.New("dingtalk staff directory unavailable")
	}
	email, err := directory.DingTalkStaffEmail(ctx, ownerResourceKey, message.SenderStaffID)
	if err != nil {
		return workspace.DirectoryUser{}, "无法通过钉钉通讯录读取你的邮箱，请联系任务所有者检查通讯录权限。", err
	}
	email = strings.TrimSpace(email)
	at := strings.IndexByte(email, '@')
	if at <= 0 || at != strings.LastIndexByte(email, '@') || at == len(email)-1 {
		return workspace.DirectoryUser{}, "你的钉钉通讯录邮箱格式无效，请联系管理员。", dingtalkbot.ErrUnauthorized
	}
	if actor, emailErr := s.workspace.DirectoryUserByEmail(ctx, email); emailErr == nil {
		return actor, "", nil
	}
	username := email[:at]
	if !domainUsernamePattern.MatchString(username) {
		return workspace.DirectoryUser{}, "你的钉钉身份尚未绑定到 TuGantry 账号，请先完成钉钉单聊绑定或联系管理员核对邮箱。", dingtalkbot.ErrUnauthorized
	}
	actor, err := s.workspace.DirectoryUserByUsername(ctx, username)
	if err != nil || actor.Email == "" || !strings.EqualFold(strings.TrimSpace(actor.Email), email) {
		return workspace.DirectoryUser{}, "你的钉钉身份尚未绑定到 TuGantry 账号，请先完成钉钉单聊绑定或联系任务所有者。", dingtalkbot.ErrUnauthorized
	}
	return actor, "", nil
}

func (s *Server) ProcessDingTalkMessageStream(ctx context.Context, message dingtalkbot.Message, progress func(dingtalkbot.Progress) error) (string, error) {
	claimed, err := s.workspace.ClaimDingTalkMessage(ctx, message.ID)
	if err != nil || !claimed {
		return "", err
	}
	if message.ConversationType == "1" {
		return s.processDingTalkPersonalMessage(ctx, message, progress)
	}
	taskRoute, err := s.workspace.DingTalkTaskByConversation(ctx, message.OpenConversationID)
	if err != nil {
		return "该群尚未绑定共享任务。", dingtalkbot.ErrUnauthorized
	}
	actor, errReply, err := s.resolveDingTalkGroupActor(ctx, taskRoute.OwnerResourceKey, message)
	if err != nil {
		return errReply, err
	}
	project, err := s.resolveProject(ctx, taskRoute.OwnerResourceKey, taskRoute.ProjectID)
	if err != nil {
		return "暂时无法读取任务所属项目，请稍后再试。", err
	}
	if err = s.requireSCMRepositoryRead(ctx, taskRoute.OwnerResourceKey, project, actor); err != nil {
		switch {
		case errors.Is(err, errGiteaMemberAuthorizationRequired):
			return fmt.Sprintf("请先在 %s 设置中使用自己的账号完成 Gitea 授权，再加入这个代码库任务。", s.brandName()), dingtalkbot.ErrUnauthorized
		case errors.Is(err, errGiteaRepositoryReadRequired):
			return "你的 Gitea 账号没有此代码库的读取权限，无法加入任务。", dingtalkbot.ErrUnauthorized
		case errors.Is(err, errGiteaPermissionCheckUnavailable):
			return "暂时无法验证你的 Gitea 代码库权限，请稍后再试。", err
		default:
			return "暂时无法验证你的代码库权限，请稍后再试。", err
		}
	}
	if _, err = s.workspace.GrantDingTalkTaskMember(ctx, message.OpenConversationID, actor.Subject); err != nil {
		return "该群尚未绑定共享任务。", err
	}
	task, err := s.workspace.ResolveDingTalkTask(ctx, message.OpenConversationID, actor.Subject)
	if err != nil {
		return "你暂未获得该共享任务的访问权限。", dingtalkbot.ErrUnauthorized
	}
	runBytes := make([]byte, 16)
	if _, err = rand.Read(runBytes); err != nil {
		return "暂时无法创建任务执行标识，请稍后再试。", err
	}
	traceID := observability.NewTraceID()
	runID := hex.EncodeToString(runBytes)
	ctx = observability.WithCorrelation(ctx, observability.Correlation{
		TraceID:  traceID,
		TaskID:   task.ID,
		RunID:    runID,
		Username: actor.Username,
	})
	if task.Engine == "codex" && actor.Subject != task.OwnerSubject {
		return "协作者暂不能通过群聊运行 Codex 任务。", nil
	}
	settings, err := s.agent.Model(ctx, task.OwnerResourceKey)
	if err != nil || !settings.Configured {
		return "任务所有者的 Agent 模型尚未配置。", err
	}
	type preparedImage struct {
		metadata runtime.Attachment
		data     []byte
	}
	var attachmentStore runtime.TaskAttachmentStore
	var preparedImages []preparedImage
	if message.HasImages() {
		var ok bool
		attachmentStore, ok = s.agent.(runtime.TaskAttachmentStore)
		if !ok {
			return "Agent Runtime 暂不支持图片附件。", errors.New("task attachment store unavailable")
		}
		images, loadErr := message.LoadImages(ctx)
		if errors.Is(loadErr, dingtalkbot.ErrTooManyImages) {
			return "一次最多发送 4 张图片。", nil
		}
		if loadErr != nil {
			return "读取钉钉图片失败，请重新发送。", loadErr
		}
		for _, source := range images {
			metadata, data, attachmentErr := sanitizeImageAttachment(source.Name, source.Data)
			if attachmentErr != "" {
				return dingTalkAttachmentErrorMessage(attachmentErr), errors.New(attachmentErr)
			}
			preparedImages = append(preparedImages, preparedImage{metadata: metadata, data: data})
		}
	}
	if message.HasImages() && !modelSupportsTaskImages(task.ModelID) {
		return "当前任务不支持图片附件。", errors.New("task image input is not supported")
	}
	disabledSkills, err := s.workspace.DisabledSkills(ctx, actor.ResourceKey)
	if err != nil {
		return "", err
	}
	disabledSkills, err = s.disableLocalComputerForSharedTask(ctx, task.OwnerSubject, task.ID, disabledSkills)
	if err != nil {
		return "", err
	}
	profile := "collaborator_safe"
	if actor.Subject == task.OwnerSubject {
		profile = "owner_normal"
	}
	ref := runtime.TaskRef{
		ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, ModelID: task.ModelID,
		OwnerUsername: task.OwnerUsername,
		Actor:         actor.ResourceKey, ActorUsername: actor.Username, ExecutionProfile: profile, DisabledSkills: disabledSkills,
		TraceID: traceID, RunID: runID,
	}
	if len(preparedImages) > 0 {
		for _, image := range preparedImages {
			attachment, createErr := attachmentStore.CreateTaskAttachment(ctx, task.OwnerResourceKey, ref, image.metadata, image.data)
			if createErr != nil {
				if errors.Is(createErr, runtime.ErrWorkspaceDiskFull) {
					return "个人存储空间已满，无法保存图片附件。请先清理不需要的旧文件或已归档项目后再试（不会影响 Skills）。", createErr
				}
				return "保存图片附件失败，请稍后重试。", createErr
			}
			ref.Attachments = append(ref.Attachments, attachment)
		}
	}
	prompter, ok := s.agent.(runtime.TaskPrompter)
	if !ok {
		return "Agent Runtime 暂不可用。", errors.New("task prompter unavailable")
	}
	emitProgress := func(update dingtalkbot.Progress) {
		if progress != nil {
			if err := progress(update); err != nil {
				slog.WarnContext(ctx, "publish DingTalk turn progress failed", "error", err)
			}
		}
	}
	emitProgress(dingtalkbot.Progress{Content: "正在分析请求……", Status: dingtalkbot.StatusProcessing})
	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if actor.Subject != task.OwnerSubject {
		runKey := task.ID + "\x00" + actor.Subject
		cleanup, trackErr := s.trackSharedRun(turnCtx, runKey, cancel, false)
		if trackErr != nil {
			return "共享任务协调暂不可用。", trackErr
		}
		defer cleanup(true)
	}
	var answer strings.Builder
	toolStatusShown := false
	err = prompter.PromptTask(turnCtx, task.OwnerResourceKey, ref, message.Text, func(event runtime.Event) error {
		s.recordSkillUsage(turnCtx, task.ID, runID, event)
		if event.Type == "tool_execution_start" && !toolStatusShown {
			toolStatusShown = true
			emitProgress(dingtalkbot.Progress{Content: "正在执行任务所需操作……", Status: dingtalkbot.StatusExecuting})
		}
		if event.Type == "text_delta" {
			if text, ok := event.Data.(string); ok {
				answer.WriteString(text)
				emitProgress(dingtalkbot.Progress{Content: answer.String(), Status: dingtalkbot.StatusInputting})
			}
		}
		return nil
	})
	if errors.Is(err, runtime.ErrRuntimeBusy) {
		return "任务正在执行，请稍后再试。", nil
	}
	if errors.Is(err, runtime.ErrWorkspaceDiskFull) {
		return "个人存储空间已满，无法继续执行。请先清理不需要的旧文件或已归档项目后再试（不会影响 Skills）。", err
	}
	if err != nil {
		return "本次任务执行失败，请稍后重试。", err
	}
	if err = s.workspace.TouchSharedTask(context.WithoutCancel(ctx), task.ID); err != nil {
		slog.WarnContext(ctx, "update shared task activity after DingTalk turn failed", "error", err)
	}
	return answer.String(), nil
}

func (s *Server) resolveProject(ctx context.Context, owner, id string) (workspace.Project, error) {
	navigator, err := s.navigation(ctx, owner)
	if err != nil {
		return workspace.Project{}, err
	}
	return navigator.ResolveProject(ctx, owner, id)
}
func (s *Server) resolveTask(ctx context.Context, owner, id string) (workspace.Task, error) {
	navigator, err := s.navigation(ctx, owner)
	if err != nil {
		return workspace.Task{}, err
	}
	return navigator.ResolveTask(ctx, owner, id)
}

type taskAccess struct {
	Task          workspace.Task
	OwnerSubject  string
	OwnerResource string
	OwnerUsername string
	OwnerName     string
	ProjectName   string
	Shared        bool
	MembershipID  string
}

func (s *Server) accessibleTask(ctx context.Context, principal auth.Principal, id string) (taskAccess, error) {
	task, err := s.resolveTask(ctx, principal.ResourceKey, id)
	if err == nil {
		return taskAccess{Task: task, OwnerSubject: principal.Subject, OwnerResource: principal.ResourceKey, OwnerUsername: principal.Username, OwnerName: principal.DisplayName}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return taskAccess{}, err
	}
	shared, sharedErr := s.workspace.ResolveSharedTask(ctx, principal.Subject, id)
	if sharedErr != nil {
		return taskAccess{}, sharedErr
	}
	return taskAccess{
		Task: shared.Task, OwnerSubject: shared.OwnerSubject, OwnerResource: shared.OwnerResourceKey,
		OwnerUsername: shared.OwnerUsername, OwnerName: shared.OwnerDisplayName, ProjectName: shared.ProjectName,
		Shared: true, MembershipID: shared.MembershipID,
	}, nil
}

var projectFilesPathPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^([a-f0-9]{32})/generated/(?:[A-Za-z0-9_-][A-Za-z0-9._-]*/)*[A-Za-z0-9_-][A-Za-z0-9._-]*$`),
	regexp.MustCompile(`^files/([a-f0-9]{32})(?:/|$)`),
	regexp.MustCompile(`^api/(?:raw|resources|tus)/([a-f0-9]{32})(?:/|$)`),
	regexp.MustCompile(`^api/(?:preview/[^/]+|subtitle)/([a-f0-9]{32})(?:/|$)`),
}

var cleanProjectFilePathPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^files/([a-f0-9]{32})/(generated/(?:[A-Za-z0-9_-][A-Za-z0-9._-]*/)*[A-Za-z0-9_-][A-Za-z0-9._-]*)$`),
	// Keep historical artifact URLs readable after the public URL root is
	// unified with the File Browser page route.
	regexp.MustCompile(`^([a-f0-9]{32})/(generated/(?:[A-Za-z0-9_-][A-Za-z0-9._-]*/)*[A-Za-z0-9_-][A-Za-z0-9._-]*)$`),
}

var projectFilesDestinationPattern = regexp.MustCompile(`^/?([a-f0-9]{32})(?:/|$)`)

var fileBrowserPreferenceFields = map[string]bool{
	"aceEditorTheme":        true,
	"dateFormat":            true,
	"hideDotfiles":          true,
	"locale":                true,
	"redirectAfterCopyMove": true,
	"singleClick":           true,
	"sorting":               true,
	"viewMode":              true,
}

const maxFileBrowserPreferenceRequestBytes = 64 << 10

func validateFileBrowserPreferenceUpdate(r *http.Request) error {
	pathID, err := strconv.ParseUint(r.PathValue("userID"), 10, 64)
	if err != nil || pathID == 0 {
		return errors.New("invalid user id")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxFileBrowserPreferenceRequestBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxFileBrowserPreferenceRequestBytes {
		return errors.New("preference request too large")
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var update struct {
		What  string   `json:"what"`
		Which []string `json:"which"`
		Data  struct {
			ID uint64 `json:"id"`
		} `json:"data"`
	}
	if err = json.Unmarshal(body, &update); err != nil || update.What != "user" || update.Data.ID != pathID || len(update.Which) == 0 {
		return errors.New("invalid preference update")
	}
	for _, field := range update.Which {
		if !fileBrowserPreferenceFields[field] {
			return errors.New("unsupported preference field")
		}
	}
	return nil
}

func projectIDFromFilesPath(path string) string {
	for _, pattern := range projectFilesPathPatterns {
		if match := pattern.FindStringSubmatch(path); len(match) == 2 {
			return match[1]
		}
	}
	return ""
}

func cleanProjectFilePath(path string) (string, string, bool) {
	for _, pattern := range cleanProjectFilePathPatterns {
		if match := pattern.FindStringSubmatch(path); len(match) == 3 {
			return match[1], match[2], true
		}
	}
	return "", "", false
}

func isFileBrowserRawPath(path string) bool {
	return strings.HasPrefix(strings.TrimPrefix(path, "/api/v1/files/"), "api/raw/")
}

func isFileBrowserInlinePreview(r *http.Request, projectID string) bool {
	if r.Method != http.MethodGet || projectID == "" {
		return false
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/files/")
	if _, _, ok := cleanProjectFilePath(path); ok {
		return !strings.HasSuffix(path, "/")
	}
	if strings.HasPrefix(path, "api/resources/") {
		// File Browser's own links always suffix directories with `/`. Keep
		// directory listings on the employee identity so personal sorting and
		// view preferences remain effective; only file content needs the reader.
		return !strings.HasSuffix(path, "/")
	}
	if r.URL.Query().Get("inline") != "true" {
		return false
	}
	if strings.HasPrefix(path, "api/raw/") {
		query := r.URL.Query()
		return len(query) == 1 && query.Get("inline") == "true"
	}
	return strings.HasPrefix(path, "api/preview/") || strings.HasPrefix(path, "api/subtitle/")
}

func fileBrowserPreviewToken(ctx context.Context, target *url.URL) (string, error) {
	loginURL := *target
	loginURL.Path = strings.TrimRight(loginURL.Path, "/") + "/api/v1/files/api/login"
	loginURL.RawQuery = ""
	loginURL.Fragment = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, loginURL.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-TuGantry-User", fileBrowserPreviewPrincipal)
	response, err := fileBrowserPreviewClient.Do(req)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("preview login returned %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	token := strings.TrimSpace(string(raw))
	if err != nil || len(token) == 0 || len(token) > 4096 || strings.Count(token, ".") != 2 {
		return "", errors.New("invalid preview token")
	}
	return token, nil
}

func (s *Server) projectFiles(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	projectID := projectIDFromFilesPath(strings.TrimPrefix(r.URL.Path, "/api/v1/files/"))
	inlinePreview := isFileBrowserInlinePreview(r, projectID)
	// File Browser uses api/raw for both explicit downloads and inline previews.
	// Only the narrowly shaped inline request may proceed; attachment/archive
	// requests remain denied at the trusted Backend boundary.
	if isFileBrowserRawPath(r.URL.Path) && !inlinePreview {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "project_file_download_disabled"})
		return
	}
	browser, ok := s.agent.(runtime.ProjectFileBrowser)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "project_files_unavailable"})
		return
	}
	isAuthRequest := r.Method == http.MethodPost && (r.URL.Path == "/api/v1/files/api/login" || r.URL.Path == "/api/v1/files/api/renew")
	isPreferenceRequest := r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/v1/files/api/users/")
	if isPreferenceRequest {
		if err := validateFileBrowserPreferenceUpdate(r); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_file_browser_preferences"})
			return
		}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !isAuthRequest && !isPreferenceRequest && projectID == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "project_not_found"})
		return
	}
	if r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/files/api/resources/") {
		destinationMatch := projectFilesDestinationPattern.FindStringSubmatch(r.URL.Query().Get("destination"))
		if r.URL.Query().Get("action") != "rename" || len(destinationMatch) != 2 || destinationMatch[1] != projectID {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_project_file_rename"})
			return
		}
	}
	if projectID != "" {
		project, err := s.resolveProject(r.Context(), p.ResourceKey, projectID)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "project_not_found"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), s.cfg.RuntimeStartTimeout+30*time.Second)
		defer cancel()
		if err = browser.PrepareProjectFiles(ctx, p.ResourceKey, project.ID, project.Key); err != nil {
			slog.ErrorContext(r.Context(), "prepare project file browser failed", "error", err, "resource_key", p.ResourceKey)
			if errors.Is(err, runtime.ErrWorkspaceDiskFull) {
				writeJSON(w, http.StatusInsufficientStorage, map[string]string{"error": "workspace_disk_full"})
				return
			}
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "project_files_unavailable"})
			return
		}
		// File Browser's page routes do not implement HEAD and return 404 even
		// when the prepared project alias exists. HEAD is TuGantry's authenticated
		// readiness probe, so complete it here after ownership and preparation
		// have succeeded instead of forwarding it to the sidecar.
		if r.Method == http.MethodHead {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	target := browser.ProjectFilesEndpoint(p.ResourceKey)
	if target == nil || target.Scheme == "" || target.Host == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "project_files_unavailable"})
		return
	}
	previewToken := ""
	if inlinePreview {
		var err error
		previewToken, err = fileBrowserPreviewToken(r.Context(), target)
		if err != nil {
			slog.ErrorContext(r.Context(), "project file browser preview authorization failed", "error", err, "resource_key", p.ResourceKey)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "project_file_preview_unavailable"})
			return
		}
	}
	downloadName, err := documentDownloadName(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_document_download_name"})
		return
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		fileBrowserAuth := strings.TrimSpace(req.Header.Get("X-Auth"))
		if len(fileBrowserAuth) > 4096 || strings.Count(fileBrowserAuth, ".") != 2 {
			fileBrowserAuth = ""
		}
		if fileBrowserAuth == "" {
			if cookie, err := req.Cookie("auth"); err == nil && len(cookie.Value) <= 4096 && strings.Count(cookie.Value, ".") == 2 {
				fileBrowserAuth = cookie.Value
			}
		}
		originalDirector(req)
		if projectID, relativePath, ok := cleanProjectFilePath(strings.TrimPrefix(req.URL.Path, "/api/v1/files/")); ok {
			req.URL.Path = "/api/v1/files/api/raw/" + projectID + "/" + relativePath
			req.URL.RawQuery = "inline=true"
		}
		if req.URL.Path == "/api/v1/files/api/resources" {
			req.URL.Path += "/"
		}
		req.Host = target.Host
		req.Header.Del("Authorization")
		req.Header.Del("X-Auth")
		req.Header.Del("Cookie")
		req.Header.Del("X-TuGantry-User")
		req.Header.Set("X-TuGantry-User", p.ResourceKey)
		if previewToken != "" {
			req.AddCookie(&http.Cookie{Name: "auth", Value: previewToken})
			req.Header.Set("X-Auth", previewToken)
			req.Header.Set("X-TuGantry-User", fileBrowserPreviewPrincipal)
		} else if fileBrowserAuth != "" {
			req.AddCookie(&http.Cookie{Name: "auth", Value: fileBrowserAuth})
			req.Header.Set("X-Auth", fileBrowserAuth)
		}
	}
	proxy.ModifyResponse = func(response *http.Response) error {
		response.Header.Del("Set-Cookie")
		response.Header.Set("Cache-Control", "no-store")
		applyDocumentDownloadName(response, downloadName)
		return nil
	}
	proxy.ErrorHandler = func(response http.ResponseWriter, _ *http.Request, err error) {
		slog.ErrorContext(r.Context(), "project file browser proxy failed", "error", err)
		writeJSON(response, http.StatusBadGateway, map[string]string{"error": "project_files_unavailable"})
	}
	proxy.ServeHTTP(w, r)
}

func (s *Server) getXiaohongshuAuthorization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	authorizer, ok := s.agent.(runtime.XiaohongshuAuthorizer)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "xiaohongshu_authorization_unavailable"})
		return
	}
	status, err := authorizer.XiaohongshuAuthorization(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "xiaohongshu_authorization_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) skills(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	cataloger, ok := s.agent.(runtime.SkillCataloger)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "skills_unavailable"})
		return
	}
	modelID := r.URL.Query().Get("modelId")
	if len(modelID) > 128 || strings.ContainsAny(modelID, "\r\n\x00") || (modelID != "" && strings.TrimSpace(modelID) == "") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_model_id"})
		return
	}
	skills, err := cataloger.Skills(r.Context(), p.ResourceKey, modelID)
	if err != nil {
		if errors.Is(err, runtime.ErrInvalidModelID) || errors.Is(err, runtime.ErrPersonalModelUnsupported) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_model_id"})
			return
		}
		slog.ErrorContext(r.Context(), "read runtime skills failed", "error", err, "resource_key", p.ResourceKey)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "skills_unavailable"})
		return
	}
	personal := []workspace.PersonalSkill{}
	for _, skill := range skills {
		if skill.Origin == "personal" {
			personal = append(personal, workspace.PersonalSkill{ID: skill.ID, Name: skill.Name, Description: skill.Description, RelativePath: skill.RelativePath, ContentHash: skill.ContentHash})
		}
	}
	if err := s.workspace.SyncPersonalSkills(r.Context(), p.ResourceKey, personal); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "personal_skills_sync_failed"})
		return
	}
	disabled, err := s.workspace.DisabledSkills(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "skill_settings_unavailable"})
		return
	}
	disabledSet := make(map[string]bool, len(disabled))
	for _, skillID := range disabled {
		disabledSet[runtime.CanonicalSkillID(skillID)] = true
	}
	for index := range skills {
		if skills[index].Origin != "personal" {
			skills[index].ID = runtime.CanonicalSkillID(skills[index].ID)
			if skills[index].ID == "scm-git" {
				skills[index].Name = "SCM 代码协作"
				skills[index].CLI = "git / scm"
			}
		}
		if skills[index].CLI == "" {
			skills[index].CLI = skillCLIs[skills[index].ID]
		}
		if !skills[index].Available && skills[index].Enabled {
			skills[index].Available = true
		}
		skills[index].UserEnabled = !disabledSet[skills[index].ID]
		skills[index].Enabled = skills[index].Available && skills[index].UserEnabled
	}
	skills = s.appendDeclaredPluginSkills(skills, modelID, disabledSet)
	usage, usageErr := s.workspace.RecentSkillUsage(r.Context(), time.Now())
	for index := range skills {
		if skills[index].Origin != "personal" {
			skills[index].RecentUses = usage[skills[index].ID]
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"skills": skills, "popularityAvailable": usageErr == nil, "personalSkillImportPolicy": s.personalSkillImportPolicy(r.Context(), p.ResourceKey)})
}

func (s *Server) putSkill(w http.ResponseWriter, r *http.Request) {
	skillID := runtime.CanonicalSkillID(r.PathValue("skillID"))
	p := r.Context().Value(principalKey).(auth.Principal)
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if (!runtime.ValidSkillID(skillID) && !s.hasDeclaredPluginSkill(skillID) && !s.workspace.HasPersonalSkill(r.Context(), p.ResourceKey, skillID)) || json.NewDecoder(r.Body).Decode(&in) != nil || in.Enabled == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_skill_setting"})
		return
	}
	if err := s.workspace.SetSkillEnabled(r.Context(), p.ResourceKey, skillID, *in.Enabled); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "skill_setting_update_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": skillID, "userEnabled": *in.Enabled})
}

func (s *Server) getDingTalkAuthorization(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	authorizer, ok := s.agent.(runtime.DingTalkAuthorizer)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "dingtalk_authorization_unavailable"})
		return
	}
	status, err := authorizer.DingTalkAuthorization(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "dingtalk_authorization_unavailable"})
		return
	}
	writeJSON(w, 200, status)
}

func (s *Server) getOpenAIAuthorization(w http.ResponseWriter, r *http.Request) {
	authorizer, ok := s.agent.(runtime.OpenAIAuthorizer)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "openai_auth_unavailable"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	status, err := authorizer.OpenAIAuthorization(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "openai_auth_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) startOpenAIAuthorization(w http.ResponseWriter, r *http.Request) {
	authorizer, ok := s.agent.(runtime.OpenAIAuthorizer)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "openai_auth_unavailable"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	status, err := authorizer.StartOpenAIAuthorization(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "openai_auth_start_failed"})
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) deleteOpenAIAuthorization(w http.ResponseWriter, r *http.Request) {
	authorizer, ok := s.agent.(runtime.OpenAIAuthorizer)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "openai_auth_unavailable"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	if err := authorizer.RemoveOpenAIAuthorization(r.Context(), p.ResourceKey); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "openai_auth_remove_failed"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func modelProvisioningFailure(ctx context.Context, code string, err error) map[string]string {
	reason, message := litellm.ProvisioningFailure(err)
	return map[string]string{"error": code, "reason": reason, "message": message, "traceId": observability.FromContext(ctx).TraceID}
}

func (s *Server) initializeRuntime(w http.ResponseWriter, r *http.Request) {
	ctx, span := observability.StartSpan(r.Context(), "runtime.initialize")
	defer observability.EndSpan(span, nil)
	r = r.WithContext(ctx)
	p := r.Context().Value(principalKey).(auth.Principal)
	// A browser session can outlive a reviewed model-catalog deployment. Reconcile
	// the employee LiteLLM user and key before warming an existing Runtime so an
	// already signed-in employee does not keep stale model permissions.
	if s.liteLLMClient() != nil {
		if s.managesLiteLLMModels() {
			configured, _ := s.reconcileManagedLiteLLMState(r.Context())
			if !configured {
				err := errors.New("system LLM provider must be configured before starting workspace")
				slog.WarnContext(r.Context(), "reject runtime initialize before system LLM onboarding", "resource_key", p.ResourceKey)
				writeJSON(w, http.StatusServiceUnavailable, modelProvisioningFailure(r.Context(), "runtime_model_provisioning_unavailable", err))
				return
			}
		}
		if err := s.reconcileRuntimeCredential(r.Context(), p); err != nil {
			slog.ErrorContext(r.Context(), "reconcile employee model credential failed", "error", err, "resource_key", p.ResourceKey)
			writeJSON(w, http.StatusServiceUnavailable, modelProvisioningFailure(r.Context(), "runtime_model_provisioning_unavailable", err))
			return
		}
	}
	if err := s.ensureBridgeLLMSynced(r.Context()); err != nil {
		slog.WarnContext(r.Context(), "sync bridge llm config before initialize failed", "error", err)
	}
	initializer, ok := s.agent.(runtime.RuntimeInitializer)
	if !ok {
		writeJSON(w, http.StatusOK, runtime.RuntimeStatus{State: "ready", Progress: 100})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	status, err := initializer.RuntimeStatus(ctx, p.ResourceKey)
	cancel()
	if err == nil && status.State == "ready" {
		writeJSON(w, http.StatusOK, status)
		return
	}
	status, err = s.startRuntimeWarmup(r.Context(), p.ResourceKey)
	if err != nil {
		slog.ErrorContext(r.Context(), "prepare runtime initialization failed", "resource_key", p.ResourceKey)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "runtime_initialize_unavailable", "message": "个人工作空间暂时无法开始恢复，请稍后重试。", "traceId": observability.FromContext(r.Context()).TraceID})
		return
	}
	writeJSON(w, http.StatusAccepted, status)
}

func (s *Server) completeRuntimeInitialization(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Outcome string `json:"outcome"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_initialization_result"})
		return
	}
	if input.Outcome != "ready" && input.Outcome != "degraded" && input.Outcome != "failed" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_initialization_result"})
		return
	}
	sessionID, _ := r.Context().Value(sessionIDKey).(string)
	manager, ok := s.sessions.(auth.InitializationSessionManager)
	if !ok || sessionID == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	initialization, completed := manager.CompleteInitialization(sessionID)
	if !completed || !observability.ValidTraceID(initialization.TraceID) || !observability.ValidSpanID(initialization.RootSpanID) || initialization.StartedAt.IsZero() {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx := observability.WithCorrelation(r.Context(), observability.Correlation{TraceID: initialization.TraceID})
	_, span := observability.StartReconstructedRoot(ctx, "tugantry.login_initialization", initialization.TraceID, initialization.RootSpanID, initialization.StartedAt,
		attribute.String("tugantry.initialization.outcome", input.Outcome),
		attribute.String("tugantry.auth.mode", s.cfg.AuthMode),
	)
	var spanErr error
	if input.Outcome != "ready" {
		spanErr = fmt.Errorf("initialization_%s", input.Outcome)
	}
	observability.EndSpan(span, spanErr)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runtimeStatus(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	if err := s.ensureBridgeLLMSynced(r.Context()); err != nil {
		slog.WarnContext(r.Context(), "sync bridge llm config before initialize failed", "error", err)
	}
	initializer, ok := s.agent.(runtime.RuntimeInitializer)
	if !ok {
		writeJSON(w, http.StatusOK, runtime.RuntimeStatus{State: "ready", Progress: 100})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	status, err := initializer.RuntimeStatus(ctx, p.ResourceKey)
	if err != nil {
		slog.ErrorContext(r.Context(), "read runtime status failed", "error", err, "resource_key", p.ResourceKey)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "runtime_status_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) startDingTalkAuthorization(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	authorizer, ok := s.agent.(runtime.DingTalkAuthorizer)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "dingtalk_authorization_unavailable"})
		return
	}
	status, err := authorizer.StartDingTalkAuthorization(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "dingtalk_authorization_failed"})
		return
	}
	writeJSON(w, 200, status)
}

func (s *Server) startXiaohongshuAuthorization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	authorizer, ok := s.agent.(runtime.XiaohongshuAuthorizer)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "xiaohongshu_authorization_unavailable"})
		return
	}
	status, err := authorizer.StartXiaohongshuAuthorization(r.Context(), p.ResourceKey)
	if err != nil {
		if errors.Is(err, xhsworker.ErrBusy) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "xiaohongshu_busy"})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "xiaohongshu_authorization_failed"})
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name            string `json:"name"`
		GiteaOwner      string `json:"giteaOwner"`
		GiteaRepository string `json:"giteaRepository"`
		RepositoryURL   string `json:"repositoryUrl"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_project"})
		return
	}
	if strings.TrimSpace(in.GiteaOwner) == "" && strings.TrimSpace(in.GiteaRepository) == "" && strings.TrimSpace(in.RepositoryURL) != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_repository_provider"})
		return
	}
	giteaRequested := strings.TrimSpace(in.GiteaOwner) != "" || strings.TrimSpace(in.GiteaRepository) != ""
	var repositoryURL, provider string
	var validRepository bool
	if giteaRequested {
		if s.giteaOrigin() == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gitea_unavailable"})
			return
		}
		repositoryURL, validRepository = s.buildGiteaRepositoryURL(in.GiteaOwner, in.GiteaRepository)
		provider = "gitea"
		if strings.TrimSuffix(strings.TrimSpace(in.RepositoryURL), "/") != "" && strings.TrimSuffix(strings.TrimSpace(in.RepositoryURL), "/") != repositoryURL {
			validRepository = false
		}
	} else {
		validRepository = strings.TrimSpace(in.RepositoryURL) == ""
	}
	if !validRepository {
		writeJSON(w, 400, map[string]string{"error": "invalid_project"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	if provider == "gitea" {
		authorizer, ok := s.agent.(runtime.GiteaAuthorizer)
		if !ok {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gitea_authorization_unavailable"})
			return
		}
		status, authErr := authorizer.GiteaAuthorization(r.Context(), p.ResourceKey)
		if authErr != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gitea_authorization_unavailable"})
			return
		}
		if status.State != "authorized" {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "gitea_not_authorized"})
			return
		}
	}
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	engine, modelID, err := s.workspace.AgentSettings(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "agent_settings_unavailable"})
		return
	}
	effort, err := s.workspace.AgentReasoning(r.Context(), p.ResourceKey, modelID)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "agent_settings_unavailable"})
		return
	}
	r = r.WithContext(workspace.WithCreationReasoning(r.Context(), effort))
	var project workspace.Project
	if creator, ok := navigator.(workspace.RuntimeProjectCreator); ok {
		project, err = creator.CreateProjectWithRuntime(r.Context(), p.ResourceKey, in.Name, engine, modelID)
	} else if creator, ok := navigator.(workspace.EngineProjectCreator); ok && modelID == workspace.DefaultModelID {
		project, err = creator.CreateProjectWithEngine(r.Context(), p.ResourceKey, in.Name, engine)
	} else if engine == "pi" {
		project, err = navigator.CreateProject(r.Context(), p.ResourceKey, in.Name)
	} else {
		writeJSON(w, 503, map[string]string{"error": "codex_runtime_unavailable"})
		return
	}
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_project"})
		return
	}
	if repositoryURL != "" {
		manager, ok := s.agent.(runtime.SCMProjectManager)
		if !ok {
			_, _ = navigator.ArchiveNavigationProject(r.Context(), p.ResourceKey, project.ID)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scm_project_unavailable"})
			return
		}
		_, err = manager.ImportSCMProject(r.Context(), p.ResourceKey, project.Key, repositoryURL, p.Username, p.DisplayName, p.Email)
		if err != nil {
			_, archiveErr := navigator.ArchiveNavigationProject(r.Context(), p.ResourceKey, project.ID)
			if archiveErr != nil {
				slog.ErrorContext(r.Context(), "failed to hide project after repository import failure", "resource_key", p.ResourceKey, "project_id", project.ID, "error", archiveErr)
			}
			errorCode := safeSCMError(err)
			if provider == "gitea" {
				errorCode = "gitea_operation_failed"
			}
			slog.WarnContext(r.Context(), "code project creation failed", "provider", provider, "resource_key", p.ResourceKey, "project_id", project.ID, "error_code", errorCode)
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": errorCode})
			return
		}
		project.RepositoryProvider = provider
	}
	writeJSON(w, 201, project)
}

func (s *Server) taskHistory(w http.ResponseWriter, r *http.Request) {
	ctx, span := observability.StartSpan(r.Context(), "workspace.restore_history")
	var spanErr error
	defer func() { observability.EndSpan(span, spanErr) }()
	r = r.WithContext(ctx)
	p := r.Context().Value(principalKey).(auth.Principal)
	taskID := r.PathValue("taskID")
	access, err := s.accessibleTask(r.Context(), p, taskID)
	if errors.Is(err, sql.ErrNoRows) {
		spanErr = err
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		spanErr = err
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	historian, ok := s.agent.(runtime.TaskHistorian)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "history_unavailable"})
		return
	}
	task := access.Task
	before := strings.TrimSpace(r.URL.Query().Get("before"))
	paginated := r.URL.Query().Get("limit") == "6"
	detail := strings.HasSuffix(r.URL.Path, "/history/detail")
	automation := strings.HasPrefix(r.URL.Path, "/api/v1/automation/")
	format := 0
	if detail {
		before = r.URL.Query().Get("cursor")
		paginated = true
		if before == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_history_cursor"})
			return
		}
	}
	if detail || r.URL.Query().Get("format") == "cursor-v2" {
		format = 2
	}
	if r.URL.Query().Get("format") == "cursor-v3" {
		format = 3
	}
	preferV3 := r.URL.Query().Get("prefer") == "cursor-v3"
	section := r.URL.Query().Get("section")
	if r.URL.Query().Has("format") && r.URL.Query().Get("format") != "cursor-v2" && r.URL.Query().Get("format") != "cursor-v3" ||
		r.URL.Query().Has("prefer") && (!preferV3 || format != 2 || detail) ||
		(format >= 2 && (!paginated || task.Engine != "" && task.Engine != "pi" || automation)) ||
		(format == 3 && detail && section != "content" && section != "process") ||
		(r.URL.Query().Has("section") && (format != 3 || !detail)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_history_cursor"})
		return
	}
	if (r.URL.Query().Has("limit") && !paginated) || (before != "" && !paginated) || len(before) > 512 || strings.ContainsAny(before, "\r\n\x00") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_history_cursor"})
		return
	}
	page, err := historian.TaskHistory(r.Context(), access.OwnerResource, runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, OwnerUsername: access.OwnerUsername, HistoryBefore: before, HistoryPaginated: paginated, HistoryFormat: format, HistoryDetail: detail, HistoryLegacyStrict: paginated && !automation, HistoryPreferV3: preferV3, HistorySection: section})
	if err != nil {
		spanErr = err
		if errors.Is(err, runtime.ErrInvalidHistoryCursor) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_history_cursor"})
			return
		}
		if errors.Is(err, runtime.ErrHistorySnapshotChanged) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "history_snapshot_expired"})
			return
		}
		if errors.Is(err, runtime.ErrHistoryIncomplete) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_incomplete"})
			return
		}
		if errors.Is(err, runtime.ErrHistoryRuntimeUpdateRequired) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "history_runtime_update_required"})
			return
		}
		if errors.Is(err, runtime.ErrRuntimeEngineMismatch) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "runtime_engine_mismatch", "taskEngine": task.Engine})
			return
		}
		writeJSON(w, 503, map[string]string{"error": "history_unavailable"})
		return
	}
	safeTurns := make([]runtime.HistoryTurn, 0, len(page.Turns))
	for _, turn := range page.Turns {
		if turn.Kind != "" && turn.Kind != "chat" {
			continue
		}
		if turn.Kind == "chat" && (!domainUsernamePattern.MatchString(turn.ActorUsername) || !strings.HasPrefix(turn.Message, "@") || len(turn.Message) > 32000) {
			continue
		}
		if turn.Engine == "" {
			turn.Engine = task.Engine
		}
		for index := range turn.Attachments {
			if !attachmentIDPattern.MatchString(turn.Attachments[index].ID) {
				turn.Attachments = nil
				break
			}
			turn.Attachments[index].URL = taskAttachmentURL(task.ID, turn.Attachments[index].ID)
			if strings.HasPrefix(r.URL.Path, "/api/v1/automation/") {
				turn.Attachments[index].URL = automationTaskAttachmentURL(task.ID, turn.Attachments[index].ID)
			}
		}
		filtered := make([]runtime.Event, 0, len(turn.Events))
		for _, event := range turn.Events {
			if event.Type == "history_process" && page.FormatVersion != 3 {
				continue
			}
			if safe, accepted := clientHistoryEvent(event, task.ID, page.FormatVersion == 3 || format == 2 && turn.Fragment != nil); accepted {
				if strings.HasPrefix(r.URL.Path, "/api/v1/automation/") {
					safe = automationArtifactEvent(safe)
				}
				if detail {
					safe = limitHistoryToolOutput(safe)
				}
				filtered = append(filtered, safe)
			}
		}
		turn.Events = filtered
		safeTurns = append(safeTurns, turn)
	}
	status := http.StatusOK
	if page.State == "indexing" {
		status = http.StatusAccepted
		w.Header().Set("Retry-After", "2")
	}
	response := map[string]any{"turns": safeTurns, "nextCursor": page.NextCursor, "hasMore": page.HasMore}
	if !detail && before == "" && !automation && page.ContextUsage != nil {
		if safeUsage, ok := sanitizeContextUsage(page.ContextUsage); ok {
			response["contextUsage"] = safeUsage
		}
	}
	if format >= 2 {
		response["formatVersion"], response["state"], response["snapshot"] = page.FormatVersion, page.State, page.Snapshot
		encoded, encodeErr := json.Marshal(response)
		if encodeErr == nil && len(encoded)+1 > 100_000 && response["contextUsage"] != nil {
			delete(response, "contextUsage")
			encoded, encodeErr = json.Marshal(response)
		}
		if encodeErr != nil || len(encoded)+1 > 100_000 {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "history_incomplete"})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(append(encoded, '\n'))
		return
	}
	writeJSON(w, status, response)
}

var attachmentIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

func (s *Server) createLegacyTaskAttachment(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	access, store, ref, ok := s.taskAttachmentAccess(w, r, p)
	if !ok {
		return
	}
	// Reserve multipart framing space beyond the single-file limit; the file
	// itself is bounded separately before forwarding it to the employee Runtime.
	const maxRequestBytes = runtime.MaxTaskAttachmentBytes + 1024*1024
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	if err := r.ParseMultipartForm(maxRequestBytes); err != nil {
		var tooLarge *http.MaxBytesError
		if r.Header.Get("X-TuGantry-Attachment-Policy") == "2" && errors.As(err, &tooLarge) {
			attachmentError(w, 409, "attachment_policy_unconfirmed")
			return
		}
		writeJSON(w, 400, map[string]string{"error": "invalid_attachment"})
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_attachment"})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, runtime.MaxTaskAttachmentBytes+1))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_attachment"})
		return
	}
	if _, document := composerFileTypes[strings.ToLower(filepath.Ext(header.Filename))]; !document {
		select {
		case s.attachmentImageSlots <- struct{}{}:
			defer func() { <-s.attachmentImageSlots }()
		case <-r.Context().Done():
			return
		}
	}
	inputSize := int64(len(data))
	metadata, data, attachmentErr, imageDetails := sanitizeComposerAttachmentDetailed(header.Filename, data)
	if attachmentErr != "" {
		logRejectedImageAttachment(r.Context(), attachmentErr, inputSize, imageDetails)
		attachmentErrorWithDetails(w, 400, attachmentErr, imageDetails)
		return
	}
	attachment, err := store.CreateTaskAttachment(r.Context(), access.OwnerResource, ref, metadata, data)
	if err != nil {
		if errors.Is(err, runtime.ErrWorkspaceDiskFull) {
			writeJSON(w, http.StatusInsufficientStorage, map[string]string{"error": "workspace_disk_full", "reason": "workspace_disk_full"})
			return
		}
		writeJSON(w, 503, map[string]string{"error": "attachment_upload_failed"})
		return
	}
	attachment.URL = taskAttachmentURL(access.Task.ID, attachment.ID)
	if strings.HasPrefix(r.URL.Path, "/api/v1/automation/") {
		attachment.URL = automationTaskAttachmentURL(access.Task.ID, attachment.ID)
	}
	writeJSON(w, 201, attachment)
}

type imageValidationDetails struct {
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	Pixels       int64  `json:"pixels,omitempty"`
	MaxPixels    int64  `json:"maxPixels"`
	MaxDimension int    `json:"maxDimension"`
	SubReason    string `json:"subReason,omitempty"`
	DecodeStage  string `json:"-"`
	DecodeFailed bool   `json:"-"`
}

func sanitizeImageAttachment(name string, data []byte) (runtime.Attachment, []byte, string) {
	// Bot and generated-image callers retain their existing provider limits;
	// only composer uploads opt into the larger task attachment limit.
	return sanitizeImageAttachmentWithLimit(name, data, 7*1024*1024)
}

func sanitizeImageAttachmentWithLimit(name string, data []byte, maxBytes int) (runtime.Attachment, []byte, string) {
	metadata, sanitized, reason, _ := sanitizeImageAttachmentDetailed(name, data, maxBytes, attachmentpolicy.MaxImagePixels(), attachmentpolicy.MaxImageDimension())
	return metadata, sanitized, reason
}

func sanitizeImageAttachmentDetailed(name string, data []byte, maxBytes int, maxPixels int64, maxDimension int) (runtime.Attachment, []byte, string, *imageValidationDetails) {
	if maxPixels <= 0 {
		maxPixels = attachmentpolicy.MaxImagePixels()
	}
	if maxDimension <= 0 {
		maxDimension = attachmentpolicy.MaxImageDimension()
	}
	if len(data) == 0 || len(data) > maxBytes {
		return runtime.Attachment{}, nil, "attachment_too_large", nil
	}
	mimeType := http.DetectContentType(data)
	if mimeType != "image/png" && mimeType != "image/jpeg" {
		return runtime.Attachment{}, nil, "unsupported_attachment_type", nil
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return runtime.Attachment{}, nil, "invalid_attachment", &imageValidationDetails{
			MaxPixels:    maxPixels,
			MaxDimension: maxDimension,
			DecodeStage:  "config",
			DecodeFailed: true,
		}
	}
	if config.Width < 1 || config.Height < 1 {
		return runtime.Attachment{}, nil, "invalid_attachment_dimensions", &imageValidationDetails{
			Width:        config.Width,
			Height:       config.Height,
			MaxPixels:    maxPixels,
			MaxDimension: maxDimension,
			SubReason:    "zero_dimensions",
		}
	}
	pixels := int64(config.Width) * int64(config.Height)
	if config.Width > maxDimension || config.Height > maxDimension {
		return runtime.Attachment{}, nil, "invalid_attachment_dimensions", &imageValidationDetails{
			Width:        config.Width,
			Height:       config.Height,
			Pixels:       pixels,
			MaxPixels:    maxPixels,
			MaxDimension: maxDimension,
			SubReason:    "dimension_exceeded",
		}
	}
	if pixels > maxPixels {
		return runtime.Attachment{}, nil, "invalid_attachment_dimensions", &imageValidationDetails{
			Width:        config.Width,
			Height:       config.Height,
			Pixels:       pixels,
			MaxPixels:    maxPixels,
			MaxDimension: maxDimension,
			SubReason:    "pixels_exceeded",
		}
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return runtime.Attachment{}, nil, "invalid_attachment", &imageValidationDetails{
			Width:        config.Width,
			Height:       config.Height,
			Pixels:       pixels,
			MaxPixels:    maxPixels,
			MaxDimension: maxDimension,
			DecodeStage:  "decode",
			DecodeFailed: true,
		}
	}
	var sanitized bytes.Buffer
	if mimeType == "image/png" {
		err = png.Encode(&sanitized, decoded)
	} else {
		err = jpeg.Encode(&sanitized, decoded, &jpeg.Options{Quality: 92})
	}
	if err != nil || sanitized.Len() == 0 || sanitized.Len() > maxBytes {
		return runtime.Attachment{}, nil, "invalid_attachment", &imageValidationDetails{
			Width:        config.Width,
			Height:       config.Height,
			Pixels:       pixels,
			MaxPixels:    maxPixels,
			MaxDimension: maxDimension,
			DecodeStage:  "encode",
			DecodeFailed: err != nil,
		}
	}
	name = strings.TrimSpace(name)
	if len(name) > 120 {
		name = name[:120]
	}
	metadata := runtime.Attachment{
		Name: name, MIMEType: mimeType, Width: config.Width, Height: config.Height, Size: int64(sanitized.Len()),
	}
	return metadata, sanitized.Bytes(), "", nil
}

func dingTalkAttachmentErrorMessage(code string) string {
	switch code {
	case "attachment_too_large":
		return "图片为空或超过 7 MiB，请压缩后重试。"
	case "unsupported_attachment_type":
		return "目前只支持 PNG 和 JPEG 图片。"
	case "invalid_attachment_dimensions":
		return "图片尺寸无效或像素过大。"
	default:
		return "图片内容无效，请重新发送。"
	}
}

func (s *Server) getTaskAttachment(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	access, store, ref, ok := s.taskAttachmentAccess(w, r, p)
	if !ok {
		return
	}
	attachmentID := r.PathValue("attachmentID")
	if !attachmentIDPattern.MatchString(attachmentID) {
		writeJSON(w, 404, map[string]string{"error": "attachment_not_found"})
		return
	}
	if r.URL.Query().Get("metadata") == "1" {
		content, err := store.TaskAttachment(r.Context(), access.OwnerResource, ref, attachmentID, false)
		if err != nil {
			attachmentError(w, 404, "attachment_not_found")
			return
		}
		content.URL = taskAttachmentURL(access.Task.ID, attachmentID)
		if strings.HasPrefix(r.URL.Path, "/api/v1/automation/") {
			content.URL = automationTaskAttachmentURL(access.Task.ID, attachmentID)
		}
		writeJSON(w, 200, content.Attachment)
		return
	}
	if stream, ok := s.agent.(runtime.AttachmentStreamStore); ok {
		s.streamTaskAttachment(w, r, stream, access.OwnerResource, ref, attachmentID)
		return
	}
	content, err := store.TaskAttachment(r.Context(), access.OwnerResource, ref, attachmentID, true)
	if err != nil || (content.MIMEType != "image/png" && content.MIMEType != "image/jpeg" && !composerFileMIME(content.MIMEType)) || len(content.Data) == 0 || int64(len(content.Data)) > attachmentpolicy.MaxDocumentBytes() {
		writeJSON(w, 404, map[string]string{"error": "attachment_not_found"})
		return
	}
	w.Header().Set("Content-Type", content.MIMEType)
	w.Header().Set("Content-Length", strconv.Itoa(len(content.Data)))
	w.Header().Set("Content-Disposition", `inline; filename="`+attachmentID+`"`)
	if composerFileMIME(content.MIMEType) {
		w.Header().Set("Content-Disposition", composerDisposition(content.Name))
		w.Header().Set("Content-Security-Policy", "sandbox")
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content.Data)
}

func (s *Server) deleteTaskAttachment(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	access, store, ref, ok := s.taskAttachmentAccess(w, r, p)
	if !ok {
		return
	}
	attachmentID := r.PathValue("attachmentID")
	if !attachmentIDPattern.MatchString(attachmentID) {
		attachmentError(w, 404, "attachment_not_found")
		return
	}
	err := s.workspace.WithAttachmentGuard(r.Context(), access.Task.ID, func() error {
		referenced, err := s.workspace.AttachmentReferenced(r.Context(), access.Task.ID, attachmentID)
		if err != nil {
			return err
		}
		if referenced {
			return workspace.ErrAttachmentInUse
		}
		return store.DeleteTaskAttachment(r.Context(), access.OwnerResource, ref, attachmentID)
	})
	if err != nil {
		if errors.Is(err, workspace.ErrAttachmentInUse) {
			attachmentError(w, 409, "attachment_in_use")
		} else {
			attachmentError(w, 404, "attachment_not_found")
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) taskAttachmentAccess(w http.ResponseWriter, r *http.Request, p auth.Principal) (taskAccess, runtime.TaskAttachmentStore, runtime.TaskRef, bool) {
	access, err := s.accessibleTask(r.Context(), p, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return taskAccess{}, nil, runtime.TaskRef{}, false
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return taskAccess{}, nil, runtime.TaskRef{}, false
	}
	store, ok := s.agent.(runtime.TaskAttachmentStore)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "attachments_unavailable"})
		return taskAccess{}, nil, runtime.TaskRef{}, false
	}
	task := access.Task
	return access, store, runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, OwnerUsername: access.OwnerUsername}, true
}

func taskAttachmentURL(taskID, attachmentID string) string {
	return "/api/v1/tasks/" + taskID + "/attachments/" + attachmentID
}

func automationTaskAttachmentURL(taskID, attachmentID string) string {
	return "/api/v1/automation/tasks/" + taskID + "/attachments/" + attachmentID
}

func taskChartURL(taskID, chartID string) string {
	return "/api/v1/tasks/" + taskID + "/charts/" + chartID
}

func (s *Server) sharedTasks(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	tasks, err := s.workspace.ListSharedTasks(r.Context(), p.Subject)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "shared_tasks_unavailable"})
		return
	}
	bindings, err := s.workspace.ListDingTalkBoundTaskIDs(r.Context(), p.Subject, p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "shared_tasks_unavailable"})
		return
	}
	weComBindings, err := s.workspace.ListWeComBoundTaskIDs(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "shared_tasks_unavailable"})
		return
	}
	for i := range tasks {
		tasks[i].DingTalkBound = bindings[tasks[i].ID]
		tasks[i].WeComBound = weComBindings[tasks[i].ID]
	}
	writeJSON(w, 200, map[string]any{"tasks": tasks})
}

func (s *Server) sharedTaskUpdates(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	updates, err := s.workspace.ListSharedTaskUpdates(r.Context(), p.Subject)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "shared_task_updates_unavailable"})
		return
	}
	bindings, err := s.workspace.ListDingTalkBoundTaskIDs(r.Context(), p.Subject, p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "shared_task_updates_unavailable"})
		return
	}
	weComBindings, err := s.workspace.ListWeComBoundTaskIDs(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "shared_task_updates_unavailable"})
		return
	}
	writeJSON(w, 200, map[string]any{"updates": updates, "dingTalkBindings": bindings, "weComBindings": weComBindings})
}

func directoryUser(p auth.Principal) workspace.DirectoryUser {
	username := strings.ToLower(strings.TrimSpace(p.Username))
	if username == "" {
		username = strings.ToLower(strings.TrimSpace(strings.SplitN(p.Email, "@", 2)[0]))
	}
	return workspace.DirectoryUser{Subject: p.Subject, ResourceKey: p.ResourceKey, Username: username, DisplayName: p.DisplayName, Email: p.Email}
}

func (s *Server) taskMembers(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	task, err := s.resolveTask(r.Context(), p.ResourceKey, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	members, err := s.workspace.TaskMembers(r.Context(), p.Subject, task.ID)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "members_unavailable"})
		return
	}
	writeJSON(w, 200, map[string]any{"owner": directoryUser(p), "members": members})
}

func (s *Server) taskParticipants(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	access, err := s.accessibleTask(r.Context(), p, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	members, err := s.workspace.TaskMembers(r.Context(), access.OwnerSubject, access.Task.ID)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "members_unavailable"})
		return
	}
	if len(members) == 0 {
		writeJSON(w, 409, map[string]string{"error": "task_not_shared"})
		return
	}
	participants := make([]map[string]string, 0, len(members)+1)
	participants = append(participants, map[string]string{"username": access.OwnerUsername, "displayName": access.OwnerName, "role": "owner"})
	for _, member := range members {
		participants = append(participants, map[string]string{"username": member.Username, "displayName": member.DisplayName, "role": "member"})
	}
	writeJSON(w, 200, map[string]any{"participants": participants})
}

func (s *Server) addTaskMemberMessage(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Message string `json:"message"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	if json.NewDecoder(r.Body).Decode(&input) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_member_message"})
		return
	}
	input.Message = strings.TrimSpace(input.Message)
	target, ok := memberMessageTarget(input.Message)
	if !ok || len(input.Message) > 32000 {
		writeJSON(w, 400, map[string]string{"error": "invalid_member_message"})
		return
	}
	unlock, coordinationErr := s.acquireBackendLease(r.Context(), &s.shareMu, "workspace-mutations")
	if coordinationErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "shared_task_coordination_unavailable"})
		return
	}
	defer unlock()
	p := r.Context().Value(principalKey).(auth.Principal)
	access, err := s.accessibleTask(r.Context(), p, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	members, err := s.workspace.TaskMembers(r.Context(), access.OwnerSubject, access.Task.ID)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "members_unavailable"})
		return
	}
	if len(members) == 0 {
		writeJSON(w, 409, map[string]string{"error": "task_not_shared"})
		return
	}
	targetAllowed := target == "所有人" || strings.EqualFold(target, access.OwnerUsername)
	for _, member := range members {
		targetAllowed = targetAllowed || strings.EqualFold(target, member.Username)
	}
	if !targetAllowed {
		writeJSON(w, 400, map[string]string{"error": "member_message_target_not_found"})
		return
	}
	messenger, ok := s.agent.(runtime.TaskMemberMessenger)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "member_messages_unavailable"})
		return
	}
	task := access.Task
	saved, err := messenger.AppendTaskMemberMessage(r.Context(), access.OwnerResource, runtime.TaskRef{
		ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, OwnerUsername: access.OwnerUsername,
	}, directoryUser(p).Username, input.Message)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "member_message_failed"})
		return
	}
	saved.Kind = "chat"
	saved.Message = input.Message
	saved.ActorUsername = directoryUser(p).Username
	saved.Events = nil
	if err = s.workspace.TouchSharedTask(context.WithoutCancel(r.Context()), task.ID); err != nil {
		slog.WarnContext(r.Context(), "update shared task activity after member message failed", "error", err, "task_id", task.ID)
	}
	writeJSON(w, http.StatusCreated, saved)
}

func memberMessageTarget(message string) (string, bool) {
	if !strings.HasPrefix(message, "@") {
		return "", false
	}
	fields := strings.Fields(strings.TrimPrefix(message, "@"))
	if len(fields) < 2 || fields[0] == "" {
		return "", false
	}
	target := fields[0]
	return target, target == "所有人" || domainUsernamePattern.MatchString(target)
}

func (s *Server) addTaskMember(w http.ResponseWriter, r *http.Request) {
	var input struct {
		DomainUsername string `json:"domainUsername"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if json.NewDecoder(r.Body).Decode(&input) != nil || !domainUsernamePattern.MatchString(input.DomainUsername) {
		writeJSON(w, 400, map[string]string{"error": "invalid_domain_username"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	task, err := s.resolveTask(r.Context(), p.ResourceKey, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	project, err := s.resolveProject(r.Context(), p.ResourceKey, task.ProjectID)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	member, err := s.workspace.DirectoryUserByUsername(r.Context(), input.DomainUsername)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "domain_user_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "directory_unavailable"})
		return
	}
	if member.Subject == p.Subject {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot_share_with_self"})
		return
	}
	if err = s.requireSCMRepositoryRead(r.Context(), p.ResourceKey, project, member); err != nil {
		switch {
		case errors.Is(err, errGiteaMemberAuthorizationRequired):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "gitea_member_authorization_required"})
		case errors.Is(err, errGiteaRepositoryReadRequired):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "gitea_repository_read_required"})
		case errors.Is(err, errGiteaPermissionCheckUnavailable):
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "gitea_permission_check_unavailable"})
		default:
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "gitea_permission_check_unavailable"})
		}
		return
	}
	unlock, coordinationErr := s.acquireBackendLease(r.Context(), &s.shareMu, "workspace-mutations")
	if coordinationErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "shared_task_coordination_unavailable"})
		return
	}
	defer unlock()
	result, err := s.workspace.ShareTask(r.Context(), directoryUser(p), project, task, member)
	if err != nil {
		if strings.Contains(err.Error(), "invalid task member") {
			writeJSON(w, 400, map[string]string{"error": "cannot_share_with_self"})
			return
		}
		writeJSON(w, 503, map[string]string{"error": "share_failed"})
		return
	}
	writeJSON(w, 201, result)
}

func (s *Server) removeTaskMember(w http.ResponseWriter, r *http.Request) {
	unlock, coordinationErr := s.acquireBackendLease(r.Context(), &s.shareMu, "workspace-mutations")
	if coordinationErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "shared_task_coordination_unavailable"})
		return
	}
	defer unlock()
	p := r.Context().Value(principalKey).(auth.Principal)
	memberSubject, err := s.workspace.RemoveTaskMember(r.Context(), p.Subject, r.PathValue("taskID"), r.PathValue("membershipID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "membership_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "remove_member_failed"})
		return
	}
	runKey := r.PathValue("taskID") + "\x00" + memberSubject
	s.cancelSharedRun(r.Context(), runKey)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getDingTalkTaskBinding(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	binding, err := s.workspace.DingTalkTaskBinding(r.Context(), p.Subject, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"binding": nil})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dingtalk_binding_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"binding": binding})
}

func (s *Server) putDingTalkTaskBinding(w http.ResponseWriter, r *http.Request) {
	var input struct {
		OpenConversationID string `json:"openConversationId"`
		ConversationTitle  string `json:"conversationTitle"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if json.NewDecoder(r.Body).Decode(&input) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_dingtalk_binding"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	task, err := s.resolveTask(r.Context(), p.ResourceKey, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
		return
	}
	project, err := s.resolveProject(r.Context(), p.ResourceKey, task.ProjectID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
		return
	}
	if err = s.workspace.RegisterSharedTask(r.Context(), directoryUser(p), project, task); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dingtalk_binding_failed"})
		return
	}
	binding, err := s.workspace.BindDingTalkTask(r.Context(), p.Subject, r.PathValue("taskID"), input.OpenConversationID, input.ConversationTitle)
	if err != nil {
		switch {
		case strings.Contains(err.Error(), "task not shared"):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "task_not_shared"})
		case strings.Contains(err.Error(), "invalid dingtalk"):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_dingtalk_binding"})
		case strings.Contains(strings.ToLower(err.Error()), "unique"):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "dingtalk_group_already_bound"})
		default:
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dingtalk_binding_failed"})
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"binding": binding})
}

func (s *Server) deleteDingTalkTaskBinding(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	taskID := r.PathValue("taskID")
	_, revokedSubjects, err := s.workspace.UnbindDingTalkTaskAndMembers(r.Context(), p.Subject, taskID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "dingtalk_binding_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dingtalk_unbind_failed"})
		return
	}
	for _, subject := range revokedSubjects {
		runKey := taskID + "\x00" + subject
		s.cancelSharedRun(r.Context(), runKey)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getWorkspace(w http.ResponseWriter, r *http.Request) {
	ctx, span := observability.StartSpan(r.Context(), "workspace.restore_navigation")
	var spanErr error
	defer func() { observability.EndSpan(span, spanErr) }()
	r = r.WithContext(ctx)
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		spanErr = err
		if errors.Is(err, runtime.ErrPersonalModelUnsupported) {
			writeJSON(w, 409, map[string]string{"error": "runtime_personal_model_unsupported"})
			return
		}
		if errors.Is(err, runtime.ErrRuntimeUnavailable) {
			s.startRuntimeWarmup(r.Context(), p.ResourceKey)
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Retry-After", "1")
			writeJSON(w, http.StatusTooEarly, map[string]any{
				"error":    "runtime_initializing",
				"state":    "connecting",
				"progress": 92,
			})
			return
		}
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	projects, err := navigator.List(r.Context(), p.ResourceKey)
	if err != nil {
		spanErr = err
		if errors.Is(err, runtime.ErrPersonalModelUnsupported) {
			writeJSON(w, 409, map[string]string{"error": "runtime_personal_model_unsupported"})
			return
		}
		slog.ErrorContext(r.Context(), "list workspace failed", "error", err)
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	sharedUpdates, err := s.workspace.ListSharedTaskUpdates(r.Context(), p.Subject)
	if err != nil {
		spanErr = err
		writeJSON(w, 503, map[string]string{"error": "shared_tasks_unavailable"})
		return
	}
	dingTalkBound, err := s.workspace.ListDingTalkBoundTaskIDs(r.Context(), p.Subject, p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	weComBindings, err := s.workspace.ListWeComBoundTaskIDs(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	sharedTaskIDs := make(map[string]bool, len(sharedUpdates))
	for _, update := range sharedUpdates {
		sharedTaskIDs[update.TaskID] = true
	}
	for projectIndex := range projects {
		for taskIndex := range projects[projectIndex].Tasks {
			task := &projects[projectIndex].Tasks[taskIndex]
			task.Shared = sharedTaskIDs[task.ID]
			task.DingTalkBound = dingTalkBound[task.ID]
			task.WeComBound = weComBindings[task.ID]
		}
	}
	writeJSON(w, 200, map[string]any{"projects": projects})
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name       string `json:"name"`
		ObjectType string `json:"objectType"`
		ObjectID   string `json:"objectId"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_task"})
		return
	}
	object, objectErr := workspace.ValidateTaskObject(in.ObjectType, in.ObjectID)
	if objectErr != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_task_object"})
		return
	}
	if object.Type != "" {
		in.Name = object.Name()
	}
	r = r.WithContext(workspace.WithTaskObject(r.Context(), object))
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	engine, modelID, err := s.workspace.AgentSettings(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "agent_settings_unavailable"})
		return
	}
	effort, err := s.workspace.AgentReasoning(r.Context(), p.ResourceKey, modelID)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "agent_settings_unavailable"})
		return
	}
	r = r.WithContext(workspace.WithCreationReasoning(r.Context(), effort))
	var task workspace.Task
	if creator, ok := navigator.(workspace.RuntimeTaskCreator); ok {
		task, err = creator.CreateTaskWithRuntime(r.Context(), p.ResourceKey, r.PathValue("projectID"), in.Name, engine, modelID)
	} else if creator, ok := navigator.(workspace.EngineTaskCreator); ok && modelID == workspace.DefaultModelID {
		task, err = creator.CreateTaskWithEngine(r.Context(), p.ResourceKey, r.PathValue("projectID"), in.Name, engine)
	} else if engine == "pi" {
		task, err = navigator.CreateTask(r.Context(), p.ResourceKey, r.PathValue("projectID"), in.Name)
	} else {
		writeJSON(w, 503, map[string]string{"error": "codex_runtime_unavailable"})
		return
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "project_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_task"})
		return
	}
	writeJSON(w, 201, task)
}

func (s *Server) getAgentSettings(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	engine, modelID, err := s.workspace.AgentSettings(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "agent_settings_unavailable"})
		return
	}
	runtimeEngine := engine
	if controller, ok := s.agent.(runtime.RuntimeEngineController); ok {
		current, currentErr := controller.RuntimeEngine(r.Context(), p.ResourceKey)
		if currentErr != nil {
			writeJSON(w, 503, map[string]string{"error": "runtime_engine_unavailable"})
			return
		}
		if workspace.ValidEngine(current) {
			runtimeEngine = current
		}
	}
	effort, err := s.workspace.AgentReasoning(r.Context(), p.ResourceKey, modelID)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "agent_settings_unavailable"})
		return
	}
	writeJSON(w, 200, map[string]any{"engine": engine, "modelId": modelID, "runtimeEngine": runtimeEngine, "reasoningEffort": effort, "openAIModels": workspace.SelectableOpenAIModels()})
}

func (s *Server) putAgentSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Engine          string `json:"engine"`
		ModelID         string `json:"modelId"`
		ReasoningEffort string `json:"reasoningEffort"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if json.NewDecoder(r.Body).Decode(&in) != nil || !workspace.ValidEngine(in.Engine) {
		writeJSON(w, 400, map[string]string{"error": "invalid_agent_settings"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	if in.ModelID == "" {
		in.ModelID = s.workspace.CompanyDefaultModel()
	}
	if in.ReasoningEffort == "" {
		in.ReasoningEffort = workspace.CreationReasoning(r.Context(), in.ModelID)
	}
	if (workspace.IsOpenAIModel(in.ModelID) && workspace.SelectableOpenAIModels()[in.ModelID] == nil) || !s.workspace.ValidAgentModel(in.Engine, in.ModelID) || !s.workspace.ValidModelReasoning(in.ModelID, in.ReasoningEffort) {
		writeJSON(w, 400, map[string]string{"error": "invalid_agent_settings"})
		return
	}
	if controller, ok := s.agent.(runtime.RuntimeEngineController); ok {
		if err := controller.SwitchRuntimeEngine(r.Context(), p.ResourceKey, in.Engine); err != nil {
			switch {
			case errors.Is(err, runtime.ErrRuntimeBusy):
				writeJSON(w, http.StatusConflict, map[string]string{"error": "runtime_busy"})
			default:
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "runtime_switch_failed"})
			}
			return
		}
	}
	if err := s.workspace.SetAgentSettings(r.Context(), p.ResourceKey, in.Engine, in.ModelID, in.ReasoningEffort); err != nil {
		writeJSON(w, 503, map[string]string{"error": "agent_settings_update_failed"})
		return
	}
	writeJSON(w, 200, map[string]string{"engine": in.Engine, "modelId": in.ModelID, "runtimeEngine": in.Engine, "reasoningEffort": in.ReasoningEffort})
}

func (s *Server) validTaskModel(modelID string) bool {
	if !s.workspace.IsValidModelID(modelID) {
		return false
	}
	if workspace.IsOpenAIModel(modelID) {
		return true
	}
	for _, allowed := range s.activeModels() {
		if allowed == modelID {
			return true
		}
	}
	return false
}

func (s *Server) putTaskModel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ModelID string `json:"modelId"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if json.NewDecoder(r.Body).Decode(&in) != nil || !s.validTaskModel(in.ModelID) {
		writeJSON(w, 400, map[string]string{"error": "invalid_model_id"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	currentTask, err := navigator.ResolveTask(r.Context(), p.ResourceKey, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	} else if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	if !workspace.ValidAgentModel(currentTask.Engine, in.ModelID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_model_id"})
		return
	}
	updater, ok := navigator.(workspace.TaskModelUpdater)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "task_model_update_unavailable"})
		return
	}
	task, err := updater.SetTaskModel(r.Context(), p.ResourceKey, r.PathValue("taskID"), in.ModelID)
	if err != nil {
		if errors.Is(err, runtime.ErrRuntimeBusy) {
			writeJSON(w, 409, map[string]string{"error": "task_busy"})
			return
		}
		writeJSON(w, 503, map[string]string{"error": "task_model_update_failed"})
		return
	}
	_ = s.workspace.UpdateSharedTask(r.Context(), p.Subject, task)
	writeJSON(w, 200, task)
}

func (s *Server) putTaskReasoning(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ReasoningEffort string `json:"reasoningEffort"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if json.NewDecoder(r.Body).Decode(&in) != nil || !workspace.ValidReasoningEffort(in.ReasoningEffort) {
		writeJSON(w, 400, map[string]string{"error": "invalid_reasoning_effort"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	task, err := navigator.ResolveTask(r.Context(), p.ResourceKey, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	if !s.workspace.IsValidModelID(task.ModelID) || workspace.IsOpenAIModel(task.ModelID) {
		writeJSON(w, 400, map[string]string{"error": "reasoning_not_supported"})
		return
	}
	updater, ok := navigator.(workspace.TaskReasoningUpdater)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "task_reasoning_update_unavailable"})
		return
	}
	// ADR-0187 removed the selector. Keep this endpoint during rolling upgrades
	// so an older browser tab converges to the fixed high setting.
	task, err = updater.SetTaskReasoning(r.Context(), p.ResourceKey, r.PathValue("taskID"), workspace.DefaultReasoningEffort)
	if err != nil {
		if errors.Is(err, runtime.ErrRuntimeBusy) {
			writeJSON(w, 409, map[string]string{"error": "task_busy"})
			return
		}
		writeJSON(w, 503, map[string]string{"error": "task_reasoning_update_failed"})
		return
	}
	_ = s.workspace.UpdateSharedTask(r.Context(), p.Subject, task)
	writeJSON(w, 200, task)
}

func (s *Server) renameProject(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_project"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	project, err := navigator.RenameProject(r.Context(), p.ResourceKey, r.PathValue("projectID"), in.Name)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "project_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_project"})
		return
	}
	_ = s.workspace.UpdateSharedProject(r.Context(), p.Subject, project)
	writeJSON(w, 200, project)
}

func (s *Server) renameTask(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_task"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	task, err := navigator.RenameTask(r.Context(), p.ResourceKey, r.PathValue("taskID"), in.Name)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_task"})
		return
	}
	_ = s.workspace.UpdateSharedTask(r.Context(), p.Subject, task)
	writeJSON(w, 200, task)
}

func (s *Server) archivedTasks(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "archive_unavailable"})
		return
	}
	tasks, err := navigator.ListArchived(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "archive_unavailable"})
		return
	}
	projects, err := navigator.ListArchivedProjects(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "archive_unavailable"})
		return
	}
	writeJSON(w, 200, map[string]any{"tasks": tasks, "projects": projects})
}

func confirmedArchiveDeletion(r *http.Request) bool {
	var input struct {
		Confirmed bool `json:"confirmed"`
	}
	return json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&input) == nil && input.Confirmed
}

func (s *Server) deleteArchivedTask(w http.ResponseWriter, r *http.Request) {
	if !confirmedArchiveDeletion(r) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "confirmation_required"})
		return
	}
	unlock, err := s.acquireBackendLease(r.Context(), &s.shareMu, "workspace-mutations")
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_coordination_unavailable"})
		return
	}
	defer unlock()
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err == nil {
		err = navigator.DeleteArchivedTask(r.Context(), p.ResourceKey, r.PathValue("taskID"))
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "archived_task_not_found"})
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "delete archived task failed", "error", err, "resource_key", p.ResourceKey, "task_id", r.PathValue("taskID"))
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "archive_delete_failed"})
		return
	}
	slog.InfoContext(r.Context(), "archived task permanently deleted", "resource_key", p.ResourceKey, "task_id", r.PathValue("taskID"))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteArchivedProject(w http.ResponseWriter, r *http.Request) {
	if !confirmedArchiveDeletion(r) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "confirmation_required"})
		return
	}
	unlock, err := s.acquireBackendLease(r.Context(), &s.shareMu, "workspace-mutations")
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_coordination_unavailable"})
		return
	}
	defer unlock()
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err == nil {
		err = navigator.DeleteArchivedProject(r.Context(), p.ResourceKey, r.PathValue("projectID"))
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "archived_project_not_found"})
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "delete archived project failed", "error", err, "resource_key", p.ResourceKey, "project_id", r.PathValue("projectID"))
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "archive_delete_failed"})
		return
	}
	slog.InfoContext(r.Context(), "archived project permanently deleted", "resource_key", p.ResourceKey, "project_id", r.PathValue("projectID"))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) archiveProject(w http.ResponseWriter, r *http.Request) {
	unlock, coordinationErr := s.acquireBackendLease(r.Context(), &s.shareMu, "workspace-mutations")
	if coordinationErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_coordination_unavailable"})
		return
	}
	defer unlock()
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	project, err := navigator.ResolveProject(r.Context(), p.ResourceKey, r.PathValue("projectID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "project_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	for _, task := range project.Tasks {
		shared, sharedErr := s.workspace.TaskShared(r.Context(), p.Subject, task.ID)
		if sharedErr != nil {
			writeJSON(w, 503, map[string]string{"error": "shared_status_unavailable"})
			return
		}
		if shared {
			writeJSON(w, 409, map[string]string{"error": "project_contains_shared_tasks"})
			return
		}
	}
	archiver, ok := s.agent.(runtime.TaskArchiver)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "archive_unavailable"})
		return
	}
	archivedRefs := make([]runtime.TaskRef, 0, len(project.Tasks))
	rollback := func() {
		for index := len(archivedRefs) - 1; index >= 0; index-- {
			_ = archiver.RestoreTask(context.WithoutCancel(r.Context()), p.ResourceKey, archivedRefs[index])
		}
	}
	for _, task := range project.Tasks {
		ref := runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, OwnerUsername: p.Username}
		if err = archiver.ArchiveTask(r.Context(), p.ResourceKey, ref); err != nil {
			rollback()
			if errors.Is(err, runtime.ErrRuntimeBusy) {
				writeJSON(w, 409, map[string]string{"error": "project_busy"})
				return
			}
			writeJSON(w, 503, map[string]string{"error": "archive_failed"})
			return
		}
		archivedRefs = append(archivedRefs, ref)
	}
	archived, err := navigator.ArchiveNavigationProject(r.Context(), p.ResourceKey, project.ID)
	if err != nil {
		rollback()
		writeJSON(w, 503, map[string]string{"error": "archive_failed"})
		return
	}
	taskIDs := make([]string, 0, len(project.Tasks))
	for _, task := range project.Tasks {
		taskIDs = append(taskIDs, task.ID)
	}
	if err = s.workspace.DeleteScheduledTasksForTasks(r.Context(), p.ResourceKey, taskIDs); err != nil {
		_, _ = navigator.RestoreNavigationProject(context.WithoutCancel(r.Context()), p.ResourceKey, project.ID)
		rollback()
		writeJSON(w, 503, map[string]string{"error": "archive_failed"})
		return
	}
	writeJSON(w, 200, archived)
}

func (s *Server) archiveTask(w http.ResponseWriter, r *http.Request) {
	unlock, coordinationErr := s.acquireBackendLease(r.Context(), &s.shareMu, "workspace-mutations")
	if coordinationErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_coordination_unavailable"})
		return
	}
	defer unlock()
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	task, err := navigator.ResolveTask(r.Context(), p.ResourceKey, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
		return
	}
	shared, err := s.workspace.TaskShared(r.Context(), p.Subject, task.ID)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "shared_status_unavailable"})
		return
	}
	if shared {
		writeJSON(w, 409, map[string]string{"error": "task_still_shared"})
		return
	}
	var input struct {
		ConfirmWeComUnbind bool `json:"confirmWeComUnbind"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1024))
	decoder.DisallowUnknownFields()
	if decodeErr := decoder.Decode(&input); decodeErr != nil && !errors.Is(decodeErr, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	weComBound := false
	if binding, bindingErr := s.workspace.WeComTaskBinding(r.Context(), p.ResourceKey); bindingErr == nil {
		weComBound = binding.TaskID == task.ID
	} else if !errors.Is(bindingErr, sql.ErrNoRows) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wecom_binding_unavailable"})
		return
	}
	if weComBound && !input.ConfirmWeComUnbind {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "task_bound_to_wecom"})
		return
	}
	archiver, ok := s.agent.(runtime.TaskArchiver)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "archive_unavailable"})
		return
	}
	ref := runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, OwnerUsername: p.Username}
	weComBindingRemoved := false
	if weComBound {
		weComBindingRemoved, err = s.workspace.UnbindWeComTaskForTask(r.Context(), p.ResourceKey, task.ID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wecom_unbind_failed"})
			return
		}
	}
	restoreWeComBinding := func() {
		if weComBindingRemoved {
			_, _ = s.workspace.BindWeComTask(context.WithoutCancel(r.Context()), p.ResourceKey, task.ID)
		}
	}
	if err = archiver.ArchiveTask(r.Context(), p.ResourceKey, ref); err != nil {
		restoreWeComBinding()
		if errors.Is(err, runtime.ErrRuntimeBusy) {
			writeJSON(w, 409, map[string]string{"error": "task_busy"})
			return
		}
		writeJSON(w, 503, map[string]string{"error": "archive_failed"})
		return
	}
	archived, err := navigator.ArchiveNavigationTask(r.Context(), p.ResourceKey, task.ID)
	if err != nil {
		_ = archiver.RestoreTask(context.WithoutCancel(r.Context()), p.ResourceKey, ref)
		restoreWeComBinding()
		writeJSON(w, 503, map[string]string{"error": "archive_failed"})
		return
	}
	if err = s.workspace.DeleteScheduledTasksForTasks(r.Context(), p.ResourceKey, []string{task.ID}); err != nil {
		_, _ = navigator.RestoreNavigationTask(context.WithoutCancel(r.Context()), p.ResourceKey, task.ID)
		_ = archiver.RestoreTask(context.WithoutCancel(r.Context()), p.ResourceKey, ref)
		restoreWeComBinding()
		writeJSON(w, 503, map[string]string{"error": "archive_failed"})
		return
	}
	writeJSON(w, 200, archived)
}

func (s *Server) restoreTask(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "archive_unavailable"})
		return
	}
	archived, err := navigator.ResolveArchivedTask(r.Context(), p.ResourceKey, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "archived_task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "archive_unavailable"})
		return
	}
	if archived.ProjectArchived {
		writeJSON(w, 409, map[string]string{"error": "project_archived"})
		return
	}
	archiver, ok := s.agent.(runtime.TaskArchiver)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "archive_unavailable"})
		return
	}
	ref := runtime.TaskRef{ProjectKey: archived.ProjectKey, Key: archived.Key, LegacyID: archived.ID, Engine: archived.Engine, OwnerUsername: p.Username}
	if err = archiver.RestoreTask(r.Context(), p.ResourceKey, ref); err != nil {
		writeJSON(w, 503, map[string]string{"error": "restore_failed"})
		return
	}
	task, err := navigator.RestoreNavigationTask(r.Context(), p.ResourceKey, archived.ID)
	if err != nil {
		_ = archiver.ArchiveTask(context.WithoutCancel(r.Context()), p.ResourceKey, ref)
		if errors.Is(err, workspace.ErrProjectArchived) {
			writeJSON(w, 409, map[string]string{"error": "project_archived"})
			return
		}
		writeJSON(w, 503, map[string]string{"error": "restore_failed"})
		return
	}
	writeJSON(w, 200, task)
}

func (s *Server) restoreProject(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	navigator, err := s.navigation(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "archive_unavailable"})
		return
	}
	archived, err := navigator.ResolveArchivedProject(r.Context(), p.ResourceKey, r.PathValue("projectID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "archived_project_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "archive_unavailable"})
		return
	}
	archiver, ok := s.agent.(runtime.TaskArchiver)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "archive_unavailable"})
		return
	}
	restoredRefs := make([]runtime.TaskRef, 0, len(archived.Tasks))
	rollback := func() {
		for index := len(restoredRefs) - 1; index >= 0; index-- {
			_ = archiver.ArchiveTask(context.WithoutCancel(r.Context()), p.ResourceKey, restoredRefs[index])
		}
	}
	for _, task := range archived.Tasks {
		ref := runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, OwnerUsername: p.Username}
		if err = archiver.RestoreTask(r.Context(), p.ResourceKey, ref); err != nil {
			rollback()
			writeJSON(w, 503, map[string]string{"error": "restore_failed"})
			return
		}
		restoredRefs = append(restoredRefs, ref)
	}
	project, err := navigator.RestoreNavigationProject(r.Context(), p.ResourceKey, archived.ID)
	if err != nil {
		rollback()
		writeJSON(w, 503, map[string]string{"error": "restore_failed"})
		return
	}
	writeJSON(w, 200, project)
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if e := s.workspace.DatabaseHealth(ctx); e != nil {
		writeJSON(w, 503, map[string]string{"error": "database_not_ready"})
		return
	}
	if health, ok := s.sessions.(interface{ Health(context.Context) error }); ok {
		if e := health.Health(ctx); e != nil {
			writeJSON(w, 503, map[string]string{"error": "session_database_not_ready"})
			return
		}
	}
	if e := s.agent.Health(ctx); e != nil {
		writeJSON(w, 503, map[string]string{"error": "runtime_not_ready"})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	trace := auth.InitializationTrace{
		TraceID:    observability.FromContext(r.Context()).TraceID,
		RootSpanID: observability.NewSpanID(),
		StartedAt:  time.Now().UTC(),
	}
	loginContext := observability.WithRemoteParent(r.Context(), trace.TraceID, trace.RootSpanID)
	ctx, loginSpan := observability.StartSpan(loginContext, "auth.login")
	if s.cfg.AuthMode == "dev" {
		username := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("as")))
		if username == "" {
			username = s.cfg.DevPrincipal
		}
		if username != "alice" && username != "bob" && username != s.cfg.DevPrincipal {
			observability.EndSpan(loginSpan, errors.New("invalid dev user"))
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_dev_user"})
			return
		}
		principal := localDevPrincipalForConfig(s.cfg, username)
		if err := s.prepareLogin(ctx, principal); err != nil {
			observability.EndSpan(loginSpan, err)
			slog.ErrorContext(ctx, "prepare employee login failed", "error", err, "resource_key", principal.ResourceKey)
			writeJSON(w, http.StatusServiceUnavailable, modelProvisioningFailure(ctx, "login_provisioning_unavailable", err))
			return
		}
		id := s.createInitializationSession(principal, nil, trace)
		if id == "" {
			observability.EndSpan(loginSpan, errors.New("session unavailable"))
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "session_unavailable"})
			return
		}
		observability.EndSpan(loginSpan, nil)
		s.cookie(w, id)
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	if s.cfg.AuthMode == "builtin" {
		observability.EndSpan(loginSpan, nil)
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	if s.cfg.AuthMode == "builtin" {
		observability.EndSpan(loginSpan, nil)
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	oidcClient, _, validEntry := s.oidcEntry(r)
	if !validEntry || oidcClient == nil {
		observability.EndSpan(loginSpan, errors.New("unrecognized login entry"))
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_login_entry"})
		return
	}
	loginURL, state, err := oidcClient.LoginURL(ctx, trace)
	if err != nil {
		observability.EndSpan(loginSpan, err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "login_state_unavailable"})
		return
	}
	stateCookie, validState := loginStateCookie(state, s.cfg.CookieSecure)
	if !validState {
		invalidStateErr := errors.New("OIDC generated an invalid login state")
		observability.EndSpan(loginSpan, invalidStateErr)
		slog.ErrorContext(ctx, "create OIDC login state cookie failed")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "login_state_unavailable"})
		return
	}
	observability.EndSpan(loginSpan, nil)
	http.SetCookie(w, stateCookie)
	http.Redirect(w, r, loginURL, http.StatusFound)
}

func (s *Server) reauthenticate(w http.ResponseWriter, r *http.Request) {
	if s.cfg.AuthMode != "oidc" {
		http.Redirect(w, r, "/api/v1/auth/login", http.StatusFound)
		return
	}
	oidcClient, _, validEntry := s.oidcEntry(r)
	if !validEntry || oidcClient == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_login_entry"})
		return
	}
	if current, err := r.Cookie("tugantry_session"); err == nil {
		s.deleteOIDCSession(r.Context(), current.Value, oidcClient)
		http.SetCookie(w, &http.Cookie{Name: "tugantry_session", MaxAge: -1, Path: "/", HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode})
	}
	trace := auth.InitializationTrace{TraceID: observability.FromContext(r.Context()).TraceID, RootSpanID: observability.NewSpanID(), StartedAt: time.Now().UTC()}
	loginURL, state, err := oidcClient.SilentLoginURL(r.Context(), trace)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "login_state_unavailable"})
		return
	}
	stateCookie, validState := loginStateCookie(state, s.cfg.CookieSecure)
	markerCookie, validMarker := silentReauthCookie(state, s.cfg.CookieSecure)
	if !validState || !validMarker {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "login_state_unavailable"})
		return
	}
	http.SetCookie(w, stateCookie)
	http.SetCookie(w, markerCookie)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, loginURL, http.StatusFound)
}

const (
	legacyLoginStateCookieName = "tugantry_login_state"
	loginStateCookiePrefix     = legacyLoginStateCookieName + "_"
	loginStateCookiePath       = "/api/v1/auth/callback"
	loginRecoveryCookieName    = "tugantry_login_recovery"
	loginRecoveryCookiePath    = "/api/v1/auth"
	silentReauthCookiePrefix   = "tugantry_silent_reauth_"
)

func loginStateCookieName(state string) (string, bool) {
	if len(state) < 16 || len(state) > 128 {
		return "", false
	}
	for _, char := range state {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '-' || char == '_' {
			continue
		}
		return "", false
	}
	return loginStateCookiePrefix + state, true
}

func loginStateCookie(state string, secure bool) (*http.Cookie, bool) {
	name, ok := loginStateCookieName(state)
	if !ok {
		return nil, false
	}
	return &http.Cookie{
		Name: name, Value: state, Path: loginStateCookiePath,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode, MaxAge: int(auth.LoginFlowTTL.Seconds()),
	}, true
}

func callbackLoginStateCookie(r *http.Request, state string) (string, bool) {
	name, validState := loginStateCookieName(state)
	if !validState {
		return "", false
	}
	if stateCookie, err := r.Cookie(name); err == nil {
		return name, subtle.ConstantTimeCompare([]byte(stateCookie.Value), []byte(state)) == 1
	}
	legacyCookie, err := r.Cookie(legacyLoginStateCookieName)
	if err != nil {
		return "", false
	}
	return legacyLoginStateCookieName, subtle.ConstantTimeCompare([]byte(legacyCookie.Value), []byte(state)) == 1
}

func expireLoginStateCookie(name string, secure bool) *http.Cookie {
	return &http.Cookie{
		Name: name, Path: loginStateCookiePath, MaxAge: -1,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode,
	}
}

func silentReauthCookie(state string, secure bool) (*http.Cookie, bool) {
	name, ok := loginStateCookieName(state)
	if !ok {
		return nil, false
	}
	name = silentReauthCookiePrefix + strings.TrimPrefix(name, loginStateCookiePrefix)
	return &http.Cookie{Name: name, Value: "1", Path: loginStateCookiePath, HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode, MaxAge: int(auth.LoginFlowTTL.Seconds())}, true
}

func silentReauthMarker(r *http.Request, state string) (string, bool) {
	name, ok := loginStateCookieName(state)
	if !ok {
		return "", false
	}
	name = silentReauthCookiePrefix + strings.TrimPrefix(name, loginStateCookiePrefix)
	_, err := r.Cookie(name)
	return name, err == nil
}

func expireSilentReauthCookie(name string, secure bool) *http.Cookie {
	return &http.Cookie{Name: name, Path: loginStateCookiePath, MaxAge: -1, HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode}
}

func loginRecoveryCookie(secure bool, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: loginRecoveryCookieName, Value: "1", Path: loginRecoveryCookiePath, MaxAge: maxAge,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode,
	}
}

// restartExpiredLoginFlow repeats only the OIDC authorization request; it
// never accepts the failed callback. The short-lived marker limits automatic
// recovery to one attempt so a browser that cannot persist cookies does not
// enter an infinite redirect loop.
func restartExpiredLoginFlow(w http.ResponseWriter, r *http.Request, secure bool) bool {
	if _, err := r.Cookie(loginRecoveryCookieName); err == nil {
		return false
	}
	http.SetCookie(w, loginRecoveryCookie(secure, 180))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/api/v1/auth/login", http.StatusFound)
	return true
}

func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	oidcClient, frontendURL, validEntry := s.oidcEntry(r)
	if !validEntry || oidcClient == nil {
		http.Error(w, "OIDC disabled", 400)
		return
	}
	state := r.URL.Query().Get("state")
	silentMarkerName, silent := silentReauthMarker(r, state)
	stateCookieName, validStateCookie := callbackLoginStateCookie(r, state)
	if !validStateCookie {
		slog.WarnContext(r.Context(), "OIDC callback login state unavailable")
		if stateCookieName != "" {
			http.SetCookie(w, expireLoginStateCookie(stateCookieName, s.cfg.CookieSecure))
		}
		if restartExpiredLoginFlow(w, r, s.cfg.CookieSecure) {
			return
		}
		slog.WarnContext(r.Context(), "OIDC callback rejected after automatic login recovery")
		http.Error(w, "login rejected", http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, expireLoginStateCookie(stateCookieName, s.cfg.CookieSecure))
	if silent {
		http.SetCookie(w, expireSilentReauthCookie(silentMarkerName, s.cfg.CookieSecure))
	}
	if providerError := strings.TrimSpace(r.URL.Query().Get("error")); providerError != "" {
		if err := oidcClient.DiscardLogin(r.Context(), state); err != nil {
			slog.WarnContext(r.Context(), "Discard rejected OIDC login flow failed", "reason", "login_flow_store_unavailable")
		}
		if silent {
			slog.InfoContext(r.Context(), "Silent OIDC reauthentication requires employee interaction")
			http.Redirect(w, r, "/api/v1/auth/login", http.StatusFound)
			return
		}
		slog.WarnContext(r.Context(), "OIDC callback rejected by provider", "reason", "provider_error")
		http.Error(w, "login rejected", http.StatusUnauthorized)
		return
	}
	callbackStartedAt := time.Now().UTC()
	login, e := oidcClient.Exchange(r.Context(), state, r.URL.Query().Get("code"))
	if e != nil {
		if errors.Is(e, auth.ErrInvalidLoginState) && restartExpiredLoginFlow(w, r, s.cfg.CookieSecure) {
			slog.WarnContext(r.Context(), "OIDC callback login state expired; restarting authentication")
			return
		}
		slog.WarnContext(r.Context(), "OIDC callback rejected", "error", e)
		http.Error(w, "login rejected", http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, loginRecoveryCookie(s.cfg.CookieSecure, -1))
	p := login.Principal
	if s.publicAccessRequest(r) && s.cfg.OIDCRequiredRole != "" && !principalHasRole(p, s.cfg.OIDCRequiredRole) {
		slog.WarnContext(r.Context(), "OIDC public callback rejected: base employee role missing")
		http.Error(w, "login rejected", http.StatusUnauthorized)
		return
	}
	trace := login.Trace
	if !observability.ValidTraceID(trace.TraceID) {
		trace.TraceID = observability.NewTraceID()
	}
	if !observability.ValidSpanID(trace.RootSpanID) {
		trace.RootSpanID = observability.NewSpanID()
	}
	if trace.StartedAt.IsZero() {
		trace.StartedAt = time.Now().UTC()
	}
	ctx := observability.WithCorrelation(r.Context(), observability.Correlation{TraceID: trace.TraceID, Username: p.Username})
	ctx = observability.WithRemoteParent(ctx, trace.TraceID, trace.RootSpanID)
	ctx, callbackSpan := observability.StartSpanAt(ctx, "auth.callback", callbackStartedAt)
	ctx, provisionSpan := observability.StartSpan(ctx, "auth.provision_employee")
	if err := s.prepareLogin(ctx, p); err != nil {
		observability.EndSpan(provisionSpan, err)
		observability.EndSpan(callbackSpan, err)
		slog.ErrorContext(ctx, "prepare employee login failed", "error", err, "resource_key", p.ResourceKey)
		failure := modelProvisioningFailure(ctx, "login_provisioning_unavailable", err)
		http.Error(w, failure["message"]+"\n排查编号："+failure["traceId"], http.StatusServiceUnavailable)
		return
	}
	observability.EndSpan(provisionSpan, nil)
	id := s.createInitializationSession(p, login.Token, trace)
	if id == "" {
		observability.EndSpan(callbackSpan, errors.New("session unavailable"))
		http.Error(w, "session unavailable", http.StatusServiceUnavailable)
		return
	}
	observability.EndSpan(callbackSpan, nil)
	s.cookie(w, id)
	http.Redirect(w, r, frontendURL, http.StatusFound)
}

func (s *Server) oidcEntry(r *http.Request) (*auth.OIDC, string, bool) {
	if s.cfg.PublicURL == "" {
		return s.oidc, s.cfg.FrontendURL, true
	}
	host := strings.ToLower(strings.TrimSuffix(r.Host, "."))
	if origin := s.publicAccessOrigin(r); origin != "" {
		if origin == s.cfg.PublicAccessURL {
			return s.publicOIDC, origin, true
		}
		client := s.publicAliasOIDC[origin]
		return client, origin, client != nil
	}
	if target, err := url.Parse(s.cfg.PublicURL); err == nil && host == strings.ToLower(target.Host) {
		return s.oidc, s.cfg.FrontendURL, true
	}
	return nil, "", false
}

func (s *Server) publicAccessOrigin(r *http.Request) string {
	if s.cfg.PublicAccessURL == "" {
		return ""
	}
	origins := append([]string{s.cfg.PublicAccessURL}, s.cfg.PublicAccessAliases...)
	for _, origin := range origins {
		target, err := url.Parse(origin)
		if err == nil && strings.EqualFold(strings.TrimSuffix(r.Host, "."), target.Host) {
			return origin
		}
	}
	return ""
}

func (s *Server) publicAccessRequest(r *http.Request) bool {
	return s.publicAccessOrigin(r) != ""
}

func principalHasRole(principal auth.Principal, required string) bool {
	for _, role := range principal.Roles {
		if subtle.ConstantTimeCompare([]byte(role), []byte(required)) == 1 {
			return true
		}
	}
	return false
}

func (s *Server) isAdminPrincipal(p auth.Principal) bool {
	if s.cfg.AuthMode == "dev" || principalHasRole(p, "admin") {
		return true
	}
	if s.cfg.AuthMode != "oidc" {
		return false
	}
	if s.cfg.OIDCAdminRole != "" && principalHasRole(p, s.cfg.OIDCAdminRole) {
		return true
	}
	if len(s.cfg.OIDCAdminUsers) == 0 {
		return false
	}
	dirUsername := directoryUser(p).Username
	for _, candidate := range []string{p.Username, p.Email, p.Subject, dirUsername} {
		normalized := strings.ToLower(strings.TrimSpace(candidate))
		if normalized == "" {
			continue
		}
		for _, allowed := range s.cfg.OIDCAdminUsers {
			if subtle.ConstantTimeCompare([]byte(normalized), []byte(allowed)) == 1 {
				return true
			}
		}
	}
	return false
}

func (s *Server) createInitializationSession(principal auth.Principal, token *oauth2.Token, trace auth.InitializationTrace) string {
	if manager, ok := s.sessions.(auth.InitializationSessionManager); ok {
		return manager.CreateWithInitialization(principal, token, trace)
	}
	if token != nil {
		return s.sessions.CreateOIDC(principal, token)
	}
	return s.sessions.Create(principal)
}

func (s *Server) reconcileRuntimeCredential(ctx context.Context, principal auth.Principal) error {
	if err := s.ensureDirectoryUser(ctx, directoryUser(principal)); err != nil {
		return fmt.Errorf("update employee directory: %w", err)
	}
	if liteLLM := s.liteLLMClient(); liteLLM == nil || liteLLM.IsDirect() {
		return nil
	}
	store, ok := s.agent.(litellm.CredentialStore)
	if !ok {
		return errors.New("employee LiteLLM credential store unavailable")
	}
	return s.liteLLMClient().EnsureUser(ctx, store, litellm.Principal{
		ResourceKey: principal.ResourceKey, Username: directoryUser(principal).Username,
		Email: principal.Email, DisplayName: principal.DisplayName,
	})
}

func (s *Server) prepareLogin(ctx context.Context, principal auth.Principal) error {
	if s.managesLiteLLMModels() && !s.isManagedLiteLLMConfigured(ctx) {
		if err := s.ensureDirectoryUser(ctx, directoryUser(principal)); err != nil {
			return fmt.Errorf("update employee directory: %w", err)
		}
		slog.InfoContext(ctx, "defer LiteLLM credential provisioning until system LLM onboarding completes", "resource_key", principal.ResourceKey)
		return nil
	}
	return s.reconcileRuntimeCredential(ctx, principal)
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	redirectURL := "/"
	var oidcClient *auth.OIDC
	if s.cfg.AuthMode == "oidc" {
		var frontendURL string
		var ok bool
		oidcClient, frontendURL, ok = s.oidcEntry(r)
		if !ok || oidcClient == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_logout_entry"})
			return
		}
		var err error
		redirectURL, err = oidcClient.LogoutURL(frontendURL)
		if err != nil {
			slog.ErrorContext(r.Context(), "create OIDC logout URL failed", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "logout_unavailable"})
			return
		}
	}
	if c, e := r.Cookie("tugantry_session"); e == nil {
		s.deleteOIDCSession(r.Context(), c.Value, oidcClient)
	}
	http.SetCookie(w, &http.Cookie{Name: "tugantry_session", MaxAge: -1, Path: "/", HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode})
	writeJSON(w, http.StatusOK, map[string]string{"redirectUrl": redirectURL})
}

func (s *Server) deleteOIDCSession(ctx context.Context, sessionID string, oidcClient *auth.OIDC) {
	manager, ok := s.sessions.(auth.SourceTokenSessionManager)
	if !ok {
		s.sessions.Delete(sessionID)
		return
	}
	source, found := manager.DeleteWithSourceToken(sessionID)
	if !found || source == nil || strings.TrimSpace(source.RefreshToken) == "" || oidcClient == nil {
		return
	}
	revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := oidcClient.RevokeRefreshToken(revokeCtx, source.RefreshToken); err != nil {
		slog.WarnContext(ctx, "revoke OIDC offline token failed", "error", err)
	}
}
func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{
		"displayName":          p.DisplayName,
		"username":             p.Username,
		"email":                p.Email,
		"roles":                p.Roles,
		"isAdmin":              s.isAdminPrincipal(p),
		"authMode":             s.cfg.AuthMode,
		"fileBrowserEnabled":   !s.publicFileBrowserRequest(r),
		"asrEnabled":           s.speech != nil,
		"objectStorageEnabled": s.objectStore != nil,
		"modelProxyEnabled":    s.modelProxy != nil,
	})
}
func (s *Server) workspaceStorageSummary(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	w.Header().Set("Cache-Control", "no-store")
	provider, ok := s.agent.(runtime.WorkspaceStorageSummaryProvider)
	if !ok {
		writeJSON(w, http.StatusOK, runtime.WorkspaceStorageSummary{Available: false, State: "unsupported"})
		return
	}
	summary, err := provider.WorkspaceStorageSummary(r.Context(), p.ResourceKey)
	if err != nil {
		slog.WarnContext(r.Context(), "read employee workspace storage summary failed", "error", err, "resource_key", p.ResourceKey)
		writeJSON(w, http.StatusOK, runtime.WorkspaceStorageSummary{Available: false, State: "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, summary)
}
func (s *Server) profile(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	w.Header().Set("Cache-Control", "no-store")
	provider, ok := s.agent.(runtime.WorkspaceUsageProvider)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_usage_unavailable"})
		return
	}
	usage, err := provider.WorkspaceUsage(r.Context(), p.ResourceKey)
	if err != nil {
		slog.ErrorContext(r.Context(), "read employee workspace usage failed", "error", err, "resource_key", p.ResourceKey)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_usage_unavailable"})
		return
	}
	modelUsage := litellm.Usage{}
	if liteLLM := s.liteLLMClient(); liteLLM != nil {
		modelUsage, err = liteLLM.Usage(r.Context(), p.ResourceKey)
		if err != nil {
			slog.ErrorContext(r.Context(), "read employee LiteLLM usage failed", "error", err, "resource_key", p.ResourceKey)
			modelUsage = litellm.Usage{}
		}
	}
	miniMaxUsage := s.readEmployeeMiniMaxUsage(r.Context(), p.ResourceKey)
	qichachaUsage, err := s.workspace.QichachaUsage(r.Context(), p.ResourceKey)
	if err != nil {
		slog.ErrorContext(r.Context(), "read employee Qichacha usage failed", "resource_key", p.ResourceKey)
		qichachaUsage = workspace.QichachaUsage{}
	}
	_, storeOK := s.agent.(litellm.CredentialStore)
	_, prepareOK := s.agent.(runtime.LiteLLMKeyRotationPreparer)
	litellmKeyRotationAvailable := s.liteLLMClient() != nil && storeOK && prepareOK
	writeJSON(w, http.StatusOK, map[string]any{
		"displayName":                 p.DisplayName,
		"username":                    p.Username,
		"email":                       p.Email,
		"storage":                     usage,
		"litellm":                     modelUsage,
		"litellmKeyRotationAvailable": litellmKeyRotationAvailable,
		"minimax":                     miniMaxUsage,
		"qichacha":                    qichachaUsage,
	})
}

func (s *Server) clearDevelopmentCache(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Confirmed bool `json:"confirmed"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if json.NewDecoder(r.Body).Decode(&input) != nil || !input.Confirmed {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "confirmation_required"})
		return
	}
	manager, ok := s.agent.(runtime.DevelopmentCacheManager)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "development_cache_cleanup_unavailable"})
		return
	}
	unlock, err := s.acquireBackendLease(r.Context(), &s.shareMu, "workspace-mutations")
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_coordination_unavailable"})
		return
	}
	defer unlock()
	usage, err := manager.ClearDevelopmentCache(r.Context(), p.ResourceKey)
	if errors.Is(err, runtime.ErrRuntimeBusy) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "runtime_busy"})
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "clear employee development cache failed", "error", err, "resource_key", p.ResourceKey)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "development_cache_cleanup_unavailable"})
		return
	}
	slog.InfoContext(r.Context(), "employee development cache cleared", "resource_key", p.ResourceKey)
	writeJSON(w, http.StatusOK, usage)
}

func (s *Server) rotateLiteLLMKey(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	var in struct {
		Confirmed bool `json:"confirmed"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	if json.NewDecoder(r.Body).Decode(&in) != nil || !in.Confirmed {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "confirmation_required"})
		return
	}
	store, storeOK := s.agent.(litellm.CredentialStore)
	preparer, prepareOK := s.agent.(runtime.LiteLLMKeyRotationPreparer)
	liteLLMClient := s.liteLLMClient()
	if liteLLMClient == nil || !storeOK || !prepareOK {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "litellm_key_rotation_unavailable"})
		return
	}
	if err := preparer.PrepareLiteLLMKeyRotation(r.Context(), p.ResourceKey); err != nil {
		if errors.Is(err, runtime.ErrRuntimeBusy) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "runtime_busy"})
			return
		}
		slog.ErrorContext(r.Context(), "prepare employee LiteLLM key rotation failed", "error", err, "resource_key", p.ResourceKey)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "litellm_key_rotation_unavailable"})
		return
	}
	key, err := liteLLMClient.RotateKey(r.Context(), store, litellm.Principal{
		ResourceKey: p.ResourceKey, Username: directoryUser(p).Username,
		Email: p.Email, DisplayName: p.DisplayName,
	})
	if err != nil {
		slog.ErrorContext(r.Context(), "rotate employee LiteLLM key failed", "error", err, "resource_key", p.ResourceKey)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "litellm_key_rotation_unavailable"})
		return
	}
	slog.InfoContext(r.Context(), "employee LiteLLM key rotated and returned for copy", "resource_key", p.ResourceKey)
	writeJSON(w, http.StatusOK, map[string]any{"rotated": true, "key": key})
}
func (s *Server) getModel(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	settings, err := s.agent.Model(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "model_settings_unavailable"})
		return
	}
	writeJSON(w, 200, settings)
}
func (s *Server) modelCatalog(w http.ResponseWriter, r *http.Request) {
	if s.managesLiteLLMModels() {
		s.llmMu.RLock()
		needsReconcile := s.llmConfigSource == "none"
		s.llmMu.RUnlock()
		if needsReconcile {
			s.reconcileManagedLiteLLMState(r.Context())
		}
	}
	providers := []map[string]any{}
	if modelsList := s.activeModels(); len(modelsList) > 0 {
		models := make([]map[string]any, 0, len(modelsList))
		for _, modelID := range modelsList {
			if !s.workspace.IsValidModelID(modelID) {
				continue
			}
			models = append(models, map[string]any{"id": modelID, "name": s.taskModelName(modelID), "group": s.taskModelGroup(modelID), "engines": []string{"pi", "codex"}, "imageInput": s.modelSupportsTaskImages(modelID)})
		}
		if len(models) > 0 {
			providers = append(providers, map[string]any{"id": "litellm", "name": "平台模型", "external": true, "platformManagedKey": true, "models": models})
		}
	}
	openAIModels := []map[string]any{}
	for _, id := range workspace.OpenAIModelIDs() {
		openAIModels = append(openAIModels, map[string]any{"id": id, "name": id, "group": "external", "engines": []string{"codex"}, "imageInput": modelSupportsTaskImages(id)})
	}
	providers = append(providers, map[string]any{"id": "openai-chatgpt", "name": "OpenAI ChatGPT Coding Plan", "external": true, "platformManagedKey": false, "models": openAIModels})
	writeJSON(w, 200, map[string]any{"providers": providers})
}

func modelSupportsTaskImages(modelID string) bool {
	m, _ := modelcatalog.Lookup(modelID)
	return m.Images || (workspace.IsOpenAIModel(modelID) && modelID != "gpt-5.3-codex-spark")
}

func (s *Server) modelSupportsTaskImages(modelID string) bool {
	if m, ok := modelcatalog.Resolve(modelID, append(modelcatalog.IDs(), s.activeModels()...)); ok {
		return m.Images
	}
	return workspace.IsOpenAIModel(modelID) && modelID != "gpt-5.3-codex-spark"
}

func taskImageModelIDs() []string {
	ids := []string{}
	for _, id := range modelcatalog.IDs() {
		if modelSupportsTaskImages(id) {
			ids = append(ids, id)
		}
	}
	for _, id := range workspace.OpenAIModelIDs() {
		if modelSupportsTaskImages(id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *Server) taskModelGroup(modelID string) string {
	if m, ok := modelcatalog.Resolve(modelID, append(modelcatalog.IDs(), s.activeModels()...)); ok && m.InternalSkills {
		return "domestic"
	}
	if workspace.IsOpenAIModel(modelID) {
		return "external"
	}
	switch modelID {
	case workspace.OpenAICodexModelID:
		return "external"
	default:
		return "unsupported"
	}
}

func (s *Server) taskModelName(modelID string) string {
	if m, ok := modelcatalog.Resolve(modelID, append(modelcatalog.IDs(), s.activeModels()...)); ok {
		return m.Name
	}
	switch modelID {
	case workspace.OpenAICodexModelID:
		return "GPT-6.2 Astra"
	default:
		return modelID
	}
}

func (s *Server) putModel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Provider string `json:"provider"`
		ModelID  string `json:"modelId"`
		APIKey   string `json:"apiKey"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_model_configuration"})
		return
	}
	platformManagedKey := in.Provider == "deepseek" || in.Provider == "litellm"
	keyRequired := !platformManagedKey
	if !s.validModel(in.Provider, in.ModelID) || (platformManagedKey && in.APIKey != "") || (keyRequired && len(in.APIKey) < 8) || len(in.APIKey) > 4096 {
		writeJSON(w, 400, map[string]string{"error": "invalid_model_configuration"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	if err := s.agent.ConfigureModel(r.Context(), p.ResourceKey, runtime.ModelConfig{Provider: in.Provider, ModelID: in.ModelID, APIKey: in.APIKey}); err != nil {
		if errors.Is(err, runtime.ErrRuntimeBusy) {
			writeJSON(w, 409, map[string]string{"error": "runtime_busy"})
			return
		}
		slog.ErrorContext(r.Context(), "configure model failed", "error", err, "resource_key", p.ResourceKey)
		writeJSON(w, 503, map[string]string{"error": "model_configuration_failed"})
		return
	}
	writeJSON(w, 200, runtime.ModelSettings{Configured: true, Provider: in.Provider, ModelID: in.ModelID})
}
func (s *Server) validModel(provider, modelID string) bool {
	switch provider {
	case "deepseek":
		return deepSeekModels[modelID]
	case "deepseek-internal":
		return internalDeepSeekModels[modelID]
	case "tugantry-internal":
		return false
	case "litellm", "openai-compatible", "anthropic":
		for _, allowed := range s.activeModels() {
			if modelID == allowed {
				return true
			}
		}
		return false
	default:
		return false
	}
}
func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Message       string   `json:"message"`
		TaskID        string   `json:"taskId"`
		ReplaceLatest bool     `json:"replaceLatest"`
		AttachmentIDs []string `json:"attachmentIds"`
		RunID         string   `json:"runId"`
		After         int64    `json:"after"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	if e := json.NewDecoder(r.Body).Decode(&in); e != nil || (strings.TrimSpace(in.Message) == "" && len(in.AttachmentIDs) == 0) || len(in.AttachmentIDs) > attachmentpolicy.MaxCount() || (len(in.AttachmentIDs) > 0 && in.TaskID == "") {
		writeJSON(w, 400, map[string]string{"error": "invalid_message"})
		return
	}
	if len(in.AttachmentIDs) > 0 && strings.TrimSpace(in.Message) == "" {
		in.Message = "请分析这些附件。"
	}
	if in.RunID == "" {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "run_id_unavailable"})
			return
		}
		in.RunID = hex.EncodeToString(raw)
	}
	if !attachmentIDPattern.MatchString(in.RunID) || in.After < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_run_cursor"})
		return
	}
	correlation := observability.FromContext(r.Context())
	r = r.WithContext(observability.WithCorrelation(r.Context(), observability.Correlation{
		TraceID: correlation.TraceID,
		TaskID:  in.TaskID,
		RunID:   in.RunID,
	}))
	turnContext, turnSpan := observability.StartSpan(r.Context(), "tugantry.agent_turn",
		attribute.String("tugantry.operation", "agent_turn"),
	)
	defer turnSpan.End()
	r = r.WithContext(turnContext)
	slog.InfoContext(r.Context(), "agent turn request accepted")
	p := r.Context().Value(principalKey).(auth.Principal)
	var taskRef runtime.TaskRef
	var access taskAccess
	sharedConversation := false
	localComputerRestricted := false
	runtimePrincipal := p.ResourceKey
	if in.TaskID != "" {
		var taskErr error
		access, taskErr = s.accessibleTask(r.Context(), p, in.TaskID)
		if errors.Is(taskErr, sql.ErrNoRows) {
			writeJSON(w, 404, map[string]string{"error": "task_not_found"})
			return
		}
		if taskErr != nil {
			writeJSON(w, 503, map[string]string{"error": "workspace_unavailable"})
			return
		}
		if access.Shared && in.ReplaceLatest {
			writeJSON(w, 403, map[string]string{"error": "shared_task_replace_forbidden"})
			return
		}
		task := access.Task
		if access.Shared && task.Engine == "codex" {
			writeJSON(w, 409, map[string]string{"error": "shared_codex_unavailable"})
			return
		}
		runtimePrincipal = access.OwnerResource
		profile := "owner_normal"
		if access.Shared {
			profile = "collaborator_safe"
		}
		sharedConversation = access.Shared
		if !sharedConversation {
			var sharedErr error
			sharedConversation, sharedErr = s.workspace.TaskShared(r.Context(), p.Subject, task.ID)
			if sharedErr != nil {
				writeJSON(w, 503, map[string]string{"error": "shared_status_unavailable"})
				return
			}
		}
		localComputerRestricted = sharedConversation
		if !localComputerRestricted {
			var restrictionErr error
			localComputerRestricted, restrictionErr = s.workspace.TaskLocalComputerRestricted(r.Context(), access.OwnerSubject, task.ID)
			if restrictionErr != nil {
				writeJSON(w, 503, map[string]string{"error": "shared_status_unavailable"})
				return
			}
		}
		if sharedConversation && strings.HasPrefix(strings.TrimSpace(in.Message), "@") {
			writeJSON(w, 409, map[string]string{"error": "member_message_not_agent_turn"})
			return
		}
		actorUsername := ""
		if sharedConversation {
			actorUsername = directoryUser(p).Username
		}
		taskRef = runtime.TaskRef{
			ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, ModelID: task.ModelID,
			OwnerUsername: access.OwnerUsername,
			Actor:         p.ResourceKey, ActorUsername: actorUsername, ExecutionProfile: profile,
			TraceID: correlation.TraceID, RunID: in.RunID, AfterSequence: in.After,
		}
		if reason := s.loadTaskAttachments(r.Context(), access.OwnerResource, &taskRef, in.AttachmentIDs); reason != "" {
			attachmentError(w, 409, reason)
			return
		}
	}
	disabledSkills, err := s.workspace.DisabledSkills(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "skill_settings_unavailable"})
		return
	}
	if localComputerRestricted {
		disabledSkills = disableLocalComputerSkills(disabledSkills)
	}
	taskRef.DisabledSkills = disabledSkills
	settings, err := s.agent.Model(r.Context(), runtimePrincipal)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "model_settings_unavailable"})
		return
	}
	if !settings.Configured {
		writeJSON(w, 409, map[string]string{"error": "model_not_configured"})
		return
	}
	f, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]string{"error": "streaming_unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	terminalSeen := false
	var terminalObservation turnTerminalObservation
	var sharedCleanup func(bool)
	if access.Shared {
		runKey := access.Task.ID + "\x00" + p.Subject + "/" + in.RunID
		cancelRun := func() {
			cancel()
			if aborter, ok := s.agent.(runtime.TaskAborter); ok {
				abortCtx, abortCancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer abortCancel()
				abortErr := aborter.AbortTask(abortCtx, access.OwnerResource, taskRef)
				logTurnAbortResult(r.Context(), taskRef, "shared_run_guard", abortErr)
				if abortErr != nil {
					slog.WarnContext(r.Context(), "abort revoked shared task run failed", "error", abortErr)
				}
			}
		}
		cleanup, trackErr := s.trackSharedRun(ctx, runKey, cancelRun, true)
		if trackErr != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "shared_task_coordination_unavailable"})
			return
		}
		sharedCleanup = cleanup
	}
	var endActiveOnce sync.Once
	endActiveRun := func() {
		if in.TaskID == "" {
			return
		}
		endActiveOnce.Do(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cleanupCancel()
			if err := s.workspace.EndActiveTaskRun(cleanupCtx, in.TaskID, in.RunID); err != nil {
				slog.WarnContext(r.Context(), "clear completed active task run failed", "error", err)
			} else {
				s.wakeTaskTurnQueue()
			}
		})
	}
	if in.TaskID != "" {
		active, activeErr := s.workspace.ActiveTaskRun(r.Context(), in.TaskID)
		if activeErr == nil && active.RunID != in.RunID {
			if sharedCleanup != nil {
				sharedCleanup(true)
			}
			writeJSON(w, http.StatusConflict, map[string]string{"error": "task_busy"})
			return
		}
		if errors.Is(activeErr, sql.ErrNoRows) {
			queued, queueErr := s.workspace.ListTaskTurnQueue(r.Context(), in.TaskID)
			if queueErr != nil {
				if sharedCleanup != nil {
					sharedCleanup(true)
				}
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_queue_unavailable"})
				return
			}
			if len(queued) > 0 {
				if sharedCleanup != nil {
					sharedCleanup(true)
				}
				writeJSON(w, http.StatusConflict, map[string]string{"error": "task_busy"})
				return
			}
		} else if activeErr != nil {
			if sharedCleanup != nil {
				sharedCleanup(true)
			}
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "active_run_unavailable"})
			return
		}
		if err := s.workspace.WithAttachmentGuard(r.Context(), in.TaskID, func() error {
			if reason := s.loadTaskAttachments(r.Context(), runtimePrincipal, &taskRef, in.AttachmentIDs); reason != "" {
				return &attachmentSubmissionError{reason: reason}
			}
			_, err := s.workspace.RegisterActiveTaskRun(r.Context(), in.TaskID, in.RunID, p.Subject, 24*time.Hour)
			return err
		}); errors.Is(err, workspace.ErrTaskRunActive) {
			if sharedCleanup != nil {
				sharedCleanup(true)
			}
			writeJSON(w, http.StatusConflict, map[string]string{"error": "task_busy"})
			return
		} else if err != nil {
			if sharedCleanup != nil {
				sharedCleanup(true)
			}
			var submission *attachmentSubmissionError
			if errors.As(err, &submission) {
				attachmentError(w, 409, submission.reason)
			} else {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "active_run_unavailable"})
			}
			return
		}
		if err := s.workspace.ResetTaskWakeupChain(r.Context(), in.TaskID, runtimePrincipal); err != nil {
			slog.WarnContext(r.Context(), "reset task wakeup chain failed", "error", err, "task_id", in.TaskID)
		}
		if _, err := s.workspace.CancelTaskWakeupTimersByEvent(r.Context(), runtimePrincipal, in.TaskID, []string{"any", "user_message"}, "canceled_by_user_message"); err != nil {
			slog.WarnContext(r.Context(), "cancel task wakeup timers on user message failed", "error", err, "task_id", in.TaskID)
		}
		defer func() {
			if terminalSeen {
				endActiveRun()
			}
		}()
		defer s.keepActiveTaskRun(ctx, in.TaskID, in.RunID)()
	}
	if sharedCleanup != nil {
		defer func() { sharedCleanup(terminalSeen) }()
	}
	seq := in.After
	var streamMu sync.Mutex
	emit := func(e runtime.Event) error {
		s.recordSkillUsage(ctx, in.TaskID, in.RunID, e)
		var ok bool
		e, ok = clientStreamEvent(e, in.TaskID)
		if !ok {
			return nil
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/automation/") {
			e = automationArtifactEvent(e)
		}
		if e.Type == "done" || e.Type == "error" {
			terminalObservation.observe(e)
			terminalSeen = true
			// Clear the active run lock before flushing the terminal event so an
			// immediate follow-up Turn cannot race post-Turn cleanup and fail with task_busy.
			if in.TaskID != "" {
				endActiveRun()
			}
		}
		streamMu.Lock()
		defer streamMu.Unlock()
		if e.Type == "stream_capability" {
			b, _ := json.Marshal(e.Data)
			if _, x := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, b); x != nil {
				return x
			}
			f.Flush()
			return nil
		}
		if e.Sequence > 0 {
			seq = e.Sequence
		} else {
			seq++
		}
		b, _ := json.Marshal(e.Data)
		if _, x := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", seq, e.Type, b); x != nil {
			return x
		}
		f.Flush()
		return nil
	}
	heartbeatDone := make(chan struct{})
	heartbeatStopped := make(chan struct{})
	go func() {
		defer close(heartbeatStopped)
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeatDone:
				return
			case <-ticker.C:
				streamMu.Lock()
				_, err := io.WriteString(w, ": keepalive\n\n")
				if err == nil {
					f.Flush()
				}
				streamMu.Unlock()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() {
		close(heartbeatDone)
		<-heartbeatStopped
	}()
	if taskRef.ActorUsername != "" {
		streamMu.Lock()
		b, _ := json.Marshal(map[string]string{"username": taskRef.ActorUsername})
		if _, err := fmt.Fprintf(w, "event: turn_actor\ndata: %s\n\n", b); err != nil {
			streamMu.Unlock()
			return
		}
		f.Flush()
		streamMu.Unlock()
	}
	if err := s.ensureBridgeLLMSynced(ctx); err != nil {
		slog.WarnContext(ctx, "sync bridge llm config before prompt failed", "error", err)
	}
	var promptErr error
	if in.ReplaceLatest {
		replacer, ok := s.agent.(runtime.TaskReplacer)
		if !ok || in.TaskID == "" {
			promptErr = errors.New("replace latest turn unsupported")
		} else {
			promptErr = replacer.ReplaceLatestTask(ctx, runtimePrincipal, taskRef, in.Message, emit)
		}
	} else if taskAgent, ok := s.agent.(runtime.TaskPrompter); ok && in.TaskID != "" {
		promptErr = taskAgent.PromptTask(ctx, runtimePrincipal, taskRef, in.Message, emit)
	} else {
		promptErr = s.agent.Prompt(ctx, runtimePrincipal, in.Message, emit)
	}
	if e := promptErr; e != nil && !errors.Is(e, context.Canceled) && errors.Is(e, runtime.ErrRuntimeStreamInterrupted) {
		// The Runtime owns this independently executing Run. A resumable
		// journal subscription failure is a transport interruption, not an
		// Agent terminal state. Leave active-run registered so the browser can
		// reconnect with the same run ID and cursor.
		slog.WarnContext(r.Context(), "agent run stream interrupted", "error", e)
	} else if e != nil && !errors.Is(e, context.Canceled) {
		slog.ErrorContext(r.Context(), "agent prompt failed", "error", e)
		code := "runtime_error"
		if errors.Is(e, runtime.ErrRuntimeBusy) {
			code = "task_busy"
		} else if errors.Is(e, runtime.ErrRuntimeEngineMismatch) {
			code = "runtime_engine_mismatch"
		} else if errors.Is(e, runtime.ErrWorkspaceDiskFull) {
			code = "workspace_disk_full"
		}
		_ = emit(runtime.Event{Type: "error", Data: map[string]string{"code": code}})
	}
	if terminalSeen {
		terminalObservation.log(r.Context(), "agent turn stream reached terminal event", "direct")
	}
	if in.TaskID != "" {
		if err := s.workspace.TouchSharedTask(context.WithoutCancel(r.Context()), in.TaskID); err != nil {
			slog.WarnContext(r.Context(), "update shared task activity failed", "error", err)
		}
	}
}

func (s *Server) evaluateGoal(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID      string `json:"id"`
		Goal    string `json:"goal"`
		Answer  string `json:"answer"`
		Attempt int    `json:"attempt"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	if json.NewDecoder(r.Body).Decode(&in) != nil || !attachmentIDPattern.MatchString(in.ID) || in.Attempt < 1 || in.Attempt > 20 || strings.TrimSpace(in.Goal) == "" || strings.TrimSpace(in.Answer) == "" || len(in.Goal) > 32000 || len(in.Answer) > 32000 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_goal_evaluation"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	access, err := s.accessibleTask(r.Context(), p, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "goal_evaluation_unavailable"})
		return
	}
	store, storeOK := s.agent.(litellm.CredentialStore)
	goalEval := s.goalEvaluatorClient()
	directEval, hasDirectCheck := goalEval.(interface{ IsDirect() bool })
	directMode := hasDirectCheck && directEval.IsDirect()
	if goalEval == nil || (!storeOK && !directMode) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "goal_evaluation_unavailable"})
		return
	}
	result, err := goalEval.EvaluateGoal(r.Context(), store, access.OwnerResource, in.Goal, in.Answer, in.Attempt)
	if err != nil || (result.Status != "continue" && result.Status != "complete" && result.Status != "blocked") {
		slog.WarnContext(r.Context(), "goal evaluation failed", "error", err, "task_id", access.Task.ID, "attempt", in.Attempt)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "goal_evaluation_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": in.ID, "attempt": in.Attempt, "status": result.Status})
}

func (s *Server) activeTaskRun(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	taskID := r.PathValue("taskID")
	if _, err := s.accessibleTask(r.Context(), p, taskID); errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
		return
	}
	run, err := s.workspace.ActiveTaskRun(r.Context(), taskID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]bool{"active": false})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "active_run_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"active": true, "runId": run.RunID, "startedAt": run.StartedAt})
}

func (s *Server) resumeActiveTaskRun(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	taskID := r.PathValue("taskID")
	after, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if err != nil || after < 0 || !attachmentIDPattern.MatchString(r.URL.Query().Get("runId")) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_run_cursor"})
		return
	}
	access, err := s.accessibleTask(r.Context(), p, taskID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
		return
	}
	active, err := s.workspace.ActiveTaskRun(r.Context(), taskID)
	if errors.Is(err, sql.ErrNoRows) {
		queued, queueErr := s.workspace.TaskTurnQueueItem(r.Context(), taskID, r.URL.Query().Get("runId"))
		if queueErr == nil && (queued.Status == "waiting" || queued.Status == "dispatching" || queued.Status == "running") {
			writeJSON(w, http.StatusTooEarly, map[string]string{"error": "queued_run_pending"})
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "active_run_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "active_run_unavailable"})
		return
	}
	if active.RunID != r.URL.Query().Get("runId") {
		queued, queueErr := s.workspace.TaskTurnQueueItem(r.Context(), taskID, r.URL.Query().Get("runId"))
		if queueErr == nil && (queued.Status == "waiting" || queued.Status == "dispatching" || queued.Status == "running") {
			writeJSON(w, http.StatusTooEarly, map[string]string{"error": "queued_run_pending"})
			return
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": "active_run_changed"})
		return
	}
	correlation := observability.FromContext(r.Context())
	r = r.WithContext(observability.WithCorrelation(r.Context(), observability.Correlation{
		TraceID: correlation.TraceID,
		TaskID:  taskID,
		RunID:   active.RunID,
	}))
	subscriber, ok := s.agent.(runtime.TaskRunSubscriber)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "run_resume_unavailable"})
		return
	}
	task := access.Task
	ref := runtime.TaskRef{
		ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, ModelID: task.ModelID,
		OwnerUsername: access.OwnerUsername, TraceID: correlation.TraceID, RunID: active.RunID, AfterSequence: after,
	}
	f, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "streaming_unsupported"})
		return
	}
	// This GET observes an independently executing Runtime Run. Its lifetime is
	// bounded by the browser connection and Runtime terminal event, not the
	// ordinary API request timeout.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer s.keepActiveTaskRun(ctx, task.ID, active.RunID)()
	terminalSeen := false
	var terminalObservation turnTerminalObservation
	terminalStatus := "completed"
	terminalErrorCode := ""
	if access.Shared {
		runKey := task.ID + "\x00" + p.Subject + "/" + active.RunID
		cancelRun := func() {
			cancel()
			if active.ActorSubject == p.Subject {
				if aborter, abortOK := s.agent.(runtime.TaskAborter); abortOK {
					abortCtx, abortCancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer abortCancel()
					abortErr := aborter.AbortTask(abortCtx, access.OwnerResource, ref)
					logTurnAbortResult(r.Context(), ref, "shared_run_guard", abortErr)
				}
			}
		}
		cleanup, trackErr := s.trackSharedRun(ctx, runKey, cancelRun, true)
		if trackErr != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "shared_task_coordination_unavailable"})
			return
		}
		defer func() { cleanup(terminalSeen) }()
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	seq := after
	var finishOnce sync.Once
	finishResumedRun := func() {
		finishOnce.Do(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cleanupCancel()
			if err := s.workspace.EndActiveTaskRun(cleanupCtx, taskID, active.RunID); err != nil {
				slog.WarnContext(r.Context(), "clear resumed active task run failed", "error", err)
			} else {
				s.wakeTaskTurnQueue()
			}
			if err := s.workspace.FinishTaskTurn(cleanupCtx, active.RunID, terminalStatus, terminalErrorCode); err != nil {
				slog.WarnContext(r.Context(), "finish resumed queued task run failed", "error", err)
			}
			if err := s.workspace.FinishScheduledTaskRun(cleanupCtx, active.RunID, terminalStatus, terminalErrorCode); err != nil {
				slog.WarnContext(r.Context(), "finish resumed scheduled task run failed", "error", err)
			}
		})
	}
	emit := func(event runtime.Event) error {
		s.recordSkillUsage(r.Context(), taskID, active.RunID, event)
		var visible bool
		event, visible = clientStreamEvent(event, taskID)
		if !visible {
			return nil
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/automation/") {
			event = automationArtifactEvent(event)
		}
		if event.Type == "stream_capability" {
			body, _ := json.Marshal(event.Data)
			if _, writeErr := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, body); writeErr != nil {
				return writeErr
			}
			f.Flush()
			return nil
		}
		if event.Sequence > 0 {
			seq = event.Sequence
		} else {
			seq++
		}
		if event.Type == "done" || event.Type == "error" {
			terminalObservation.observe(event)
			terminalSeen = true
			if event.Type == "error" {
				terminalStatus = "failed"
				terminalErrorCode = runtimeEventErrorCode(event.Data)
				if terminalErrorCode == "aborted" {
					terminalStatus = "canceled"
				}
			}
			finishResumedRun()
		}
		body, _ := json.Marshal(event.Data)
		if _, writeErr := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", seq, event.Type, body); writeErr != nil {
			return writeErr
		}
		f.Flush()
		return nil
	}
	if err = subscriber.ResumeTask(ctx, access.OwnerResource, ref, emit); err != nil && !errors.Is(err, context.Canceled) {
		slog.WarnContext(r.Context(), "resume active task run stream failed", "error", err)
	}
	if terminalSeen {
		terminalObservation.log(r.Context(), "agent turn terminal observed", "resume")
		finishResumedRun()
	}
}

func runtimeEventErrorCode(data any) string {
	if values, ok := data.(map[string]string); ok && values["code"] != "" {
		return values["code"]
	}
	if values, ok := data.(map[string]any); ok {
		if code, ok := values["code"].(string); ok && code != "" {
			return code
		}
	}
	return "runtime_error"
}

func (s *Server) abortTask(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	access, err := s.accessibleTask(r.Context(), p, r.PathValue("taskID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
		return
	}
	aborter, ok := s.agent.(runtime.TaskAborter)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_abort_unavailable"})
		return
	}
	task := access.Task
	active, err := s.workspace.ActiveTaskRun(r.Context(), task.ID)
	if errors.Is(err, sql.ErrNoRows) {
		// The browser can retain a stale local "running" flag after the stream
		// has already observed or persisted its terminal event. Treat stopping
		// an already-finished Run as an idempotent success.
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": "finished"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "active_run_unavailable"})
		return
	}
	correlation := observability.FromContext(r.Context())
	r = r.WithContext(observability.WithCorrelation(r.Context(), observability.Correlation{
		TraceID: correlation.TraceID,
		TaskID:  task.ID,
		RunID:   active.RunID,
	}))
	ref := runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, OwnerUsername: access.OwnerUsername, TraceID: correlation.TraceID, RunID: active.RunID}
	err = aborter.AbortTask(r.Context(), access.OwnerResource, ref)
	logTurnAbortResult(r.Context(), ref, "explicit_abort_request", err)
	if err != nil {
		if errors.Is(err, runtime.ErrTaskRunFinished) {
			if cleanupErr := s.workspace.EndActiveTaskRun(r.Context(), task.ID, active.RunID); cleanupErr != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "active_run_cleanup_failed"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": "finished"})
			return
		}
		if errors.Is(err, runtime.ErrTaskNotRunning) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "task_not_running"})
			return
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_abort_failed"})
		return
	}
	// Runtime abort is asynchronous: HTTP 202 only confirms that cancellation
	// was requested. Keep the active-run index until the journal emits a
	// terminal event so a refresh can still discover and observe the Run.
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "state": "cancelling"})
}

func (s *Server) startRuntimeWarmup(parent context.Context, resourceKey string) (runtime.RuntimeStatus, error) {
	if err := s.ensureBridgeLLMSynced(parent); err != nil {
		slog.WarnContext(parent, "sync bridge llm config before initialize failed", "error", err)
	}
	initializer, ok := s.agent.(runtime.RuntimeInitializer)
	if !ok {
		return runtime.RuntimeStatus{State: "ready", Progress: 100}, nil
	}
	status := runtime.RuntimeStatus{State: "creating", Progress: 5}
	if preparer, supported := s.agent.(runtime.RuntimeWarmPreparer); supported {
		var prepareErr error
		prepareCtx, cancel := context.WithTimeout(parent, 5*time.Second)
		status, prepareErr = preparer.PrepareWarm(prepareCtx, resourceKey)
		cancel()
		if prepareErr != nil {
			return runtime.RuntimeStatus{}, prepareErr
		}
	}
	timeout := runtimeWarmupTimeout(s.cfg)
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), timeout)
		defer cancel()
		ctx = runtime.WithRestoreAttempt(ctx, status.AttemptID)
		ctx, span := observability.StartSpan(ctx, "runtime.warm")
		err := initializer.Warm(ctx, resourceKey)
		observability.EndSpan(span, err)
		if err != nil {
			slog.ErrorContext(ctx, "runtime warmup failed", "error", err, "resource_key", resourceKey)
		}
	}()
	return status, nil
}

// The outer worker deadline must not truncate the configured cold restore.
// The Kubernetes path still enforces the shorter normal-start deadline.
func runtimeWarmupTimeout(cfg config.Config) time.Duration {
	timeout := cfg.RuntimeStartTimeout
	if timeout <= 0 {
		timeout = 3 * time.Minute
	}
	if cfg.RuntimeStorageEnabled && cfg.RuntimeRestoreTimeout > timeout {
		timeout = cfg.RuntimeRestoreTimeout
	}
	return timeout + 30*time.Second
}

// runtimeRequired is placed inside require so the employee resource key always
// comes from the verified server-side session. A 425 response is emitted before
// the business handler sees the request, making a single client replay safe.
func (s *Server) runtimeRequired(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := s.ensureBridgeLLMSynced(r.Context()); err != nil {
			slog.WarnContext(r.Context(), "sync bridge llm config before initialize failed", "error", err)
		}
		initializer, ok := s.agent.(runtime.RuntimeInitializer)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		p := r.Context().Value(principalKey).(auth.Principal)
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		var status runtime.RuntimeStatus
		var done func()
		var err error
		if gate, gated := s.agent.(runtime.RuntimeRequestGate); gated {
			status, done, err = gate.BeginRuntimeRequest(ctx, p.ResourceKey)
		} else {
			status, err = initializer.RuntimeStatus(ctx, p.ResourceKey)
		}
		cancel()
		if done != nil {
			defer done()
		}
		if err != nil {
			slog.ErrorContext(r.Context(), "check runtime before request failed", "error", err, "resource_key", p.ResourceKey)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "runtime_status_unavailable"})
			return
		}
		if status.State == "ready" {
			next.ServeHTTP(w, r.WithContext(runtime.MarkRuntimeReady(r.Context(), p.ResourceKey)))
			return
		}
		if status.State != "switching" {
			s.startRuntimeWarmup(r.Context(), p.ResourceKey)
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Retry-After", "1")
		writeJSON(w, http.StatusTooEarly, map[string]any{
			"error":    "runtime_initializing",
			"state":    status.State,
			"progress": status.Progress,
		})
	})
}

// lookupBrowserSession distinguishes an unavailable store from an expired login.
func (s *Server) lookupBrowserSession(w http.ResponseWriter, r *http.Request, id string, touch bool) (auth.Session, bool) {
	var session auth.Session
	var found bool
	var err error
	if store, ok := s.sessions.(auth.SessionLookup); ok {
		session, found, err = store.LookupSession(r.Context(), id, touch)
	} else if touch {
		session, found = s.sessions.Get(id)
	} else {
		session, found = s.sessions.Peek(id)
	}
	if err != nil {
		// Database errors can contain connection details; never log the raw error.
		slog.ErrorContext(r.Context(), "browser session store unavailable")
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "session_store_unavailable"})
		return auth.Session{}, false
	}
	if !found {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return auth.Session{}, false
	}
	return session, true
}

func detachedWriteContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		return context.WithTimeout(context.Background(), 5*time.Second)
	}
	return context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
}

func (s *Server) updateIntegrationOperationDetached(parent context.Context, operation workspace.IntegrationOperation, status, remoteHandle, result, errorCode string) error {
	ctx, cancel := detachedWriteContext(parent)
	defer cancel()
	return s.workspace.UpdateIntegrationOperation(ctx, operation, status, remoteHandle, result, errorCode)
}

func (s *Server) ensureDirectoryUser(ctx context.Context, user workspace.DirectoryUser) error {
	user.Username = strings.ToLower(strings.TrimSpace(user.Username))
	user.DisplayName = strings.TrimSpace(user.DisplayName)
	if user.Subject != "" {
		s.directoryCacheMu.RLock()
		cached, ok := s.directoryUsers[user.Subject]
		s.directoryCacheMu.RUnlock()
		if ok && cached == user {
			return nil
		}
	}
	if err := s.workspace.UpsertDirectoryUser(ctx, user); err != nil {
		return err
	}
	if user.Subject != "" {
		s.directoryCacheMu.Lock()
		if s.directoryUsers == nil {
			s.directoryUsers = map[string]workspace.DirectoryUser{}
		}
		s.directoryUsers[user.Subject] = user
		s.directoryCacheMu.Unlock()
	}
	return nil
}

func (s *Server) require(next http.Handler) http.Handler {
	return s.requireSession(true, next)
}

// requirePassive authenticates background browser polling endpoints without
// extending browser_sessions.last_seen so idle browser tabs still expire on schedule.
func (s *Server) requirePassive(next http.Handler) http.Handler {
	return s.requireSession(false, next)
}

func (s *Server) requireSession(touch bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, e := r.Cookie("tugantry_session")
		if e != nil {
			writeJSON(w, 401, map[string]string{"error": "unauthenticated"})
			return
		}
		v, ok := s.lookupBrowserSession(w, r, c.Value, touch)
		if !ok {
			return
		}
		if s.publicAccessRequest(r) && !principalHasRole(v.Principal, s.cfg.OIDCPublicRequiredRole) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "public_access_forbidden"})
			return
		}
		correlation := observability.FromContext(r.Context())
		if v.Initialization.TraceID != "" && v.Initialization.CompletedAt.IsZero() && observability.ValidTraceID(v.Initialization.TraceID) {
			correlation.TraceID = v.Initialization.TraceID
		}
		correlation.Username = v.Principal.Username
		ctx := observability.WithCorrelation(r.Context(), correlation)
		if v.Initialization.CompletedAt.IsZero() {
			ctx = observability.WithRemoteParent(ctx, v.Initialization.TraceID, v.Initialization.RootSpanID)
		}
		if err := s.ensureDirectoryUser(ctx, directoryUser(v.Principal)); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "directory_unavailable"})
			return
		}
		slog.InfoContext(ctx, "request authenticated")
		ctx = context.WithValue(ctx, principalKey, v.Principal)
		ctx = context.WithValue(ctx, sessionIDKey, c.Value)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// sessionStatus is deliberately not wrapped by require: require refreshes
// LastSeen, while this endpoint exists so an open browser can observe expiry
// without keeping an otherwise idle session alive.
func (s *Server) sessionStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	cookie, err := r.Cookie("tugantry_session")
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	session, ok := s.lookupBrowserSession(w, r, cookie.Value, false)
	if !ok {
		return
	}
	if s.publicAccessRequest(r) && !principalHasRole(session.Principal, s.cfg.OIDCPublicRequiredRole) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "public_access_forbidden"})
		return
	}
	idleExpiry := session.LastSeen.Add(s.cfg.SessionIdle)
	absoluteExpiry := session.ExpiresAt
	if absoluteExpiry.IsZero() {
		absoluteExpiry = session.CreatedAt.Add(s.cfg.SessionAbsolute)
	}
	expiresAt := idleExpiry
	if absoluteExpiry.Before(expiresAt) {
		expiresAt = absoluteExpiry
	}
	writeJSON(w, http.StatusOK, map[string]string{"expiresAt": expiresAt.UTC().Format(time.RFC3339Nano)})
}

func (s *Server) sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		allowed := false
		for _, candidate := range s.cfg.AllowedOrigins {
			if subtle.ConstantTimeCompare([]byte(origin), []byte(candidate)) == 1 {
				allowed = true
				break
			}
		}
		if !allowed {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid_origin"})
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (s *Server) cookie(w http.ResponseWriter, id string) {
	http.SetCookie(w, &http.Cookie{Name: "tugantry_session", Value: id, Path: "/", HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: int(s.cfg.SessionAbsolute.Seconds())})
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func randomHex(bytes int) string {
	value := make([]byte, bytes)
	if _, err := rand.Read(value); err != nil {
		panic(err)
	}
	return hex.EncodeToString(value)
}

// Confirmation references and user-supplied card identifiers must not be copied into access logs.
func requestLogPath(path string) string {
	if strings.HasPrefix(path, "/api/v1/integrations/confirmations/") {
		return "/api/v1/integrations/confirmations/{key}"
	}
	if strings.HasPrefix(path, "/api/v1/automation/confirmations/") {
		return "/api/v1/automation/confirmations/{key}"
	}
	if strings.HasPrefix(path, "/api/v1/tasks/") && strings.Contains(path, "/generations/") {
		if strings.HasSuffix(path, "/content") {
			return "/api/v1/tasks/{task}/generations/{id}/content"
		}
		return "/api/v1/tasks/{task}/generations/{id}"
	}
	return path
}

func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		w.Header().Set("X-Request-ID", hex.EncodeToString(b))
		traceID := strings.ToLower(strings.TrimSpace(r.Header.Get(observability.TraceHeader)))
		if !observability.ValidTraceID(traceID) {
			traceID = observability.NewTraceID()
		}
		w.Header().Set(observability.TraceHeader, traceID)
		taskID := strings.TrimSpace(r.Header.Get(observability.TaskHeader))
		runID := strings.TrimSpace(r.Header.Get(observability.RunHeader))
		if len(taskID) > 128 || strings.ContainsAny(taskID, "\r\n\x00") {
			taskID = ""
		}
		if len(runID) > 128 || strings.ContainsAny(runID, "\r\n\x00") {
			runID = ""
		}
		ctx := observability.WithCorrelation(r.Context(), observability.Correlation{
			TraceID: traceID,
			TaskID:  taskID,
			RunID:   runID,
		})
		started := time.Now()
		path := requestLogPath(r.URL.Path)
		slog.InfoContext(ctx, "http request started", "method", r.Method, "path", path)
		defer func() {
			slog.InfoContext(ctx, "http request finished", "method", r.Method, "path", path, "duration_ms", time.Since(started).Milliseconds())
		}()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if x := recover(); x != nil {
				slog.ErrorContext(r.Context(), "request panic", "error", x)
				writeJSON(w, 500, map[string]string{"error": "internal_error"})
			}
		}()
		next.ServeHTTP(w, r)
	})
}
