package auth

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

type pendingLogin struct {
	Verifier, Nonce string
	Expires         time.Time
	Trace           InitializationTrace
}

type LoginFlowStore interface {
	PutLoginFlow(context.Context, string, string, string, time.Time, InitializationTrace) error
	TakeLoginFlow(context.Context, string) (string, string, time.Time, InitializationTrace, bool, error)
	DiscardLoginFlow(context.Context, string) error
}
type idTokenClaims struct {
	Sub               string   `json:"sub"`
	Nonce             string   `json:"nonce"`
	Name              string   `json:"name"`
	Email             string   `json:"email"`
	PreferredUsername string   `json:"preferred_username"`
	Roles             []string `json:"roles"`
	Groups            []string `json:"groups"`
	RealmAccess       struct {
		Roles []string `json:"roles"`
	} `json:"realm_access"`
}

// OIDCClientOptions customizes backend-to-IdP HTTPS requests, such as trusting
// a self-signed cluster CA or routing issuer host connections via an internal
// gateway Service while preserving strict TLS certificate/host verification.
type OIDCClientOptions struct {
	CAFile          string
	InternalAddr    string
	DiscoveryURL    string
	AllowEmptyEmail bool
}
type OIDC struct {
	issuer, resourceIssuer, requiredRole, endSessionEndpoint, revocationEndpoint string
	allowEmptyEmail                                                              bool
	provider                                                                     *oidc.Provider
	verifier                                                                     *oidc.IDTokenVerifier
	oauth                                                                        oauth2.Config
	httpClient                                                                   *http.Client
	verifyDelegated                                                              func(context.Context, string, string) error
	mu                                                                           sync.Mutex
	pending                                                                      map[string]pendingLogin
	loginFlows                                                                   LoginFlowStore
}

type Login struct {
	Principal Principal
	Token     *oauth2.Token
	Trace     InitializationTrace
}

type DelegatedToken struct {
	AccessToken string
	Expiry      time.Time
}

// DelegationPolicy adds resource-specific authorization checks to the common
// token exchange flow. Empty optional fields preserve the existing strict
// identity and single-audience checks.
type DelegationPolicy struct {
	Scope              string
	Audience           string
	AuthorizedParty    string
	RequiredClientRole string
	MaxLifetime        time.Duration
	RequireFreshSource bool
	RequireNumericUID  bool
}

const LoginFlowTTL = 15 * time.Minute
const offlineAccessScope = "offline_access"

var ErrInvalidLoginState = errors.New("invalid or expired login state")
var ErrSourceReauthenticationRequired = errors.New("OIDC source reauthentication required")

func NewOIDC(ctx context.Context, issuer, clientID, secret, redirect, role string) (*OIDC, error) {
	return NewOIDCWithOptions(ctx, issuer, clientID, secret, redirect, role, issuer, OIDCClientOptions{})
}

// NewOIDCWithResourceIssuer verifies tokens against issuer while deriving the
// employee resource key from resourceIssuer. This is only for two explicitly
// configured host aliases of the same Keycloak realm and preserves existing
// Runtime/PVC ownership when the same realm is reached through a public host.
func NewOIDCWithResourceIssuer(ctx context.Context, issuer, clientID, secret, redirect, role, resourceIssuer string) (*OIDC, error) {
	return NewOIDCWithOptions(ctx, issuer, clientID, secret, redirect, role, resourceIssuer, OIDCClientOptions{})
}

