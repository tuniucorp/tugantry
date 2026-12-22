package httpapi

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testConnectorCAPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "TuGantry Connector Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestWindowsConnectorDeviceFlowAndFRPPluginAuthorization(t *testing.T) {
	s := devServer(&fakeAgent{})
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, []byte("-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.cfg.ConnectorEnabled = true
	s.cfg.ConnectorTokenKey = "connector-token-key-012345678901234567890"
	s.cfg.ConnectorFRPServerAddr = "connector.example.test"
	s.cfg.ConnectorFRPServerPort = 7000
	s.cfg.ConnectorFRPServerName = "connector.example.test"
	s.cfg.ConnectorFRPTrustedCAFile = caPath
	s.cfg.ConnectorFRPPluginToken = "frp-plugin-token-012345678901234567890"
	s.cfg.ConnectorFRPRemotePortMin, s.cfg.ConnectorFRPRemotePortMax = 24000, 24010

	start := performConnectorRequest(t, s, http.MethodPost, "/api/v1/connectors/device-authorizations", `{"client":{"name":"TuGantry Connector","version":"0.1.0","platform":"win32","arch":"x64"}}`, "", nil)
	if start.Code != http.StatusCreated {
		t.Fatalf("start status=%d body=%s", start.Code, start.Body.String())
	}
	var pairing struct {
		DeviceCode      string `json:"deviceCode"`
		UserCode        string `json:"userCode"`
		VerificationURI string `json:"verificationUri"`
	}
	if json.Unmarshal(start.Body.Bytes(), &pairing) != nil || pairing.DeviceCode == "" || pairing.UserCode == "" || pairing.VerificationURI != "http://tugantry.test/skills/local-computer" {
		t.Fatalf("pairing=%+v body=%s", pairing, start.Body.String())
	}
	pending := performConnectorRequest(t, s, http.MethodPost, "/api/v1/connectors/device-token", `{"deviceCode":"`+pairing.DeviceCode+`"}`, "", nil)
	if pending.Code != http.StatusPreconditionRequired {
		t.Fatalf("pending status=%d body=%s", pending.Code, pending.Body.String())
	}
	cookie := loginCookie(t, s)
	status := performConnectorRequest(t, s, http.MethodGet, "/api/v1/settings/connectors/pairing/"+pairing.UserCode, "", "", cookie)
	if status.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", status.Code, status.Body.String())
	}
	approved := performConnectorRequest(t, s, http.MethodPost, "/api/v1/settings/connectors/pairing/"+pairing.UserCode+"/approve", `{}`, "http://tugantry.test", cookie)
	if approved.Code != http.StatusOK {
		t.Fatalf("approve=%d body=%s", approved.Code, approved.Body.String())
	}
	tokenResponse := performConnectorRequest(t, s, http.MethodPost, "/api/v1/connectors/device-token", `{"deviceCode":"`+pairing.DeviceCode+`"}`, "", nil)
	var token struct {
		ConnectorToken string `json:"connectorToken"`
	}
	if tokenResponse.Code != http.StatusOK || json.Unmarshal(tokenResponse.Body.Bytes(), &token) != nil || token.ConnectorToken == "" {
		t.Fatalf("exchange=%d body=%s", tokenResponse.Code, tokenResponse.Body.String())
	}
	leaseResponse := performConnectorRequest(t, s, http.MethodGet, "/api/v1/connectors/lease", "", "Bearer "+token.ConnectorToken, nil)
	var lease struct {
		LeaseID      string `json:"leaseId"`
		LeaseToken   string `json:"leaseToken"`
		ServerName   string `json:"serverName"`
		TrustedCAPEM string `json:"trustedCaPEM"`
		Capabilities []struct {
			ID         string `json:"id"`
			ProxyName  string `json:"proxyName"`
			RemotePort int    `json:"remotePort"`
		} `json:"capabilities"`
	}
	if leaseResponse.Code != http.StatusOK || json.Unmarshal(leaseResponse.Body.Bytes(), &lease) != nil || lease.LeaseID == "" || lease.LeaseToken == "" || lease.ServerName == "" || lease.TrustedCAPEM == "" || len(lease.Capabilities) != 3 || lease.Capabilities[0].ID != "connector.health" || lease.Capabilities[1].ID != "browser.chrome" || lease.Capabilities[2].ID != "computer.files" {
		t.Fatalf("lease=%d body=%s", leaseResponse.Code, leaseResponse.Body.String())
	}
	heartbeat := performConnectorRequest(t, s, http.MethodPost, "/api/v1/connectors/heartbeat", "", "Bearer "+token.ConnectorToken, nil)
	if heartbeat.Code != http.StatusNoContent {
		t.Fatalf("heartbeat=%d body=%s", heartbeat.Code, heartbeat.Body.String())
	}
	frpUser := "connector_" + lease.LeaseID
	loginBody, _ := json.Marshal(map[string]any{"version": "0.1.0", "op": "Login", "content": map[string]any{"user": frpUser, "metas": map[string]string{"lease_token": lease.LeaseToken}}})
	pluginLogin := performConnectorRequest(t, s, http.MethodPost, "/internal/v1/connectors/frp/auth?op=Login", string(loginBody), "Bearer "+s.cfg.ConnectorFRPPluginToken, nil)
	if pluginLogin.Code != http.StatusOK || bytes.Contains(pluginLogin.Body.Bytes(), []byte(`"reject":true`)) {
		t.Fatalf("plugin login=%d body=%s", pluginLogin.Code, pluginLogin.Body.String())
	}
	wrongLoginBody, _ := json.Marshal(map[string]any{"version": "0.1.0", "op": "Login", "content": map[string]any{"user": "connector_wrong", "metas": map[string]string{"lease_token": lease.LeaseToken}}})
	wrongLogin := performConnectorRequest(t, s, http.MethodPost, "/internal/v1/connectors/frp/auth?op=Login", string(wrongLoginBody), "Bearer "+s.cfg.ConnectorFRPPluginToken, nil)
	if wrongLogin.Code != http.StatusOK || !bytes.Contains(wrongLogin.Body.Bytes(), []byte(`"reject":true`)) {
		t.Fatalf("wrong user login=%d body=%s", wrongLogin.Code, wrongLogin.Body.String())
	}
	capability := lease.Capabilities[0]
	proxyBody, _ := json.Marshal(map[string]any{"version": "0.1.0", "op": "NewProxy", "content": map[string]any{"user": map[string]any{"user": frpUser, "metas": map[string]string{"lease_token": lease.LeaseToken}}, "proxy_name": frpUser + "." + capability.ProxyName, "proxy_type": "tcp", "remote_port": capability.RemotePort, "metas": map[string]string{"capability": capability.ID}}})
	pluginProxy := performConnectorRequest(t, s, http.MethodPost, "/internal/v1/connectors/frp/auth?op=NewProxy", string(proxyBody), "Bearer "+s.cfg.ConnectorFRPPluginToken, nil)
	if pluginProxy.Code != http.StatusOK || bytes.Contains(pluginProxy.Body.Bytes(), []byte(`"reject":true`)) {
		t.Fatalf("plugin proxy=%d body=%s", pluginProxy.Code, pluginProxy.Body.String())
	}
	rawProxyBody, _ := json.Marshal(map[string]any{"version": "0.1.0", "op": "NewProxy", "content": map[string]any{"user": map[string]any{"user": frpUser, "metas": map[string]string{"lease_token": lease.LeaseToken}}, "proxy_name": capability.ProxyName, "proxy_type": "tcp", "remote_port": capability.RemotePort, "metas": map[string]string{"capability": capability.ID}}})
	rawProxy := performConnectorRequest(t, s, http.MethodPost, "/internal/v1/connectors/frp/auth?op=NewProxy", string(rawProxyBody), "Bearer "+s.cfg.ConnectorFRPPluginToken, nil)
	if rawProxy.Code != http.StatusOK || !bytes.Contains(rawProxy.Body.Bytes(), []byte(`"reject":true`)) {
		t.Fatalf("raw proxy=%d body=%s", rawProxy.Code, rawProxy.Body.String())
	}
	proxyBody = bytes.Replace(proxyBody, []byte(`"remote_port":24000`), []byte(`"remote_port":22`), 1)
	rejected := performConnectorRequest(t, s, http.MethodPost, "/internal/v1/connectors/frp/auth?op=NewProxy", string(proxyBody), "Bearer "+s.cfg.ConnectorFRPPluginToken, nil)
	if rejected.Code != http.StatusOK || !bytes.Contains(rejected.Body.Bytes(), []byte(`"reject":true`)) {
		t.Fatalf("invalid proxy=%d body=%s", rejected.Code, rejected.Body.String())
	}
	released := performConnectorRequest(t, s, http.MethodDelete, "/api/v1/connectors/lease", "", "Bearer "+token.ConnectorToken, nil)
	if released.Code != http.StatusNoContent {
		t.Fatalf("release=%d body=%s", released.Code, released.Body.String())
	}
	rejectedAfterRelease := performConnectorRequest(t, s, http.MethodPost, "/internal/v1/connectors/frp/auth?op=Login", string(loginBody), "Bearer "+s.cfg.ConnectorFRPPluginToken, nil)
	if rejectedAfterRelease.Code != http.StatusOK || !bytes.Contains(rejectedAfterRelease.Body.Bytes(), []byte(`"reject":true`)) {
		t.Fatalf("released lease login=%d body=%s", rejectedAfterRelease.Code, rejectedAfterRelease.Body.String())
	}
}

