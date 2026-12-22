package runtime

// 本地显式验收：正式 Backend 方法和真实 Worker；Secret 仅由进程内 fake client 保存。
// 默认跳过，不读取 kubeconfig、不连接公司 SSO，也不持久化真实认证包。
import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tugantry/backend/internal/xhsworker"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

type localXHSReceipt struct {
	SMSDispatch        *xhsworker.SMSDispatch `json:"smsDispatch,omitempty"`
	SMSInputBlocked    bool                   `json:"smsInputBlocked"`
	State              string                 `json:"state"`
	QRImage            string                 `json:"qrImage,omitempty"`
	ExpiresAt          string                 `json:"expiresAt,omitempty"`
	Error              string                 `json:"error,omitempty"`
	Saved              bool                   `json:"saved"`
	Acknowledged       bool                   `json:"acknowledged"`
	ReadOnlyVerified   bool                   `json:"readOnlyVerified"`
	OwnershipChecked   bool                   `json:"ownershipChecked"`
	AccessChecked      bool                   `json:"accessChecked"`
	FixtureOnly        bool                   `json:"fixtureOnly"`
	ExpectedFailure    bool                   `json:"expectedFailure"`
	ObservationChecked bool                   `json:"observationChecked"`
	SMSInputChecked    bool                   `json:"smsInputChecked"`
}

func localXHSIdentityVerified(result xhsworker.ExecuteResult) bool {
	if result.ExitCode != 0 {
		return false
	}
	var payload struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal([]byte(result.Stdout), &payload) != nil {
		return false
	}
	raw := []byte(result.Stdout)
	if len(payload.Data) > 0 && string(payload.Data) != "null" {
		raw = payload.Data
	}
	var identity struct {
		Authenticated bool `json:"authenticated"`
		User          *struct {
			ID    string `json:"id"`
			Guest *bool  `json:"guest"`
		} `json:"user"`
	}
	return json.Unmarshal(raw, &identity) == nil && identity.Authenticated && identity.User != nil && identity.User.Guest != nil && !*identity.User.Guest && strings.TrimSpace(identity.User.ID) != ""
}

func TestLocalXHSIdentityRequiresUpstreamAuthenticatedNonGuest(t *testing.T) {
	for _, body := range []string{
		`{"authenticated":true,"user":{"id":"fixture","guest":false}}`,
		`{"data":{"authenticated":true,"user":{"id":"fixture","guest":false}}}`,
	} {
		if !localXHSIdentityVerified(xhsworker.ExecuteResult{Stdout: body}) {
			t.Fatal("valid identity proof rejected")
		}
	}
	for _, body := range []string{
		`{"authenticated":true}`, `{"authenticated":true,"user":{"id":"fixture"}}`,
		`{"authenticated":true,"user":{"id":"fixture","guest":true}}`,
		`{"authenticated":true,"user":{"id":"","guest":false}}`,
		`{"authenticated":false,"user":{"id":"fixture","guest":false}}`, `not-json`,
	} {
		if localXHSIdentityVerified(xhsworker.ExecuteResult{Stdout: body}) {
			t.Fatal("insufficient identity proof accepted")
		}
	}
	if localXHSIdentityVerified(xhsworker.ExecuteResult{ExitCode: 1, Stdout: `{"authenticated":true,"user":{"id":"fixture","guest":false}}`}) {
		t.Fatal("failed command accepted")
	}
}

