package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMobileDownloadsManifestAndDeepLink(t *testing.T) {
	manifestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/downloads/android/manifest.json":
			_, _ = w.Write([]byte(`{
				"version":"0.2.0",
				"versionCode":200,
				"minAndroidVersion":"10",
				"apk":"TuGantry-Android-0.2.0.apk",
				"androidApkUrl":"/downloads/android/TuGantry-Android-0.2.0.apk",
				"sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				"sizeBytes":4194304,
				"signingMode":"ad_hoc_ci"
			}`))
		case "/bad/manifest.json":
			_, _ = w.Write([]byte(`{"version":"0.2.0","androidApkUrl":"http://evil.example.com/app.apk"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer manifestSrv.Close()

	s := builtinServer(t, "http://127.0.0.1:11434/v1")
	adminCookie, memberCookie, _ := setupAdminAndMember(t, s)
	s.cfg.PublicURL = "https://tugantry.example.com:8443/"
	s.cfg.AuthMode = "oidc"
	s.cfg.OIDCIssuer = "https://sso.example.com/realms/tugantry"
	s.cfg.AndroidDownloadsManifestURL = manifestSrv.URL + "/downloads/android/manifest.json"

	resp := jsonRequest(t, s, http.MethodGet, "/api/v1/settings/mobile", nil, memberCookie)
	if resp.Code != http.StatusOK {
		t.Fatalf("get mobile settings=%d body=%s", resp.Code, resp.Body.String())
	}
	var payload struct {
		Enabled           bool   `json:"enabled"`
		CanConfigure      bool   `json:"canConfigure"`
		ConfigSource      string `json:"configSource"`
		ApkURL            string `json:"apkUrl"`
		InstallPageURL    string `json:"installPageUrl"`
		Version           string `json:"version"`
		SHA256            string `json:"sha256"`
		SizeBytes         int64  `json:"sizeBytes"`
		SigningMode       string `json:"signingMode"`
		MinAndroidVersion string `json:"minAndroidVersion"`
		ServerURL         string `json:"serverUrl"`
		SSOOrigin         string `json:"ssoOrigin"`
		DeepLinkURL       string `json:"deepLinkUrl"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode=%v body=%s", err, resp.Body.String())
	}
	if !payload.Enabled || payload.CanConfigure || payload.ConfigSource != "env" {
		t.Fatalf("unexpected status flags: %+v", payload)
	}
	if payload.ApkURL != "/downloads/android/TuGantry-Android-0.2.0.apk" || payload.InstallPageURL != "/downloads/android/" {
		t.Fatalf("unexpected apk/install urls: %+v", payload)
	}
	if payload.SHA256 != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" || payload.SizeBytes != 4194304 || payload.SigningMode != "ad_hoc_ci" {
		t.Fatalf("unexpected manifest metadata: %+v", payload)
	}
	if payload.ServerURL != "https://tugantry.example.com:8443" || payload.SSOOrigin != "https://sso.example.com" {
		t.Fatalf("unexpected server/sso origins: %+v", payload)
	}
	expectedDeepLink := "tugantry://connect?server=https%3A%2F%2Ftugantry.example.com%3A8443&sso=https%3A%2F%2Fsso.example.com"
	if payload.DeepLinkURL != expectedDeepLink {
		t.Fatalf("deepLinkUrl = %q, want %q", payload.DeepLinkURL, expectedDeepLink)
	}

	// Same-origin OIDC issuer must omit sso param from deep link.
	s.cfg.OIDCIssuer = "https://tugantry.example.com:8443/auth/realms/tugantry"
	sameOriginResp := jsonRequest(t, s, http.MethodGet, "/api/v1/settings/mobile", nil, memberCookie)
	var sameOriginPayload struct {
		SSOOrigin   string `json:"ssoOrigin"`
		DeepLinkURL string `json:"deepLinkUrl"`
	}
	_ = json.Unmarshal(sameOriginResp.Body.Bytes(), &sameOriginPayload)
	if sameOriginPayload.SSOOrigin != "" || sameOriginPayload.DeepLinkURL != "tugantry://connect?server=https%3A%2F%2Ftugantry.example.com%3A8443" {
		t.Fatalf("expected same-origin OIDC to omit sso param: %+v", sameOriginPayload)
	}

	// Untrusted plain HTTP URL in manifest must be ignored.
	s.cfg.AndroidDownloadsManifestURL = manifestSrv.URL + "/bad/manifest.json"
	badManifestResp := jsonRequest(t, s, http.MethodGet, "/api/v1/settings/mobile", nil, memberCookie)
	if !bytes.Contains(badManifestResp.Body.Bytes(), []byte(`"enabled":false`)) || !bytes.Contains(badManifestResp.Body.Bytes(), []byte(`"apkUrl":""`)) {
		t.Fatalf("expected untrusted manifest download URL to be ignored: %s", badManifestResp.Body.String())
	}

	// Non-admin cannot modify mobile settings.
	forbidden := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/mobile", map[string]any{
		"apkDownloadUrl": "https://releases.example.com/TuGantry-Android-0.3.0.apk",
	}, memberCookie)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("non-admin PUT status=%d body=%s", forbidden.Code, forbidden.Body.String())
	}

	// Path traversal is rejected on admin override.
	traversal := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/mobile", map[string]any{
		"apkDownloadUrl": "/downloads/../../etc/passwd",
	}, adminCookie)
	if traversal.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal url, got %d body=%s", traversal.Code, traversal.Body.String())
	}

	// Admin override overrides APK URL and omits stale manifest SHA-256.
	s.cfg.AndroidDownloadsManifestURL = manifestSrv.URL + "/downloads/android/manifest.json"
	overridden := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/mobile", map[string]any{
		"apkDownloadUrl": "https://releases.example.com/TuGantry-Android-0.3.0.apk",
		"version":        "0.3.0",
	}, adminCookie)
	if overridden.Code != http.StatusOK {
		t.Fatalf("admin override PUT status=%d body=%s", overridden.Code, overridden.Body.String())
	}
	if !bytes.Contains(overridden.Body.Bytes(), []byte(`"apkUrl":"https://releases.example.com/TuGantry-Android-0.3.0.apk"`)) ||
		!bytes.Contains(overridden.Body.Bytes(), []byte(`"sha256":""`)) ||
		!bytes.Contains(overridden.Body.Bytes(), []byte(`"configSource":"database"`)) {
		t.Fatalf("unexpected override payload: %s", overridden.Body.String())
	}

	// Explicit disable hides downloads even when manifest URL is set.
	disabled := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/mobile", map[string]any{
		"enabled": false,
	}, adminCookie)
	if disabled.Code != http.StatusOK || !bytes.Contains(disabled.Body.Bytes(), []byte(`"enabled":false`)) || !bytes.Contains(disabled.Body.Bytes(), []byte(`"apkUrl":""`)) {
		t.Fatalf("expected explicit disable to suppress downloads: %d %s", disabled.Code, disabled.Body.String())
	}

	// Delete restores env/manifest resolution.
	cleared := jsonRequest(t, s, http.MethodDelete, "/api/v1/settings/mobile", nil, adminCookie)
	if cleared.Code != http.StatusOK || !bytes.Contains(cleared.Body.Bytes(), []byte(`"enabled":true`)) || !bytes.Contains(cleared.Body.Bytes(), []byte(`"configSource":"env"`)) {
		t.Fatalf("expected DELETE to restore env config: %d %s", cleared.Code, cleared.Body.String())
	}
}