// NewOIDCWithOptions initializes an OIDC client with optional CA trust and
// internal dial routing for issuer-origin requests.
func NewOIDCWithOptions(ctx context.Context, issuer, clientID, secret, redirect, role, resourceIssuer string, opts OIDCClientOptions) (*OIDC, error) {
	issuer = strings.TrimRight(strings.TrimSpace(issuer), "/")
	resourceIssuer = strings.TrimRight(strings.TrimSpace(resourceIssuer), "/")
	if issuer == "" || resourceIssuer == "" {
		return nil, errors.New("OIDC issuer and resource issuer are required")
	}
	httpClient, err := NewOIDCHTTPClient(issuer, opts)
	if err != nil {
		return nil, err
	}
	discoveryURL := strings.TrimRight(strings.TrimSpace(opts.DiscoveryURL), "/")
	discoveryCtx := oidc.ClientContext(ctx, httpClient)
	discoveryTarget := issuer
	if discoveryURL != "" && discoveryURL != issuer {
		discoveryTarget = discoveryURL
		discoveryCtx = oidc.InsecureIssuerURLContext(discoveryCtx, issuer)
	}
	p, e := oidc.NewProvider(discoveryCtx, discoveryTarget)
	if e != nil {
		return nil, fmt.Errorf("discover OIDC provider: %w", e)
	}
	var metadata struct {
		EndSessionEndpoint string `json:"end_session_endpoint"`
		RevocationEndpoint string `json:"revocation_endpoint"`
	}
	if err := p.Claims(&metadata); err != nil {
		return nil, fmt.Errorf("read OIDC provider metadata: %w", err)
	}
	return &OIDC{issuer: issuer, resourceIssuer: resourceIssuer, requiredRole: role, endSessionEndpoint: metadata.EndSessionEndpoint, revocationEndpoint: metadata.RevocationEndpoint, allowEmptyEmail: opts.AllowEmptyEmail, provider: p, verifier: p.Verifier(&oidc.Config{ClientID: clientID}), oauth: oauth2.Config{ClientID: clientID, ClientSecret: secret, Endpoint: p.Endpoint(), RedirectURL: redirect, Scopes: []string{oidc.ScopeOpenID, "profile", "email", offlineAccessScope}}, httpClient: httpClient, verifyDelegated: func(ctx context.Context, raw, audience string) error {
		_, err := p.Verifier(&oidc.Config{ClientID: audience}).Verify(ctx, raw)
		return err
	}, pending: map[string]pendingLogin{}}, nil
}

// NewOIDCHTTPClient builds an HTTP client for OIDC discovery, token exchange,
// JWKS verification, and logout revocation using custom CA trust and/or an
// internal address override while preserving TLS host/SAN verification.
func NewOIDCHTTPClient(issuer string, opts OIDCClientOptions) (*http.Client, error) {
	caFile := strings.TrimSpace(opts.CAFile)
	internalAddr := strings.TrimSpace(opts.InternalAddr)
	if caFile == "" && internalAddr == "" {
		return http.DefaultClient, nil
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	var transport *http.Transport
	if ok && base != nil {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read OIDC CA file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("parse OIDC CA file: no certificates found")
		}
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		} else {
			transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		}
		transport.TLSClientConfig.RootCAs = pool
	}
	if internalAddr != "" {
		if _, _, err := net.SplitHostPort(internalAddr); err != nil {
			return nil, fmt.Errorf("invalid OIDC internal address: %w", err)
		}
		parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(issuer), "/"))
		if err != nil || parsed.Hostname() == "" {
			return nil, errors.New("invalid OIDC issuer host")
		}
		targetHost := parsed.Hostname()
		targetPort := parsed.Port()
		if targetPort == "" {
			switch strings.ToLower(parsed.Scheme) {
			case "https":
				targetPort = "443"
			case "http":
				targetPort = "80"
			}
		}
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, splitErr := net.SplitHostPort(addr)
			if splitErr == nil && strings.EqualFold(host, targetHost) && (targetPort == "" || port == targetPort) {
				return dialer.DialContext(ctx, network, internalAddr)
			}
			return dialer.DialContext(ctx, network, addr)
		}
	}
	return &http.Client{Transport: transport, Timeout: 15 * time.Second}, nil
}

