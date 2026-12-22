package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/xhsworker"
)

type xhsObservationAgent struct {
	*fakeAgent
	calls     int
	principal string
	locator   string
}

func (a *xhsObservationAgent) SubmitXiaohongshuSMS(_ context.Context, principal string, input xhsworker.SMSSubmissionRequest) (xhsworker.SMSSubmission, error) {
	a.calls++
	a.principal = principal
	if principal != auth.ResourceKey("dev", "alice") {
		return xhsworker.SMSSubmission{}, xhsworker.ErrAuthorizationNotFound
	}
	return xhsworker.SMSSubmission{AuthorizationID: input.AuthorizationID, ChallengeID: input.ChallengeID, SubmissionID: input.SubmissionID, State: "pending"}, nil
}

func TestXiaohongshuSMSRequiresOwnSessionOriginAndDoesNotEchoInput(t *testing.T) {
	agent := &xhsObservationAgent{fakeAgent: &fakeAgent{settings: runtime.ModelSettings{Configured: true}}}
	s := devServer(agent)
	alice, bob := loginCookieAs(t, s, "alice"), loginCookieAs(t, s, "bob")
	body := `{"authorizationId":"00000000-0000-4000-8000-000000000001","challengeId":"00000000-0000-4000-8000-000000000002","submissionId":"00000000-0000-4000-8000-000000000003","code":"000123"}`
	request := func(cookie *http.Cookie, origin, data string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/settings/xiaohongshu/sms", strings.NewReader(data))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	if request(nil, "http://tugantry.test", body).Code != 401 {
		t.Fatal("missing session accepted")
	}
	for _, origin := range []string{"", "https://evil.invalid"} {
		if request(alice, origin, body).Code != 403 {
			t.Fatal("cross-origin SMS accepted")
		}
	}
	for _, invalid := range []string{body + body, strings.Replace(body, `"code":"000123"`, `"code":"12345"`, 1), strings.Replace(body, `"code":"000123"`, `"code":"000123","principal":"other"`, 1), strings.Repeat("x", 1025)} {
		if request(alice, "http://tugantry.test", invalid).Code != 400 {
			t.Fatal("invalid SMS input accepted")
		}
	}
	if agent.calls != 0 {
		t.Fatal("rejected request reached worker")
	}
	if request(bob, "http://tugantry.test", body).Code != 404 || agent.principal != auth.ResourceKey("dev", "bob") {
		t.Fatal("foreign employee was not rebound")
	}
	result := request(alice, "http://tugantry.test", body)
	if result.Code != 200 || agent.principal != auth.ResourceKey("dev", "alice") || result.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("own SMS submission failed")
	}
	if strings.Contains(result.Body.String(), "000123") || strings.Contains(result.Body.String(), `"code"`) || strings.Contains(result.Body.String(), "authorized") {
		t.Fatal("input or false authorization success exposed")
	}
}

func (a *xhsObservationAgent) XiaohongshuAuthorizationObservation(_ context.Context, principal, locator string) (xhsworker.AuthObservation, error) {
	a.calls++
	a.principal, a.locator = principal, locator
	if principal != auth.ResourceKey("dev", "alice") {
		return xhsworker.AuthObservation{}, xhsworker.ErrAuthorizationNotFound
	}
	return xhsworker.AuthObservation{AuthorizationID: locator, ReadOnly: true}, nil
}

func TestXiaohongshuObservationRequiresOwnSessionAndStrictOrigin(t *testing.T) {
	const locator = "00000000-0000-4000-8000-000000000001"
	agent := &xhsObservationAgent{fakeAgent: &fakeAgent{settings: runtime.ModelSettings{Configured: true}}}
	s := devServer(agent)
	alice, bob := loginCookieAs(t, s, "alice"), loginCookieAs(t, s, "bob")
	request := func(cookie *http.Cookie, origin, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/settings/xiaohongshu/observation", strings.NewReader(body))
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	body := `{"authorizationId":"` + locator + `"}`
	if got := request(nil, "http://tugantry.test", body); got.Code != 401 {
		t.Fatalf("missing session status=%d", got.Code)
	}
	for _, origin := range []string{"", "https://evil.invalid"} {
		if got := request(alice, origin, body); got.Code != 403 {
			t.Fatalf("invalid origin status=%d", got.Code)
		}
	}
	for _, invalid := range []string{`{"authorizationId":"invalid"}`, `{"authorizationId":"` + locator + `","principal":"alice"}`, body + body, strings.Repeat("x", 1025)} {
		if got := request(alice, "http://tugantry.test", invalid); got.Code != 400 {
			t.Fatalf("invalid request status=%d", got.Code)
		}
	}
	if agent.calls != 0 {
		t.Fatal("rejected request reached observer")
	}
	if got := request(bob, "http://tugantry.test", body); got.Code != 404 || agent.principal != auth.ResourceKey("dev", "bob") {
		t.Fatal("foreign employee was not rebound")
	}
	got := request(alice, "http://tugantry.test", body)
	if got.Code != 200 || agent.principal != auth.ResourceKey("dev", "alice") || agent.locator != locator || got.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("own observation or cache policy failed")
	}
	if strings.Contains(got.Body.String(), "attemptId") || strings.Contains(got.Body.String(), "bundle") {
		t.Fatal("private authorization data exposed")
	}
}

func TestXiaohongshuProxyReportsAuthorizationRequired(t *testing.T) {
	agent := &fakeAgent{xhsRuntimeErr: xhsworker.ErrNotAuthorized}
	server := New(config.Config{Environment: "test", AuthMode: "dev", SessionIdle: time.Hour, SessionAbsolute: time.Hour}, nil, agent)
	req := httptest.NewRequest(http.MethodPost, "/internal/v1/xiaohongshu/execute", strings.NewReader(`{"argv":["status"]}`))
	req.Header.Set("Authorization", "Bearer runtime-xhs-token")
	req.Header.Set("X-TuGantry-Principal", "employee-a")
	rec := httptest.NewRecorder()

	server.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"error":"xiaohongshu_not_authorized"`) {
		t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
	}
	if agent.xhsPrincipal != "employee-a" {
		t.Fatalf("principal=%q", agent.xhsPrincipal)
	}
}
