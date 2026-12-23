package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/workspace"
)

const mobileClientConfigProvider = "mobile_client"

type mobileStoredSettings struct {
	Enabled        *bool  `json:"enabled,omitempty"`
	ApkDownloadURL string `json:"apkDownloadUrl,omitempty"`
	Version        string `json:"version,omitempty"`
}

type androidDownloadsManifest struct {
	Version           string `json:"version"`
	VersionCode       int    `json:"versionCode"`
	MinAndroidVersion string `json:"minAndroidVersion"`
	Apk               string `json:"apk"`
	AndroidApkURL     string `json:"androidApkUrl"`
	SHA256            string `json:"sha256"`
	SizeBytes         int64  `json:"sizeBytes"`
	SigningMode       string `json:"signingMode"`
}

type effectiveMobileConfig struct {
	Enabled           bool
	ExplicitEnabled   *bool
	ConfigSource      string
	ApkDownloadURL    string
	InstallPageURL    string
	Version           string
	VersionCode       int
	MinAndroidVersion string
	SHA256            string
	SizeBytes         int64
	SigningMode       string
	OverrideApkURL    string
	OverrideVersion   string
	UpdatedBy         string
	UpdatedAt         string
}

func validMobileArtifactFilename(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" &&
		len(name) <= 200 &&
		!strings.HasPrefix(name, ".") &&
		!strings.ContainsAny(name, `/\?#`) &&
		!strings.Contains(name, "..") &&
		!strings.ContainsFunc(name, unicode.IsControl) &&
		!strings.ContainsFunc(name, unicode.IsSpace)
}

func (s *Server) resolveMobileConfig(ctx context.Context) effectiveMobileConfig {
	eff := effectiveMobileConfig{
		ConfigSource: "unconfigured",
	}
	envApkURL := strings.TrimSpace(s.cfg.AndroidDownloadURL)
	if envApkURL != "" && validClientDownloadURL(envApkURL) {
		eff.ApkDownloadURL = envApkURL
	}
	eff.Version = strings.TrimSpace(s.cfg.AndroidVersion)
	envConfigured := eff.ApkDownloadURL != "" || strings.TrimSpace(s.cfg.AndroidDownloadsManifestURL) != ""
	if envConfigured {
		eff.ConfigSource = "env"
	}

	if s.workspace != nil && s.integrationCodec != nil {
		if cred, ok, err := s.workspace.IntegrationCredential(ctx, s.integrationCodec, mobileClientConfigProvider, workspace.IntegrationScopePlatform); err == nil && ok {
			var stored mobileStoredSettings
			if json.Unmarshal([]byte(cred.PayloadJSON), &stored) == nil {
				eff.ConfigSource = "database"
				eff.UpdatedBy = cred.UpdatedBy
				eff.UpdatedAt = cred.UpdatedAt
				eff.ExplicitEnabled = stored.Enabled
				if v := strings.TrimSpace(stored.Version); v != "" {
					eff.Version = v
					eff.OverrideVersion = v
				}
				if v := strings.TrimSpace(stored.ApkDownloadURL); v != "" && validClientDownloadURL(v) {
					eff.ApkDownloadURL = v
					eff.OverrideApkURL = v
				}
			}
		}
	}

	disabledExplicitly := eff.ExplicitEnabled != nil && !*eff.ExplicitEnabled
	var manifest androidDownloadsManifest
	var manifestURL string
	if !disabledExplicitly && strings.TrimSpace(s.cfg.AndroidDownloadsManifestURL) != "" {
		if fetched, ok := fetchAndroidDownloadsManifest(ctx, s.cfg.AndroidDownloadsManifestURL); ok {
			manifest = fetched
			if manifest.AndroidApkURL != "" && validClientDownloadURL(manifest.AndroidApkURL) {
				manifestURL = manifest.AndroidApkURL
			} else if manifest.Apk != "" && validMobileArtifactFilename(manifest.Apk) {
				manifestURL = "/downloads/android/" + manifest.Apk
			}
			if eff.Version == "" && manifest.Version != "" && len(manifest.Version) <= 40 {
				eff.Version = manifest.Version
			}
			if eff.ApkDownloadURL == "" && manifestURL != "" {
				eff.ApkDownloadURL = manifestURL
			}
			if eff.ApkDownloadURL != "" && eff.ApkDownloadURL == manifestURL {
				eff.SHA256 = manifest.SHA256
				eff.SizeBytes = manifest.SizeBytes
				eff.SigningMode = manifest.SigningMode
				eff.VersionCode = manifest.VersionCode
				eff.MinAndroidVersion = manifest.MinAndroidVersion
			}
		}
	}

	if !disabledExplicitly && eff.ApkDownloadURL != "" {
		eff.Enabled = true
	} else if eff.ExplicitEnabled != nil && *eff.ExplicitEnabled && eff.ApkDownloadURL != "" {
		eff.Enabled = true
	}

	if eff.Enabled && (strings.HasPrefix(eff.ApkDownloadURL, "/downloads/android/") || strings.Contains(s.cfg.AndroidDownloadsManifestURL, "/downloads/android/")) {
		eff.InstallPageURL = "/downloads/android/"
	}
	if eff.Enabled && eff.MinAndroidVersion == "" {
		eff.MinAndroidVersion = "10"
	}
	return eff
}