func performConnectorRequest(t *testing.T, server *Server, method, path, body, authorization string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, "http://tugantry.test"+path, bytes.NewBufferString(body))
	if authorization != "" {
		if authorization == "http://tugantry.test" {
			request.Header.Set("Origin", authorization)
		} else {
			request.Header.Set("Authorization", authorization)
		}
	}
	if cookie != nil {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}

func TestConnectorRejectsUnsupportedPlatformArchitectures(t *testing.T) {
	s := devServer(&fakeAgent{})
	s.cfg.ConnectorEnabled = true
	s.cfg.ConnectorTokenKey = "connector-token-key-012345678901234567890"
	for _, client := range []string{`"platform":"win32","arch":"arm64"`, `"platform":"win32","arch":"ia32"`, `"platform":"linux","arch":"x64"`} {
		response := performConnectorRequest(t, s, http.MethodPost, "/api/v1/connectors/device-authorizations", `{"client":{"name":"TuGantry Connector","version":"0.4.0",`+client+`}}`, "", nil)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("unsupported client accepted: %s", client)
		}
	}
}

func TestDynamicConnectorConfigurationInSkillsUIWithoutEnv(t *testing.T) {
	s := builtinServer(t, "http://127.0.0.1:11434/v1")
	adminCookie, memberCookie, _ := setupAdminAndMember(t, s)
	caPEM := testConnectorCAPEM(t)

	// Initially unconfigured: non-admin and admin both receive 200 with enabled=false.
	memberInitial := jsonRequest(t, s, http.MethodGet, "/api/v1/settings/connectors", nil, memberCookie)
	if memberInitial.Code != http.StatusOK || bytes.Contains(memberInitial.Body.Bytes(), []byte(`"adminConfig"`)) || !bytes.Contains(memberInitial.Body.Bytes(), []byte(`"canConfigure":false`)) {
		t.Fatalf("member initial=%d body=%s", memberInitial.Code, memberInitial.Body.String())
	}
	adminInitial := jsonRequest(t, s, http.MethodGet, "/api/v1/settings/connectors", nil, adminCookie)
	if adminInitial.Code != http.StatusOK || !bytes.Contains(adminInitial.Body.Bytes(), []byte(`"canConfigure":true`)) {
		t.Fatalf("admin initial=%d body=%s", adminInitial.Code, adminInitial.Body.String())
	}

	// Non-admin cannot save connector config.
	payload := map[string]any{
		"enabled":                true,
		"frpServerAddr":          "frp.example.com",
		"frpServerPort":          7000,
		"frpServerName":          "frp.example.com",
		"frpInternalHost":        "127.0.0.1",
		"frpTrustedCaPem":        caPEM,
		"generateFrpPluginToken": true,
		"version":                "0.5.0",
		"macArm64DownloadUrl":    "https://releases.example.com/tugantry-connector-0.5.0-arm64.dmg",
	}
	forbidden := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/connectors/config", payload, memberCookie)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("non-admin put status=%d body=%s", forbidden.Code, forbidden.Body.String())
	}

	// Admin configures FRP & download URLs dynamically without any env vars.
	saved := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/connectors/config", payload, adminCookie)
	if saved.Code != http.StatusOK {
		t.Fatalf("admin put status=%d body=%s", saved.Code, saved.Body.String())
	}
	var savedBody struct {
		Enabled                 bool   `json:"enabled"`
		Configured              bool   `json:"configured"`
		GeneratedFRPPluginToken string `json:"generatedFrpPluginToken"`
		Downloads               []struct {
			ID   string `json:"id"`
			Href string `json:"href"`
		} `json:"downloads"`
	}
	if json.Unmarshal(saved.Body.Bytes(), &savedBody) != nil || !savedBody.Enabled || !savedBody.Configured || len(savedBody.GeneratedFRPPluginToken) < 32 || len(savedBody.Downloads) != 1 || savedBody.Downloads[0].ID != "mac-arm64" {
		t.Fatalf("savedBody=%+v raw=%s", savedBody, saved.Body.String())
	}
	if bytes.Contains(saved.Body.Bytes(), []byte("-----BEGIN CERTIFICATE-----")) {
		t.Fatalf("CA PEM should not be returned verbatim in settings response")
	}

	// Pairing and lease now succeed using DB-configured TuGantry Connector client.
	start := performConnectorRequest(t, s, http.MethodPost, "/api/v1/connectors/device-authorizations", `{"client":{"name":"TuGantry Connector","version":"0.5.0","platform":"darwin","arch":"arm64"}}`, "", nil)
	if start.Code != http.StatusCreated {
		t.Fatalf("dynamic start=%d body=%s", start.Code, start.Body.String())
	}
	var pairing struct {
		DeviceCode string `json:"deviceCode"`
		UserCode   string `json:"userCode"`
	}
	_ = json.Unmarshal(start.Body.Bytes(), &pairing)
	if approved := jsonRequest(t, s, http.MethodPost, "/api/v1/settings/connectors/pairing/"+pairing.UserCode+"/approve", map[string]any{}, memberCookie); approved.Code != http.StatusOK {
		t.Fatalf("approve=%d body=%s", approved.Code, approved.Body.String())
	}
	tokenResp := performConnectorRequest(t, s, http.MethodPost, "/api/v1/connectors/device-token", `{"deviceCode":"`+pairing.DeviceCode+`"}`, "", nil)
	var token struct {
		ConnectorToken string `json:"connectorToken"`
	}
	if tokenResp.Code != http.StatusOK || json.Unmarshal(tokenResp.Body.Bytes(), &token) != nil {
		t.Fatalf("token=%d body=%s", tokenResp.Code, tokenResp.Body.String())
	}
	leaseResp := performConnectorRequest(t, s, http.MethodGet, "/api/v1/connectors/lease", "", "Bearer "+token.ConnectorToken, nil)
	if leaseResp.Code != http.StatusOK || !bytes.Contains(leaseResp.Body.Bytes(), []byte(`"serverAddr":"frp.example.com"`)) {
		t.Fatalf("lease=%d body=%s", leaseResp.Code, leaseResp.Body.String())
	}
	var lease struct {
		LeaseID    string `json:"leaseId"`
		LeaseToken string `json:"leaseToken"`
	}
	_ = json.Unmarshal(leaseResp.Body.Bytes(), &lease)
	loginBody, _ := json.Marshal(map[string]any{"version": "0.1.0", "op": "Login", "content": map[string]any{"user": "connector_" + lease.LeaseID, "metas": map[string]string{"lease_token": lease.LeaseToken}}})
	pluginLogin := performConnectorRequest(t, s, http.MethodPost, "/internal/v1/connectors/frp/auth?op=Login", string(loginBody), "Bearer "+savedBody.GeneratedFRPPluginToken, nil)
	if pluginLogin.Code != http.StatusOK || bytes.Contains(pluginLogin.Body.Bytes(), []byte(`"reject":true`)) {
		t.Fatalf("plugin login with generated token=%d body=%s", pluginLogin.Code, pluginLogin.Body.String())
	}

	// Clearing config resets connector to unconfigured.
	cleared := jsonRequest(t, s, http.MethodDelete, "/api/v1/settings/connectors/config", nil, adminCookie)
	if cleared.Code != http.StatusOK || !bytes.Contains(cleared.Body.Bytes(), []byte(`"configSource":"unconfigured"`)) {
		t.Fatalf("cleared=%d body=%s", cleared.Code, cleared.Body.String())
	}
}

