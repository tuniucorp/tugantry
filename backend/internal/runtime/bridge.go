package runtime

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"tugantry/backend/internal/attachmentpolicy"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/plugins"
	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/workspace"
	"tugantry/backend/internal/xhsworker"

	"go.opentelemetry.io/otel/attribute"
)

type Bridge struct {
	personalModelResolver func(context.Context, string) (string, string, error)
	base, token           string
	runtimePrincipal      string
	allowMultiPrincipal   bool
	client                *http.Client
	streamClient          *http.Client
	files                 *url.URL
	browser             *url.URL
	browserToken        string
	xhs                 *xhsworker.Client
	qichacha            *toolworker.Client
	gcx                 *toolworker.Client
	wecom               *toolworker.Client
	giteaCredentialFile string
	giteaMu             sync.Mutex
	routes              map[string]bridgePrincipalRoute
	plugins             *plugins.Registry
	pluginBackendURL    string
	pluginSyncMu        sync.Mutex
	syncedPluginsFor    map[string]bool
}
type bridgePrincipalRoute struct {
	BaseURL             string `json:"bridge"`
	FilesURL            string `json:"files"`
	GiteaCredentialFile string `json:"giteaCredentialFile,omitempty"`
	files               *url.URL
}
type bridgeStatusError struct{ status int }
type RuntimeEngineState struct {
	EmptyInitializationVersion int    `json:"emptyInitializationVersion"`
	RestoreProtocolVersion     int    `json:"restoreProtocolVersion"`
	RestoreRequired            bool   `json:"restoreRequired"`
	RestoreActivated           bool   `json:"restoreActivated"`
	Engine                     string `json:"engine"`
	Active                     int    `json:"active"`
	Queued                     int    `json:"queued"`
}

func (e *bridgeStatusError) Error() string { return fmt.Sprintf("bridge status %d", e.status) }

