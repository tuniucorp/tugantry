package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/config"
	"tugantry/backend/internal/dreamina"
	hunyuan3d "tugantry/backend/internal/integrations/hunyuan3d"
	minimaxadapter "tugantry/backend/internal/integrations/minimax"
	zhihuadapter "tugantry/backend/internal/integrations/zhihu"
	"tugantry/backend/internal/ocr"
	"tugantry/backend/internal/tencentsearch"
	"tugantry/backend/internal/toolworker"
	"tugantry/backend/internal/videoindex"
)

type credCaptureAgent struct {
	*fakeAgent
	lastQichachaCred string
	lastGCXCred      string
	lastZhihuCred    string
}

func (a *credCaptureAgent) AuthenticateQichachaRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "employee-runtime-token"
}
func (a *credCaptureAgent) ExecuteQichacha(ctx context.Context, _ string, _ toolworker.Request) (toolworker.Result, error) {
	// Exercise toolworker.Client to verify X-TuGantry-Upstream-Credential propagation.
	var captured string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured = r.Header.Get("X-TuGantry-Upstream-Credential")
		_ = json.NewEncoder(w).Encode(toolworker.Result{ExitCode: 0, Stdout: `{"ok":true}`})
	}))
	defer srv.Close()
	client := toolworker.NewClient(srv.URL, strings.Repeat("q", 32), time.Second)
	res, err := client.Execute(ctx, toolworker.Request{Principal: "p", Argv: []string{"company", "get_company_registration_info", "测试", "--json"}})
	a.lastQichachaCred = captured
	return res, err
}

func (a *credCaptureAgent) AuthenticateZhihuRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "employee-runtime-token"
}
func (a *credCaptureAgent) AuthenticateGCXRuntime(_ context.Context, principal, token string) bool {
	return principal != "" && token == "employee-runtime-token"
}
func (a *credCaptureAgent) ExecuteGCX(ctx context.Context, _ string, _ toolworker.Request) (toolworker.Result, error) {
	var captured string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured = r.Header.Get("X-TuGantry-Plugin-Credentials")
		_ = json.NewEncoder(w).Encode(toolworker.Result{ExitCode: 0, Stdout: `{"ok":true}`})
	}))
	defer srv.Close()
	client := toolworker.NewClient(srv.URL, strings.Repeat("g", 32), time.Second)
	res, err := client.Execute(ctx, toolworker.Request{Principal: "p", Argv: []string{"config", "check"}})
	a.lastGCXCred = captured
	return res, err
}

func setupAdminAndMember(t *testing.T, s *Server) (adminCookie, memberCookie *http.Cookie, memberKey string) {
	t.Helper()
	setup := jsonRequest(t, s, http.MethodPost, "/api/v1/auth/setup", map[string]string{
		"username":    "admin",
		"password":    "admin-pass-123",
		"displayName": "Admin",
	})
	if setup.Code != http.StatusOK {
		t.Fatalf("setup=%d %s", setup.Code, setup.Body.String())
	}
	adminCookie = firstCookie(t, setup)
	created := jsonRequest(t, s, http.MethodPost, "/api/v1/admin/users", map[string]string{
		"username":    "member1",
		"password":    "member-pass-123",
		"displayName": "Member 1",
		"role":        "member",
	}, adminCookie)
	if created.Code != http.StatusCreated {
		t.Fatalf("create user=%d %s", created.Code, created.Body.String())
	}
	login := jsonRequest(t, s, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "member1",
		"password": "member-pass-123",
	})
	if login.Code != http.StatusOK {
		t.Fatalf("member login=%d %s", login.Code, login.Body.String())
	}
	memberCookie = firstCookie(t, login)
	return adminCookie, memberCookie, auth.ResourceKey("builtin", "member1")
}

func firstCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("missing session cookie")
	}
	return cookies[0]
}

