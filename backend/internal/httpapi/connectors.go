package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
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
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	localbrowseradapter "tugantry/backend/internal/integrations/localbrowser"
	"tugantry/backend/internal/workspace"
)

const (
	connectorLeaseLifetime          = 15 * time.Minute
	connectorPlatformConfigProvider = "connector"
)

var connectorDownloadsManifestClient = &http.Client{
	Timeout:   1500 * time.Millisecond,
	Transport: &http.Transport{Proxy: nil},
}

var connectorUserCodePattern = regexp.MustCompile(`^[A-Z2-9]{4}-[A-Z2-9]{4}$`)

type connectorClientInput struct {
	Client struct {
		Name     string `json:"name"`
		Version  string `json:"version"`
		Platform string `json:"platform"`
		Arch     string `json:"arch"`
	} `json:"client"`
}

type connectorStoredSettings struct {
	Enabled             bool   `json:"enabled"`
	FRPServerAddr       string `json:"frpServerAddr,omitempty"`
	FRPServerPort       int    `json:"frpServerPort,omitempty"`
	FRPServerName       string `json:"frpServerName,omitempty"`
	FRPInternalHost     string `json:"frpInternalHost,omitempty"`
	FRPRemotePortMin    int    `json:"frpRemotePortMin,omitempty"`
	FRPRemotePortMax    int    `json:"frpRemotePortMax,omitempty"`
	FRPTrustedCAPEM     string `json:"frpTrustedCaPem,omitempty"`
	FRPPluginToken      string `json:"frpPluginToken,omitempty"`
	TokenKey            string `json:"tokenKey,omitempty"`
	Version             string `json:"version,omitempty"`
	MacArm64DownloadURL string `json:"macArm64DownloadUrl,omitempty"`
	MacX64DownloadURL   string `json:"macX64DownloadUrl,omitempty"`
	WinX64DownloadURL   string `json:"winX64DownloadUrl,omitempty"`
}

type effectiveConnectorConfig struct {
	Enabled             bool
	Configured          bool
	EnvConfigured       bool
	DBConfigured        bool
	ConfigSource        string
	FRPServerAddr       string
	FRPServerPort       int
	FRPServerName       string
	FRPInternalHost     string
	FRPRemotePortMin    int
	FRPRemotePortMax    int
	FRPTrustedCAPEM     string
	FRPPluginToken      string
	TokenKey            string
	Version             string
	MacArm64DownloadURL string
	MacX64DownloadURL   string
	WinX64DownloadURL   string
	UpdatedBy           string
	UpdatedAt           string
}

type ConnectorDownloadItem struct {
	ID     string `json:"id"`
	Arch   string `json:"arch"`
	Detail string `json:"detail"`
	Href   string `json:"href"`
}

func connectorDownloadDetail(base, version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return base
	}
	return base + " · " + version
}

func connectorDownloads(eff effectiveConnectorConfig) []ConnectorDownloadItem {
	items := make([]ConnectorDownloadItem, 0, 3)
	if eff.WinX64DownloadURL != "" {
		items = append(items, ConnectorDownloadItem{
			ID:     "win-x64",
			Arch:   "Windows 10 / 11",
			Detail: connectorDownloadDetail("64 位 · EXE", eff.Version),
			Href:   eff.WinX64DownloadURL,
		})
	}
	if eff.MacArm64DownloadURL != "" {
		items = append(items, ConnectorDownloadItem{
			ID:     "mac-arm64",
			Arch:   "Mac · Apple 芯片",
			Detail: connectorDownloadDetail("M1 及后续芯片 · DMG", eff.Version),
			Href:   eff.MacArm64DownloadURL,
		})
	}
	if eff.MacX64DownloadURL != "" {
		items = append(items, ConnectorDownloadItem{
			ID:     "mac-x64",
			Arch:   "Mac · Intel 芯片",
			Detail: connectorDownloadDetail("x64 · DMG", eff.Version),
			Href:   eff.MacX64DownloadURL,
		})
	}
	return items
}

