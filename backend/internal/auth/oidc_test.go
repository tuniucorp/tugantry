package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

func TestSilentLoginURLUsesPromptNoneAndPKCE(t *testing.T) {
	o := &OIDC{oauth: oauth2.Config{ClientID: "tugantry", RedirectURL: "https://tugantry.test/api/v1/auth/callback", Endpoint: oauth2.Endpoint{AuthURL: "https://sso.test/authorize"}, Scopes: []string{oidc.ScopeOpenID, "profile", "email", offlineAccessScope}}, pending: map[string]pendingLogin{}}
	loginURL, _, err := o.SilentLoginURL(t.Context(), InitializationTrace{})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(loginURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if query.Get("prompt") != "none" || query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" || query.Get("nonce") == "" || !strings.Contains(query.Get("scope"), offlineAccessScope) {
		t.Fatalf("silent login query=%v", query)
	}
}

func TestRevokeRefreshTokenUsesTrustedProviderEndpoint(t *testing.T) {
	var revoked string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		clientID, secret, ok := r.BasicAuth()
		if !ok || clientID != "tugantry" || secret != "client-secret" || r.Form.Get("token_type_hint") != "refresh_token" {
			t.Fatalf("unexpected revocation request auth=%q/%q form=%v", clientID, secret, r.Form)
		}
		revoked = r.Form.Get("token")
		w.WriteHeader(http.StatusOK)
	}))
	defer provider.Close()
	o := &OIDC{
		issuer: provider.URL, revocationEndpoint: provider.URL + "/revoke",
		oauth: oauth2.Config{ClientID: "tugantry", ClientSecret: "client-secret"}, httpClient: provider.Client(),
	}
	if err := o.RevokeRefreshToken(t.Context(), "offline-refresh-token"); err != nil {
		t.Fatal(err)
	}
	if revoked != "offline-refresh-token" {
		t.Fatalf("revoked token=%q", revoked)
	}
	o.revocationEndpoint = "https://evil.example.test/revoke"
	if err := o.RevokeRefreshToken(t.Context(), "offline-refresh-token"); err == nil {
		t.Fatal("expected cross-origin revocation endpoint rejection")
	}
}

func TestTokenHasScopeRequiresOfflineAccess(t *testing.T) {
	if !tokenHasScope((&oauth2.Token{}).WithExtra(map[string]any{"scope": "openid profile offline_access"}), offlineAccessScope) {
		t.Fatal("offline_access scope was not detected")
	}
	if tokenHasScope((&oauth2.Token{}).WithExtra(map[string]any{"scope": "openid profile"}), offlineAccessScope) {
		t.Fatal("missing offline_access scope was accepted")
	}
}

func TestPrincipalRequiresConfiguredClientRoleClaim(t *testing.T) {
	o := &OIDC{issuer: "https://sso.example.test/realms/test", requiredRole: "tugantry-user"}

	principal, err := o.principal(idTokenClaims{
		Sub:               "employee-subject",
		Nonce:             "expected-nonce",
		PreferredUsername: "employee",
		Email:             "employee@example.test",
		Roles:             []string{"tugantry-user"},
	}, "expected-nonce")
	if err != nil {
		t.Fatal(err)
	}
	if principal.Subject != "employee-subject" || principal.DisplayName != "employee" || principal.Email != "employee@example.test" {
		t.Fatalf("principal=%+v", principal)
	}
}

func TestPrincipalAllowsEmptyRequiredRoleOrMatchingRoleClaim(t *testing.T) {
	openOIDC := &OIDC{issuer: "https://sso.example.test/realms/test"}
	p, err := openOIDC.principal(idTokenClaims{Sub: "employee", Nonce: "nonce", Email: "employee@example.test"}, "nonce")
	if err != nil || p.Subject != "employee" {
		t.Fatalf("optional role failed: p=%+v err=%v", p, err)
	}
	restricted := &OIDC{issuer: "https://sso.example.test/realms/test", requiredRole: "tugantry-user"}
	if _, err := restricted.principal(idTokenClaims{Sub: "employee", Nonce: "nonce", Email: "employee@example.test"}, "nonce"); err == nil {
		t.Fatal("expected missing required role rejection")
	}
}