func (o *OIDC) clientContext(ctx context.Context) context.Context {
	if o == nil || o.httpClient == nil {
		return ctx
	}
	return oidc.ClientContext(ctx, o.httpClient)
}

func (o *OIDC) Issuer() string {
	if o == nil {
		return ""
	}
	return o.issuer
}

func (o *OIDC) LogoutURL(postLogoutRedirect string) (string, error) {
	if strings.TrimSpace(o.endSessionEndpoint) == "" {
		return "", errors.New("OIDC end session endpoint unavailable")
	}
	endpoint, err := url.Parse(o.endSessionEndpoint)
	if err != nil || endpoint.Host == "" || endpoint.User != nil || (endpoint.Scheme != "https" && !(endpoint.Scheme == "http" && isLoopbackHost(endpoint.Hostname()))) {
		return "", errors.New("OIDC end session endpoint is invalid")
	}
	issuer, err := url.Parse(o.issuer)
	if err != nil || !strings.EqualFold(endpoint.Host, issuer.Host) {
		return "", errors.New("OIDC end session endpoint origin mismatch")
	}
	redirect, err := url.Parse(postLogoutRedirect)
	if err != nil || redirect.Scheme != "https" || redirect.Host == "" || redirect.User != nil || redirect.RawQuery != "" || redirect.Fragment != "" {
		return "", errors.New("post logout redirect is invalid")
	}
	query := endpoint.Query()
	query.Set("client_id", o.oauth.ClientID)
	query.Set("post_logout_redirect_uri", redirect.String())
	endpoint.RawQuery = query.Encode()
	return endpoint.String(), nil
}