func (s *Server) resolveConnectorConfig(ctx context.Context) effectiveConnectorConfig {
	eff := effectiveConnectorConfig{
		Enabled:             s.cfg.ConnectorEnabled,
		FRPServerAddr:       strings.TrimSpace(s.cfg.ConnectorFRPServerAddr),
		FRPServerPort:       s.cfg.ConnectorFRPServerPort,
		FRPServerName:       strings.TrimSpace(s.cfg.ConnectorFRPServerName),
		FRPInternalHost:     strings.TrimSpace(s.cfg.ConnectorFRPInternalHost),
		FRPRemotePortMin:    s.cfg.ConnectorFRPRemotePortMin,
		FRPRemotePortMax:    s.cfg.ConnectorFRPRemotePortMax,
		FRPPluginToken:      strings.TrimSpace(s.cfg.ConnectorFRPPluginToken),
		TokenKey:            s.cfg.ConnectorTokenKey,
		Version:             strings.TrimSpace(s.cfg.ConnectorVersion),
		MacArm64DownloadURL: strings.TrimSpace(s.cfg.ConnectorMacArm64DownloadURL),
		MacX64DownloadURL:   strings.TrimSpace(s.cfg.ConnectorMacX64DownloadURL),
		WinX64DownloadURL:   strings.TrimSpace(s.cfg.ConnectorWinX64DownloadURL),
	}
	if eff.FRPServerPort == 0 {
		eff.FRPServerPort = 7000
	}
	if eff.FRPRemotePortMin == 0 && eff.FRPRemotePortMax == 0 {
		eff.FRPRemotePortMin, eff.FRPRemotePortMax = 24000, 24999
	}
	if s.cfg.ConnectorFRPTrustedCAFile != "" {
		if raw, err := os.ReadFile(s.cfg.ConnectorFRPTrustedCAFile); err == nil && len(raw) > 0 && len(raw) <= 64<<10 {
			eff.FRPTrustedCAPEM = string(raw)
		}
	}
	eff.EnvConfigured = s.cfg.ConnectorEnabled &&
		len(eff.TokenKey) >= 32 &&
		len(eff.FRPPluginToken) >= 32 &&
		config.ValidConnectorHost(eff.FRPServerAddr) &&
		config.ValidConnectorHost(eff.FRPServerName) &&
		config.ValidConnectorHost(eff.FRPInternalHost) &&
		config.ValidConnectorCAPEM([]byte(eff.FRPTrustedCAPEM))

	if s.workspace != nil && s.integrationCodec != nil {
		if cred, ok, err := s.workspace.IntegrationCredential(ctx, s.integrationCodec, connectorPlatformConfigProvider, workspace.IntegrationScopePlatform); err == nil && ok {
			var stored connectorStoredSettings
			if json.Unmarshal([]byte(cred.PayloadJSON), &stored) == nil {
				eff.DBConfigured = true
				eff.UpdatedBy = cred.UpdatedBy
				eff.UpdatedAt = cred.UpdatedAt
				eff.Enabled = stored.Enabled
				if v := strings.TrimSpace(stored.FRPServerAddr); v != "" {
					eff.FRPServerAddr = v
				}
				if stored.FRPServerPort > 0 {
					eff.FRPServerPort = stored.FRPServerPort
				}
				if v := strings.TrimSpace(stored.FRPServerName); v != "" {
					eff.FRPServerName = v
				}
				if v := strings.TrimSpace(stored.FRPInternalHost); v != "" {
					eff.FRPInternalHost = v
				}
				if stored.FRPRemotePortMin > 0 {
					eff.FRPRemotePortMin = stored.FRPRemotePortMin
				}
				if stored.FRPRemotePortMax > 0 {
					eff.FRPRemotePortMax = stored.FRPRemotePortMax
				}
				if v := strings.TrimSpace(stored.FRPTrustedCAPEM); v != "" {
					eff.FRPTrustedCAPEM = v + "\n"
				}
				if v := strings.TrimSpace(stored.FRPPluginToken); v != "" {
					eff.FRPPluginToken = v
				}
				if v := strings.TrimSpace(stored.TokenKey); v != "" {
					eff.TokenKey = v
				}
				eff.Version = strings.TrimSpace(stored.Version)
				eff.MacArm64DownloadURL = strings.TrimSpace(stored.MacArm64DownloadURL)
				eff.MacX64DownloadURL = strings.TrimSpace(stored.MacX64DownloadURL)
				eff.WinX64DownloadURL = strings.TrimSpace(stored.WinX64DownloadURL)
			}
		}
	}
	if eff.FRPServerName == "" && eff.FRPServerAddr != "" {
		eff.FRPServerName = eff.FRPServerAddr
	}
	if manifestURL := strings.TrimSpace(s.cfg.ConnectorDownloadsManifestURL); manifestURL != "" && (eff.MacArm64DownloadURL == "" || eff.MacX64DownloadURL == "" || eff.WinX64DownloadURL == "" || eff.Version == "") {
		if manifest, ok := fetchConnectorDownloadsManifest(ctx, manifestURL); ok {
			if eff.Version == "" && manifest.Version != "" && len(manifest.Version) <= 40 {
				eff.Version = manifest.Version
			}
			if eff.MacArm64DownloadURL == "" && manifest.MacArm64URL != "" && validClientDownloadURL(manifest.MacArm64URL) {
				eff.MacArm64DownloadURL = manifest.MacArm64URL
			}
			if eff.MacX64DownloadURL == "" && manifest.MacX64URL != "" && validClientDownloadURL(manifest.MacX64URL) {
				eff.MacX64DownloadURL = manifest.MacX64URL
			}
			if eff.WinX64DownloadURL == "" && manifest.WinX64URL != "" && validClientDownloadURL(manifest.WinX64URL) {
				eff.WinX64DownloadURL = manifest.WinX64URL
			}
		}
	}
	eff.Configured = eff.Enabled &&
		len(eff.TokenKey) >= 32 &&
		len(eff.FRPPluginToken) >= 32 &&
		config.ValidConnectorHost(eff.FRPServerAddr) &&
		config.ValidConnectorHost(eff.FRPServerName) &&
		config.ValidConnectorHost(eff.FRPInternalHost) &&
		eff.FRPServerPort >= 1 && eff.FRPServerPort <= 65535 &&
		eff.FRPRemotePortMin >= 1024 && eff.FRPRemotePortMax <= 65535 &&
		eff.FRPRemotePortMin <= eff.FRPRemotePortMax &&
		eff.FRPRemotePortMax-eff.FRPRemotePortMin <= 9999 &&
		config.ValidConnectorCAPEM([]byte(eff.FRPTrustedCAPEM))
	switch {
	case eff.DBConfigured:
		eff.ConfigSource = "database"
	case eff.EnvConfigured || s.cfg.ConnectorEnabled:
		eff.ConfigSource = "env"
	default:
		eff.ConfigSource = "unconfigured"
	}
	return eff
}