func TestPublicIssuerAliasUsesCanonicalResourceKey(t *testing.T) {
	const (
		canonicalIssuer = "https://sso.example.test/realms/org"
		publicIssuer    = "https://sso-public.example.test/realms/org"
		sub             = "same-keycloak-user-id"
	)
	o := &OIDC{issuer: publicIssuer, resourceIssuer: canonicalIssuer, requiredRole: "tugantry-public-user"}
	principal, err := o.principal(idTokenClaims{
		Sub: sub, Nonce: "nonce", PreferredUsername: "employee", Email: "employee@example.test",
		Roles: []string{"tugantry-user", "tugantry-public-user"},
	}, "nonce")
	if err != nil {
		t.Fatal(err)
	}
	if principal.Issuer != publicIssuer {
		t.Fatalf("principal issuer=%q", principal.Issuer)
	}
	if principal.ResourceKey != ResourceKey(canonicalIssuer, sub) {
		t.Fatalf("resource key=%q want=%q", principal.ResourceKey, ResourceKey(canonicalIssuer, sub))
	}
	if principal.ResourceKey == ResourceKey(publicIssuer, sub) {
		t.Fatal("public issuer created a second employee resource key")
	}
}

func TestLogoutURLUsesProviderEndpointAndTrustedRedirect(t *testing.T) {
	o := &OIDC{
		issuer:             "https://sso.example.test/realms/org",
		endSessionEndpoint: "https://sso.example.test/realms/org/protocol/openid-connect/logout",
		oauth:              oauth2.Config{ClientID: "tugantry"},
	}
	logoutURL, err := o.LogoutURL("https://tugantry.example.test")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(logoutURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Host != "sso.example.test" || parsed.Query().Get("client_id") != "tugantry" || parsed.Query().Get("post_logout_redirect_uri") != "https://tugantry.example.test" {
		t.Fatalf("logout URL=%s", logoutURL)
	}

	o.endSessionEndpoint = "https://evil.example.test/logout"
	if _, err = o.LogoutURL("https://tugantry.example.test"); err == nil {
		t.Fatal("expected cross-origin logout endpoint rejection")
	}
}

func TestDelegateExchangesForExactAudienceWithoutRefreshToken(t *testing.T) {
	principal := Principal{Subject: "employee-subject", Username: "alice", Email: "alice@example.test"}
	delegatedJWT := unsignedTestJWT(t, map[string]any{
		"iss":                "https://sso.example.test/realms/test",
		"sub":                principal.Subject,
		"aud":                "grafana-gcx",
		"exp":                time.Now().Add(5 * time.Minute).Unix(),
		"preferred_username": principal.Username,
		"email":              principal.Email,
	})
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		username, password, ok := r.BasicAuth()
		if !ok || username != "tugantry" || password != "client-secret" {
			t.Fatalf("unexpected client authentication: %q %q %v", username, password, ok)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		want := url.Values{
			"grant_type":           {"urn:ietf:params:oauth:grant-type:token-exchange"},
			"subject_token":        {"source-access-token"},
			"subject_token_type":   {"urn:ietf:params:oauth:token-type:access_token"},
			"requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
			"scope":                {"grafana-gcx-audience"},
			"audience":             {"grafana-gcx"},
		}
		for key, values := range want {
			if got := r.Form[key]; len(got) != 1 || got[0] != values[0] {
				t.Fatalf("form[%s]=%v", key, got)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":       delegatedJWT,
			"expires_in":         300,
			"token_type":         "Bearer",
			"issued_token_type":  "urn:ietf:params:oauth:token-type:access_token",
			"refresh_expires_in": 0,
		})
	}))
	defer server.Close()

	o := &OIDC{
		issuer: "https://sso.example.test/realms/test",
		oauth: oauth2.Config{
			ClientID:     "tugantry",
			ClientSecret: "client-secret",
			Endpoint:     oauth2.Endpoint{TokenURL: server.URL},
		},
		httpClient:      server.Client(),
		verifyDelegated: func(context.Context, string, string) error { return nil },
	}
	source := &oauth2.Token{AccessToken: "source-access-token", RefreshToken: "source-refresh-token", Expiry: time.Now().Add(time.Minute)}
	refreshed, delegated, err := o.Delegate(t.Context(), principal, source, "grafana-gcx-audience", "grafana-gcx")
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 || refreshed.AccessToken != source.AccessToken || delegated.AccessToken != delegatedJWT || time.Until(delegated.Expiry) < 4*time.Minute {
		t.Fatalf("requests=%d refreshed=%+v delegated=%+v", requests, refreshed, delegated)
	}
}