func TestConnectorRelativeDownloadsManifestAndCACertDownload(t *testing.T) {
	caPEM := testConnectorCAPEM(t)
	manifestSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_, _ = w.Write([]byte(`{"version":"0.4.4","macArm64Url":"/downloads/connector/TuGantry-Connector-0.4.4-arm64.dmg","winX64Url":"/downloads/connector/TuGantry-Connector-0.4.4-x64-setup.exe","macX64Url":"http://evil.example.com/bad.dmg"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer manifestSrv.Close()

	s := builtinServer(t, "http://127.0.0.1:11434/v1")
	adminCookie, memberCookie, _ := setupAdminAndMember(t, s)
	caPath := filepath.Join(t.TempDir(), "oidc-ca.crt")
	if err := os.WriteFile(caPath, []byte(caPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	s.cfg.OIDCCAFile = caPath
	s.cfg.ConnectorDownloadsManifestURL = manifestSrv.URL + "/manifest.json"

	// Manifest exposes only valid same-origin /downloads/... or HTTPS items.
	resp := jsonRequest(t, s, http.MethodGet, "/api/v1/settings/connectors", nil, memberCookie)
	if resp.Code != http.StatusOK {
		t.Fatalf("settings status=%d body=%s", resp.Code, resp.Body.String())
	}
	var payload struct {
		CACertificateURL string `json:"caCertificateUrl"`
		Downloads        []struct {
			ID   string `json:"id"`
			Href string `json:"href"`
		} `json:"downloads"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode=%v body=%s", err, resp.Body.String())
	}
	if payload.CACertificateURL != "/api/v1/connectors/ca.crt" {
		t.Fatalf("unexpected caCertificateUrl: %+v", payload)
	}
	if len(payload.Downloads) != 2 || payload.Downloads[0].Href != "/downloads/connector/TuGantry-Connector-0.4.4-x64-setup.exe" || payload.Downloads[1].Href != "/downloads/connector/TuGantry-Connector-0.4.4-arm64.dmg" {
		t.Fatalf("unexpected manifest downloads: %+v", payload.Downloads)
	}

	// CA cert endpoint serves public PEM certificate with attachment headers.
	caResp := performConnectorRequest(t, s, http.MethodGet, "/api/v1/connectors/ca.crt", "", "", nil)
	if caResp.Code != http.StatusOK || !bytes.Contains(caResp.Body.Bytes(), []byte("BEGIN CERTIFICATE")) || bytes.Contains(caResp.Body.Bytes(), []byte("PRIVATE KEY")) {
		t.Fatalf("ca download=%d body=%s", caResp.Code, caResp.Body.String())
	}

	// Path traversal in relative /downloads/ URL is rejected by admin config save.
	bad := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/connectors/config", map[string]any{
		"enabled":             false,
		"macArm64DownloadUrl": "/downloads/../../etc/passwd",
	}, adminCookie)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for traversal download url, got %d body=%s", bad.Code, bad.Body.String())
	}

	// Safe relative /downloads/ URL is accepted in admin config save.
	good := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/connectors/config", map[string]any{
		"enabled":             false,
		"macArm64DownloadUrl": "/downloads/connector/custom-arm64.dmg",
	}, adminCookie)
	if good.Code != http.StatusOK {
		t.Fatalf("expected 200 for safe relative download url, got %d body=%s", good.Code, good.Body.String())
	}
}