func decodeBridgeError(resp *http.Response) error {
	if resp.StatusCode == http.StatusInsufficientStorage {
		return ErrWorkspaceDiskFull
	}
	var failure struct {
		Error string `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure) == nil && failure.Error == "workspace_disk_full" {
		return ErrWorkspaceDiskFull
	}
	return &bridgeStatusError{status: resp.StatusCode}
}

func NewBridge(base, token string, timeout time.Duration) *Bridge {
	return &Bridge{
		base:         strings.TrimRight(base, "/"),
		token:        token,
		client:       &http.Client{Timeout: timeout},
		streamClient: &http.Client{},
	}
}

func (b *Bridge) ConfigurePrincipalRoutes(raw string) error {
	var routes map[string]bridgePrincipalRoute
	if err := json.Unmarshal([]byte(raw), &routes); err != nil || len(routes) == 0 {
		return fmt.Errorf("invalid runtime bridge routes")
	}
	for principal, route := range routes {
		if strings.TrimSpace(principal) == "" {
			return fmt.Errorf("runtime bridge route has empty principal")
		}
		bridgeURL, err := url.Parse(route.BaseURL)
		if err != nil || bridgeURL.Scheme == "" || bridgeURL.Host == "" {
			return fmt.Errorf("invalid runtime bridge route for principal")
		}
		filesURL, err := url.Parse(route.FilesURL)
		if err != nil || filesURL.Scheme == "" || filesURL.Host == "" {
			return fmt.Errorf("invalid runtime file route for principal")
		}
		route.BaseURL = strings.TrimRight(bridgeURL.String(), "/")
		route.files = filesURL
		if route.GiteaCredentialFile != "" {
			route.GiteaCredentialFile = filepath.Clean(route.GiteaCredentialFile)
			if !filepath.IsAbs(route.GiteaCredentialFile) {
				return fmt.Errorf("runtime bridge Gitea credential file must be absolute")
			}
		}
		routes[principal] = route
	}
	b.routes = routes
	return nil
}

func (b *Bridge) route(principal string) bridgePrincipalRoute {
	if route, ok := b.routes[principal]; ok {
		return route
	}
	if len(b.routes) != 0 {
		return bridgePrincipalRoute{}
	}
	return bridgePrincipalRoute{BaseURL: b.base, files: b.files, GiteaCredentialFile: b.giteaCredentialFile}
}

func (b *Bridge) SetLocalGiteaCredentialFile(path string) error {
	if path != "" && !filepath.IsAbs(path) {
		return fmt.Errorf("local Gitea credential file must be absolute")
	}
	b.giteaCredentialFile = path
	return nil
}

func (b *Bridge) GiteaAuthorization(ctx context.Context, principal string) (GiteaAuthSettings, error) {
	username, _, err := b.GiteaCredentials(ctx, principal)
	if errors.Is(err, os.ErrNotExist) {
		return GiteaAuthSettings{State: "not_authorized"}, nil
	}
	if err != nil {
		return GiteaAuthSettings{}, err
	}
	return GiteaAuthSettings{State: "authorized", Username: username}, nil
}

func (b *Bridge) GiteaCredentials(_ context.Context, principal string) (string, string, error) {
	path := b.route(principal).GiteaCredentialFile
	if principal == "" || path == "" {
		return "", "", fmt.Errorf("local Gitea authorization is unavailable")
	}
	b.giteaMu.Lock()
	defer b.giteaMu.Unlock()
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	var saved struct{ Username, Token string }
	if json.Unmarshal(raw, &saved) != nil || !validSCMCredential(saved.Username, saved.Token) {
		return "", "", fmt.Errorf("stored local Gitea authorization is invalid")
	}
	return saved.Username, saved.Token, nil
}

func (b *Bridge) ConfigureGiteaAuthorization(_ context.Context, principal, username, token string) error {
	path := b.route(principal).GiteaCredentialFile
	if principal == "" || path == "" || !validSCMCredential(username, token) {
		return fmt.Errorf("invalid local Gitea authorization")
	}
	b.giteaMu.Lock()
	defer b.giteaMu.Unlock()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, _ := json.Marshal(map[string]string{"username": username, "token": token})
	tmp, err := os.CreateTemp(dir, ".gitea-credential-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0o600); err == nil {
		_, err = tmp.Write(raw)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	return err
}

func validSCMCredential(username, token string) bool {
	return len(username) >= 1 && len(username) <= 64 && len(token) >= 8 && len(token) <= 4096 &&
		strings.TrimSpace(username) == username && strings.TrimSpace(token) == token &&
		!strings.ContainsAny(username+token, "\r\n\x00")
}

func (b *Bridge) AuthenticateSCMRuntime(_ context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}

func (b *Bridge) AuthenticateSCMGitTicket(_ context.Context, value string) (SCMGitTicket, bool) {
	ticket, ok := validateSCMGitTicket(value, []byte(b.token), time.Now())
	if !ok || !validBridgePrincipal(ticket.Principal) || (!b.allowMultiPrincipal && (b.runtimePrincipal == "" || ticket.Principal != b.runtimePrincipal)) {
		return SCMGitTicket{}, false
	}
	return ticket, true
}

func validBridgePrincipal(principal string) bool {
	if len(principal) == 0 || len(principal) > 256 {
		return false
	}
	for i := 0; i < len(principal); i++ {
		c := principal[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == ':') {
			return false
		}
	}
	return true
}

// authenticateRuntime reuses the local Bridge bearer token. Single-user local
// topologies bind one explicit principal; shared multi-tenant bridge topologies
// (AUTH_MODE=builtin/oidc) opt in via SetAllowMultiPrincipal(true).
func (b *Bridge) authenticateRuntime(principal, token string) bool {
	if !validBridgePrincipal(principal) || token == "" || len(token) != len(b.token) {
		return false
	}
	if !b.allowMultiPrincipal && (b.runtimePrincipal == "" || principal != b.runtimePrincipal) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(b.token)) == 1
}
func (b *Bridge) AuthenticateBrowserRuntime(ctx context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}
func (b *Bridge) AuthenticateOCRRuntime(ctx context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}
func (b *Bridge) AuthenticateMediaRuntime(ctx context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}
func (b *Bridge) AuthenticateMarkItDownRuntime(ctx context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}
func (b *Bridge) AuthenticateChartRuntime(ctx context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}
func (b *Bridge) AuthenticateQichachaRuntime(ctx context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}
func (b *Bridge) AuthenticateGCXRuntime(ctx context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}
func (b *Bridge) AuthenticateZhihuRuntime(ctx context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}
func (b *Bridge) AuthenticateWeComRuntime(ctx context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}
func (b *Bridge) AuthenticatePluginRuntime(ctx context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}
func (b *Bridge) SetBrowserWorkerEndpoint(raw, token string) error {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Scheme == "" || endpoint.Host == "" || len(token) < 32 {
		return fmt.Errorf("invalid browser worker configuration")
	}
	b.browser, b.browserToken = endpoint, token
	return nil
}
func (b *Bridge) SetXiaohongshuWorkerEndpoint(raw, token string) error {
	if strings.TrimSpace(raw) == "" || len(token) < 32 {
		return fmt.Errorf("invalid xiaohongshu worker configuration")
	}
	b.xhs = xhsworker.NewClient(raw, token, b.client.Timeout)
	return nil
}
func (b *Bridge) SetQichachaWorkerEndpoint(raw, token string) error {
	if strings.TrimSpace(raw) == "" || len(token) < 32 {
		return fmt.Errorf("invalid qichacha worker configuration")
	}
	b.qichacha = toolworker.NewClient(raw, token, b.client.Timeout)
	return nil
}
func (b *Bridge) SetGCXWorkerEndpoint(raw, token string) error {
	if strings.TrimSpace(raw) == "" || len(token) < 32 {
		return fmt.Errorf("invalid gcx worker configuration")
	}
	b.gcx = toolworker.NewClient(raw, token, b.client.Timeout)
	return nil
}
func (b *Bridge) SetWeComWorkerEndpoint(raw, token string) error {
	if strings.TrimSpace(raw) == "" || len(token) < 32 {
		return fmt.Errorf("invalid WeCom worker configuration")
	}
	b.wecom = toolworker.NewClient(raw, token, b.client.Timeout)
	return nil
}
func (b *Bridge) ExecuteQichacha(ctx context.Context, principal string, request toolworker.Request) (toolworker.Result, error) {
	if b.qichacha == nil {
		return toolworker.Result{}, fmt.Errorf("qichacha worker unavailable")
	}
	request.Principal, request.Environment = principal, nil
	return b.qichacha.Execute(ctx, request)
}
func (b *Bridge) ExecuteGCX(ctx context.Context, principal string, request toolworker.Request) (toolworker.Result, error) {
	if b.gcx == nil {
		return toolworker.Result{}, toolworker.ErrUnavailable
	}
	request.Principal, request.Environment = principal, nil
	return b.gcx.Execute(ctx, request)
}
func (b *Bridge) ExecuteWeCom(ctx context.Context, principal string, request toolworker.Request) (toolworker.Result, error) {
	if b.wecom == nil {
		return toolworker.Result{}, fmt.Errorf("WeCom worker unavailable")
	}
	request.Principal, request.Environment = principal, nil
	return b.wecom.Execute(ctx, request)
}
func (b *Bridge) ExecuteWeComFile(ctx context.Context, principal string, request toolworker.FileRequest) (toolworker.Result, error) {
	if b.wecom == nil {
		return toolworker.Result{}, fmt.Errorf("WeCom worker unavailable")
	}
	request.Principal = principal
	return b.wecom.ExecuteFile(ctx, request)
}
func (b *Bridge) ExecuteBrowser(ctx context.Context, _ string, request BrowserRequest) (BrowserResult, error) {
	if b.browser == nil {
		return BrowserResult{}, fmt.Errorf("browser worker is unavailable")
	}
	body, _ := json.Marshal(request)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.browser.String(), bytes.NewReader(body))
	if err != nil {
		return BrowserResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+b.browserToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return BrowserResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return BrowserResult{}, &bridgeStatusError{status: resp.StatusCode}
	}
	var result BrowserResult
	if err = json.NewDecoder(io.LimitReader(resp.Body, 48<<20)).Decode(&result); err != nil {
		return BrowserResult{}, err
	}
	return result, nil
}
func (b *Bridge) SetProjectFilesEndpoint(raw string) error {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Scheme == "" || endpoint.Host == "" {
		return fmt.Errorf("invalid project file browser URL %q", raw)
	}
	b.files = endpoint
	return nil
}
func (b *Bridge) PrepareProjectFiles(ctx context.Context, principal, projectID, projectKey string) error {
	return b.prepareProjectFiles(ctx, principal, projectID, projectKey)
}
func (b *Bridge) ProjectFilesEndpoint(principal string) *url.URL { return b.route(principal).files }

func (b *Bridge) SCMProjectStatus(ctx context.Context, principal, projectKey string) (SCMProjectSettings, error) {
	return b.scmProjectAction(ctx, principal, projectKey, http.MethodGet, "status", nil, "", "", "")
}
func (b *Bridge) ImportSCMProject(ctx context.Context, principal, projectKey, repositoryURL, username, displayName, email string) (SCMProjectSettings, error) {
	return b.scmProjectAction(ctx, principal, projectKey, http.MethodPost, "import", map[string]string{"repositoryUrl": repositoryURL}, username, displayName, email)
}
func (b *Bridge) PullSCMProject(ctx context.Context, principal, projectKey, username, displayName, email string) (SCMProjectSettings, error) {
	return b.scmProjectAction(ctx, principal, projectKey, http.MethodPost, "pull", map[string]string{}, username, displayName, email)
}
func (b *Bridge) PrepareSCMPullRequest(ctx context.Context, principal, projectKey, username, displayName, email string) (SCMProjectSettings, error) {
	return b.scmProjectAction(ctx, principal, projectKey, http.MethodPost, "prepare", map[string]string{}, username, displayName, email)
}
func (b *Bridge) SubmitSCMProject(ctx context.Context, principal, projectKey string, confirmation SCMPullRequestConfirmation, username, displayName, email string) (SCMProjectSettings, error) {
	return b.scmProjectAction(ctx, principal, projectKey, http.MethodPost, "submit", confirmation, username, displayName, email)
}
func (b *Bridge) scmProjectAction(ctx context.Context, principal, projectKey, method, action string, input any, username, displayName, email string) (SCMProjectSettings, error) {
	var body io.Reader
	if input != nil {
		encoded, _ := json.Marshal(input)
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.route(principal).BaseURL+"/v1/projects/"+projectKey+"/scm/"+action, body)
	if err != nil {
		return SCMProjectSettings{}, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	req.Header.Set("X-TuGantry-Username", username)
	setRuntimeIdentityHeaders(ctx, req, username)
	req.Header.Set("X-TuGantry-Display-Name", displayName)
	req.Header.Set("X-TuGantry-Email", email)
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return SCMProjectSettings{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return SCMProjectSettings{}, ErrRuntimeBusy
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&failure)
		if failure.Error != "" {
			return SCMProjectSettings{}, errors.New(failure.Error)
		}
		return SCMProjectSettings{}, &bridgeStatusError{status: resp.StatusCode}
	}
	var result SCMProjectSettings
	if err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil {
		return SCMProjectSettings{}, err
	}
	return result, nil
}
func (b *Bridge) Model(context.Context, string) (ModelSettings, error) {
	return ModelSettings{Configured: true, ModelID: "bridge-managed"}, nil
}
func (b *Bridge) ConfigureModel(context.Context, string, ModelConfig) error {
	return fmt.Errorf("static bridge model is managed by its runtime")
}

// ConfigureSystemLLM pushes platform LLM credentials and model routing to the active runtime bridge.
func (b *Bridge) ConfigureSystemLLM(ctx context.Context, cfg SystemLLMConfig) error {
	payload, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	targets := make([]string, 0, 1+len(b.routes))
	seen := map[string]bool{}
	if b.base != "" {
		targets = append(targets, b.base)
		seen[b.base] = true
	}
	for _, route := range b.routes {
		if route.BaseURL != "" && !seen[route.BaseURL] {
			seen[route.BaseURL] = true
			targets = append(targets, route.BaseURL)
		}
	}
	if len(targets) == 0 {
		return errors.New("bridge runtime endpoint unavailable")
	}
	for _, baseURL := range targets {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/llm-config", bytes.NewReader(payload))
		if reqErr != nil {
			return reqErr
		}
		req.Header.Set("Authorization", "Bearer "+b.token)
		if b.runtimePrincipal != "" {
			req.Header.Set("X-TuGantry-Principal", b.runtimePrincipal)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, doErr := b.client.Do(req)
		if doErr != nil {
			return doErr
		}
		var pushErr error
		func() {
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				var failure struct {
					Error string `json:"error"`
				}
				_ = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&failure)
				if failure.Error != "" {
					pushErr = errors.New(failure.Error)
				} else {
					pushErr = &bridgeStatusError{status: resp.StatusCode}
				}
			}
		}()
		if pushErr != nil {
			return pushErr
		}
	}
	return nil
}
func (b *Bridge) Health(ctx context.Context) error {
	bases := map[string]bool{b.base: true}
	for _, route := range b.routes {
		bases[route.BaseURL] = true
	}
	for base := range bases {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/readyz", nil)
		resp, e := b.client.Do(req)
		if e != nil {
			return e
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("bridge ready status %d", resp.StatusCode)
		}
	}
	return nil
}

func (b *Bridge) RuntimeEngineState(ctx context.Context) (RuntimeEngineState, error) {
	var state RuntimeEngineState
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.base+"/readyz", nil)
	if err != nil {
		return state, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	resp, err := b.client.Do(req)
	if err != nil {
		return state, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return state, &bridgeStatusError{status: resp.StatusCode}
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&state); err != nil {
		return state, fmt.Errorf("decode runtime engine state: %w", err)
	}
	if (state.Engine != "pi" && state.Engine != "codex") || state.Active < 0 || state.Queued < 0 {
		return RuntimeEngineState{}, errors.New("invalid runtime engine state")
	}
	return state, nil
}

// RuntimeEngine reports the engine that is actually running behind the local
// bridge. Unlike Kubernetes mode, bridge mode cannot replace its own Runtime
// container, so the persisted employee preference is not authoritative here.
func (b *Bridge) RuntimeEngine(ctx context.Context, _ string) (string, error) {
	state, err := b.RuntimeEngineState(ctx)
	if err != nil {
		return "", err
	}
	return state.Engine, nil
}

// SwitchRuntimeEngine only accepts the engine already provided by the local
// bridge. Changing Pi/Codex locally requires rebuilding the Compose Runtime;
// pretending that the switch succeeded leaves the UI and the real container
// on different engines and makes compatible history look unavailable.
func (b *Bridge) SwitchRuntimeEngine(ctx context.Context, _ string, engine string) error {
	if engine != "pi" && engine != "codex" {
		return ErrRuntimeEngineMismatch
	}
	state, err := b.RuntimeEngineState(ctx)
	if err != nil {
		return err
	}
	if state.Active > 0 || state.Queued > 0 {
		return ErrRuntimeBusy
	}
	if state.Engine != engine {
		return ErrRuntimeEngineMismatch
	}
	return nil
}

func (b *Bridge) SetPlugins(reg *plugins.Registry, internalBackendBaseURL string) {
	b.pluginSyncMu.Lock()
	defer b.pluginSyncMu.Unlock()
	b.plugins = reg
	base := strings.TrimRight(strings.TrimSpace(internalBackendBaseURL), "/")
	if base != "" {
		b.pluginBackendURL = base + "/internal/v1/plugins"
	} else {
		b.pluginBackendURL = ""
	}
	b.syncedPluginsFor = make(map[string]bool)
}

// SyncPluginSpecs pushes full active plugin specs (including hydrated SKILL.md and
// skillFiles) to a runtime Pod without altering its pre-provisioned runtime tokens.
func (b *Bridge) SyncPluginSpecs(ctx context.Context, principal string, reg *plugins.Registry) error {
	if reg == nil || reg.Count() == 0 {
		return nil
	}
	payload := map[string]any{
		"plugins":   reg.ActiveSpecs(),
		"principal": principal,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.route(principal).BaseURL+"/v1/plugins", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &bridgeStatusError{status: resp.StatusCode}
	}
	return nil
}

func (b *Bridge) syncPlugins(ctx context.Context, principal string) error {
	if b.plugins == nil || b.plugins.Count() == 0 {
		return nil
	}
	syncKey := principal + "|" + b.route(principal).BaseURL
	b.pluginSyncMu.Lock()
	alreadySynced := b.syncedPluginsFor[syncKey]
	b.pluginSyncMu.Unlock()
	if alreadySynced {
		return nil
	}
	payload := map[string]any{
		"plugins":          b.plugins.ActiveSpecs(),
		"pluginBackendUrl": b.pluginBackendURL,
		"principal":        principal,
	}
	if tokensRaw := b.plugins.PrincipalTokensJSON(b.token, principal); tokensRaw != "" {
		var tokenMap map[string]string
		if json.Unmarshal([]byte(tokensRaw), &tokenMap) == nil {
			payload["tokens"] = tokenMap
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.route(principal).BaseURL+"/v1/plugins", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &bridgeStatusError{status: resp.StatusCode}
	}
	b.pluginSyncMu.Lock()
	if b.syncedPluginsFor == nil {
		b.syncedPluginsFor = make(map[string]bool)
	}
	b.syncedPluginsFor[syncKey] = true
	b.pluginSyncMu.Unlock()
	return nil
}

func (b *Bridge) Skills(ctx context.Context, principal, modelID string) ([]Skill, error) {
	if b.plugins != nil && b.plugins.Count() > 0 {
		_ = b.syncPlugins(ctx, principal)
	}
	endpoint, err := url.Parse(b.route(principal).BaseURL + "/v1/skills")
	if err != nil {
		return nil, err
	}
	query := endpoint.Query()
	query.Set("modelId", modelID)
	endpoint.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, "")
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusBadRequest {
			var reason struct{ Error string }
			if json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&reason) == nil && reason.Error == "invalid_model_id" {
				if workspace.IsOpenAIModel(modelID) {
					return nil, ErrPersonalModelUnsupported
				}
				return nil, ErrInvalidModelID
			}
		}
		return nil, &bridgeStatusError{status: resp.StatusCode}
	}
	var result struct {
		Skills []Skill `json:"skills"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode bridge skills: %w", err)
	}
	return result.Skills, nil
}
func (b *Bridge) WorkspaceStorageSummary(ctx context.Context, principal string) (WorkspaceStorageSummary, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.route(principal).BaseURL+"/v1/workspace/storage-summary", nil)
	if err != nil {
		return WorkspaceStorageSummary{}, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, "")
	resp, err := b.client.Do(req)
	if err != nil {
		return WorkspaceStorageSummary{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return WorkspaceStorageSummary{Available: false, State: "upgrade_required"}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return WorkspaceStorageSummary{}, decodeBridgeError(resp)
	}
	var result WorkspaceStorageSummary
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result); err != nil {
		return WorkspaceStorageSummary{}, fmt.Errorf("decode workspace storage summary: %w", err)
	}
	if result.UsedBytes < 0 || result.AvailableBytes < 0 || result.TotalBytes <= 0 {
		return WorkspaceStorageSummary{}, errors.New("invalid workspace storage summary")
	}
	result.Available = true
	return result, nil
}
func (b *Bridge) WorkspaceUsage(ctx context.Context, principal string) (WorkspaceUsage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.route(principal).BaseURL+"/v1/workspace/usage", nil)
	if err != nil {
		return WorkspaceUsage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, "")
	resp, err := b.client.Do(req)
	if err != nil {
		return WorkspaceUsage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return WorkspaceUsage{}, decodeBridgeError(resp)
	}
	var result WorkspaceUsage
	if err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil {
		return WorkspaceUsage{}, fmt.Errorf("decode workspace usage: %w", err)
	}
	if result.UsedBytes < 0 || result.DevelopmentCacheBytes < 0 || result.DevelopmentCacheBytes > result.UsedBytes || result.TotalBytes <= 0 {
		return WorkspaceUsage{}, errors.New("invalid workspace usage")
	}
	return result, nil
}
func (b *Bridge) ClearDevelopmentCache(ctx context.Context, principal string) (WorkspaceUsage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.route(principal).BaseURL+"/v1/workspace/development-cache/clear", nil)
	if err != nil {
		return WorkspaceUsage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, "")
	resp, err := b.client.Do(req)
	if err != nil {
		return WorkspaceUsage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return WorkspaceUsage{}, ErrRuntimeBusy
	}
	if resp.StatusCode != http.StatusOK {
		return WorkspaceUsage{}, decodeBridgeError(resp)
	}
	var result WorkspaceUsage
	if err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil {
		return WorkspaceUsage{}, fmt.Errorf("decode workspace usage after development cache cleanup: %w", err)
	}
	if result.UsedBytes < 0 || result.DevelopmentCacheBytes != 0 || result.TotalBytes <= 0 {
		return WorkspaceUsage{}, errors.New("invalid workspace usage after development cache cleanup")
	}
	return result, nil
}
func (b *Bridge) Prompt(ctx context.Context, principal, prompt string, emit func(Event) error) error {
	return b.prompt(ctx, "/v1/prompt", principal, "", nil, nil, prompt, false, principal, "", "", "owner_normal", observability.FromContext(ctx).TraceID, "", 0, emit)
}