func (s *Server) localBrowserClient(eff effectiveConnectorConfig) *localbrowseradapter.Client {
	s.localBrowserMu.RLock()
	client := s.localBrowser
	host := s.localBrowserHost
	s.localBrowserMu.RUnlock()
	if client != nil && (eff.FRPInternalHost == "" || eff.FRPInternalHost == host) {
		return client
	}
	if eff.FRPInternalHost == "" {
		return nil
	}
	s.localBrowserMu.Lock()
	defer s.localBrowserMu.Unlock()
	if s.localBrowser != nil && s.localBrowserHost == eff.FRPInternalHost {
		return s.localBrowser
	}
	timeout := min(s.cfg.RequestTimeout, 40*time.Second)
	if timeout <= 0 {
		timeout = 40 * time.Second
	}
	created, err := localbrowseradapter.New(eff.FRPInternalHost, &http.Client{
		Timeout:       timeout,
		Transport:     &http.Transport{Proxy: nil},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	})
	if err != nil {
		return nil
	}
	s.localBrowser = created
	s.localBrowserHost = eff.FRPInternalHost
	return created
}

func validConnectorClientName(name string) bool {
	return strings.TrimSpace(name) == "TuGantry Connector"
}

type connectorDownloadsManifest struct {
	Version     string `json:"version"`
	MacArm64URL string `json:"macArm64Url"`
	MacX64URL   string `json:"macX64Url"`
	WinX64URL   string `json:"winX64Url"`
}

func fetchDownloadsManifestJSON(ctx context.Context, manifestURL string, target any) bool {
	reqCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return false
	}
	resp, err := connectorDownloadsManifestClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(target) == nil
}

func fetchConnectorDownloadsManifest(ctx context.Context, manifestURL string) (connectorDownloadsManifest, bool) {
	var manifest connectorDownloadsManifest
	if !fetchDownloadsManifestJSON(ctx, manifestURL, &manifest) {
		return connectorDownloadsManifest{}, false
	}
	manifest.Version = strings.TrimSpace(manifest.Version)
	manifest.MacArm64URL = strings.TrimSpace(manifest.MacArm64URL)
	manifest.MacX64URL = strings.TrimSpace(manifest.MacX64URL)
	manifest.WinX64URL = strings.TrimSpace(manifest.WinX64URL)
	return manifest, true
}

func validClientDownloadURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	if len(raw) > 1024 || strings.ContainsFunc(raw, unicode.IsControl) || strings.ContainsFunc(raw, unicode.IsSpace) {
		return false
	}
	if strings.HasPrefix(raw, "/downloads/") {
		return !strings.HasPrefix(raw, "//") && !strings.Contains(raw, "\\") && !strings.Contains(raw, "..") && !strings.ContainsAny(raw, "?#") && len(raw) > len("/downloads/")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	host := strings.ToLower(u.Hostname())
	return u.Scheme == "http" && (host == "127.0.0.1" || host == "localhost")
}