func TestDelegateRejectsIdentityMismatchAndRefreshToken(t *testing.T) {
	principal := Principal{Subject: "employee-subject", Username: "alice", Email: "alice@example.test"}
	for _, tt := range []struct {
		name         string
		claims       map[string]any
		refreshToken string
	}{
		{name: "wrong audience", claims: map[string]any{"iss": "issuer", "sub": principal.Subject, "aud": "other", "exp": time.Now().Add(5 * time.Minute).Unix(), "preferred_username": principal.Username, "email": principal.Email}},
		{name: "refresh token returned", claims: map[string]any{"iss": "issuer", "sub": principal.Subject, "aud": "grafana-gcx", "exp": time.Now().Add(5 * time.Minute).Unix(), "preferred_username": principal.Username, "email": principal.Email}, refreshToken: "must-not-be-issued"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":      unsignedTestJWT(t, tt.claims),
					"expires_in":        300,
					"token_type":        "Bearer",
					"issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
					"refresh_token":     tt.refreshToken,
				})
			}))
			defer server.Close()
			o := &OIDC{issuer: "issuer", oauth: oauth2.Config{ClientID: "tugantry", ClientSecret: "secret", Endpoint: oauth2.Endpoint{TokenURL: server.URL}}, httpClient: server.Client(), verifyDelegated: func(context.Context, string, string) error { return nil }}
			_, _, err := o.Delegate(t.Context(), principal, &oauth2.Token{AccessToken: "source", Expiry: time.Now().Add(time.Minute)}, "grafana-gcx-audience", "grafana-gcx")
			if err == nil {
				t.Fatal("expected delegated token rejection")
			}
		})
	}
}