func TestIntegrationCredentialsPermissionsMaskingAndPrecedence(t *testing.T) {
	s := builtinServer(t, "http://127.0.0.1:11434/v1")
	adminCookie, memberCookie, memberKey := setupAdminAndMember(t, s)

	// Member cannot write platform scope.
	forbidden := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/tencent-web-search", map[string]string{
		"scope":  "platform",
		"apiKey": "wsa-platform-secret-012345678901",
	}, memberCookie)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("member platform save=%d body=%s", forbidden.Code, forbidden.Body.String())
	}

	// Admin saves platform tencent-web-search key (including Tencent two-line export format).
	savedPlatform := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/tencent-web-search", map[string]string{
		"scope":  "platform",
		"apiKey": "KeyName: default\nAPI KEY: wsa-platform-secret-012345678901",
	}, adminCookie)
	if savedPlatform.Code != http.StatusOK || !strings.Contains(savedPlatform.Body.String(), `"state":"authorized"`) || !strings.Contains(savedPlatform.Body.String(), `"platformConfigured":true`) || strings.Contains(savedPlatform.Body.String(), "wsa-platform-secret") {
		t.Fatalf("admin save=%d body=%s", savedPlatform.Code, savedPlatform.Body.String())
	}

	// Member sees platform authorization and effectiveSource=platform, without seeing plaintext.
	memberList := jsonRequest(t, s, http.MethodGet, "/api/v1/settings/integrations", nil, memberCookie)
	if memberList.Code != http.StatusOK || strings.Contains(memberList.Body.String(), "wsa-platform-secret") || !strings.Contains(memberList.Body.String(), `"effectiveSource":"platform"`) {
		t.Fatalf("member list=%d body=%s", memberList.Code, memberList.Body.String())
	}

	// Member saves personal override -> precedence switches to personal.
	savedPersonal := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/tencent-web-search", map[string]string{
		"scope":  "personal",
		"apiKey": "wsa-personal-secret-012345678901",
	}, memberCookie)
	if savedPersonal.Code != http.StatusOK || !strings.Contains(savedPersonal.Body.String(), `"effectiveSource":"personal"`) || strings.Contains(savedPersonal.Body.String(), "wsa-personal-secret") {
		t.Fatalf("member personal save=%d body=%s", savedPersonal.Code, savedPersonal.Body.String())
	}

	payload, source, _, found := s.resolveIntegrationPayload(context.Background(), memberKey, "tencent-web-search")
	if !found || source != "personal" || payload.APIKey != "wsa-personal-secret-012345678901" {
		t.Fatalf("unexpected resolved credential: found=%v source=%q payload=%+v", found, source, payload)
	}

	// Deleting personal override falls back to platform.
	delPersonal := jsonRequest(t, s, http.MethodDelete, "/api/v1/settings/integrations/tencent-web-search?scope=personal", nil, memberCookie)
	if delPersonal.Code != http.StatusOK || !strings.Contains(delPersonal.Body.String(), `"effectiveSource":"platform"`) {
		t.Fatalf("delete personal=%d body=%s", delPersonal.Code, delPersonal.Body.String())
	}
	payload, source, _, found = s.resolveIntegrationPayload(context.Background(), memberKey, "tencent-web-search")
	if !found || source != "platform" || payload.APIKey != "wsa-platform-secret-012345678901" {
		t.Fatalf("unexpected platform fallback: found=%v source=%q payload=%+v", found, source, payload)
	}
}