func (s *Server) caPEMFromConfigOrConnector(eff effectiveConnectorConfig) string {
	for _, path := range []string{strings.TrimSpace(s.cfg.OIDCCAFile), strings.TrimSpace(s.cfg.ConnectorFRPTrustedCAFile)} {
		if path == "" {
			continue
		}
		if raw, err := os.ReadFile(path); err == nil && config.ValidConnectorCAPEM(raw) {
			return strings.TrimSpace(string(raw)) + "\n"
		}
	}
	if config.ValidConnectorCAPEM([]byte(eff.FRPTrustedCAPEM)) {
		return strings.TrimSpace(eff.FRPTrustedCAPEM) + "\n"
	}
	return ""
}

func (s *Server) connectorCACertificate(w http.ResponseWriter, r *http.Request) {
	caPEM := s.caPEMFromConfigOrConnector(s.resolveConnectorConfig(r.Context()))
	if caPEM == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="tugantry-ca.crt"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(caPEM))
}

func connectorSettingsResponse(eff effectiveConnectorConfig, devices []workspace.Connector, isAdmin, hasCACert bool) map[string]any {
	if devices == nil {
		devices = []workspace.Connector{}
	}
	caCertURL := ""
	if hasCACert {
		caCertURL = "/api/v1/connectors/ca.crt"
	}
	payload := map[string]any{
		"enabled":          eff.Enabled,
		"configured":       eff.Configured,
		"configSource":     eff.ConfigSource,
		"envConfigured":    eff.EnvConfigured,
		"canConfigure":     isAdmin,
		"devices":          devices,
		"downloads":        connectorDownloads(eff),
		"caCertificateUrl": caCertURL,
	}
	if isAdmin {
		caFingerprint := ""
		if eff.FRPTrustedCAPEM != "" {
			sum := sha256.Sum256([]byte(strings.TrimSpace(eff.FRPTrustedCAPEM)))
			caFingerprint = hex.EncodeToString(sum[:8])
		}
		pluginHint := ""
		if eff.FRPPluginToken != "" {
			pluginHint = workspace.MaskAPIKey(eff.FRPPluginToken)
		}
		payload["adminConfig"] = map[string]any{
			"enabled":              eff.Enabled,
			"frpServerAddr":        eff.FRPServerAddr,
			"frpServerPort":        eff.FRPServerPort,
			"frpServerName":        eff.FRPServerName,
			"frpInternalHost":      eff.FRPInternalHost,
			"frpRemotePortMin":     eff.FRPRemotePortMin,
			"frpRemotePortMax":     eff.FRPRemotePortMax,
			"hasTrustedCaPem":      config.ValidConnectorCAPEM([]byte(eff.FRPTrustedCAPEM)),
			"trustedCaFingerprint": caFingerprint,
			"hasFrpPluginToken":    len(eff.FRPPluginToken) >= 32,
			"frpPluginTokenHint":   pluginHint,
			"hasTokenKey":          len(eff.TokenKey) >= 32,
			"version":              eff.Version,
			"macArm64DownloadUrl":  eff.MacArm64DownloadURL,
			"macX64DownloadUrl":    eff.MacX64DownloadURL,
			"winX64DownloadUrl":    eff.WinX64DownloadURL,
			"updatedBy":            eff.UpdatedBy,
			"updatedAt":            eff.UpdatedAt,
		}
	}
	return payload
}

func (s *Server) startConnectorDeviceAuthorization(w http.ResponseWriter, r *http.Request) {
	eff := s.resolveConnectorConfig(r.Context())
	if !eff.Enabled || len(eff.TokenKey) < 32 {
		http.NotFound(w, r)
		return
	}
	var input connectorClientInput
	if err := decodeConnectorJSON(r, &input); err != nil || !validConnectorClientName(input.Client.Name) || strings.TrimSpace(input.Client.Version) == "" || len(input.Client.Version) > 40 || !((input.Client.Platform == "darwin" && (input.Client.Arch == "arm64" || input.Client.Arch == "x64")) || (input.Client.Platform == "win32" && input.Client.Arch == "x64")) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_connector_client"})
		return
	}
	deviceCode := connectorRandomToken(32)
	userCode := connectorUserCode()
	expiresAt := time.Now().UTC().Add(10 * time.Minute)
	clientLabel := strings.TrimSpace(input.Client.Name)
	deviceName := fmt.Sprintf("%s · %s/%s", clientLabel, input.Client.Platform, input.Client.Arch)
	_, err := s.workspace.CreateConnectorDeviceAuthorization(r.Context(), connectorLookupWithKey(eff.TokenKey, deviceCode), connectorLookupWithKey(eff.TokenKey, userCode), deviceName, input.Client.Platform, expiresAt)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_pairing_unavailable"})
		return
	}
	baseURL := strings.TrimRight(s.cfg.PublicURL, "/")
	if origin := s.publicAccessOrigin(r); origin != "" {
		baseURL = origin
	}
	verification := baseURL + "/skills/local-computer"
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{
		"deviceCode": deviceCode, "userCode": userCode, "verificationUri": verification,
		"verificationUriComplete": verification + "?user_code=" + userCode,
		"expiresAt":               expiresAt.Format(time.RFC3339Nano), "intervalSeconds": 3,
	})
}