func TestDelegateWithPolicyRequiresAuthorizedPartyAndRole(t *testing.T) {
	principal := Principal{Subject: "employee-subject", Username: "alice", Email: "alice@example.test"}
	claims := map[string]any{
		"iss": "issuer", "sub": principal.Subject, "aud": "customer-communication-mcp",
		"azp": "tugantry", "iat": time.Now().Add(-time.Minute).Unix(), "nbf": time.Now().Add(-time.Minute).Unix(), "exp": time.Now().Add(5 * time.Minute).Unix(),
		"preferred_username": principal.Username,
		"resource_access":    map[string]any{"customer-communication-mcp": map[string]any{"roles": []string{"customer-communication-read-own"}}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": unsignedTestJWT(t, claims), "expires_in": 300, "token_type": "Bearer",
			"issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
		})
	}))
	defer server.Close()
	o := &OIDC{issuer: "issuer", oauth: oauth2.Config{ClientID: "tugantry", ClientSecret: "secret", Endpoint: oauth2.Endpoint{TokenURL: server.URL}}, httpClient: server.Client(), verifyDelegated: func(context.Context, string, string) error { return nil }}
	policy := DelegationPolicy{
		Scope: "customer-communication-mcp-audience", Audience: "customer-communication-mcp",
		AuthorizedParty: "tugantry", RequiredClientRole: "customer-communication-read-own", MaxLifetime: 10 * time.Minute,
	}
	_, delegated, err := o.DelegateWithPolicy(t.Context(), principal, &oauth2.Token{AccessToken: "source", Expiry: time.Now().Add(time.Minute)}, policy)
	if err != nil {
		t.Fatal(err)
	}
	if delegated.AccessToken == "" {
		t.Fatal("delegated access token is empty")
	}

	for _, mutation := range []struct {
		name  string
		apply func(map[string]any)
	}{
		{name: "wrong authorized party", apply: func(value map[string]any) { value["azp"] = "other" }},
		{name: "missing role", apply: func(value map[string]any) { value["resource_access"] = map[string]any{} }},
		{name: "wrong employee username", apply: func(value map[string]any) { value["preferred_username"] = "other" }},
		{name: "missing issued at", apply: func(value map[string]any) { delete(value, "iat") }},
		{name: "lifetime too long", apply: func(value map[string]any) { value["exp"] = time.Now().Add(11 * time.Minute).Unix() }},
		{name: "future not before", apply: func(value map[string]any) { value["nbf"] = time.Now().Add(2 * time.Minute).Unix() }},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			copyClaims := make(map[string]any, len(claims))
			for key, value := range claims {
				copyClaims[key] = value
			}
			mutation.apply(copyClaims)
			badServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"access_token": unsignedTestJWT(t, copyClaims), "expires_in": 300, "token_type": "Bearer"})
			}))
			defer badServer.Close()
			badOIDC := &OIDC{issuer: "issuer", oauth: oauth2.Config{ClientID: "tugantry", ClientSecret: "secret", Endpoint: oauth2.Endpoint{TokenURL: badServer.URL}}, httpClient: badServer.Client(), verifyDelegated: func(context.Context, string, string) error { return nil }}
			if _, _, err := badOIDC.DelegateWithPolicy(t.Context(), principal, &oauth2.Token{AccessToken: "source", Expiry: time.Now().Add(time.Minute)}, policy); err == nil {
				t.Fatal("expected delegated policy rejection")
			}
		})
	}
}

func TestHotelDelegationRequiresPositiveNumericUID(t *testing.T) {
	principal := Principal{Subject: "employee", Username: "alice"}
	for _, uid := range []any{123, "123", nil, "", 0, -1, 1.5, "employee-uuid", "1e3"} {
		claims := map[string]any{"iss": "issuer", "sub": "employee", "preferred_username": "alice", "aud": "tof-individua-hotel-mcp", "exp": time.Now().Add(5 * time.Minute).Unix(), "uid": uid}
		_, err := validateDelegatedClaims(unsignedTestJWT(t, claims), "issuer", DelegationPolicy{Audience: "tof-individua-hotel-mcp", RequireNumericUID: true}, principal)
		valid := uid == 123 || uid == "123"
		if (err == nil) != valid {
			t.Fatalf("uid %v accepted=%v", uid, err == nil)
		}
	}
}