func TestWorkersAndAdaptersReceiveDynamicCredentialsFromBackendDB(t *testing.T) {
	agent := &credCaptureAgent{fakeAgent: &fakeAgent{}}
	s := builtinServer(t, "http://127.0.0.1:11434/v1")
	s.agent = agent
	s.cfg.RuntimeBridgeToken = "test-runtime-bridge-token-123456"
	adminCookie, memberCookie, memberKey := setupAdminAndMember(t, s)

	// 1. Qichacha + Zhihu propagate credential via toolworker context -> header.
	_ = jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/qichacha", map[string]string{"scope": "platform", "apiKey": "qcc-platform-key-1234"}, adminCookie)
	_ = jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/zhihu", map[string]string{"scope": "personal", "accessSecret": "zhihu-member-secret-1234"}, memberCookie)

	qReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/qichacha/execute", strings.NewReader(`{"argv":["company","get_company_registration_info","测试","--json"]}`))
	qReq.Header.Set("Authorization", "Bearer employee-runtime-token")
	qReq.Header.Set("X-TuGantry-Principal", memberKey)
	qRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(qRec, qReq)
	if qRec.Code != http.StatusOK || agent.lastQichachaCred != "qcc-platform-key-1234" {
		t.Fatalf("qichacha code=%d cred=%q body=%s", qRec.Code, agent.lastQichachaCred, qRec.Body.String())
	}

	var zhihuAuth string
	zhSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		zhihuAuth = r.Header.Get("Authorization")
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req["method"] {
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26"}}`))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`))
		}
	}))
	defer zhSrv.Close()
	s.zhihu = zhihuadapter.New(zhihuadapter.Config{BaseURL: zhSrv.URL, AllowPrivate: true, Timeout: time.Second})
	zReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/zhihu/execute", strings.NewReader(`{"argv":["call","answer","{\"query\":\"测试\"}"]}`))
	zReq.Header.Set("Authorization", "Bearer employee-runtime-token")
	zReq.Header.Set("X-TuGantry-Principal", memberKey)
	zRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(zRec, zReq)
	if zRec.Code != http.StatusOK || zhihuAuth != "Bearer zhihu-member-secret-1234" {
		t.Fatalf("zhihu code=%d auth=%q body=%s", zRec.Code, zhihuAuth, zRec.Body.String())
	}

	// 2. Tencent OCR receives SecretId/SecretKey/Region headers.
	var ocrSID, ocrSKey, ocrRegion string
	ocrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ocrSID = r.Header.Get("X-TuGantry-OCR-Secret-Id")
		ocrSKey = r.Header.Get("X-TuGantry-OCR-Secret-Key")
		ocrRegion = r.Header.Get("X-TuGantry-OCR-Region")
		_, _ = w.Write([]byte(`{"TextDetections":[{"DetectedText":"ok"}]}`))
	}))
	defer ocrSrv.Close()
	s.ocr = ocr.NewClient(ocrSrv.URL, strings.Repeat("o", 32), time.Second)
	_ = jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/tencent-ocr", map[string]string{
		"scope": "personal", "secretId": "AKIDpersonal123", "secretKey": "SecretPersonal456", "region": "ap-shanghai",
	}, memberCookie)
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	oReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/ocr/recognize", strings.NewReader(`{"principal":"`+memberKey+`","mode":"accurate","format":"text","imageBase64":"`+base64.StdEncoding.EncodeToString(png)+`"}`))
	oReq.Header.Set("Authorization", "Bearer runtime-ocr-token")
	oRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(oRec, oReq)
	if oRec.Code != http.StatusOK || ocrSID != "AKIDpersonal123" || ocrSKey != "SecretPersonal456" || ocrRegion != "ap-shanghai" {
		t.Fatalf("ocr code=%d sid=%q skey=%q region=%q body=%s", oRec.Code, ocrSID, ocrSKey, ocrRegion, oRec.Body.String())
	}

	// 3. Dreamina receives session header.
	var dreaminaSession string
	dreaminaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dreaminaSession = r.Header.Get("X-TuGantry-Dreamina-Session")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"credit":10}}`))
	}))
	defer dreaminaSrv.Close()
	s.dreamina = dreamina.NewClient(dreaminaSrv.URL, strings.Repeat("d", 32), time.Second)
	_ = jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/dreamina", map[string]string{"scope": "platform", "sessionId": "dreamina-sess-987654"}, adminCookie)
	dReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/dreamina/execute", strings.NewReader(`{"principal":"`+memberKey+`","argv":["user_credit"],"idempotencyKey":"dreamina-idemp-0001"}`))
	dReq.Header.Set("Authorization", "Bearer runtime-dreamina-token")
	dRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(dRec, dReq)
	if dRec.Code != http.StatusOK || dreaminaSession != "dreamina-sess-987654" {
		t.Fatalf("dreamina code=%d session=%q body=%s", dRec.Code, dreaminaSession, dRec.Body.String())
	}

	// 4. MiniMax & Hunyuan 3D bind dynamic CredentialVersion & send upstream Authorization.
	var miniMaxAuth, hunyuanAuth string
	mmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		miniMaxAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"task_id":"99901"}`))
	}))
	defer mmSrv.Close()
	hySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hunyuanAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"Response":{"JobId":"job_hy_1","RequestId":"req-1"}}`))
	}))
	defer hySrv.Close()
	s.minimax = minimaxadapter.New(minimaxadapter.Config{BaseURL: mmSrv.URL, AllowPrivate: true, Timeout: time.Second})
	s.hunyuan3d = hunyuan3d.New(hunyuan3d.Config{BaseURL: hySrv.URL, AllowPrivate: true, Timeout: time.Second})
	_ = jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/minimax", map[string]string{"scope": "personal", "apiKey": "minimax-user-key-1234"}, memberCookie)
	_ = jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/hunyuan-3d", map[string]string{"scope": "platform", "apiKey": "hunyuan-plat-key-1234"}, adminCookie)

	project, err := s.workspace.CreateProject(context.Background(), memberKey, "Integration Test")
	if err != nil {
		t.Fatal(err)
	}
	taskID := project.Tasks[0].ID

	mmPrep := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(`{"principal":"`+memberKey+`","taskId":"`+taskID+`","runId":"`+strings.Repeat("a", 32)+`","action":"minimax_video_prepare","prompt":"日落视频","duration":5,"resolution":"2K","ratio":"16:9"}`))
	mmPrep.Header.Set("Authorization", "Bearer "+s.cfg.RuntimeBridgeToken)
	mmPrepRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(mmPrepRec, mmPrep)
	var mmPrepOut struct{ ConfirmationKey string }
	_ = json.Unmarshal(mmPrepRec.Body.Bytes(), &mmPrepOut)
	mmConf := jsonRequest(t, s, http.MethodPost, "/api/v1/integrations/confirmations/"+mmPrepOut.ConfirmationKey, map[string]string{"decision": "confirm"}, memberCookie)
	if mmConf.Code != http.StatusOK || miniMaxAuth != "Bearer minimax-user-key-1234" {
		t.Fatalf("minimax confirm=%d auth=%q body=%s", mmConf.Code, miniMaxAuth, mmConf.Body.String())
	}

	unauthUsageReq := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/settings/integrations/minimax/usage", nil)
	unauthUsageRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(unauthUsageRec, unauthUsageReq)
	if unauthUsageRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated minimax usage status=%d", unauthUsageRec.Code)
	}

	usageReq := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/settings/integrations/minimax/usage", nil)
	usageReq.AddCookie(memberCookie)
	usageRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(usageRec, usageReq)
	if usageRec.Code != http.StatusOK {
		t.Fatalf("minimax usage status=%d body=%s", usageRec.Code, usageRec.Body.String())
	}
	if usageRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("minimax usage response cache-control=%q", usageRec.Header().Get("Cache-Control"))
	}
	var miniMaxUsage struct {
		Available bool `json:"available"`
		Total     struct {
			Requests      int `json:"requests"`
			VideoRequests int `json:"videoRequests"`
			VideoSeconds  int `json:"videoSeconds"`
			InProgress    int `json:"inProgress"`
		} `json:"total"`
	}
	if err := json.Unmarshal(usageRec.Body.Bytes(), &miniMaxUsage); err != nil {
		t.Fatal(err)
	}
	if !miniMaxUsage.Available || miniMaxUsage.Total.Requests != 1 || miniMaxUsage.Total.VideoRequests != 1 || miniMaxUsage.Total.VideoSeconds != 5 || miniMaxUsage.Total.InProgress != 1 {
		t.Fatalf("unexpected minimax usage=%+v body=%s", miniMaxUsage, usageRec.Body.String())
	}

	hyPrep := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(`{"principal":"`+memberKey+`","taskId":"`+taskID+`","runId":"`+strings.Repeat("b", 32)+`","action":"hunyuan_3d_prepare","prompt":"卡通小牛","mode":"pro"}`))
	hyPrep.Header.Set("Authorization", "Bearer "+s.cfg.RuntimeBridgeToken)
	hyPrepRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(hyPrepRec, hyPrep)
	var hyPrepOut struct{ ConfirmationKey string }
	_ = json.Unmarshal(hyPrepRec.Body.Bytes(), &hyPrepOut)
	hyConf := jsonRequest(t, s, http.MethodPost, "/api/v1/integrations/confirmations/"+hyPrepOut.ConfirmationKey, map[string]string{"decision": "confirm"}, memberCookie)
	if hyConf.Code != http.StatusOK || hunyuanAuth != "hunyuan-plat-key-1234" {
		t.Fatalf("hunyuan confirm=%d auth=%q body=%s", hyConf.Code, hunyuanAuth, hyConf.Body.String())
	}

	// 5. Grafana gcx propagates server/token/orgId JSON via X-TuGantry-Plugin-Credentials.
	putGCX := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/grafana-gcx", map[string]string{
		"scope": "platform", "server": "https://grafana.example.com/", "token": "glsa_platform_secret_1234", "orgId": "7",
	}, adminCookie)
	if putGCX.Code != http.StatusOK {
		t.Fatalf("put grafana-gcx=%d body=%s", putGCX.Code, putGCX.Body.String())
	}
	gReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/gcx/execute", strings.NewReader(`{"argv":["config","check"]}`))
	gReq.Header.Set("Authorization", "Bearer employee-runtime-token")
	gReq.Header.Set("X-TuGantry-Principal", memberKey)
	gRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(gRec, gReq)
	var gCreds map[string]string
	_ = json.Unmarshal([]byte(agent.lastGCXCred), &gCreds)
	if gRec.Code != http.StatusOK || gCreds["server"] != "https://grafana.example.com" || gCreds["token"] != "glsa_platform_secret_1234" || gCreds["orgId"] != "7" {
		t.Fatalf("gcx code=%d cred=%q body=%s", gRec.Code, agent.lastGCXCred, gRec.Body.String())
	}

	// 6. Volc Ark context propagates X-Video-Ark-Api-Key header on Embed.
	var arkHeader string
	arkSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arkHeader = r.Header.Get("X-Video-Ark-Api-Key")
		_, _ = w.Write([]byte(`{"embedding":[1,0,0,0]}`))
	}))
	defer arkSrv.Close()
	_ = jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/volc-ark", map[string]string{"scope": "personal", "apiKey": "ark-personal-secret-1234"}, memberCookie)
	vClient := videoindex.New(arkSrv.URL, strings.Repeat("v", 32), time.Second)
	s.cfg = config.Config{Environment: "test"}
	_, err = vClient.Embed(s.volcArkContext(context.Background(), memberKey), "海边日落")
	if err != nil || arkHeader != "ark-personal-secret-1234" {
		t.Fatalf("volc ark embed err=%v header=%q", err, arkHeader)
	}
}