func TestXiaohongshuLocalAcceptance(t *testing.T) {
	mode := os.Getenv("TUGANTRY_XHS_LOCAL_ACCEPTANCE")
	if mode == "" {
		t.Skip("仅由显式本地验收启动器启用")
	}
	if mode != "real" && mode != "offline-success" && mode != "offline-471" && mode != "offline-recover-471" && mode != "offline-sms-471" && mode != "offline-sms-rejected" {
		t.Fatal("invalid local acceptance mode")
	}
	endpoint, err := url.Parse(os.Getenv("TUGANTRY_XHS_LOCAL_WORKER_URL"))
	token := os.Getenv("TUGANTRY_XHS_LOCAL_WORKER_TOKEN")
	if err != nil || endpoint.Scheme != "http" || endpoint.Hostname() != "127.0.0.1" || endpoint.Port() == "" || endpoint.User != nil || endpoint.Path != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" || len(token) < 32 {
		t.Fatal("only an explicitly configured local worker is accepted")
	}
	page, err := os.ReadFile(filepath.Join("..", "..", "..", "experiments", "xiaohongshu-auth-probe", "acceptance.html"))
	if err != nil {
		t.Fatal("local acceptance page unavailable")
	}
	script, err := os.ReadFile(filepath.Join("..", "..", "..", "experiments", "xiaohongshu-auth-probe", "acceptance.js"))
	if err != nil {
		t.Fatal("local acceptance script unavailable")
	}
	// 真实账号内容及内部 RPC 错误不进入 go test 输出。生产日志脱敏另由既有专项测试覆盖。
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	defer slog.SetDefault(logger)
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Minute)
	defer cancel()
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal("local session creation failed")
	}
	session := hex.EncodeToString(random[:])
	principal := "local-xhs-" + session[:24]
	const namespace = "local-xhs-acceptance"
	client := fake.NewSimpleClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: modelSecretName(principal), ResourceVersion: "1"}, Data: map[string][]byte{}})
	agent := newKubernetesWithClient(client, KubernetesConfig{Namespace: namespace, XiaohongshuWorkerURL: endpoint.String(), XiaohongshuWorkerToken: token, RequestTimeout: 130 * time.Second})
	var mu sync.Mutex
	view := localXHSReceipt{State: "idle", FixtureOnly: mode != "real"}
	var once sync.Once
	done := make(chan struct{})
	finish := func() { close(done) }
	setStatus := func(status XiaohongshuAuthSettings) {
		mu.Lock()
		defer mu.Unlock()
		view.State, view.Error = status.State, status.Error
		view.SMSDispatch = status.SMSDispatch.Public()
		view.QRImage, view.ExpiresAt = status.QRImage, status.ExpiresAt
		if view.State != "pending" && view.State != "scanned" {
			view.QRImage = ""
		}
	}
	fail := func(reason string) {
		mu.Lock()
		view.State, view.Error, view.QRImage = "failed", reason, ""
		mu.Unlock()
	}
	run := func() {
		defer finish()
		status, err := agent.StartXiaohongshuAuthorization(ctx, principal)
		if err != nil {
			fail("start_unavailable")
			return
		}
		setStatus(status)
		locator := status.AuthorizationID
		smsSubmitted := false
		progressSeen := map[string]bool{}
		for {
			if status.State == "failed" {
				if (mode == "offline-471" || mode == "offline-sms-rejected") && status.Error == "verification_required" {
					secret, loadErr := client.CoreV1().Secrets(namespace).Get(ctx, modelSecretName(principal), metav1.GetOptions{})
					mu.Lock()
					view.ExpectedFailure = loadErr == nil && len(secret.Data["xhs-auth-bundle"]) == 0
					mu.Unlock()
				}
				return
			}
			if status.State == "authorized" {
				break
			}
			if (mode == "offline-recover-471" || mode == "offline-sms-471" || mode == "offline-sms-rejected") && locator != "" && status.Stage == "awaiting_verification" {
				_, otherErr := agent.XiaohongshuAuthorizationObservation(ctx, principal+"-other", locator)
				frame, viewErr := agent.XiaohongshuAuthorizationObservation(ctx, principal, locator)
				if mode == "offline-sms-471" {
					marker := fmt.Sprintf("picture=%t,component=%t", frame.Available, frame.SMSChallenge != nil)
					if !progressSeen[marker] {
						progressSeen[marker] = true
						fmt.Printf("XHS_ACCEPTANCE {\"event\":\"local_synthetic_sms_progress\",\"stage\":%q}\n", marker)
					}
				}
				if !errors.Is(otherErr, xhsworker.ErrAuthorizationNotFound) || viewErr != nil {
					fail("observation_unverified")
					return
				}
				if mode == "offline-sms-rejected" && frame.SMSDispatch != nil && frame.SMSDispatch.Reason == "daily_limit" {
					input := xhsworker.SMSSubmissionRequest{AuthorizationID: locator, ChallengeID: "00000000-0000-4000-8000-000000000002", SubmissionID: "00000000-0000-4000-8000-000000000003", Code: "000123"}
					_, denied := agent.SubmitXiaohongshuSMS(ctx, principal, input)
					input.Code = ""
					if !errors.Is(denied, xhsworker.ErrVerificationChanged) || frame.SMSChallenge != nil && frame.SMSChallenge.Ready {
						fail("unaccepted_sms_received_input")
						return
					}
					mu.Lock()
					view.SMSInputBlocked = true
					mu.Unlock()
				}
				// 原 SDK 在异步初始化前可以先返回合法只读画面；只有短信组件
				// 实际出现才记为专项验收，过渡画面不能替代该证据。
				if frame.Available && frame.Components != nil && frame.Components.SMSCodeCandidates == 1 {
					valid := frame.ReadOnly && frame.Components != nil && frame.Components.SMSCodeCandidates == 1
					frame.Image = ""
					if !valid {
						fail("observation_invalid")
						return
					}
					mu.Lock()
					view.ObservationChecked = true
					mu.Unlock()
					if mode == "offline-sms-471" && !smsSubmitted && frame.SMSChallenge != nil && frame.SMSChallenge.Ready {
						input := xhsworker.SMSSubmissionRequest{AuthorizationID: locator, ChallengeID: frame.SMSChallenge.ChallengeID, SubmissionID: "00000000-0000-4000-8000-000000000003", Code: "000123"}
						_, otherErr := agent.SubmitXiaohongshuSMS(ctx, principal+"-other", input)
						old := input
						old.ChallengeID = "00000000-0000-4000-8000-000000000004"
						_, oldErr := agent.SubmitXiaohongshuSMS(ctx, principal, old)
						receipt, inputErr := agent.SubmitXiaohongshuSMS(ctx, principal, input)
						input.Code = ""
						if !errors.Is(otherErr, xhsworker.ErrAuthorizationNotFound) || !errors.Is(oldErr, xhsworker.ErrVerificationChanged) || inputErr != nil || receipt.State != "pending" {
							fail("sms_delivery_unverified")
							return
						}
						smsSubmitted = true
						mu.Lock()
						view.SMSInputChecked = true
						mu.Unlock()
					}
				}
			}
			select {
			case <-ctx.Done():
				fail("acceptance_expired")
				return
			case <-time.After(time.Second):
			}
			callCtx, stop := context.WithTimeout(ctx, 15*time.Second)
			status, err = agent.XiaohongshuAuthorization(callCtx, principal)
			stop()
			if err != nil {
				fail("status_or_save_unavailable")
				return
			}
			setStatus(status)
		}
		if (mode == "offline-recover-471" || mode == "offline-sms-471" || mode == "offline-sms-rejected") && locator != "" {
			frame, viewErr := agent.XiaohongshuAuthorizationObservation(ctx, principal, locator)
			mu.Lock()
			observed := view.ObservationChecked
			mu.Unlock()
			if !observed || viewErr != nil || frame.Available || frame.Image != "" {
				fail("observation_cleanup_unverified")
				return
			}
		}
		secret, err := client.CoreV1().Secrets(namespace).Get(ctx, modelSecretName(principal), metav1.GetOptions{})
		if err != nil || len(secret.Data["xhs-auth-bundle"]) == 0 {
			fail("save_unverified")
			return
		}
		// 生产方法仅在保存并成功 ACK 后返回 authorized；再次不给认证包查 Worker，验证其未保留包。
		workerState, err := agent.xhs.AuthStatus(ctx, principal, "")
		if err != nil || workerState.State != "not_authorized" || workerState.Bundle != "" {
			fail("ack_unverified")
			return
		}
		mu.Lock()
		view.State, view.Saved, view.Acknowledged = "checking", true, true
		mu.Unlock()
		// 只调用固定只读命令；认证包由实际 Backend 方法从该员工 Secret 注入。
		result, err := agent.ExecuteXiaohongshu(ctx, principal, xhsworker.ExecuteRequest{Argv: []string{"status", "--json"}})
		verified := err == nil && localXHSIdentityVerified(result)
		result.Stdout, result.Stderr = "", ""
		if !verified {
			fail("readonly_unverified")
			return
		}
		_, otherErr := agent.ExecuteXiaohongshu(ctx, principal+"-other", xhsworker.ExecuteRequest{Argv: []string{"status", "--json"}})
		_, emptyErr := agent.xhs.Execute(ctx, xhsworker.ExecuteRequest{Principal: principal, Argv: []string{"status", "--json"}})
		if !errors.Is(otherErr, xhsworker.ErrNotAuthorized) || !errors.Is(emptyErr, xhsworker.ErrNotAuthorized) {
			fail("ownership_unverified")
			return
		}
		mu.Lock()
		view.State, view.ReadOnlyVerified, view.OwnershipChecked = "passed", true, true
		mu.Unlock()
	}
	begin := func() {
		mu.Lock()
		view.State = "starting"
		mu.Unlock()
		go run()
	}
	var origin string
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		write := func(code int, value any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(value)
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if "http://"+r.Host != origin || (r.Header.Get("Sec-Fetch-Site") == "cross-site" && !(r.URL.Path == "/" && r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document")) {
			write(403, map[string]string{"error": "local_origin_required"})
			return
		}
		if r.Method == "GET" && r.URL.RequestURI() == "/" {
			http.SetCookie(w, &http.Cookie{Name: "local_xhs_acceptance", Value: session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 600})
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; img-src data:; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
			_, _ = w.Write(page)
			return
		}
		cookie, err := r.Cookie("local_xhs_acceptance")
		if err != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(session)) != 1 {
			write(401, map[string]string{"error": "local_session_required"})
			return
		}
		if r.Method == "GET" && r.URL.RequestURI() == "/app.js" {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			_, _ = w.Write(script)
			return
		}
		if r.Method == "GET" && r.URL.RequestURI() == "/current" {
			mu.Lock()
			defer mu.Unlock()
			write(200, view)
			return
		}
		if r.Method == "POST" && r.URL.RequestURI() == "/start" && r.Header.Get("Origin") == origin {
			body, err := io.ReadAll(io.LimitReader(r.Body, 1))
			if err != nil || len(body) != 0 {
				write(400, map[string]string{"error": "empty_body_required"})
				return
			}
			once.Do(begin)
			write(202, map[string]bool{"started": true})
			return
		}
		write(403, map[string]string{"error": "operation_not_allowed"})
	}))
	server.Config.ReadHeaderTimeout = 10 * time.Second
	server.Config.ReadTimeout = 15 * time.Second
	server.Config.WriteTimeout = 15 * time.Second
	server.Config.IdleTimeout = 15 * time.Second
	server.Config.MaxHeaderBytes = 8 * 1024
	origin = "http://" + server.Listener.Addr().String()
	server.Start()
	defer server.Close()
	// 在任何扫码前验证本次实际预览入口，拒绝请求不能触发登录。
	for _, check := range []struct {
		method, path, host, requestOrigin, body string
		cookie                                  bool
		want                                    int
	}{
		{method: "GET", path: "/current", want: 401},
		{method: "GET", path: "/current", host: "evil.invalid", cookie: true, want: 403},
		{method: "POST", path: "/start", requestOrigin: "https://evil.invalid", cookie: true, want: 403},
		{method: "POST", path: "/start", requestOrigin: origin, want: 401},
		{method: "POST", path: "/start", requestOrigin: origin, body: `{"principal":"other"}`, cookie: true, want: 400},
	} {
		request, err := http.NewRequestWithContext(ctx, check.method, origin+check.path, strings.NewReader(check.body))
		if err != nil {
			t.Fatal("local boundary request failed")
		}
		if check.host != "" {
			request.Host = check.host
		}
		request.Header.Set("Origin", check.requestOrigin)
		if check.cookie {
			request.AddCookie(&http.Cookie{Name: "local_xhs_acceptance", Value: session})
		}
		response, err := (&http.Client{Timeout: 3 * time.Second}).Do(request)
		if err != nil {
			t.Fatal("local boundary check unavailable")
		}
		_ = response.Body.Close()
		if response.StatusCode != check.want {
			t.Fatal("local access boundary failed")
		}
	}
	mu.Lock()
	view.AccessChecked = true
	mu.Unlock()
	if mode == "real" {
		event, _ := json.Marshal(map[string]any{"event": "local_acceptance_ready", "url": origin, "fixtureOnly": false, "savesToMemoryOnly": true})
		fmt.Printf("XHS_ACCEPTANCE %s\n", event)
	} else {
		once.Do(begin)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("local acceptance expired")
	}
	mu.Lock()
	view.QRImage, view.ExpiresAt = "", ""
	final := view
	mu.Unlock()
	if mode == "offline-sms-471" && !final.SMSInputChecked {
		t.Fatal("SMS operation was not exercised")
	}
	event, _ := json.Marshal(map[string]any{"event": "local_acceptance_outcome", "result": final, "fullAcceptancePassed": false})
	fmt.Printf("XHS_ACCEPTANCE %s\n", event)
	if mode == "real" {
		// 给正在轮询的本人页面读取终态，随后随测试进程释放内存凭证。
		select {
		case <-time.After(15 * time.Second):
		case <-ctx.Done():
		}
	}
	if mode == "offline-sms-rejected" && (!final.ObservationChecked || !final.SMSInputBlocked || final.SMSDispatch == nil || final.SMSDispatch.Reason != "daily_limit") {
		t.Fatal("rejected SMS did not retain reason and block input")
	}
	if mode == "offline-471" || mode == "offline-sms-rejected" {
		if !final.ExpectedFailure || final.Saved || final.Acknowledged || final.ReadOnlyVerified {
			t.Fatal("471 must end without saving, ACK or identity success")
		}
	} else if final.State != "passed" || !final.Saved || !final.Acknowledged || !final.ReadOnlyVerified || !final.OwnershipChecked || !final.AccessChecked {
		t.Fatal("local authorization chain not accepted")
	}
}