func TestDelegateWithPolicyAcceptsOptionalNotBeforeClaim(t *testing.T) {
	principal := Principal{Subject: "employee-subject", Username: "alice", Email: "alice@example.test"}
	claims := map[string]any{
		"iss": "issuer", "sub": principal.Subject, "aud": "customer-communication-mcp",
		"azp": "tugantry", "iat": time.Now().Add(-time.Minute).Unix(), "exp": time.Now().Add(5 * time.Minute).Unix(),
		"preferred_username": principal.Username,
		"resource_access":    map[string]any{"customer-communication-mcp": map[string]any{"roles": []string{"customer-communication-read-own"}}},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": unsignedTestJWT(t, claims), "expires_in": 300, "token_type": "Bearer",
			"issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
		})
	}))
	defer server.Close()
	o := &OIDC{issuer: "issuer", oauth: oauth2.Config{ClientID: "tugantry", ClientSecret: "secret", Endpoint: oauth2.Endpoint{TokenURL: server.URL}}, httpClient: server.Client(), verifyDelegated: func(context.Context, string, string) error { return nil }}
	_, _, err := o.DelegateWithPolicy(t.Context(), principal, &oauth2.Token{AccessToken: "source", Expiry: time.Now().Add(time.Minute)}, DelegationPolicy{
		Scope: "customer-communication-mcp-audience", Audience: "customer-communication-mcp",
		AuthorizedParty: "tugantry", RequiredClientRole: "customer-communication-read-own", MaxLifetime: 10 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDelegateWithPolicyRefreshesValidSourceWhenPolicyRequiresFreshAuthorization(t *testing.T) {
	principal := Principal{Subject: "employee-subject", Username: "alice", Email: "alice@example.test"}
	claims := map[string]any{
		"iss": "issuer", "sub": principal.Subject, "aud": "customer-communication-mcp",
		"azp": "tugantry", "iat": time.Now().Add(-time.Minute).Unix(), "nbf": time.Now().Add(-time.Minute).Unix(), "exp": time.Now().Add(5 * time.Minute).Unix(),
		"preferred_username": principal.Username, "email": principal.Email,
		"resource_access": map[string]any{"customer-communication-mcp": map[string]any{"roles": []string{"customer-communication-read-all"}}},
	}
	refreshRequests := 0
	exchangeRequests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Form.Get("grant_type") {
		case "refresh_token":
			refreshRequests++
			if r.Form.Get("refresh_token") != "source-refresh-token" {
				t.Fatalf("refresh_token=%q", r.Form.Get("refresh_token"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "fresh-source-access-token", "refresh_token": "rotated-refresh-token", "expires_in": 3600, "token_type": "Bearer",
			})
		case "urn:ietf:params:oauth:grant-type:token-exchange":
			exchangeRequests++
			if r.Form.Get("subject_token") != "fresh-source-access-token" {
				t.Fatalf("subject_token=%q", r.Form.Get("subject_token"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": unsignedTestJWT(t, claims), "expires_in": 300, "token_type": "Bearer",
				"issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
			})
		default:
			t.Fatalf("unexpected grant_type=%q", r.Form.Get("grant_type"))
		}
	}))
	defer server.Close()
	o := &OIDC{
		issuer:          "issuer",
		oauth:           oauth2.Config{ClientID: "tugantry", ClientSecret: "secret", Endpoint: oauth2.Endpoint{TokenURL: server.URL}},
		httpClient:      server.Client(),
		verifyDelegated: func(context.Context, string, string) error { return nil },
	}
	refreshed, _, err := o.DelegateWithPolicy(t.Context(), principal, &oauth2.Token{
		AccessToken: "still-valid-but-stale-source", RefreshToken: "source-refresh-token", Expiry: time.Now().Add(time.Hour),
	}, DelegationPolicy{
		Scope: "customer-communication-mcp-audience", Audience: "customer-communication-mcp",
		AuthorizedParty: "tugantry", RequiredClientRole: "customer-communication-read-all", MaxLifetime: 10 * time.Minute,
		RequireFreshSource: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if refreshRequests != 1 || exchangeRequests != 1 {
		t.Fatalf("refresh requests=%d exchange requests=%d", refreshRequests, exchangeRequests)
	}
	if refreshed.AccessToken != "fresh-source-access-token" || refreshed.RefreshToken != "rotated-refresh-token" {
		t.Fatalf("refreshed source=%+v", refreshed)
	}
}

func unsignedTestJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join([]string{base64.RawURLEncoding.EncodeToString(header), base64.RawURLEncoding.EncodeToString(payload), "signature"}, ".")
}

func TestPrincipalRejectsMissingRoleOrWrongNonce(t *testing.T) {
	o := &OIDC{issuer: "https://sso.example.test/realms/test", requiredRole: "tugantry-user"}
	tests := []struct {
		name  string
		claim idTokenClaims
		nonce string
	}{
		{name: "missing role", claim: idTokenClaims{Sub: "employee", Nonce: "nonce"}, nonce: "nonce"},
		{name: "wrong nonce", claim: idTokenClaims{Sub: "employee", Nonce: "other", Roles: []string{"tugantry-user"}}, nonce: "nonce"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := o.principal(tt.claim, tt.nonce); err == nil {
				t.Fatal("expected authorization failure")
			}
		})
	}
}

func TestPrincipalMergesRolesGroupsAndRealmAccess(t *testing.T) {
	o := &OIDC{issuer: "https://sso.example.test/realms/test", requiredRole: "tugantry-user"}
	var claims idTokenClaims
	claims.Sub = "emp-1"
	claims.Nonce = "n1"
	claims.PreferredUsername = "alice"
	claims.Email = "alice@example.test"
	claims.Roles = []string{"tugantry-user", "tugantry-admin"}
	claims.RealmAccess.Roles = []string{"tugantry-admin", "realm-ops"}
	claims.Groups = []string{"platform-admins", "realm-ops", "  "}
	principal, err := o.principal(claims, "n1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"tugantry-user", "tugantry-admin", "realm-ops", "platform-admins"}
	if strings.Join(principal.Roles, ",") != strings.Join(want, ",") {
		t.Fatalf("merged roles=%v want=%v", principal.Roles, want)
	}
}

func TestNewOIDCWithOptionsTrustsCustomCAAndInternalDialAddr(t *testing.T) {
	var discoveryHits int
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		discoveryHits++
		w.Header().Set("Content-Type", "application/json")
		issuer := "https://127.0.0.1/auth/realms/tugantry"
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 issuer,
			"authorization_endpoint": issuer + "/protocol/openid-connect/auth",
			"token_endpoint":         issuer + "/protocol/openid-connect/token",
			"jwks_uri":               issuer + "/protocol/openid-connect/certs",
			"end_session_endpoint":   issuer + "/protocol/openid-connect/logout",
			"revocation_endpoint":    issuer + "/protocol/openid-connect/revoke",
		})
	}))
	defer tlsServer.Close()

	cert, err := x509.ParseCertificate(tlsServer.TLS.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}

	internalAddr := strings.TrimPrefix(tlsServer.URL, "https://")
	client, err := NewOIDCWithOptions(
		t.Context(),
		"https://127.0.0.1/auth/realms/tugantry",
		"tugantry",
		"client-secret",
		"https://127.0.0.1/api/v1/auth/callback",
		"tugantry-user",
		"https://127.0.0.1/auth/realms/tugantry",
		OIDCClientOptions{CAFile: caPath, InternalAddr: internalAddr},
	)
	if err != nil {
		t.Fatalf("NewOIDCWithOptions failed: %v", err)
	}
	if discoveryHits != 1 || client.Issuer() != "https://127.0.0.1/auth/realms/tugantry" {
		t.Fatalf("unexpected OIDC client state: hits=%d issuer=%q", discoveryHits, client.Issuer())
	}
}