func TestAPISIXEgressKeyWiringAndTencentSearchEgressRouting(t *testing.T) {
	var seenSearchPath, seenSearchAuth, seenSearchAPIKey string
	searchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenSearchPath = r.URL.Path
		seenSearchAuth = r.Header.Get("Authorization")
		seenSearchAPIKey = r.Header.Get("apikey")
		var rpc struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&rpc)
		w.Header().Set("Content-Type", "application/json")
		switch rpc.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-search")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}`))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"search result"}]}}`))
		}
	}))
	defer searchSrv.Close()

	s := builtinServer(t, "http://127.0.0.1:11434/v1")
	s.cfg.RuntimeBridgeToken = "test-runtime-bridge-token-123456"
	s.cfg.AllowPrivateIntegrationEndpoints = true
	s.cfg.APISIXEgressKey = "apisix-egress-shared-key-123456"
	s.cfg.TencentWebSearchBaseURL = searchSrv.URL + "/egress/tencent-web-search"
	s.zhihu = zhihuadapter.New(zhihuadapter.Config{BaseURL: "http://apisix.local/egress/zhihu", EgressKey: s.cfg.APISIXEgressKey, AllowPrivate: true})
	s.minimax = minimaxadapter.New(minimaxadapter.Config{BaseURL: "http://apisix.local/egress/minimax", EgressKey: s.cfg.APISIXEgressKey, AllowPrivate: true})
	s.hunyuan3d = hunyuan3d.New(hunyuan3d.Config{BaseURL: "http://apisix.local/egress/hunyuan-3d", EgressKey: s.cfg.APISIXEgressKey, AllowPrivate: true})
	s.tencentSearch = tencentsearch.NewWithConfig(tencentsearch.Config{
		BaseURL:      s.cfg.TencentWebSearchBaseURL,
		EgressKey:    s.cfg.APISIXEgressKey,
		Key:          s.cfg.TencentWebSearchKey,
		AllowPrivate: true,
	})

	adminCookie, memberCookie, memberKey := setupAdminAndMember(t, s)
	listRes := jsonRequest(t, s, http.MethodGet, "/api/v1/settings/integrations", nil, adminCookie)
	if listRes.Code != http.StatusOK {
		t.Fatalf("list integrations=%d %s", listRes.Code, listRes.Body.String())
	}
	var listPayload struct {
		Integrations []struct {
			Provider      string `json:"provider"`
			State         string `json:"state"`
			EnvConfigured bool   `json:"envConfigured"`
		} `json:"integrations"`
	}
	if err := json.Unmarshal(listRes.Body.Bytes(), &listPayload); err != nil {
		t.Fatal(err)
	}
	byProvider := map[string]struct {
		state string
		env   bool
	}{}
	for _, item := range listPayload.Integrations {
		byProvider[item.Provider] = struct {
			state string
			env   bool
		}{item.State, item.EnvConfigured}
	}
	for _, provider := range []string{"tencent-web-search", "zhihu", "minimax", "hunyuan-3d"} {
		st, ok := byProvider[provider]
		if !ok || st.env || st.state != "not_authorized" {
			t.Fatalf("provider %s must stay not_authorized with APISIXEgressKey only, got %+v (found=%v)", provider, st, ok)
		}
	}

	// Save personal Tencent Web Search key and verify execute routes via BaseURL + EgressKey.
	saveRes := jsonRequest(t, s, http.MethodPut, "/api/v1/settings/integrations/tencent-web-search", map[string]string{
		"scope":  "personal",
		"apiKey": "wsa-member-key-0123456789abcd",
	}, memberCookie)
	if saveRes.Code != http.StatusOK {
		t.Fatalf("save search key=%d %s", saveRes.Code, saveRes.Body.String())
	}
	project, err := s.workspace.CreateProject(context.Background(), memberKey, "Search Egress Test")
	if err != nil {
		t.Fatal(err)
	}
	execReq := httptest.NewRequest(http.MethodPost, "http://tugantry.test/internal/v1/task-admin/execute", strings.NewReader(`{"principal":"`+memberKey+`","taskId":"`+project.Tasks[0].ID+`","action":"tencent_web_search","webSearch":{"Query":"APISIX"}}`))
	execReq.Header.Set("Authorization", "Bearer "+s.cfg.RuntimeBridgeToken)
	execRec := httptest.NewRecorder()
	s.Handler().ServeHTTP(execRec, execReq)
	if execRec.Code != http.StatusOK {
		t.Fatalf("tencent_web_search=%d %s", execRec.Code, execRec.Body.String())
	}
	if seenSearchPath != "/egress/tencent-web-search/Mcp" || seenSearchAuth != "Bearer wsa-member-key-0123456789abcd" || seenSearchAPIKey != "apisix-egress-shared-key-123456" {
		t.Fatalf("unexpected search egress call: path=%q auth=%q apikey=%q", seenSearchPath, seenSearchAuth, seenSearchAPIKey)
	}
}