func fetchAndroidDownloadsManifest(ctx context.Context, manifestURL string) (androidDownloadsManifest, bool) {
	var manifest androidDownloadsManifest
	if !fetchDownloadsManifestJSON(ctx, manifestURL, &manifest) {
		return androidDownloadsManifest{}, false
	}
	manifest.Version = strings.TrimSpace(manifest.Version)
	manifest.MinAndroidVersion = strings.TrimSpace(manifest.MinAndroidVersion)
	manifest.Apk = strings.TrimSpace(manifest.Apk)
	manifest.AndroidApkURL = strings.TrimSpace(manifest.AndroidApkURL)
	manifest.SHA256 = strings.TrimSpace(manifest.SHA256)
	manifest.SigningMode = strings.TrimSpace(manifest.SigningMode)
	return manifest, true
}

func canonicalHTTPSOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" || port == "443" {
		return "https://" + host
	}
	return "https://" + host + ":" + port
}

func (s *Server) mobileConnectionTarget(r *http.Request) (serverURL, ssoOrigin, deepLinkURL string) {
	base := strings.TrimRight(s.cfg.PublicURL, "/")
	if origin := s.publicAccessOrigin(r); origin != "" {
		base = strings.TrimRight(origin, "/")
	}
	serverURL = base
	canonicalServer := canonicalHTTPSOrigin(base)
	if canonicalServer == "" {
		return serverURL, "", ""
	}
	if s.cfg.AuthMode == "oidc" {
		issuer := s.cfg.OIDCIssuer
		if s.publicAccessOrigin(r) != "" && s.cfg.OIDCPublicIssuer != "" {
			issuer = s.cfg.OIDCPublicIssuer
		}
		if candidateSSO := canonicalHTTPSOrigin(issuer); candidateSSO != "" && candidateSSO != canonicalServer {
			ssoOrigin = candidateSSO
		}
	}
	params := url.Values{}
	params.Set("server", canonicalServer)
	if ssoOrigin != "" {
		params.Set("sso", ssoOrigin)
	}
	deepLinkURL = "tugantry://connect?" + params.Encode()
	return canonicalServer, ssoOrigin, deepLinkURL
}

func (s *Server) mobileSettingsResponse(r *http.Request, eff effectiveMobileConfig, isAdmin bool) map[string]any {
	serverURL, ssoOrigin, deepLinkURL := s.mobileConnectionTarget(r)
	caCertURL := ""
	if s.caPEMFromConfigOrConnector(s.resolveConnectorConfig(r.Context())) != "" {
		caCertURL = "/api/v1/connectors/ca.crt"
	}
	payload := map[string]any{
		"enabled":           eff.Enabled,
		"configSource":      eff.ConfigSource,
		"canConfigure":      isAdmin,
		"apkUrl":            eff.ApkDownloadURL,
		"installPageUrl":    eff.InstallPageURL,
		"version":           eff.Version,
		"versionCode":       eff.VersionCode,
		"minAndroidVersion": eff.MinAndroidVersion,
		"sha256":            eff.SHA256,
		"sizeBytes":         eff.SizeBytes,
		"signingMode":       eff.SigningMode,
		"serverUrl":         serverURL,
		"ssoOrigin":         ssoOrigin,
		"deepLinkUrl":       deepLinkURL,
		"caCertificateUrl":  caCertURL,
	}
	if isAdmin {
		enabledVal := eff.Enabled
		if eff.ExplicitEnabled != nil {
			enabledVal = *eff.ExplicitEnabled
		}
		payload["adminConfig"] = map[string]any{
			"enabled":        enabledVal,
			"apkDownloadUrl": eff.OverrideApkURL,
			"version":        eff.OverrideVersion,
			"updatedBy":      eff.UpdatedBy,
			"updatedAt":      eff.UpdatedAt,
		}
	}
	return payload
}

func (s *Server) getMobileSettings(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	eff := s.resolveMobileConfig(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.mobileSettingsResponse(r, eff, s.canConfigureLLM(p)))
}

func (s *Server) putMobileSettings(w http.ResponseWriter, r *http.Request) {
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
		Enabled        *bool  `json:"enabled"`
		ApkDownloadURL string `json:"apkDownloadUrl"`
		Version        string `json:"version"`
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_mobile_config", "message": "请求格式无效"})
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_mobile_config", "message": "请求包含多余字段"})
		return
	}

	apkURL := strings.TrimSpace(input.ApkDownloadURL)
	version := strings.TrimSpace(input.Version)
	if len(version) > 40 || !validClientDownloadURL(apkURL) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_mobile_config", "message": "APK 下载链接或版本号无效（需为 /downloads/ 站内路径或 https:// 地址）"})
		return
	}

	stored := mobileStoredSettings{
		Enabled:        input.Enabled,
		ApkDownloadURL: apkURL,
		Version:        version,
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "mobile_config_encode_failed"})
		return
	}
	hint := apkURL
	if hint == "" {
		hint = "configured"
	}
	if _, err := s.workspace.SaveIntegrationCredential(r.Context(), s.integrationCodec, workspace.IntegrationCredential{
		Provider:    mobileClientConfigProvider,
		Scope:       workspace.IntegrationScopePlatform,
		PayloadJSON: string(encoded),
		Hint:        hint,
		Fingerprint: workspace.CredentialFingerprint(string(encoded)),
		UpdatedBy:   p.Username,
	}); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "mobile_config_save_failed"})
		return
	}

	updated := s.resolveMobileConfig(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.mobileSettingsResponse(r, updated, true))
}

func (s *Server) deleteMobileSettings(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	if !s.canConfigureLLM(p) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin_required"})
		return
	}
	if err := s.workspace.DeleteIntegrationCredential(r.Context(), mobileClientConfigProvider, workspace.IntegrationScopePlatform); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "mobile_config_delete_failed"})
		return
	}
	updated := s.resolveMobileConfig(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.mobileSettingsResponse(r, updated, true))
}