func (s *Server) exchangeConnectorDeviceToken(w http.ResponseWriter, r *http.Request) {
	eff := s.resolveConnectorConfig(r.Context())
	if !eff.Enabled || len(eff.TokenKey) < 32 {
		http.NotFound(w, r)
		return
	}
	var input struct {
		DeviceCode string `json:"deviceCode"`
	}
	if err := decodeConnectorJSON(r, &input); err != nil || len(input.DeviceCode) < 32 || len(input.DeviceCode) > 128 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_device_code"})
		return
	}
	deviceHash := connectorLookupWithKey(eff.TokenKey, input.DeviceCode)
	// The token is deterministic for the short-lived device code, so a lost HTTP
	// response can be retried without persisting a recoverable credential.
	connectorToken := connectorDeriveWithKey(eff.TokenKey, "connector-token", input.DeviceCode)
	connector, err := s.workspace.ConsumeConnectorDeviceAuthorization(r.Context(), deviceHash, workspace.ConnectorTokenHash(connectorToken))
	if errors.Is(err, sql.ErrNoRows) {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusPreconditionRequired, map[string]string{"error": "authorization_pending"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_pairing_unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"connectorToken": connectorToken, "connectorId": connector.ID, "employeeDisplayName": connector.EmployeeDisplayName})
}

func (s *Server) connectorPairingStatus(w http.ResponseWriter, r *http.Request) {
	eff := s.resolveConnectorConfig(r.Context())
	if !eff.Enabled || len(eff.TokenKey) < 32 {
		http.NotFound(w, r)
		return
	}
	code, ok := normalizeConnectorUserCode(r.PathValue("userCode"))
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_user_code"})
		return
	}
	authz, err := s.workspace.ConnectorDeviceAuthorizationByUserCode(r.Context(), connectorLookupWithKey(eff.TokenKey, code))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "pairing_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_pairing_unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"userCode": code, "deviceName": authz.DeviceName, "platform": authz.Platform, "expiresAt": authz.ExpiresAt, "status": authz.Status})
}

func (s *Server) approveConnectorPairing(w http.ResponseWriter, r *http.Request) {
	eff := s.resolveConnectorConfig(r.Context())
	if !eff.Enabled || len(eff.TokenKey) < 32 {
		http.NotFound(w, r)
		return
	}
	code, ok := normalizeConnectorUserCode(r.PathValue("userCode"))
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_user_code"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	authz, err := s.workspace.ApproveConnectorDeviceAuthorization(r.Context(), connectorLookupWithKey(eff.TokenKey, code), p.ResourceKey, p.DisplayName)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "pairing_not_pending"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_pairing_unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"connectorId": authz.ConnectorID, "status": "approved"})
}

func (s *Server) listConnectors(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	isAdmin := s.canConfigureLLM(p)
	eff := s.resolveConnectorConfig(r.Context())
	hasCA := s.caPEMFromConfigOrConnector(eff) != ""
	if !eff.Enabled {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, connectorSettingsResponse(eff, nil, isAdmin, hasCA))
		return
	}
	devices, err := s.workspace.ListConnectors(r.Context(), p.ResourceKey)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_devices_unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, connectorSettingsResponse(eff, devices, isAdmin, hasCA))
}