// RevokeRefreshToken explicitly invalidates the server-held offline token.
// Keycloak offline sessions otherwise survive ordinary browser logout, so the
// Backend must revoke the credential before discarding its encrypted copy.
func (o *OIDC) RevokeRefreshToken(ctx context.Context, refreshToken string) error {
	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil
	}
	endpoint, err := o.trustedProviderEndpoint(o.revocationEndpoint)
	if err != nil {
		return fmt.Errorf("OIDC revocation endpoint unavailable: %w", err)
	}
	form := url.Values{"token": {refreshToken}, "token_type_hint": {"refresh_token"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("create OIDC token revocation request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(o.oauth.ClientID, o.oauth.ClientSecret)
	client := o.httpClient
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(req)
	if err != nil {
		return errors.New("revoke OIDC refresh token")
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("revoke OIDC refresh token: HTTP %d", response.StatusCode)
	}
	return nil
}

func (o *OIDC) trustedProviderEndpoint(raw string) (*url.URL, error) {
	endpoint, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || endpoint.Host == "" || endpoint.User != nil || (endpoint.Scheme != "https" && !(endpoint.Scheme == "http" && isLoopbackHost(endpoint.Hostname()))) {
		return nil, errors.New("provider endpoint is invalid")
	}
	issuer, err := url.Parse(o.issuer)
	if err != nil || !strings.EqualFold(endpoint.Host, issuer.Host) {
		return nil, errors.New("provider endpoint origin mismatch")
	}
	return endpoint, nil
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func (o *OIDC) UseLoginFlowStore(store LoginFlowStore) { o.loginFlows = store }

func (o *OIDC) LoginURL(ctx context.Context, trace InitializationTrace) (string, string, error) {
	return o.loginURL(ctx, trace, "")
}

// SilentLoginURL starts a normal Authorization Code + PKCE flow while asking
// Keycloak to reuse an existing SSO session without showing credentials UI.
// If the SSO session no longer exists, the callback falls back to a fresh
// interactive flow; TuGantry never mints tokens from its own browser session.
func (o *OIDC) SilentLoginURL(ctx context.Context, trace InitializationTrace) (string, string, error) {
	return o.loginURL(ctx, trace, "none")
}

func (o *OIDC) loginURL(ctx context.Context, trace InitializationTrace, prompt string) (string, string, error) {
	state, verifier, nonce, err := o.newLoginFlow(ctx, trace)
	if err != nil {
		return "", "", err
	}
	options := []oauth2.AuthCodeOption{oidc.Nonce(nonce), oauth2.SetAuthURLParam("code_challenge", verifierChallenge(verifier)), oauth2.SetAuthURLParam("code_challenge_method", "S256")}
	if prompt != "" {
		options = append(options, oauth2.SetAuthURLParam("prompt", prompt))
	}
	return o.oauth.AuthCodeURL(state, options...), state, nil
}

func (o *OIDC) newLoginFlow(ctx context.Context, trace InitializationTrace) (string, string, string, error) {
	state, verifier, nonce := random(24), random(48), random(24)
	expires := time.Now().Add(LoginFlowTTL)
	if o.loginFlows != nil {
		if err := o.loginFlows.PutLoginFlow(ctx, state, verifier, nonce, expires, trace); err != nil {
			return "", "", "", err
		}
	} else {
		o.mu.Lock()
		for key, login := range o.pending {
			if time.Now().After(login.Expires) {
				delete(o.pending, key)
			}
		}
		o.pending[state] = pendingLogin{Verifier: verifier, Nonce: nonce, Expires: expires, Trace: trace}
		o.mu.Unlock()
	}
	return state, verifier, nonce, nil
}

func verifierChallenge(verifier string) string {
	challengeRaw := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(challengeRaw[:])
}

// RefreshSource forces a server-side refresh so current Keycloak roles and
// revocation state are observed. The returned error is deliberately typed;
// callers must start reauthentication rather than exposing it as a downstream
// authorization failure.
func (o *OIDC) RefreshSource(ctx context.Context, source *oauth2.Token) (*oauth2.Token, error) {
	if source == nil || strings.TrimSpace(source.RefreshToken) == "" {
		return nil, ErrSourceReauthenticationRequired
	}
	ctx = o.clientContext(ctx)
	seed := *source
	seed.Expiry = time.Now().Add(-time.Minute)
	refreshed, err := o.oauth.TokenSource(ctx, &seed).Token()
	if err != nil || refreshed == nil || strings.TrimSpace(refreshed.AccessToken) == "" {
		return nil, ErrSourceReauthenticationRequired
	}
	return refreshed, nil
}

// RefreshSourceForPrincipal refreshes the OIDC source token and rejects
// refreshed ID tokens whose subject or username diverges from principal.
func (o *OIDC) RefreshSourceForPrincipal(ctx context.Context, principal Principal, source *oauth2.Token) (*oauth2.Token, error) {
	refreshed, err := o.RefreshSource(ctx, source)
	if err != nil {
		return nil, err
	}
	rawID, _ := refreshed.Extra("id_token").(string)
	if strings.TrimSpace(rawID) != "" && o.verifier != nil {
		verified, verifyErr := o.verifier.Verify(o.clientContext(ctx), rawID)
		if verifyErr != nil {
			return nil, ErrSourceReauthenticationRequired
		}
		var claims struct {
			Sub               string `json:"sub"`
			PreferredUsername string `json:"preferred_username"`
		}
		if err := verified.Claims(&claims); err != nil {
			return nil, ErrSourceReauthenticationRequired
		}
		if claims.Sub == "" || (principal.Subject != "" && claims.Sub != principal.Subject) {
			return nil, ErrSourceReauthenticationRequired
		}
		if principal.Username != "" && claims.PreferredUsername != "" && !strings.EqualFold(claims.PreferredUsername, principal.Username) {
			return nil, ErrSourceReauthenticationRequired
		}
	}
	return refreshed, nil
}
func (o *OIDC) Exchange(ctx context.Context, state, code string) (Login, error) {
	ctx = o.clientContext(ctx)
	var p pendingLogin
	var ok bool
	if o.loginFlows != nil {
		verifier, nonce, expires, trace, found, err := o.loginFlows.TakeLoginFlow(ctx, state)
		if err != nil {
			return Login{}, fmt.Errorf("load login state: %w", err)
		}
		p, ok = pendingLogin{Verifier: verifier, Nonce: nonce, Expires: expires, Trace: trace}, found
	} else {
		o.mu.Lock()
		p, ok = o.pending[state]
		delete(o.pending, state)
		o.mu.Unlock()
	}
	if !ok || time.Now().After(p.Expires) {
		return Login{}, ErrInvalidLoginState
	}
	tok, e := o.oauth.Exchange(ctx, code, oauth2.VerifierOption(p.Verifier))
	if e != nil {
		return Login{}, fmt.Errorf("exchange authorization code: %w", e)
	}
	if strings.TrimSpace(tok.RefreshToken) == "" || !tokenHasScope(tok, offlineAccessScope) {
		return Login{}, errors.New("OIDC provider did not grant required offline access")
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok {
		return Login{}, errors.New("missing id_token")
	}
	id, e := o.verifier.Verify(ctx, raw)
	if e != nil {
		return Login{}, fmt.Errorf("verify id_token: %w", e)
	}
	var c idTokenClaims
	if e = id.Claims(&c); e != nil {
		return Login{}, e
	}
	principal, e := o.principal(c, p.Nonce)
	if e != nil {
		return Login{}, e
	}
	sourceToken := &oauth2.Token{AccessToken: tok.AccessToken, TokenType: tok.TokenType, RefreshToken: tok.RefreshToken, Expiry: tok.Expiry}
	return Login{Principal: principal, Token: sourceToken, Trace: p.Trace}, nil
}

func tokenHasScope(token *oauth2.Token, required string) bool {
	if token == nil {
		return false
	}
	var values []string
	switch scope := token.Extra("scope").(type) {
	case string:
		values = strings.Fields(scope)
	case []string:
		values = scope
	case []any:
		for _, value := range scope {
			if text, ok := value.(string); ok {
				values = append(values, text)
			}
		}
	}
	for _, value := range values {
		if value == required {
			return true
		}
	}
	return false
}

func (o *OIDC) DiscardLogin(ctx context.Context, state string) error {
	if o.loginFlows != nil {
		return o.loginFlows.DiscardLoginFlow(ctx, state)
	}
	o.mu.Lock()
	delete(o.pending, state)
	o.mu.Unlock()
	return nil
}

func (o *OIDC) Delegate(ctx context.Context, principal Principal, source *oauth2.Token, scope, audience string) (*oauth2.Token, DelegatedToken, error) {
	return o.DelegateWithPolicy(ctx, principal, source, DelegationPolicy{Scope: scope, Audience: audience})
}

func (o *OIDC) DelegateWithPolicy(ctx context.Context, principal Principal, source *oauth2.Token, policy DelegationPolicy) (*oauth2.Token, DelegatedToken, error) {
	ctx = o.clientContext(ctx)
	if source == nil || strings.TrimSpace(source.AccessToken) == "" {
		return nil, DelegatedToken{}, fmt.Errorf("OIDC source token unavailable: %w", ErrSourceReauthenticationRequired)
	}
	if policy.Scope == "" || policy.Audience == "" {
		return nil, DelegatedToken{}, errors.New("delegated token scope and audience are required")
	}
	refreshed := source
	var err error
	if policy.RequireFreshSource || !source.Valid() || (!source.Expiry.IsZero() && time.Until(source.Expiry) <= 30*time.Second) {
		if source.RefreshToken == "" {
			return nil, DelegatedToken{}, fmt.Errorf("OIDC source token refresh required without a refresh token: %w", ErrSourceReauthenticationRequired)
		}
		refreshed, err = o.RefreshSourceForPrincipal(ctx, principal, source)
		if err != nil {
			return nil, DelegatedToken{}, fmt.Errorf("refresh OIDC source token: %w", err)
		}
	}

	form := url.Values{
		"grant_type":           {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"subject_token":        {refreshed.AccessToken},
		"subject_token_type":   {"urn:ietf:params:oauth:token-type:access_token"},
		"requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
		"scope":                {policy.Scope},
		"audience":             {policy.Audience},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.oauth.Endpoint.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, DelegatedToken{}, fmt.Errorf("create token exchange request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(o.oauth.ClientID, o.oauth.ClientSecret)
	client := o.httpClient
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, DelegatedToken{}, fmt.Errorf("exchange delegated token: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, DelegatedToken{}, errors.New("read token exchange response")
	}
	if response.StatusCode != http.StatusOK {
		return nil, DelegatedToken{}, fmt.Errorf("token exchange returned HTTP %d", response.StatusCode)
	}
	var result struct {
		AccessToken     string `json:"access_token"`
		TokenType       string `json:"token_type"`
		IssuedTokenType string `json:"issued_token_type"`
		ExpiresIn       int64  `json:"expires_in"`
		RefreshToken    string `json:"refresh_token"`
	}
	if err = json.Unmarshal(body, &result); err != nil {
		return nil, DelegatedToken{}, errors.New("decode token exchange response")
	}
	if result.AccessToken == "" || !strings.EqualFold(result.TokenType, "Bearer") || result.ExpiresIn <= 0 {
		return nil, DelegatedToken{}, errors.New("invalid token exchange response")
	}
	if result.IssuedTokenType != "" && result.IssuedTokenType != "urn:ietf:params:oauth:token-type:access_token" {
		return nil, DelegatedToken{}, errors.New("unexpected delegated token type")
	}
	if result.RefreshToken != "" {
		return nil, DelegatedToken{}, errors.New("token exchange unexpectedly returned a refresh token")
	}
	if o.verifyDelegated == nil {
		return nil, DelegatedToken{}, errors.New("delegated token verifier unavailable")
	}
	if err = o.verifyDelegated(ctx, result.AccessToken, policy.Audience); err != nil {
		return nil, DelegatedToken{}, fmt.Errorf("verify delegated access token: %w", err)
	}
	claimExpiry, err := validateDelegatedClaims(result.AccessToken, o.issuer, policy, principal)
	if err != nil {
		return nil, DelegatedToken{}, err
	}
	responseExpiry := time.Now().Add(time.Duration(result.ExpiresIn) * time.Second)
	if claimExpiry.Before(responseExpiry) {
		responseExpiry = claimExpiry
	}
	return refreshed, DelegatedToken{AccessToken: result.AccessToken, Expiry: responseExpiry}, nil
}

func validateDelegatedClaims(raw, issuer string, policy DelegationPolicy, principal Principal) (time.Time, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return time.Time{}, errors.New("delegated access token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, errors.New("decode delegated access token")
	}
	var claims struct {
		Issuer          string          `json:"iss"`
		Subject         string          `json:"sub"`
		Audience        json.RawMessage `json:"aud"`
		AuthorizedParty string          `json:"azp"`
		Username        string          `json:"preferred_username"`
		Expiry          int64           `json:"exp"`
		NotBefore       int64           `json:"nbf"`
		IssuedAt        int64           `json:"iat"`
		UID             json.RawMessage `json:"uid"`
		ResourceAccess  map[string]struct {
			Roles []string `json:"roles"`
		} `json:"resource_access"`
	}
	if err = json.Unmarshal(payload, &claims); err != nil {
		return time.Time{}, errors.New("decode delegated access token claims")
	}
	var audiences []string
	if err = json.Unmarshal(claims.Audience, &audiences); err != nil {
		var single string
		if err = json.Unmarshal(claims.Audience, &single); err != nil {
			return time.Time{}, errors.New("invalid delegated token audience")
		}
		audiences = []string{single}
	}
	if claims.Issuer != issuer || claims.Subject != principal.Subject || len(audiences) != 1 || audiences[0] != policy.Audience {
		return time.Time{}, errors.New("delegated token identity or audience mismatch")
	}
	if policy.AuthorizedParty != "" && claims.AuthorizedParty != policy.AuthorizedParty {
		return time.Time{}, errors.New("delegated token authorized party mismatch")
	}
	if policy.RequireNumericUID {
		var uid json.Number
		if json.Unmarshal(claims.UID, &uid) != nil {
			return time.Time{}, errors.New("delegated token employee uid missing")
		}
		value, err := strconv.ParseUint(uid.String(), 10, 64)
		if err != nil || value == 0 {
			return time.Time{}, errors.New("delegated token employee uid invalid")
		}
	}
	if policy.RequiredClientRole != "" {
		roles := claims.ResourceAccess[policy.Audience].Roles
		if !containsString(roles, policy.RequiredClientRole) {
			return time.Time{}, errors.New("delegated token client role missing")
		}
	}
	// The delegated resource contract identifies the employee with the stable
	// subject and preferred_username. The audience scope intentionally does not
	// request the general-purpose email scope, so requiring an email claim here
	// would reject an otherwise valid, least-privilege exchanged token.
	if principal.Username == "" || !strings.EqualFold(claims.Username, principal.Username) {
		return time.Time{}, errors.New("delegated token employee claims mismatch")
	}
	expiry := time.Unix(claims.Expiry, 0)
	if claims.Expiry <= 0 || !expiry.After(time.Now()) {
		return time.Time{}, errors.New("delegated token expiry is invalid")
	}
	if policy.MaxLifetime > 0 {
		now := time.Now()
		clockSkew := time.Minute
		issuedAt := time.Unix(claims.IssuedAt, 0)
		if claims.IssuedAt <= 0 || issuedAt.After(now.Add(clockSkew)) || expiry.Before(issuedAt) || expiry.Sub(issuedAt) > policy.MaxLifetime {
			return time.Time{}, errors.New("delegated token lifetime is invalid")
		}
		// nbf is optional in JWT and Keycloak access tokens do not always emit
		// it. When present, it remains part of the strict temporal validation;
		// when absent, the signed iat is the start of the bounded lifetime.
		if claims.NotBefore > 0 && time.Unix(claims.NotBefore, 0).After(now.Add(clockSkew)) {
			return time.Time{}, errors.New("delegated token lifetime is invalid")
		}
	}
	return expiry, nil
}

func containsString(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}

func (o *OIDC) principal(c idTokenClaims, expectedNonce string) (Principal, error) {
	if c.Sub == "" || c.Nonce != expectedNonce {
		return Principal{}, errors.New("invalid subject or nonce")
	}
	display := c.Name
	if display == "" {
		display = c.PreferredUsername
	}
	if c.Email == "" && !o.allowEmptyEmail {
		return Principal{}, errors.New("missing email claim")
	}
	resourceIssuer := o.resourceIssuer
	if resourceIssuer == "" {
		resourceIssuer = o.issuer
	}
	roles := mergedRoles(c.Roles, c.RealmAccess.Roles, c.Groups)
	principal := Principal{Issuer: o.issuer, Subject: c.Sub, ResourceKey: ResourceKey(resourceIssuer, c.Sub), Username: c.PreferredUsername, DisplayName: display, Email: c.Email, Roles: roles}
	if o.requiredRole != "" && !containsString(roles, o.requiredRole) {
		return Principal{}, errors.New("required client role missing")
	}
	return principal, nil
}

func mergedRoles(groups ...[]string) []string {
	if len(groups) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var merged []string
	for _, group := range groups {
		for _, raw := range group {
			role := strings.TrimSpace(raw)
			if role != "" && !seen[role] {
				seen[role] = true
				merged = append(merged, role)
			}
		}
	}
	return merged
}