func TestNewOIDCWithOptionsSplitHorizonDiscoveryURL(t *testing.T) {
	publicIssuer := "https://sso.public.example/auth/realms/tugantry"
	internalDiscovery := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/realms/tugantry/.well-known/openid-configuration" {
			t.Fatalf("unexpected discovery path %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 publicIssuer,
			"authorization_endpoint": publicIssuer + "/protocol/openid-connect/auth",
			"token_endpoint":         publicIssuer + "/protocol/openid-connect/token",
			"jwks_uri":               publicIssuer + "/protocol/openid-connect/certs",
		})
	}))
	defer internalDiscovery.Close()

	client, err := NewOIDCWithOptions(
		t.Context(),
		publicIssuer,
		"tugantry",
		"client-secret",
		"https://tugantry.example.test/api/v1/auth/callback",
		"",
		publicIssuer,
		OIDCClientOptions{
			DiscoveryURL:    internalDiscovery.URL + "/auth/realms/tugantry",
			AllowEmptyEmail: true,
		},
	)
	if err != nil {
		t.Fatalf("split-horizon OIDC discovery failed: %v", err)
	}
	if client.Issuer() != publicIssuer || !client.allowEmptyEmail {
		t.Fatalf("unexpected OIDC config: issuer=%q allowEmptyEmail=%v", client.Issuer(), client.allowEmptyEmail)
	}
}

