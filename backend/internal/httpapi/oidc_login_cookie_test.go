package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"

	"golang.org/x/oauth2"
)

func TestOIDCConcurrentLoginFlowsUseIndependentCookies(t *testing.T) {
	flows := &testLoginFlowStore{flows: map[string]testLoginFlow{}}
	firstOIDC, secondOIDC := testOIDC(t), testOIDC(t)
	firstOIDC.UseLoginFlowStore(flows)
	secondOIDC.UseLoginFlowStore(flows)
	cfg := config.Config{
		Environment: "test", PublicURL: "https://tugantry.test", FrontendURL: "https://tugantry.test",
		AuthMode: "oidc", CookieSecure: true, SessionIdle: time.Hour, SessionAbsolute: time.Hour,
		RequestTimeout: time.Minute,
	}
	first, second := New(cfg, firstOIDC, &fakeAgent{}), New(cfg, secondOIDC, &fakeAgent{})

	var states []string
	var cookies []*http.Cookie
	for range 3 {
		request := httptest.NewRequest(http.MethodGet, "https://tugantry.test/api/v1/auth/login", nil)
		response := httptest.NewRecorder()
		first.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusFound {
			t.Fatalf("login status=%d body=%s", response.Code, response.Body.String())
		}
		location, err := url.Parse(response.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		state := location.Query().Get("state")
		expectedName, valid := loginStateCookieName(state)
		if !valid {
			t.Fatalf("generated invalid state %q", state)
		}
		var stateCookie *http.Cookie
		for _, cookie := range response.Result().Cookies() {
			if cookie.Name == expectedName {
				stateCookie = cookie
			}
			if cookie.Name == legacyLoginStateCookieName {
				t.Fatal("new login unexpectedly wrote the legacy shared state cookie")
			}
		}
		if stateCookie == nil || stateCookie.Value != state || stateCookie.Path != loginStateCookiePath ||
			!stateCookie.HttpOnly || !stateCookie.Secure || stateCookie.SameSite != http.SameSiteLaxMode ||
			stateCookie.MaxAge != int(auth.LoginFlowTTL.Seconds()) {
			t.Fatalf("invalid state cookie: %+v", stateCookie)
		}
		states, cookies = append(states, state), append(cookies, stateCookie)
	}
	if states[0] == states[1] || states[0] == states[2] || states[1] == states[2] {
		t.Fatalf("login states are not unique: %v", states)
	}

	for index, state := range states {
		callback := httptest.NewRequest(
			http.MethodGet,
			"https://tugantry.test/api/v1/auth/callback?code=invalid-code&state="+url.QueryEscape(state),
			nil,
		)
		for _, cookie := range cookies {
			callback.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		target := first
		if index%2 == 1 {
			target = second
		}
		target.Handler().ServeHTTP(response, callback)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("callback %d status=%d body=%s", index, response.Code, response.Body.String())
		}
		expectedName, _ := loginStateCookieName(state)
		assertOnlyExpiredLoginCookie(t, response.Result().Cookies(), expectedName)
	}
}

func TestPublicAccessUsesDedicatedCallbackAndRequiresWhitelistRole(t *testing.T) {
	cfg := config.Config{
		Environment: "test", PublicURL: "https://tugantry.internal.test", FrontendURL: "https://tugantry.internal.test",
		PublicAccessURL: "https://tugantry.public.test", OIDCPublicRequiredRole: "tugantry-public-user",
		AuthMode: "oidc", CookieSecure: true, SessionIdle: time.Hour, SessionAbsolute: time.Hour,
		RequestTimeout: time.Minute,
	}
	server := New(cfg, testOIDCWith(t, "https://tugantry.internal.test/api/v1/auth/callback", "tugantry-user"), &fakeAgent{})
	server.UsePublicOIDC(testOIDCWith(t, "https://tugantry.public.test/api/v1/auth/callback", "tugantry-public-user"))

	loginRequest := httptest.NewRequest(http.MethodGet, "https://tugantry.public.test/api/v1/auth/login", nil)
	loginResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(loginResponse, loginRequest)
	location, err := url.Parse(loginResponse.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if got := location.Query().Get("redirect_uri"); got != "https://tugantry.public.test/api/v1/auth/callback" {
		t.Fatalf("public redirect_uri=%q", got)
	}
	if !strings.Contains(location.Query().Get("scope"), "offline_access") {
		t.Fatalf("public login scope=%q", location.Query().Get("scope"))
	}

	plainSession := server.sessions.Create(auth.Principal{Subject: "employee", Username: "employee", Roles: []string{"tugantry-user"}})
	request := httptest.NewRequest(http.MethodGet, "https://tugantry.public.test/api/v1/me", nil)
	request.AddCookie(&http.Cookie{Name: "tugantry_session", Value: plainSession})
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "public_access_forbidden") {
		t.Fatalf("non-whitelisted public session status=%d body=%s", response.Code, response.Body.String())
	}

	allowedSession := server.sessions.CreateOIDC(
		auth.Principal{Subject: "allowed", ResourceKey: "allowed-resource", Username: "allowed", DisplayName: "Allowed", Email: "allowed@example.test", Roles: []string{"tugantry-user", "tugantry-public-user"}},
		&oauth2.Token{AccessToken: "source-access", RefreshToken: "source-refresh", Expiry: time.Now().Add(time.Minute)},
	)
	allowedRequest := httptest.NewRequest(http.MethodGet, "https://tugantry.public.test/api/v1/me", nil)
	allowedRequest.AddCookie(&http.Cookie{Name: "tugantry_session", Value: allowedSession})
	allowedResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(allowedResponse, allowedRequest)
	if allowedResponse.Code != http.StatusOK {
		t.Fatalf("whitelisted public session status=%d body=%s", allowedResponse.Code, allowedResponse.Body.String())
	}
}

func TestReauthenticationStartsSilentOIDCFlow(t *testing.T) {
	server := New(config.Config{
		Environment: "test", PublicURL: "https://tugantry.test", FrontendURL: "https://tugantry.test",
		AuthMode: "oidc", CookieSecure: true, SessionIdle: time.Hour, SessionAbsolute: time.Hour,
	}, testOIDC(t), &fakeAgent{})
	request := httptest.NewRequest(http.MethodGet, "https://tugantry.test/api/v1/auth/reauth", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusFound {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	location, err := url.Parse(response.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if location.Query().Get("prompt") != "none" || location.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("location=%s", location)
	}
	var hasState, hasMarker bool
	for _, cookie := range response.Result().Cookies() {
		hasState = hasState || strings.HasPrefix(cookie.Name, loginStateCookiePrefix)
		hasMarker = hasMarker || strings.HasPrefix(cookie.Name, silentReauthCookiePrefix)
	}
	if !hasState || !hasMarker {
		t.Fatalf("cookies=%+v", response.Result().Cookies())
	}
}

func TestSilentOIDCProviderErrorFallsBackToInteractiveLogin(t *testing.T) {
	const state = "silent_state_123456789"
	server := New(config.Config{Environment: "test", PublicURL: "https://tugantry.test", FrontendURL: "https://tugantry.test", AuthMode: "oidc", CookieSecure: true, SessionIdle: time.Hour, SessionAbsolute: time.Hour}, testOIDC(t), &fakeAgent{})
	stateCookie, _ := loginStateCookie(state, true)
	markerCookie, _ := silentReauthCookie(state, true)
	request := httptest.NewRequest(http.MethodGet, "https://tugantry.test/api/v1/auth/callback?error=login_required&state="+state, nil)
	request.AddCookie(stateCookie)
	request.AddCookie(markerCookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusFound || response.Header().Get("Location") != "/api/v1/auth/login" {
		t.Fatalf("status=%d location=%q body=%s", response.Code, response.Header().Get("Location"), response.Body.String())
	}
}

func TestPublicLogoutUsesMatchingOIDCEndSessionRedirect(t *testing.T) {
	cfg := config.Config{
		Environment: "test", PublicURL: "https://tugantry.internal.test", FrontendURL: "https://tugantry.internal.test",
		PublicAccessURL: "https://tugantry.public.test", OIDCPublicRequiredRole: "tugantry-public-user",
		AuthMode: "oidc", CookieSecure: true, SessionIdle: time.Hour, SessionAbsolute: time.Hour,
		RequestTimeout: time.Minute,
	}
	server := New(cfg, testOIDCWith(t, "https://tugantry.internal.test/api/v1/auth/callback", "tugantry-user"), &fakeAgent{})
	server.UsePublicOIDC(testOIDCWith(t, "https://tugantry.public.test/api/v1/auth/callback", "tugantry-public-user"))
	request := httptest.NewRequest(http.MethodPost, "https://tugantry.public.test/api/v1/auth/logout", nil)
	request.Header.Set("Origin", "https://tugantry.public.test")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var body struct {
		RedirectURL string `json:"redirectUrl"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	redirect, err := url.Parse(body.RedirectURL)
	if err != nil {
		t.Fatal(err)
	}
	if redirect.Path != "/logout" || redirect.Query().Get("client_id") != "tugantry" || redirect.Query().Get("post_logout_redirect_uri") != "https://tugantry.public.test" {
		t.Fatalf("logout redirect=%s", body.RedirectURL)
	}
}

func TestOIDCLogoutRevokesStoredOfflineToken(t *testing.T) {
	var revoked string
	var provider *httptest.Server
	provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer": provider.URL, "authorization_endpoint": provider.URL + "/authorize",
				"token_endpoint": provider.URL + "/token", "jwks_uri": provider.URL + "/keys",
				"end_session_endpoint": provider.URL + "/logout", "revocation_endpoint": provider.URL + "/revoke",
				"id_token_signing_alg_values_supported": []string{"RS256"},
			})
		case "/keys":
			_, _ = w.Write([]byte(`{"keys":[]}`))
		case "/revoke":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			revoked = r.Form.Get("token")
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	oidcClient, err := auth.NewOIDC(t.Context(), provider.URL, "tugantry", "secret", "https://tugantry.test/api/v1/auth/callback", "tugantry-user")
	if err != nil {
		t.Fatal(err)
	}
	server := New(config.Config{
		Environment: "test", PublicURL: "https://tugantry.test", FrontendURL: "https://tugantry.test",
		AuthMode: "oidc", CookieSecure: true, SessionIdle: time.Hour, SessionAbsolute: 8 * time.Hour,
	}, oidcClient, &fakeAgent{})
	sessionID := server.sessions.CreateOIDC(
		auth.Principal{Issuer: provider.URL, Subject: "employee", ResourceKey: "employee", Username: "employee", Roles: []string{"tugantry-user"}},
		&oauth2.Token{AccessToken: "source", RefreshToken: "offline-refresh-token", Expiry: time.Now().Add(time.Minute)},
	)
	request := httptest.NewRequest(http.MethodPost, "https://tugantry.test/api/v1/auth/logout", nil)
	request.Header.Set("Origin", "https://tugantry.test")
	request.AddCookie(&http.Cookie{Name: "tugantry_session", Value: sessionID})
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || revoked != "offline-refresh-token" {
		t.Fatalf("status=%d revoked=%q body=%s", response.Code, revoked, response.Body.String())
	}
	if _, ok := server.sessions.Get(sessionID); ok {
		t.Fatal("logout retained the browser session")
	}
}

func TestDelegatedTokenRejectsSessionFromUnknownIssuer(t *testing.T) {
	cfg := config.Config{
		Environment: "test", PublicURL: "https://tugantry.internal.test", FrontendURL: "https://tugantry.internal.test",
		PublicAccessURL: "https://tugantry.public.test", OIDCPublicRequiredRole: "tugantry-public-user",
		AuthMode: "oidc", CookieSecure: true, SessionIdle: time.Hour, SessionAbsolute: time.Hour,
		RequestTimeout: time.Minute,
	}
	server := New(cfg, testOIDCWith(t, "https://tugantry.internal.test/api/v1/auth/callback", "tugantry-user"), &fakeAgent{})
	server.UsePublicOIDC(testOIDCWith(t, "https://tugantry.public.test/api/v1/auth/callback", "tugantry-public-user"))
	_, _, err := server.niuFluxDelegate(t.Context(), auth.Principal{Issuer: "https://untrusted.example.test/realms/Example"}, &oauth2.Token{AccessToken: "source", Expiry: time.Now().Add(time.Hour)})
	if err == nil || !strings.Contains(err.Error(), "issuer is not configured") {
		t.Fatalf("expected unknown issuer rejection, got %v", err)
	}
}

type testLoginFlow struct {
	verifier string
	nonce    string
	expires  time.Time
	trace    auth.InitializationTrace
}

type testLoginFlowStore struct {
	mu    sync.Mutex
	flows map[string]testLoginFlow
}

func (s *testLoginFlowStore) DiscardLoginFlow(_ context.Context, state string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.flows, state)
	return nil
}

func (s *testLoginFlowStore) PutLoginFlow(_ context.Context, state, verifier, nonce string, expires time.Time, trace auth.InitializationTrace) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flows[state] = testLoginFlow{verifier: verifier, nonce: nonce, expires: expires, trace: trace}
	return nil
}

func (s *testLoginFlowStore) TakeLoginFlow(_ context.Context, state string) (string, string, time.Time, auth.InitializationTrace, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	flow, ok := s.flows[state]
	delete(s.flows, state)
	return flow.verifier, flow.nonce, flow.expires, flow.trace, ok, nil
}

func TestOIDCCallbackAcceptsLegacyStateCookieDuringRollingRelease(t *testing.T) {
	oidc := testOIDC(t)
	cfg := config.Config{
		Environment: "test", PublicURL: "https://tugantry.test", FrontendURL: "https://tugantry.test",
		AuthMode: "oidc", CookieSecure: true, SessionIdle: time.Hour, SessionAbsolute: time.Hour,
		RequestTimeout: time.Minute,
	}
	server := New(cfg, oidc, &fakeAgent{})
	loginRequest := httptest.NewRequest(http.MethodGet, "https://tugantry.test/api/v1/auth/login", nil)
	loginResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(loginResponse, loginRequest)
	location, err := url.Parse(loginResponse.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	state := location.Query().Get("state")

	callback := httptest.NewRequest(
		http.MethodGet,
		"https://tugantry.test/api/v1/auth/callback?code=invalid-code&state="+url.QueryEscape(state),
		nil,
	)
	callback.AddCookie(&http.Cookie{Name: legacyLoginStateCookieName, Value: state})
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, callback)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("callback status=%d body=%s", response.Code, response.Body.String())
	}
	assertOnlyExpiredLoginCookie(t, response.Result().Cookies(), legacyLoginStateCookieName)
}

func TestOIDCCallbackCookieRejectionLogDoesNotExposeFlowValues(t *testing.T) {
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previousLogger) })

	const (
		state       = "state_value_123456789"
		code        = "authorization-code-secret"
		cookieValue = "different-cookie-secret"
	)
	cookieName, valid := loginStateCookieName(state)
	if !valid {
		t.Fatal("test state is invalid")
	}
	server := &Server{cfg: config.Config{CookieSecure: true}, oidc: &auth.OIDC{}}
	request := httptest.NewRequest(
		http.MethodGet,
		"https://tugantry.test/api/v1/auth/callback?code="+code+"&state="+state,
		nil,
	)
	request.AddCookie(&http.Cookie{Name: cookieName, Value: cookieValue})
	// A valid legacy cookie must not override a mismatched state-specific cookie.
	request.AddCookie(&http.Cookie{Name: legacyLoginStateCookieName, Value: state})
	response := httptest.NewRecorder()
	server.callback(response, request)

	const (
		missingState = "missing_state_12345678"
		missingCode  = "missing-cookie-code-secret"
	)
	missingRequest := httptest.NewRequest(
		http.MethodGet,
		"https://tugantry.test/api/v1/auth/callback?code="+missingCode+"&state="+missingState,
		nil,
	)
	missingResponse := httptest.NewRecorder()
	server.callback(missingResponse, missingRequest)

	guardedRequest := httptest.NewRequest(
		http.MethodGet,
		"https://tugantry.test/api/v1/auth/callback?code="+missingCode+"&state="+missingState,
		nil,
	)
	guardedRequest.AddCookie(loginRecoveryCookie(true, 180))
	guardedResponse := httptest.NewRecorder()
	server.callback(guardedResponse, guardedRequest)

	if response.Code != http.StatusFound || response.Header().Get("Location") != "/api/v1/auth/login" ||
		missingResponse.Code != http.StatusFound || missingResponse.Header().Get("Location") != "/api/v1/auth/login" ||
		guardedResponse.Code != http.StatusUnauthorized ||
		strings.Count(logs.String(), "OIDC callback login state unavailable") != 3 ||
		strings.Count(logs.String(), "OIDC callback rejected after automatic login recovery") != 1 {
		t.Fatalf("mismatch=%d missing=%d guarded=%d logs=%q", response.Code, missingResponse.Code, guardedResponse.Code, logs.String())
	}
	assertLoginRecoveryCookie(t, response.Result().Cookies(), 180)
	assertLoginRecoveryCookie(t, missingResponse.Result().Cookies(), 180)
	assertOnlyExpiredLoginCookie(t, response.Result().Cookies(), cookieName)
	for _, secret := range []string{state, code, cookieName, cookieValue, missingState, missingCode} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("callback rejection log exposed flow value %q: %s", secret, logs.String())
		}
	}
}

func TestOIDCCallbackRestartsExpiredServerSideLoginFlowOnce(t *testing.T) {
	const state = "expired_state_123456789"
	flows := &testLoginFlowStore{flows: map[string]testLoginFlow{
		state: {verifier: "verifier", nonce: "nonce", expires: time.Now().Add(-time.Minute)},
	}}
	oidc := testOIDC(t)
	oidc.UseLoginFlowStore(flows)
	server := New(config.Config{
		Environment: "test", PublicURL: "https://tugantry.test", FrontendURL: "https://tugantry.test",
		AuthMode: "oidc", CookieSecure: true, SessionIdle: time.Hour, SessionAbsolute: time.Hour,
		RequestTimeout: time.Minute,
	}, oidc, &fakeAgent{})
	stateCookie, valid := loginStateCookie(state, true)
	if !valid {
		t.Fatal("test state is invalid")
	}
	request := httptest.NewRequest(
		http.MethodGet,
		"https://tugantry.test/api/v1/auth/callback?code=unused&state="+state,
		nil,
	)
	request.AddCookie(stateCookie)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusFound || response.Header().Get("Location") != "/api/v1/auth/login" {
		t.Fatalf("status=%d location=%q body=%s", response.Code, response.Header().Get("Location"), response.Body.String())
	}
	assertLoginRecoveryCookie(t, response.Result().Cookies(), 180)
	assertOnlyExpiredLoginCookie(t, response.Result().Cookies(), stateCookie.Name)
}

func assertLoginRecoveryCookie(t *testing.T, cookies []*http.Cookie, expectedMaxAge int) {
	t.Helper()
	for _, cookie := range cookies {
		if cookie.Name == loginRecoveryCookieName {
			if cookie.Path != loginRecoveryCookiePath || cookie.MaxAge != expectedMaxAge ||
				!cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode {
				t.Fatalf("invalid recovery cookie: %+v", cookie)
			}
			return
		}
	}
	t.Fatalf("missing %s cookie", loginRecoveryCookieName)
}

func assertOnlyExpiredLoginCookie(t *testing.T, cookies []*http.Cookie, expectedName string) {
	t.Helper()
	var expired []string
	for _, cookie := range cookies {
		if cookie.MaxAge < 0 {
			expired = append(expired, cookie.Name)
		}
	}
	if len(expired) != 1 || expired[0] != expectedName {
		t.Fatalf("expired login cookies=%v expected=%q", expired, expectedName)
	}
}

func TestPasskeyAPIsAreNotExposed(t *testing.T) {
	server := New(config.Config{Environment: "test", AuthMode: "dev", SessionIdle: time.Hour, SessionAbsolute: time.Hour}, nil, &fakeAgent{})
	for _, endpoint := range []struct {
		method string
		path   string
	}{
		{method: http.MethodGet, path: "/api/v1/auth/passkey"},
		{method: http.MethodPost, path: "/api/v1/auth/passkey/register"},
	} {
		request := httptest.NewRequest(endpoint.method, "https://tugantry.test"+endpoint.path, nil)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		if response.Code != http.StatusNotFound {
			t.Fatalf("%s %s status=%d body=%s", endpoint.method, endpoint.path, response.Code, response.Body.String())
		}
	}
}

func testOIDC(t *testing.T) *auth.OIDC {
	return testOIDCWith(t, "https://tugantry.test/api/v1/auth/callback", "tugantry-user")
}

func testOIDCWith(t *testing.T, redirect, role string) *auth.OIDC {
	t.Helper()
	var provider *httptest.Server
	provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                                provider.URL,
				"authorization_endpoint":                provider.URL + "/authorize",
				"token_endpoint":                        provider.URL + "/token",
				"jwks_uri":                              provider.URL + "/keys",
				"end_session_endpoint":                  provider.URL + "/logout",
				"revocation_endpoint":                   provider.URL + "/revoke",
				"id_token_signing_alg_values_supported": []string{"RS256"},
			})
		case "/token":
			http.Error(w, "invalid test authorization code", http.StatusBadRequest)
		case "/revoke":
			w.WriteHeader(http.StatusOK)
		case "/keys":
			_, _ = w.Write([]byte(`{"keys":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	oidc, err := auth.NewOIDC(
		context.Background(), provider.URL, "tugantry", "test-client-secret",
		redirect, role,
	)
	if err != nil {
		t.Fatal(err)
	}
	return oidc
}

func TestPublicAliasesUseOwnCallbackAndPublicRole(t *testing.T) {
	cfg := config.Config{Environment: "test", AuthMode: "oidc", CookieSecure: true, PublicURL: "https://internal.test", FrontendURL: "https://internal.test", PublicAccessURL: "https://public.test", PublicAccessAliases: []string{"https://public-alias.example.test", "https://www.public-alias.example.test"}, OIDCPublicRequiredRole: "tugantry-public-user", SessionIdle: time.Hour, SessionAbsolute: time.Hour}
	server := New(cfg, testOIDCWith(t, cfg.PublicURL+"/api/v1/auth/callback", "tugantry-user"), &fakeAgent{})
	clients := map[string]*auth.OIDC{}
	for _, origin := range cfg.PublicAccessAliases {
		clients[origin] = testOIDCWith(t, origin+"/api/v1/auth/callback", "tugantry-public-user")
	}
	server.UsePublicAliasOIDC(clients)
	for _, origin := range cfg.PublicAccessAliases {
		r := httptest.NewRequest("GET", origin+"/api/v1/auth/login", nil)
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		target, err := url.Parse(w.Header().Get("Location"))
		if err != nil || target.Query().Get("redirect_uri") != origin+"/api/v1/auth/callback" {
			t.Fatalf("alias callback mismatch: %s", w.Header().Get("Location"))
		}
		id := server.sessions.Create(auth.Principal{Subject: "employee", Username: "employee", Roles: []string{"tugantry-user"}})
		r = httptest.NewRequest("GET", origin+"/api/v1/me", nil)
		r.AddCookie(&http.Cookie{Name: "tugantry_session", Value: id})
		w = httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("alias bypassed public role: %d", w.Code)
		}
	}
	r := httptest.NewRequest("GET", "https://public-alias.example.test.evil.test/api/v1/auth/login", nil)
	r.Header.Set("X-Forwarded-Host", "public-alias.example.test")
	if _, _, ok := server.oidcEntry(r); ok {
		t.Fatal("untrusted host accepted")
	}
}