func (b *Bridge) prepareProjectFiles(ctx context.Context, principal, projectID, projectKey string) error {
	body, _ := json.Marshal(map[string]string{"projectId": projectID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.route(principal).BaseURL+"/v1/projects/"+projectKey+"/files/prepare", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, "")
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return decodeBridgeError(resp)
	}
	return nil
}
func (b *Bridge) PromptTask(ctx context.Context, principal string, task TaskRef, prompt string, emit func(Event) error) error {
	return b.promptTask(ctx, principal, task, prompt, false, emit)
}
func (b *Bridge) ReplaceLatestTask(ctx context.Context, principal string, task TaskRef, prompt string, emit func(Event) error) error {
	return b.promptTask(ctx, principal, task, prompt, true, emit)
}
func (b *Bridge) AbortTask(ctx context.Context, principal string, task TaskRef) error {
	path := "/v1/projects/" + task.ProjectKey + "/tasks/" + task.Key + "/abort"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.route(principal).BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, task.OwnerUsername)
	req.Header.Set("X-TuGantry-Legacy-Task-ID", task.LegacyID)
	setTraceHeader(req, task.TraceID, ctx)
	req.Header.Set(observability.TaskHeader, task.LegacyID)
	req.Header.Set(observability.RunHeader, task.RunID)
	observability.InjectHTTP(req)
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusAccepted:
		return nil
	case http.StatusOK:
		return ErrTaskRunFinished
	case http.StatusConflict:
		return ErrTaskNotRunning
	default:
		return &bridgeStatusError{status: resp.StatusCode}
	}
}
func (b *Bridge) SteerTask(ctx context.Context, principal string, task TaskRef, guidanceID, message string) error {
	attachmentIDs := make([]string, 0, len(task.Attachments))
	for _, attachment := range task.Attachments {
		attachmentIDs = append(attachmentIDs, attachment.ID)
	}
	body, _ := json.Marshal(map[string]any{
		"guidanceId": guidanceID, "message": message, "attachmentIds": attachmentIDs,
		"actorUsername": task.ActorUsername,
	})
	path := "/v1/projects/" + task.ProjectKey + "/tasks/" + task.Key + "/steer"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.route(principal).BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, task.OwnerUsername)
	req.Header.Set("X-TuGantry-Legacy-Task-ID", task.LegacyID)
	req.Header.Set(observability.TaskHeader, task.LegacyID)
	req.Header.Set(observability.RunHeader, task.RunID)
	observability.InjectHTTP(req)
	// Runtime may defer steering until the currently executing tool finishes.
	// Keep the caller context as the cancellation boundary, but do not apply the
	// ordinary short control-plane timeout while waiting at that safe boundary.
	resp, err := b.streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusConflict:
		return ErrTaskNotRunning
	default:
		return decodeBridgeError(resp)
	}
}
func (b *Bridge) ResumeTask(ctx context.Context, principal string, task TaskRef, emit func(Event) error) error {
	if task.RunID == "" {
		return errors.New("run id is required")
	}
	if err := emit(Event{Type: "stream_capability", Data: map[string]bool{"resumable": true}}); err != nil {
		return err
	}
	path := "/v1/projects/" + task.ProjectKey + "/tasks/" + task.Key + "/turns/" + task.RunID + "/events?after=" + fmt.Sprintf("%d", task.AfterSequence)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.route(principal).BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, task.OwnerUsername)
	req.Header.Set("X-TuGantry-Legacy-Task-ID", task.LegacyID)
	setTraceHeader(req, task.TraceID, ctx)
	req.Header.Set(observability.TaskHeader, task.LegacyID)
	req.Header.Set(observability.RunHeader, task.RunID)
	observability.InjectHTTP(req)
	resp, err := b.streamClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRuntimeStreamInterrupted, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %w", ErrRuntimeStreamInterrupted, &bridgeStatusError{status: resp.StatusCode})
	}
	if err = scanBridgeEvents(resp.Body, emit); err != nil {
		return fmt.Errorf("%w: %w", ErrRuntimeStreamInterrupted, err)
	}
	return nil
}
func (b *Bridge) promptTask(ctx context.Context, principal string, task TaskRef, prompt string, replaceLatest bool, emit func(Event) error) error {
	actor := task.Actor
	if actor == "" {
		actor = principal
	}
	profile := task.ExecutionProfile
	if profile == "" {
		profile = "owner_normal"
	}
	err := b.prompt(ctx, "/v1/projects/"+task.ProjectKey+"/tasks/"+task.Key+"/turns", principal, task.LegacyID, task.DisabledSkills, task.Attachments, prompt, replaceLatest, actor, task.ActorUsername, task.OwnerUsername, profile, task.TraceID, task.RunID, task.AfterSequence, emit)
	if isBridgeStatus(err, http.StatusNotFound) {
		err = b.prompt(ctx, "/v1/tasks/"+task.Key+"/turns", principal, task.LegacyID, task.DisabledSkills, task.Attachments, prompt, replaceLatest, actor, task.ActorUsername, task.OwnerUsername, profile, task.TraceID, task.RunID, task.AfterSequence, emit)
	}
	if isBridgeStatus(err, http.StatusNotFound) && task.LegacyID != "" {
		return b.prompt(ctx, "/v1/tasks/"+task.LegacyID+"/turns", principal, "", task.DisabledSkills, task.Attachments, prompt, replaceLatest, actor, task.ActorUsername, task.OwnerUsername, profile, task.TraceID, task.RunID, task.AfterSequence, emit)
	}
	return err
}
func (b *Bridge) prompt(ctx context.Context, path, principal, legacyTaskID string, disabledSkills []string, attachments []Attachment, prompt string, replaceLatest bool, actor, actorUsername, ownerUsername, executionProfile, traceID, runID string, after int64, emit func(Event) error) (returnErr error) {
	if runID == "" {
		raw := make([]byte, 16)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		runID = hex.EncodeToString(raw)
	}
	attachmentIDs := make([]string, 0)
	// Attachment IDs are scoped to the task route and resolved again by the
	// Runtime. Browser-provided paths never cross this boundary.
	for _, attachment := range attachments {
		attachmentIDs = append(attachmentIDs, attachment.ID)
	}
	if !observability.ValidTraceID(traceID) {
		traceID = observability.FromContext(ctx).TraceID
	}
	if !observability.ValidTraceID(traceID) {
		traceID = observability.NewTraceID()
	}
	ctx = observability.WithCorrelation(ctx, observability.Correlation{
		TraceID: traceID,
		TaskID:  legacyTaskID,
		RunID:   runID,
	})
	ctx, dispatchSpan := observability.StartSpan(ctx, "runtime.dispatch",
		attribute.String("rpc.system", "tugantry-runtime"),
	)
	defer func() { observability.EndSpan(dispatchSpan, returnErr) }()
	if b.plugins != nil && b.plugins.Count() > 0 {
		_ = b.syncPlugins(ctx, principal)
	}
	body, _ := json.Marshal(map[string]any{"principal": principal, "actor": actor, "actorUsername": actorUsername, "executionProfile": executionProfile, "message": prompt, "replaceLatest": replaceLatest, "attachmentIds": attachmentIDs, "traceId": traceID, "runId": runID})
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, b.route(principal).BaseURL+path, bytes.NewReader(body))
	if e != nil {
		return e
	}
	if err := b.personalModelHeaders(ctx, principal, req); err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	if b.plugins != nil && b.plugins.Count() > 0 {
		if tokensRaw := b.plugins.PrincipalTokensJSON(b.token, principal); tokensRaw != "" {
			req.Header.Set("X-TuGantry-Plugin-Tokens", tokensRaw)
		}
	}
	setRuntimeIdentityHeaders(ctx, req, ownerUsername)
	req.Header.Set(observability.TraceHeader, traceID)
	req.Header.Set(observability.TaskHeader, legacyTaskID)
	req.Header.Set(observability.RunHeader, runID)
	observability.InjectHTTP(req)
	if len(disabledSkills) > 0 {
		req.Header.Set("X-TuGantry-Disabled-Skills", strings.Join(disabledSkills, ","))
	}
	if legacyTaskID != "" {
		req.Header.Set("X-TuGantry-Legacy-Task-ID", legacyTaskID)
	}
	resp, e := b.streamClient.Do(req)
	if e != nil {
		return e
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusConflict {
			return ErrRuntimeBusy
		}
		return decodeBridgeError(resp)
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		defer resp.Body.Close()
		if err := emit(Event{Type: "stream_capability", Data: map[string]bool{"resumable": false}}); err != nil {
			return err
		}
		return scanBridgeEvents(resp.Body, emit)
	}
	resp.Body.Close()
	if err := emit(Event{Type: "stream_capability", Data: map[string]bool{"resumable": true}}); err != nil {
		return err
	}
	eventsURL := b.route(principal).BaseURL + path + "/" + runID + "/events?after=" + fmt.Sprintf("%d", after)
	eventsReq, e := http.NewRequestWithContext(ctx, http.MethodGet, eventsURL, nil)
	if e != nil {
		return e
	}
	eventsReq.Header.Set("Authorization", "Bearer "+b.token)
	eventsReq.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, eventsReq, ownerUsername)
	eventsReq.Header.Set(observability.TraceHeader, traceID)
	eventsReq.Header.Set(observability.TaskHeader, legacyTaskID)
	eventsReq.Header.Set(observability.RunHeader, runID)
	observability.InjectHTTP(eventsReq)
	if legacyTaskID != "" {
		eventsReq.Header.Set("X-TuGantry-Legacy-Task-ID", legacyTaskID)
	}
	resp, e = b.streamClient.Do(eventsReq)
	if e != nil {
		return fmt.Errorf("%w: %w", ErrRuntimeStreamInterrupted, e)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %w", ErrRuntimeStreamInterrupted, &bridgeStatusError{status: resp.StatusCode})
	}
	if e = scanBridgeEvents(resp.Body, emit); e != nil {
		return fmt.Errorf("%w: %w", ErrRuntimeStreamInterrupted, e)
	}
	return nil
}

