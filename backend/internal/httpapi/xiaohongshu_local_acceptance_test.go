package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/xhsworker"
)

// Only the surrounding Runtime is a fake; XHS calls use the actual Bridge,
// client, HTTP handlers and the explicitly supplied isolated local Worker.
type localXHSHTTPAgent struct {
	*fakeAgent
	bridge *runtime.Bridge
}

func (a *localXHSHTTPAgent) StartXiaohongshuAuthorization(ctx context.Context, p string) (runtime.XiaohongshuAuthSettings, error) {
	return a.bridge.StartXiaohongshuAuthorization(ctx, p)
}
func (a *localXHSHTTPAgent) XiaohongshuAuthorization(ctx context.Context, p string) (runtime.XiaohongshuAuthSettings, error) {
	return a.bridge.XiaohongshuAuthorization(ctx, p)
}
func (a *localXHSHTTPAgent) XiaohongshuAuthorizationObservation(ctx context.Context, p, id string) (xhsworker.AuthObservation, error) {
	return a.bridge.XiaohongshuAuthorizationObservation(ctx, p, id)
}
func (a *localXHSHTTPAgent) SubmitXiaohongshuSMS(ctx context.Context, p string, in xhsworker.SMSSubmissionRequest) (xhsworker.SMSSubmission, error) {
	return a.bridge.SubmitXiaohongshuSMS(ctx, p, in)
}

func TestXiaohongshuHTTPWorkerLocalAcceptance(t *testing.T) {
	mode := os.Getenv("TUGANTRY_XHS_LOCAL_ACCEPTANCE")
	if mode != "offline-sms-471" && mode != "offline-sms-rejected" {
		t.Skip("仅由显式本地断网验收启用")
	}
	raw, token := os.Getenv("TUGANTRY_XHS_LOCAL_WORKER_URL"), os.Getenv("TUGANTRY_XHS_LOCAL_WORKER_TOKEN")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || len(token) < 32 {
		t.Fatal("only explicit isolated loopback worker is accepted")
	}
	bridge := runtime.NewBridge("http://127.0.0.1:1", strings.Repeat("x", 32), 15*time.Second)
	if bridge.SetXiaohongshuWorkerEndpoint(raw, token) != nil {
		t.Fatal("local worker unavailable")
	}
	s := devServer(&localXHSHTTPAgent{fakeAgent: &fakeAgent{settings: runtime.ModelSettings{Configured: true}}, bridge: bridge})
	alice, bob := loginCookieAs(t, s, "alice"), loginCookieAs(t, s, "bob")
	request := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://tugantry.test"+path, strings.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("Origin", "http://tugantry.test")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	first := request("POST", "/api/v1/settings/xiaohongshu/authorize", "", alice)
	// 前一测试的保存 ACK 可能早于浏览器清理；仅明确未开始的 busy 可等待。
	for attempt := 0; first.Code == http.StatusTooManyRequests && attempt < 40; attempt++ {
		var busy struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(first.Body.Bytes(), &busy) != nil || busy.Error != "xiaohongshu_busy" {
			break
		}
		time.Sleep(250 * time.Millisecond)
		first = request("POST", "/api/v1/settings/xiaohongshu/authorize", "", alice)
	}
	if first.Code != 200 {
		t.Fatal("local HTTP authorization did not start", first.Code)
	}
	var current runtime.XiaohongshuAuthSettings
	if json.Unmarshal(first.Body.Bytes(), &current) != nil || current.AuthorizationID == "" {
		t.Fatal("invalid public authorization")
	}
	locator := current.AuthorizationID
	submitted, blocked := false, false
	deadline := time.Now().Add(150 * time.Second)
	for time.Now().Before(deadline) {
		response := request("GET", "/api/v1/settings/xiaohongshu", "", alice)
		current = runtime.XiaohongshuAuthSettings{}
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &current) != nil {
			t.Fatal("public status unavailable")
		}
		if strings.Contains(response.Body.String(), "upstreamMessage") || strings.Contains(response.Body.String(), "web_session") {
			t.Fatal("private metadata in browser status")
		}
		if current.State == "authorized" {
			break
		}
		if current.State == "failed" {
			break
		}
		if current.Stage == "awaiting_verification" {
			body := `{"authorizationId":"` + locator + `"}`
			if request("POST", "/api/v1/settings/xiaohongshu/observation", body, bob).Code != 404 {
				t.Fatal("foreign public observation accepted")
			}
			observed := request("POST", "/api/v1/settings/xiaohongshu/observation", body, alice)
			var frame xhsworker.AuthObservation
			if observed.Code != 200 || json.Unmarshal(observed.Body.Bytes(), &frame) != nil {
				t.Fatal("public observation unavailable")
			}
			input := `{"authorizationId":"` + locator + `","challengeId":"00000000-0000-4000-8000-000000000002","submissionId":"00000000-0000-4000-8000-000000000003","code":"000123"}`
			if mode == "offline-sms-rejected" && frame.SMSDispatch != nil && frame.SMSDispatch.Reason == "daily_limit" {
				if frame.SMSChallenge != nil && frame.SMSChallenge.Ready || request("POST", "/api/v1/settings/xiaohongshu/sms", input, alice).Code != 409 {
					t.Fatal("unaccepted SMS reached input")
				}
				blocked = true
			}
			if mode == "offline-sms-471" && !submitted && frame.SMSChallenge != nil && frame.SMSChallenge.Ready {
				input = strings.Replace(input, "00000000-0000-4000-8000-000000000002", frame.SMSChallenge.ChallengeID, 1)
				receipt := request("POST", "/api/v1/settings/xiaohongshu/sms", input, alice)
				if receipt.Code != 200 || strings.Contains(receipt.Body.String(), "000123") {
					t.Fatal("public input delivery failed", receipt.Code)
				}
				submitted = true
			}
		}
		time.Sleep(time.Second)
	}
	if mode == "offline-sms-rejected" {
		if !blocked || current.State != "failed" || current.SMSDispatch == nil || current.SMSDispatch.Reason != "daily_limit" || current.SMSDispatch.Message != "Exceeded today's SMS limit." {
			t.Fatal("HTTP quota summary or input block unverified")
		}
	} else if !submitted || current.State != "authorized" || current.SMSDispatch != nil {
		t.Fatal("HTTP SMS recovery unverified")
	}
	event, _ := json.Marshal(map[string]any{"event": "local_http_worker_acceptance", "mode": mode, "inputBlocked": blocked, "inputSubmitted": submitted, "state": current.State, "smsDispatch": current.SMSDispatch, "checksPassed": true, "fixtureOnly": true})
	fmt.Printf("XHS_ACCEPTANCE %s\n", event)
}