func TestPrincipalRespectsAllowEmptyEmailOption(t *testing.T) {
	strict := &OIDC{issuer: "https://sso.example.test/realms/test"}
	if _, err := strict.principal(idTokenClaims{Sub: "emp-1", Nonce: "n1", PreferredUsername: "alice"}, "n1"); err == nil {
		t.Fatal("expected missing email to fail by default")
	}
	relaxed := &OIDC{issuer: "https://sso.example.test/realms/test", allowEmptyEmail: true}
	p, err := relaxed.principal(idTokenClaims{Sub: "emp-1", Nonce: "n1", PreferredUsername: "alice"}, "n1")
	if err != nil {
		t.Fatalf("expected AllowEmptyEmail to allow missing email, got %v", err)
	}
	if p.Subject != "emp-1" || p.Username != "alice" || p.Email != "" {
		t.Fatalf("unexpected principal=%+v", p)
	}
}

func TestRefreshSourceForPrincipalVerifiesSubjectAndUsername(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signIDToken := func(issuer, sub, username string) string {
		header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"})
		payload, _ := json.Marshal(map[string]any{
			"iss":                issuer,
			"sub":                sub,
			"aud":                "tugantry",
			"preferred_username": username,
			"iat":                time.Now().Add(-time.Minute).Unix(),
			"exp":                time.Now().Add(time.Hour).Unix(),
		})
		signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
		sum := sha256.Sum256([]byte(signingInput))
		sig, signErr := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
		if signErr != nil {
			t.Fatal(signErr)
		}
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	}

	nextSub, nextUsername := "sub-alice", "alice"
	var serverURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                 serverURL,
				"authorization_endpoint": serverURL + "/auth",
				"token_endpoint":         serverURL + "/token",
				"jwks_uri":               serverURL + "/jwks",
			})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{
					"kty": "RSA",
					"kid": "k1",
					"use": "sig",
					"alg": "RS256",
					"n":   base64.RawURLEncoding.EncodeToString(priv.PublicKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.PublicKey.E)).Bytes()),
				}},
			})
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "fresh-access",
				"refresh_token": "fresh-refresh",
				"token_type":    "Bearer",
				"expires_in":    300,
				"id_token":      signIDToken(serverURL, nextSub, nextUsername),
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	serverURL = srv.URL

	client, err := NewOIDC(t.Context(), serverURL, "tugantry", "secret", "https://app.test/callback", "")
	if err != nil {
		t.Fatal(err)
	}

	seed := &oauth2.Token{AccessToken: "old-access", RefreshToken: "old-refresh", Expiry: time.Now().Add(-time.Minute)}
	principal := Principal{Subject: "sub-alice", Username: "alice", ResourceKey: ResourceKey(serverURL, "sub-alice")}
	refreshed, err := client.RefreshSourceForPrincipal(t.Context(), principal, seed)
	if err != nil || refreshed.AccessToken != "fresh-access" {
		t.Fatalf("expected matching refresh to pass, got tok=%+v err=%v", refreshed, err)
	}

	nextSub = "sub-other"
	if _, err := client.RefreshSourceForPrincipal(t.Context(), principal, seed); !errors.Is(err, ErrSourceReauthenticationRequired) {
		t.Fatalf("expected subject mismatch to require reauth, got %v", err)
	}

	nextSub, nextUsername = "sub-alice", "bob"
	if _, err := client.RefreshSourceForPrincipal(t.Context(), principal, seed); !errors.Is(err, ErrSourceReauthenticationRequired) {
		t.Fatalf("expected username mismatch to require reauth, got %v", err)
	}
}