func setTraceHeader(req *http.Request, traceID string, ctx context.Context) {
	if !observability.ValidTraceID(traceID) {
		traceID = observability.FromContext(ctx).TraceID
	}
	if observability.ValidTraceID(traceID) {
		req.Header.Set(observability.TraceHeader, traceID)
	}
}

func setRuntimeIdentityHeaders(ctx context.Context, req *http.Request, ownerUsername string) {
	username := observability.FromContext(ctx).Username
	if observability.ValidDomainUsername(username) {
		req.Header.Set("X-TuGantry-Domain-Username", username)
	}
	if observability.ValidDomainUsername(ownerUsername) {
		req.Header.Set("X-TuGantry-Owner-Username", ownerUsername)
	}
}

func scanBridgeEvents(body io.Reader, emit func(Event) error) error {
	s := bufio.NewScanner(body)
	buf := make([]byte, 64*1024)
	s.Buffer(buf, 1024*1024)
	for s.Scan() {
		var event Event
		if err := json.Unmarshal(s.Bytes(), &event); err != nil {
			return fmt.Errorf("decode bridge event: %w", err)
		}
		if err := emit(event); err != nil {
			return err
		}
	}
	return s.Err()
}

func (b *Bridge) CreateTaskAttachment(ctx context.Context, principal string, task TaskRef, metadata Attachment, data []byte) (Attachment, error) {
	body, _ := json.Marshal(map[string]any{
		"name": metadata.Name, "mimeType": metadata.MIMEType, "width": metadata.Width, "height": metadata.Height,
		"data": base64.StdEncoding.EncodeToString(data),
	})
	var result Attachment
	err := b.attachmentRequest(ctx, principal, task, http.MethodPost, "", bytes.NewReader(body), &result, false)
	return result, err
}