func (s *Server) putConnectorConfig(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	if !s.canConfigureLLM(p) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin_required"})
		return
	}
	if s.integrationCodec == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "integration_credential_store_unavailable"})
		return
	}
	var input struct {
		Enabled                *bool  `json:"enabled"`
		FRPServerAddr          string `json:"frpServerAddr"`
		FRPServerPort          int    `json:"frpServerPort"`
		FRPServerName          string `json:"frpServerName"`
		FRPInternalHost        string `json:"frpInternalHost"`
		FRPRemotePortMin       int    `json:"frpRemotePortMin"`
		FRPRemotePortMax       int    `json:"frpRemotePortMax"`
		FRPTrustedCAPEM        string `json:"frpTrustedCaPem"`
		FRPPluginToken         string `json:"frpPluginToken"`
		GenerateFRPPluginToken bool   `json:"generateFrpPluginToken"`
		Version                string `json:"version"`
		MacArm64DownloadURL    string `json:"macArm64DownloadUrl"`
		MacX64DownloadURL      string `json:"macX64DownloadUrl"`
		WinX64DownloadURL      string `json:"winX64DownloadUrl"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 256<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_connector_config", "message": "请求格式无效"})
		return
	}
	current := s.resolveConnectorConfig(r.Context())

	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	port := input.FRPServerPort
	if port == 0 {
		port = current.FRPServerPort
	}
	if port == 0 {
		port = 7000
	}
	portMin, portMax := input.FRPRemotePortMin, input.FRPRemotePortMax
	if portMin == 0 && portMax == 0 {
		portMin, portMax = current.FRPRemotePortMin, current.FRPRemotePortMax
	}
	if portMin == 0 && portMax == 0 {
		portMin, portMax = 24000, 24999
	}

	serverAddr := strings.TrimSpace(input.FRPServerAddr)
	serverName := strings.TrimSpace(input.FRPServerName)
	if serverName == "" && serverAddr != "" {
		serverName = serverAddr
	}
	internalHost := strings.TrimSpace(input.FRPInternalHost)
	version := strings.TrimSpace(input.Version)
	macArm64 := strings.TrimSpace(input.MacArm64DownloadURL)
	macX64 := strings.TrimSpace(input.MacX64DownloadURL)
	winX64 := strings.TrimSpace(input.WinX64DownloadURL)

	if len(version) > 40 || !validClientDownloadURL(macArm64) || !validClientDownloadURL(macX64) || !validClientDownloadURL(winX64) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_connector_config", "message": "下载链接或版本号无效（需为 /downloads/ 站内路径或 https:// 地址）"})
		return
	}
	if port < 1 || port > 65535 || portMin < 1024 || portMax > 65535 || portMin > portMax || portMax-portMin > 9999 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_connector_config", "message": "FRP 端口或端口范围配置无效"})
		return
	}

	caPEM := strings.TrimSpace(input.FRPTrustedCAPEM)
	if caPEM == "" {
		caPEM = strings.TrimSpace(current.FRPTrustedCAPEM)
	}
	if caPEM != "" && !config.ValidConnectorCAPEM([]byte(caPEM)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_connector_config", "message": "FRP 信任 CA 证书格式无效，且不得包含私钥"})
		return
	}

	pluginToken := strings.TrimSpace(input.FRPPluginToken)
	generatedPluginToken := ""
	if input.GenerateFRPPluginToken {
		pluginToken = connectorRandomToken(32)
		generatedPluginToken = pluginToken
	} else if pluginToken == "" {
		pluginToken = strings.TrimSpace(current.FRPPluginToken)
	}
	if pluginToken != "" && (len(pluginToken) < 32 || len(pluginToken) > 4096 || strings.ContainsFunc(pluginToken, unicode.IsControl) || strings.ContainsAny(pluginToken, " \t")) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_connector_config", "message": "FRP Plugin Token 长度至少需要 32 个字符且不能包含空白"})
		return
	}

	if serverAddr != "" && !config.ValidConnectorHost(serverAddr) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_connector_config", "message": "FRP 对外域名/IP 格式无效"})
		return
	}
	if serverName != "" && !config.ValidConnectorHost(serverName) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_connector_config", "message": "FRP TLS 服务名（SNI）格式无效"})
		return
	}
	if internalHost != "" && !config.ValidConnectorHost(internalHost) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_connector_config", "message": "FRP 内网回源主机名格式无效"})
		return
	}

	if enabled {
		if serverAddr == "" || serverName == "" || internalHost == "" || caPEM == "" || pluginToken == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_connector_config", "message": "启用连接器需要填写 FRP 对外地址、内网回源主机、CA 证书与 Plugin Token"})
			return
		}
	}

	tokenKey := current.TokenKey
	if len(tokenKey) < 32 {
		tokenKey = connectorRandomToken(32)
	}

	stored := connectorStoredSettings{
		Enabled:             enabled,
		FRPServerAddr:       serverAddr,
		FRPServerPort:       port,
		FRPServerName:       serverName,
		FRPInternalHost:     internalHost,
		FRPRemotePortMin:    portMin,
		FRPRemotePortMax:    portMax,
		FRPTrustedCAPEM:     caPEM,
		FRPPluginToken:      pluginToken,
		TokenKey:            tokenKey,
		Version:             version,
		MacArm64DownloadURL: macArm64,
		MacX64DownloadURL:   macX64,
		WinX64DownloadURL:   winX64,
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "connector_config_encode_failed"})
		return
	}
	hint := serverAddr
	if hint == "" {
		hint = "configured"
	}
	if _, err := s.workspace.SaveIntegrationCredential(r.Context(), s.integrationCodec, workspace.IntegrationCredential{
		Provider:    connectorPlatformConfigProvider,
		Scope:       workspace.IntegrationScopePlatform,
		PayloadJSON: string(encoded),
		Hint:        hint,
		Fingerprint: workspace.CredentialFingerprint(string(encoded)),
		UpdatedBy:   p.Username,
	}); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_config_save_failed"})
		return
	}

	updated := s.resolveConnectorConfig(r.Context())
	devices, _ := s.workspace.ListConnectors(r.Context(), p.ResourceKey)
	resp := connectorSettingsResponse(updated, devices, true, s.caPEMFromConfigOrConnector(updated) != "")
	if generatedPluginToken != "" {
		resp["generatedFrpPluginToken"] = generatedPluginToken
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) deleteConnectorConfig(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	if !s.canConfigureLLM(p) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin_required"})
		return
	}
	if err := s.workspace.DeleteIntegrationCredential(r.Context(), connectorPlatformConfigProvider, workspace.IntegrationScopePlatform); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_config_delete_failed"})
		return
	}
	updated := s.resolveConnectorConfig(r.Context())
	var devices []workspace.Connector
	if updated.Enabled {
		devices, _ = s.workspace.ListConnectors(r.Context(), p.ResourceKey)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, connectorSettingsResponse(updated, devices, true, s.caPEMFromConfigOrConnector(updated) != ""))
}

func (s *Server) revokeConnector(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	if err := s.workspace.RevokeConnector(r.Context(), p.ResourceKey, r.PathValue("connectorID")); errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "connector_not_found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_revoke_failed"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) connectorLease(w http.ResponseWriter, r *http.Request) {
	eff := s.resolveConnectorConfig(r.Context())
	if !eff.Enabled || len(eff.TokenKey) < 32 {
		http.NotFound(w, r)
		return
	}
	connector, rawToken, ok := s.authenticateConnector(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_connector_token"})
		return
	}
	_ = rawToken
	capabilityIDs := []string{"connector.health", "browser.chrome", "computer.files"}
	type leasedCapability struct {
		ID           string `json:"id"`
		ProxyName    string `json:"proxyName"`
		RemotePort   int    `json:"remotePort"`
		AdapterToken string `json:"adapterToken"`
	}
	capabilities := make([]leasedCapability, 0, len(capabilityIDs))
	for _, capabilityID := range capabilityIDs {
		proxyName := workspace.ConnectorProxyName(connector.ID, capabilityID)
		endpoint, err := s.workspace.EnsureConnectorEndpoint(r.Context(), connector.ID, capabilityID, proxyName, eff.FRPRemotePortMin, eff.FRPRemotePortMax)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_endpoint_unavailable"})
			return
		}
		capabilities = append(capabilities, leasedCapability{ID: capabilityID, ProxyName: endpoint.ProxyName, RemotePort: endpoint.RemotePort})
	}
	leaseID := "lease_" + randomHex(16)
	leaseToken := connectorRandomToken(32)
	expiresAt := time.Now().UTC().Add(connectorLeaseLifetime)
	if err := s.workspace.CreateConnectorLease(r.Context(), connector, leaseID, workspace.ConnectorTokenHash(leaseToken), expiresAt); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_lease_unavailable"})
		return
	}
	for index := range capabilities {
		capabilities[index].AdapterToken = connectorDeriveWithKey(eff.TokenKey, "adapter-token:"+capabilities[index].ID, leaseID)
	}
	if eff.FRPTrustedCAPEM == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_trust_unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"leaseId": leaseID, "leaseToken": leaseToken, "expiresAt": expiresAt.Format(time.RFC3339Nano),
		"serverAddr": eff.FRPServerAddr, "serverPort": eff.FRPServerPort,
		"serverName": eff.FRPServerName, "trustedCaPEM": eff.FRPTrustedCAPEM,
		"capabilities": capabilities,
	})
}

func (s *Server) connectorHeartbeat(w http.ResponseWriter, r *http.Request) {
	eff := s.resolveConnectorConfig(r.Context())
	if !eff.Enabled {
		http.NotFound(w, r)
		return
	}
	connector, _, ok := s.authenticateConnector(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_connector_token"})
		return
	}
	if err := s.workspace.MarkConnectorHeartbeat(r.Context(), connector.ID); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_heartbeat_failed"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) releaseConnectorLease(w http.ResponseWriter, r *http.Request) {
	eff := s.resolveConnectorConfig(r.Context())
	if !eff.Enabled {
		http.NotFound(w, r)
		return
	}
	connector, _, ok := s.authenticateConnector(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_connector_token"})
		return
	}
	if err := s.workspace.ReleaseConnectorLeases(r.Context(), connector.ID); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_lease_release_failed"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) revokeCurrentConnector(w http.ResponseWriter, r *http.Request) {
	connector, _, ok := s.authenticateConnector(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_connector_token"})
		return
	}
	if err := s.workspace.RevokeConnector(r.Context(), connector.Owner, connector.ID); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "connector_revoke_failed"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type frpPluginRequest struct {
	Version string          `json:"version"`
	Op      string          `json:"op"`
	Content json.RawMessage `json:"content"`
}

func (s *Server) authorizeConnectorFRP(w http.ResponseWriter, r *http.Request) {
	eff := s.resolveConnectorConfig(r.Context())
	if !eff.Enabled || len(eff.FRPPluginToken) < 32 || !constantBearer(r.Header.Get("Authorization"), eff.FRPPluginToken) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var request frpPluginRequest
	if err := decodeConnectorJSON(r, &request); err != nil || request.Version != "0.1.0" || request.Op != r.URL.Query().Get("op") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_frp_plugin_request"})
		return
	}
	allowed := false
	switch request.Op {
	case "Login":
		var content struct {
			User  string            `json:"user"`
			Metas map[string]string `json:"metas"`
		}
		if json.Unmarshal(request.Content, &content) == nil {
			_, err := s.workspace.AuthorizeConnectorFRPLogin(r.Context(), workspace.ConnectorTokenHash(content.Metas["lease_token"]), content.User)
			allowed = err == nil
		}
	case "NewProxy":
		var content struct {
			User struct {
				User  string            `json:"user"`
				Metas map[string]string `json:"metas"`
			} `json:"user"`
			ProxyName  string            `json:"proxy_name"`
			ProxyType  string            `json:"proxy_type"`
			RemotePort int               `json:"remote_port"`
			Metas      map[string]string `json:"metas"`
		}
		if json.Unmarshal(request.Content, &content) == nil {
			err := s.workspace.AuthorizeConnectorFRPProxy(r.Context(), workspace.ConnectorTokenHash(content.User.Metas["lease_token"]), content.User.User, content.Metas["capability"], content.ProxyName, content.ProxyType, content.RemotePort)
			allowed = err == nil
		}
	default:
		allowed = false
	}
	w.Header().Set("Cache-Control", "no-store")
	if !allowed {
		writeJSON(w, http.StatusOK, map[string]any{"reject": true, "reject_reason": "connector lease rejected"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reject": false, "unchange": true})
}

func (s *Server) authenticateConnector(r *http.Request) (workspace.Connector, string, bool) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") {
		return workspace.Connector{}, "", false
	}
	raw := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if raw == "" || len(raw) > 512 {
		return workspace.Connector{}, "", false
	}
	connector, err := s.workspace.AuthenticateConnector(r.Context(), raw)
	return connector, raw, err == nil
}

func connectorLookupWithKey(key, value string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte("lookup\x00" + value))
	return hex.EncodeToString(mac.Sum(nil))
}

func connectorDeriveWithKey(key, label, value string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte(label + "\x00" + value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func connectorRandomToken(size int) string {
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(value)
}

func connectorUserCode() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	value := make([]byte, 8)
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		panic(err)
	}
	for i := range value {
		value[i] = alphabet[int(random[i])%len(alphabet)]
	}
	return string(value[:4]) + "-" + string(value[4:])
}

func normalizeConnectorUserCode(raw string) (string, bool) {
	value := strings.ToUpper(strings.TrimSpace(raw))
	if len(value) == 8 {
		value = value[:4] + "-" + value[4:]
	}
	return value, connectorUserCodePattern.MatchString(value)
}

func decodeConnectorJSON(r *http.Request, target any) error {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("request contains trailing JSON")
	}
	return nil
}

func constantBearer(header, expected string) bool {
	if !strings.HasPrefix(header, "Bearer ") {
		return false
	}
	provided := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	return len(provided) == len(expected) && subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}