func (b *Bridge) TaskAttachment(ctx context.Context, principal string, task TaskRef, attachmentID string, includeData bool) (AttachmentContent, error) {
	var result AttachmentContent
	err := b.attachmentRequest(ctx, principal, task, http.MethodGet, attachmentID, nil, &result, includeData)
	return result, err
}

func (b *Bridge) DeleteTaskAttachment(ctx context.Context, principal string, task TaskRef, attachmentID string) error {
	return b.attachmentRequest(ctx, principal, task, http.MethodDelete, attachmentID, nil, nil, false)
}

func (b *Bridge) attachmentRequest(ctx context.Context, principal string, task TaskRef, method, attachmentID string, body io.Reader, out any, binary bool) error {
	path := "/v1/projects/" + task.ProjectKey + "/tasks/" + task.Key + "/attachments"
	if attachmentID != "" {
		path += "/" + attachmentID
	}
	if method == http.MethodGet && !binary {
		path += "?metadata=1"
	}
	req, err := http.NewRequestWithContext(ctx, method, b.route(principal).BaseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, task.OwnerUsername)
	req.Header.Set("X-TuGantry-Legacy-Task-ID", task.LegacyID)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return decodeBridgeError(resp)
	}
	if out == nil {
		return nil
	}
	if binary {
		content, ok := out.(*AttachmentContent)
		if !ok {
			return errors.New("invalid attachment response target")
		}
		content.Attachment = Attachment{ID: attachmentID, MIMEType: resp.Header.Get("Content-Type")}
		limit := attachmentpolicy.MaxDocumentBytes()
		if content.MIMEType == "image/png" || content.MIMEType == "image/jpeg" {
			limit = attachmentpolicy.MaxImageBytes()
		}
		content.Data, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if int64(len(content.Data)) > limit {
			return errors.New("attachment response too large")
		}
		content.Size = int64(len(content.Data))
		return err
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(out)
}

func (b *Bridge) TaskHistory(ctx context.Context, principal string, task TaskRef) (HistoryPage, error) {
	page, err := b.taskHistory(ctx, principal, "/v1/projects/"+task.ProjectKey+"/tasks/"+task.Key+"/history", task.LegacyID, task.OwnerUsername, task.HistoryBefore, task.HistoryPaginated, task.HistoryFormat, task.HistoryDetail, task.HistoryLegacyStrict, task.HistoryPreferV3, task.HistorySection)
	if isBridgeStatus(err, http.StatusNotFound) {
		page, err = b.taskHistory(ctx, principal, "/v1/tasks/"+task.Key+"/history", task.LegacyID, task.OwnerUsername, task.HistoryBefore, task.HistoryPaginated, task.HistoryFormat, task.HistoryDetail, task.HistoryLegacyStrict, task.HistoryPreferV3, task.HistorySection)
	}
	if isBridgeStatus(err, http.StatusNotFound) && task.LegacyID != "" {
		return b.taskHistory(ctx, principal, "/v1/tasks/"+task.LegacyID+"/history", "", task.OwnerUsername, task.HistoryBefore, task.HistoryPaginated, task.HistoryFormat, task.HistoryDetail, task.HistoryLegacyStrict, task.HistoryPreferV3, task.HistorySection)
	}
	return page, err
}

func (b *Bridge) AppendTaskMemberMessage(ctx context.Context, principal string, task TaskRef, actorUsername, message string) (HistoryTurn, error) {
	body, err := json.Marshal(map[string]string{"actorUsername": actorUsername, "message": message})
	if err != nil {
		return HistoryTurn{}, err
	}
	paths := []string{"/v1/projects/" + task.ProjectKey + "/tasks/" + task.Key + "/member-messages"}
	var result HistoryTurn
	for _, path := range paths {
		req, requestErr := http.NewRequestWithContext(ctx, http.MethodPost, b.route(principal).BaseURL+path, bytes.NewReader(body))
		if requestErr != nil {
			return HistoryTurn{}, requestErr
		}
		req.Header.Set("Authorization", "Bearer "+b.token)
		req.Header.Set("X-TuGantry-Principal", principal)
		setRuntimeIdentityHeaders(ctx, req, task.OwnerUsername)
		req.Header.Set("Content-Type", "application/json")
		if task.LegacyID != "" {
			req.Header.Set("X-TuGantry-Legacy-Task-ID", task.LegacyID)
		}
		resp, requestErr := b.client.Do(req)
		if requestErr != nil {
			return HistoryTurn{}, requestErr
		}
		if resp.StatusCode == http.StatusCreated {
			requestErr = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result)
			resp.Body.Close()
			if requestErr != nil {
				return HistoryTurn{}, fmt.Errorf("decode bridge member message: %w", requestErr)
			}
			return result, nil
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			return HistoryTurn{}, &bridgeStatusError{status: resp.StatusCode}
		}
	}
	return HistoryTurn{}, &bridgeStatusError{status: http.StatusNotFound}
}

func (b *Bridge) ArchiveTask(ctx context.Context, principal string, task TaskRef) error {
	return b.taskAction(ctx, principal, task, "archive")
}

func (b *Bridge) RestoreTask(ctx context.Context, principal string, task TaskRef) error {
	return b.taskAction(ctx, principal, task, "restore")
}

func (b *Bridge) taskAction(ctx context.Context, principal string, task TaskRef, action string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.route(principal).BaseURL+"/v1/projects/"+task.ProjectKey+"/tasks/"+task.Key+"/"+action, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, task.OwnerUsername)
	if task.LegacyID != "" {
		req.Header.Set("X-TuGantry-Legacy-Task-ID", task.LegacyID)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return ErrRuntimeBusy
	}
	if resp.StatusCode != http.StatusOK {
		return decodeBridgeError(resp)
	}
	return nil
}

func (b *Bridge) taskHistory(ctx context.Context, principal, path, legacyTaskID, ownerUsername, before string, paginated bool, format int, detail, legacyStrict, preferV3 bool, section string) (HistoryPage, error) {
	if paginated {
		path += "?limit=6"
		if format >= 2 {
			path += fmt.Sprintf("&format=cursor-v%d", format)
			if preferV3 {
				path += "&prefer=cursor-v3"
			}
			if section != "" {
				path += "&section=" + url.QueryEscape(section)
			}
			if detail {
				path += "&detail=1"
			}
		} else if legacyStrict {
			path += "&requireComplete=1"
		}
		if before != "" {
			path += "&before=" + url.QueryEscape(before)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.route(principal).BaseURL+path, nil)
	if err != nil {
		return HistoryPage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, ownerUsername)
	if legacyTaskID != "" {
		req.Header.Set("X-TuGantry-Legacy-Task-ID", legacyTaskID)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return HistoryPage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		if resp.StatusCode == http.StatusBadRequest {
			var result struct {
				Error string `json:"error"`
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result) == nil && result.Error == "invalid_history_cursor" {
				return HistoryPage{}, ErrInvalidHistoryCursor
			}
		}
		if resp.StatusCode == http.StatusConflict {
			var result struct {
				Error string `json:"error"`
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result) == nil {
				switch result.Error {
				case "runtime_engine_mismatch":
					return HistoryPage{}, ErrRuntimeEngineMismatch
				case "history_snapshot_expired":
					return HistoryPage{}, ErrHistorySnapshotChanged
				case "history_runtime_update_required":
					return HistoryPage{}, ErrHistoryRuntimeUpdateRequired
				}
			}
		}
		if resp.StatusCode == http.StatusServiceUnavailable {
			var result struct {
				Error string `json:"error"`
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result) == nil && result.Error == "history_incomplete" {
				return HistoryPage{}, ErrHistoryIncomplete
			}
		}
		return HistoryPage{}, &bridgeStatusError{status: resp.StatusCode}
	}
	var result HistoryPage
	if err := json.NewDecoder(io.LimitReader(resp.Body, 20<<20)).Decode(&result); err != nil {
		return HistoryPage{}, fmt.Errorf("decode bridge history: %w", err)
	}
	if format >= 2 {
		if (result.FormatVersion == format || preferV3 && result.FormatVersion == 3) && result.Pagination == fmt.Sprintf("cursor-v%d", result.FormatVersion) {
			if result.State != "ready" && result.State != "empty" && result.State != "indexing" {
				return HistoryPage{}, errors.New("invalid history state")
			}
			if (result.State == "ready" && len(result.Turns) == 0) || (result.State != "ready" && len(result.Turns) != 0) {
				return HistoryPage{}, errors.New("invalid history state")
			}
			return result, nil
		}
		return HistoryPage{}, ErrHistoryRuntimeUpdateRequired
	}
	if paginated && result.Pagination != historyPagination {
		return PaginateHistory(result.Turns, before)
	}
	return result, nil
}

type navigationTask struct {
	ObjectType      string `json:"objectType,omitempty"`
	ObjectID        string `json:"objectId,omitempty"`
	ID              string `json:"id"`
	Key             string `json:"key"`
	ProjectID       string `json:"projectId"`
	ProjectKey      string `json:"projectKey"`
	Name            string `json:"name"`
	Engine          string `json:"engine"`
	ModelID         string `json:"modelId"`
	ReasoningEffort string `json:"reasoningEffort"`
	CreatedAt       string `json:"createdAt"`
	ArchivedAt      string `json:"archivedAt"`
	ProjectName     string `json:"projectName"`
	ProjectArchived bool   `json:"projectArchived"`
}

type navigationProject struct {
	ID                 string           `json:"id"`
	Key                string           `json:"key"`
	Name               string           `json:"name"`
	HasBBT2Repository  bool             `json:"hasBBT2Repository"`
	RepositoryProvider string           `json:"repositoryProvider,omitempty"`
	CreatedAt          string           `json:"createdAt"`
	ArchivedAt         string           `json:"archivedAt"`
	Tasks              []navigationTask `json:"tasks"`
}

func toWorkspaceTask(task navigationTask) workspace.Task {
	engine := task.Engine
	if engine == "" {
		engine = "pi"
	}
	modelID := task.ModelID
	if modelID == "" {
		modelID = workspace.DefaultModelID
	}
	reasoningEffort := task.ReasoningEffort
	if reasoningEffort == "" {
		reasoningEffort = workspace.DefaultReasoningEffort
		if workspace.IsOpenAIModel(modelID) {
			reasoningEffort = "medium"
		}
	}
	return workspace.Task{ObjectType: task.ObjectType, ObjectID: task.ObjectID, ID: task.ID, Key: task.Key, ProjectID: task.ProjectID, ProjectKey: task.ProjectKey, Name: task.Name, Engine: engine, ModelID: modelID, ReasoningEffort: reasoningEffort, CreatedAt: task.CreatedAt}
}

func toWorkspaceProject(project navigationProject) workspace.Project {
	result := workspace.Project{ID: project.ID, Key: project.Key, Name: project.Name, HasBBT2Repository: project.HasBBT2Repository, RepositoryProvider: project.RepositoryProvider, Tasks: make([]workspace.Task, 0, len(project.Tasks))}
	for _, task := range project.Tasks {
		result.Tasks = append(result.Tasks, toWorkspaceTask(task))
	}
	return result
}

func toWorkspaceArchivedProject(project navigationProject) workspace.ArchivedProject {
	return workspace.ArchivedProject{Project: toWorkspaceProject(project), ArchivedAt: project.ArchivedAt}
}

func toWorkspaceArchived(task navigationTask) workspace.ArchivedTask {
	return workspace.ArchivedTask{Task: toWorkspaceTask(task), ProjectName: task.ProjectName, ArchivedAt: task.ArchivedAt, ProjectArchived: task.ProjectArchived}
}

func (b *Bridge) navigation(ctx context.Context, principal, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.route(principal).BaseURL+path, body)
	if err != nil {
		return err
	}
	if !IsAttachmentQuery(ctx) {
		if err := b.personalModelHeaders(ctx, principal, req); err != nil {
			return err
		}
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	setRuntimeIdentityHeaders(ctx, req, "")
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return sql.ErrNoRows
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if model := req.Header.Get("X-TuGantry-OpenAI-Model"); model != "" && resp.StatusCode == http.StatusBadRequest &&
			((method == http.MethodGet && path == "/v1/navigation") || (method == http.MethodPost && path == "/v1/navigation/migrate")) {
			// Older bridges mask navigation errors; confirm using their read-only model-specific skills endpoint.
			if _, probeErr := b.Skills(ctx, principal, model); errors.Is(probeErr, ErrPersonalModelUnsupported) {
				return ErrPersonalModelUnsupported
			}
		}
		return &bridgeStatusError{status: resp.StatusCode}
	}
	if output == nil {
		return nil
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(output); err != nil {
		return fmt.Errorf("decode navigation response: %w", err)
	}
	return nil
}

func (b *Bridge) MigrateNavigation(ctx context.Context, principal string, snapshot workspace.NavigationSnapshot) error {
	var result struct {
		SchemaVersion int    `json:"schemaVersion"`
		Integrity     string `json:"integrity"`
		Projects      int    `json:"projects"`
		Tasks         int    `json:"tasks"`
		ArchivedTasks int    `json:"archivedTasks"`
	}
	if err := b.navigation(ctx, principal, http.MethodPost, "/v1/navigation/migrate", snapshot, &result); err != nil {
		return err
	}
	expectedTasks := 0
	for _, project := range snapshot.Projects {
		expectedTasks += len(project.Tasks)
	}
	if result.SchemaVersion != 3 || result.Integrity != "ok" || result.Projects < len(snapshot.Projects) || result.Tasks < expectedTasks || result.ArchivedTasks < len(snapshot.ArchivedTasks) {
		return errors.New("navigation migration verification failed")
	}
	return nil
}

func (b *Bridge) List(ctx context.Context, principal string) ([]workspace.Project, error) {
	var response struct {
		Projects []navigationProject `json:"projects"`
	}
	if err := b.navigation(ctx, principal, http.MethodGet, "/v1/navigation", nil, &response); err != nil {
		return nil, err
	}
	projects := make([]workspace.Project, 0, len(response.Projects))
	for _, project := range response.Projects {
		projects = append(projects, toWorkspaceProject(project))
	}
	return projects, nil
}

func (b *Bridge) CreateProject(ctx context.Context, principal, name string) (workspace.Project, error) {
	return b.CreateProjectWithEngine(ctx, principal, name, "pi")
}

func (b *Bridge) CreateProjectWithEngine(ctx context.Context, principal, name, engine string) (workspace.Project, error) {
	return b.CreateProjectWithRuntime(ctx, principal, name, engine, workspace.DefaultModelID)
}

func (b *Bridge) CreateProjectWithRuntime(ctx context.Context, principal, name, engine, modelID string) (workspace.Project, error) {
	var project navigationProject
	err := b.navigation(ctx, principal, http.MethodPost, "/v1/navigation/projects", map[string]string{"name": name, "engine": engine, "modelId": modelID, "reasoningEffort": workspace.CreationReasoning(ctx, modelID)}, &project)
	return toWorkspaceProject(project), err
}

func (b *Bridge) ResolveProject(ctx context.Context, principal, projectID string) (workspace.Project, error) {
	var project navigationProject
	err := b.navigation(ctx, principal, http.MethodGet, "/v1/navigation/projects/"+projectID, nil, &project)
	return toWorkspaceProject(project), err
}

func (b *Bridge) RenameProject(ctx context.Context, principal, projectID, name string) (workspace.Project, error) {
	var project navigationProject
	err := b.navigation(ctx, principal, http.MethodPatch, "/v1/navigation/projects/"+projectID, map[string]string{"name": name}, &project)
	return toWorkspaceProject(project), err
}

func (b *Bridge) CreateTask(ctx context.Context, principal, projectID, name string) (workspace.Task, error) {
	return b.CreateTaskWithEngine(ctx, principal, projectID, name, "pi")
}

func (b *Bridge) CreateTaskWithEngine(ctx context.Context, principal, projectID, name, engine string) (workspace.Task, error) {
	return b.CreateTaskWithRuntime(ctx, principal, projectID, name, engine, workspace.DefaultModelID)
}

func (b *Bridge) CreateTaskWithRuntime(ctx context.Context, principal, projectID, name, engine, modelID string) (workspace.Task, error) {
	var task navigationTask
	o := workspace.CreationTaskObject(ctx)
	err := b.navigation(ctx, principal, http.MethodPost, "/v1/navigation/projects/"+projectID+"/tasks", map[string]string{"name": name, "engine": engine, "modelId": modelID, "reasoningEffort": workspace.CreationReasoning(ctx, modelID), "objectType": o.Type, "objectId": o.ID}, &task)
	return toWorkspaceTask(task), err
}

func (b *Bridge) SetTaskModel(ctx context.Context, principal, taskID, modelID string) (workspace.Task, error) {
	var task navigationTask
	err := b.navigation(ctx, principal, http.MethodPut, "/v1/navigation/tasks/"+taskID+"/model", map[string]string{"modelId": modelID}, &task)
	var statusErr *bridgeStatusError
	if errors.As(err, &statusErr) && statusErr.status == http.StatusConflict {
		return workspace.Task{}, ErrRuntimeBusy
	}
	return toWorkspaceTask(task), err
}

func (b *Bridge) SetTaskReasoning(ctx context.Context, principal, taskID, reasoningEffort string) (workspace.Task, error) {
	var task navigationTask
	err := b.navigation(ctx, principal, http.MethodPut, "/v1/navigation/tasks/"+taskID+"/reasoning", map[string]string{"reasoningEffort": reasoningEffort}, &task)
	var statusErr *bridgeStatusError
	if errors.As(err, &statusErr) && statusErr.status == http.StatusConflict {
		return workspace.Task{}, ErrRuntimeBusy
	}
	return toWorkspaceTask(task), err
}

func (b *Bridge) ResolveTask(ctx context.Context, principal, taskID string) (workspace.Task, error) {
	var task navigationTask
	err := b.navigation(ctx, principal, http.MethodGet, "/v1/navigation/tasks/"+taskID, nil, &task)
	return toWorkspaceTask(task), err
}

func (b *Bridge) RenameTask(ctx context.Context, principal, taskID, name string) (workspace.Task, error) {
	var task navigationTask
	err := b.navigation(ctx, principal, http.MethodPatch, "/v1/navigation/tasks/"+taskID, map[string]string{"name": name}, &task)
	return toWorkspaceTask(task), err
}

func (b *Bridge) ListArchived(ctx context.Context, principal string) ([]workspace.ArchivedTask, error) {
	var response struct {
		Tasks []navigationTask `json:"tasks"`
	}
	if err := b.navigation(ctx, principal, http.MethodGet, "/v1/navigation/archived-tasks", nil, &response); err != nil {
		return nil, err
	}
	tasks := make([]workspace.ArchivedTask, 0, len(response.Tasks))
	for _, task := range response.Tasks {
		tasks = append(tasks, toWorkspaceArchived(task))
	}
	return tasks, nil
}

func (b *Bridge) ListArchivedProjects(ctx context.Context, principal string) ([]workspace.ArchivedProject, error) {
	var response struct {
		Projects []navigationProject `json:"projects"`
	}
	if err := b.navigation(ctx, principal, http.MethodGet, "/v1/navigation/archived-projects", nil, &response); err != nil {
		return nil, err
	}
	projects := make([]workspace.ArchivedProject, 0, len(response.Projects))
	for _, project := range response.Projects {
		projects = append(projects, toWorkspaceArchivedProject(project))
	}
	return projects, nil
}

func (b *Bridge) ResolveArchivedProject(ctx context.Context, principal, projectID string) (workspace.ArchivedProject, error) {
	var project navigationProject
	err := b.navigation(ctx, principal, http.MethodGet, "/v1/navigation/archived-projects/"+projectID, nil, &project)
	return toWorkspaceArchivedProject(project), err
}

func (b *Bridge) ArchiveNavigationProject(ctx context.Context, principal, projectID string) (workspace.ArchivedProject, error) {
	var project navigationProject
	err := b.navigation(ctx, principal, http.MethodPost, "/v1/navigation/projects/"+projectID+"/archive", nil, &project)
	return toWorkspaceArchivedProject(project), err
}

func (b *Bridge) RestoreNavigationProject(ctx context.Context, principal, projectID string) (workspace.Project, error) {
	var project navigationProject
	err := b.navigation(ctx, principal, http.MethodPost, "/v1/navigation/projects/"+projectID+"/restore", nil, &project)
	return toWorkspaceProject(project), err
}

func (b *Bridge) DeleteArchivedProject(ctx context.Context, principal, projectID string) error {
	return b.navigation(ctx, principal, http.MethodDelete, "/v1/navigation/archived-projects/"+projectID, nil, nil)
}

func (b *Bridge) ResolveArchivedTask(ctx context.Context, principal, taskID string) (workspace.ArchivedTask, error) {
	var task navigationTask
	err := b.navigation(ctx, principal, http.MethodGet, "/v1/navigation/archived-tasks/"+taskID, nil, &task)
	return toWorkspaceArchived(task), err
}

func (b *Bridge) ArchiveNavigationTask(ctx context.Context, principal, taskID string) (workspace.ArchivedTask, error) {
	var task navigationTask
	err := b.navigation(ctx, principal, http.MethodPost, "/v1/navigation/tasks/"+taskID+"/archive", nil, &task)
	return toWorkspaceArchived(task), err
}

func (b *Bridge) RestoreNavigationTask(ctx context.Context, principal, taskID string) (workspace.Task, error) {
	var task navigationTask
	err := b.navigation(ctx, principal, http.MethodPost, "/v1/navigation/tasks/"+taskID+"/restore", nil, &task)
	if isBridgeStatus(err, http.StatusConflict) {
		return workspace.Task{}, workspace.ErrProjectArchived
	}
	return toWorkspaceTask(task), err
}

func (b *Bridge) DeleteArchivedTask(ctx context.Context, principal, taskID string) error {
	return b.navigation(ctx, principal, http.MethodDelete, "/v1/navigation/archived-tasks/"+taskID, nil, nil)
}

type bridgeDingTalkAuthSettings struct {
	DingTalkAuthSettings
	Bundle string `json:"bundle,omitempty"`
}

type bridgeOpenAIAuthSettings struct {
	OpenAIAuthSettings
	Bundle string `json:"bundle,omitempty"`
}

func (b *Bridge) OpenAIAuthorization(ctx context.Context, principal string) (OpenAIAuthSettings, error) {
	status, err := b.openAIAuthorization(ctx, principal, http.MethodGet, "/v1/openai/auth")
	return status.OpenAIAuthSettings, err
}

func (b *Bridge) StartOpenAIAuthorization(ctx context.Context, principal string) (OpenAIAuthSettings, error) {
	status, err := b.openAIAuthorization(ctx, principal, http.MethodPost, "/v1/openai/auth")
	return status.OpenAIAuthSettings, err
}

func (b *Bridge) RemoveOpenAIAuthorization(ctx context.Context, principal string) error {
	_, err := b.openAIAuthorization(ctx, principal, http.MethodDelete, "/v1/openai/auth")
	return err
}

func (b *Bridge) SnapshotOpenAIAuthorization(ctx context.Context, principal string) (bridgeOpenAIAuthSettings, error) {
	return b.openAIAuthorization(ctx, principal, http.MethodPost, "/v1/openai/auth/snapshot")
}

func (b *Bridge) openAIAuthorization(ctx context.Context, principal, method, path string) (bridgeOpenAIAuthSettings, error) {
	req, err := http.NewRequestWithContext(ctx, method, b.route(principal).BaseURL+path, nil)
	if err != nil {
		return bridgeOpenAIAuthSettings{}, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	resp, err := b.client.Do(req)
	if err != nil {
		return bridgeOpenAIAuthSettings{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return bridgeOpenAIAuthSettings{}, &bridgeStatusError{status: resp.StatusCode}
	}
	var status bridgeOpenAIAuthSettings
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&status); err != nil {
		return status, fmt.Errorf("decode bridge OpenAI auth: %w", err)
	}
	return status, nil
}

func (b *Bridge) DingTalkAuthorization(ctx context.Context, principal string) (DingTalkAuthSettings, error) {
	status, err := b.dingTalkAuthorization(ctx, principal, http.MethodGet, "/v1/dingtalk/auth")
	if err != nil {
		return DingTalkAuthSettings{}, err
	}
	if status.Bundle != "" {
		if _, err = b.dingTalkAuthorization(ctx, principal, http.MethodPost, "/v1/dingtalk/auth/ack"); err != nil {
			return DingTalkAuthSettings{}, err
		}
		status.State = "authorized"
	}
	return status.DingTalkAuthSettings, nil
}

func (b *Bridge) StartDingTalkAuthorization(ctx context.Context, principal string) (DingTalkAuthSettings, error) {
	status, err := b.dingTalkAuthorization(ctx, principal, http.MethodPost, "/v1/dingtalk/auth")
	return status.DingTalkAuthSettings, err
}

func (b *Bridge) SnapshotDingTalkAuthorization(ctx context.Context, principal string) (bridgeDingTalkAuthSettings, error) {
	status, err := b.dingTalkAuthorization(ctx, principal, http.MethodPost, "/v1/dingtalk/auth/snapshot")
	if err != nil {
		return bridgeDingTalkAuthSettings{}, err
	}
	switch status.State {
	case "authorized":
		if status.Bundle == "" {
			return bridgeDingTalkAuthSettings{}, errors.New("runtime returned invalid DingTalk authorization snapshot")
		}
	case "not_authorized":
		if status.Bundle != "" {
			return bridgeDingTalkAuthSettings{}, errors.New("runtime returned invalid DingTalk authorization snapshot")
		}
	default:
		return bridgeDingTalkAuthSettings{}, errors.New("runtime returned invalid DingTalk authorization snapshot")
	}
	return status, nil
}

func (b *Bridge) DingTalkStaffEmail(ctx context.Context, principal, staffID string) (string, error) {
	body, err := json.Marshal(map[string]string{"staffId": staffID})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.route(principal).BaseURL+"/v1/dingtalk/staff-email", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-TuGantry-Principal", principal)
	resp, err := b.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", &bridgeStatusError{status: resp.StatusCode}
	}
	var result struct {
		Email string `json:"email"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result); err != nil {
		return "", fmt.Errorf("decode DingTalk staff email: %w", err)
	}
	result.Email = strings.TrimSpace(result.Email)
	if result.Email == "" || len(result.Email) > 254 {
		return "", errors.New("runtime returned invalid DingTalk staff email")
	}
	return result.Email, nil
}

func (b *Bridge) dingTalkAuthorization(ctx context.Context, principal, method, path string) (bridgeDingTalkAuthSettings, error) {
	req, err := http.NewRequestWithContext(ctx, method, b.route(principal).BaseURL+path, nil)
	if err != nil {
		return bridgeDingTalkAuthSettings{}, err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	resp, err := b.client.Do(req)
	if err != nil {
		return bridgeDingTalkAuthSettings{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return bridgeDingTalkAuthSettings{}, &bridgeStatusError{status: resp.StatusCode}
	}
	var status bridgeDingTalkAuthSettings
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&status); err != nil {
		return status, fmt.Errorf("decode bridge dingtalk auth: %w", err)
	}
	return status, nil
}

func (b *Bridge) XiaohongshuAuthorization(ctx context.Context, principal string) (XiaohongshuAuthSettings, error) {
	if b.xhs == nil {
		return XiaohongshuAuthSettings{}, fmt.Errorf("xiaohongshu worker unavailable")
	}
	status, err := b.xhs.AuthStatus(ctx, principal, "")
	if err != nil {
		return XiaohongshuAuthSettings{}, err
	}
	if status.Bundle != "" {
		if _, err = b.xhs.AckAuth(ctx, principal, status.AttemptID, true); err != nil {
			logXiaohongshuSave(ctx, principal, status.AttemptID, "xhs_auth_ack_failed")
			return XiaohongshuAuthSettings{}, err
		}
		logXiaohongshuSave(ctx, principal, status.AttemptID, "xhs_auth_acknowledged")
		status.State = "authorized"
	}
	return xhsAuthSettings(status), nil
}

func (b *Bridge) StartXiaohongshuAuthorization(ctx context.Context, principal string) (XiaohongshuAuthSettings, error) {
	if b.xhs == nil {
		return XiaohongshuAuthSettings{}, fmt.Errorf("xiaohongshu worker unavailable")
	}
	status, err := b.xhs.StartAuth(ctx, principal)
	return xhsAuthSettings(status), err
}

func xhsAuthSettings(status xhsworker.AuthStatus) XiaohongshuAuthSettings {
	locator := status.AuthorizationID
	if !xhsworker.ValidAttemptID(locator) {
		locator = ""
	}
	return XiaohongshuAuthSettings{SMSDispatch: status.SMSDispatch.Public(), AuthorizationID: locator, State: status.State, QRImage: status.QRImage, ExpiresAt: status.ExpiresAt, Error: status.Error, Stage: status.Stage}
}

func (b *Bridge) XiaohongshuAuthorizationObservation(ctx context.Context, principal, authorizationID string) (xhsworker.AuthObservation, error) {
	return b.xhs.AuthObservation(ctx, principal, authorizationID)
}

func (b *Bridge) SubmitXiaohongshuSMS(ctx context.Context, principal string, input xhsworker.SMSSubmissionRequest) (xhsworker.SMSSubmission, error) {
	return b.xhs.SubmitSMS(ctx, principal, input)
}

func (b *Bridge) AuthenticateXiaohongshuRuntime(ctx context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}

func (b *Bridge) ExecuteXiaohongshu(ctx context.Context, principal string, request xhsworker.ExecuteRequest) (xhsworker.ExecuteResult, error) {
	if b.xhs == nil {
		return xhsworker.ExecuteResult{}, fmt.Errorf("xiaohongshu worker unavailable")
	}
	request.Principal = principal
	return b.xhs.Execute(ctx, request)
}

func isBridgeStatus(err error, status int) bool {
	var bridgeErr *bridgeStatusError
	return errors.As(err, &bridgeErr) && bridgeErr.status == status
}

var _ workspace.Navigator = (*Bridge)(nil)
var _ workspace.NavigationMigrator = (*Bridge)(nil)

// Local Bridge credentials are valid only for the explicitly configured user.
// An unconfigured Bridge fails closed; routing tables do not grant identities.
func (b *Bridge) SetRuntimePrincipal(principal string) { b.runtimePrincipal = principal }
func (b *Bridge) SetAllowMultiPrincipal(allow bool)    { b.allowMultiPrincipal = allow }
func (b *Bridge) AuthenticateTaskAdminRuntime(_ context.Context, principal, token string) bool {
	return b.authenticateRuntime(principal, token)
}

func (b *Bridge) ObserveTaskRun(ctx context.Context, principal string, task TaskRef, emit func(Event) error) error {
	return b.ResumeTask(ctx, principal, task, emit)
}

// ResolveNotificationTask bypasses navigation migration and model credential
// refresh: a push observer only reads existing task metadata.
func (b *Bridge) ResolveNotificationTask(ctx context.Context, principal, taskID string) (workspace.Task, error) {
	var task navigationTask
	err := b.notificationMetadata(ctx, principal, "/v1/navigation/tasks/"+taskID, &task)
	return toWorkspaceTask(task), err
}

// ResolveNotificationProjectName reads existing metadata without navigation initialization.
func (b *Bridge) ResolveNotificationProjectName(ctx context.Context, principal, projectID string) (string, error) {
	var project struct {
		Name string `json:"name"`
	}
	err := b.notificationMetadata(ctx, principal, "/v1/navigation/projects/"+projectID, &project)
	if err != nil {
		return "", err
	}
	return project.Name, nil
}

func (b *Bridge) notificationMetadata(ctx context.Context, principal, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.route(principal).BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return sql.ErrNoRows
	}
	if resp.StatusCode != http.StatusOK {
		return &bridgeStatusError{status: resp.StatusCode}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}
