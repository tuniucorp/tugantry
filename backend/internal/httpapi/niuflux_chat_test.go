package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/videoobjects"
	"tugantry/backend/internal/workspace"
)

func TestFluxChatConfirmedDelivery(t *testing.T) {
	for _, environment := range []string{"vat", "production"} {
		for _, tc := range []struct {
			name, kind, tier string
			spec             map[string]string
			audio            bool
		}{
			{"image", "image", "2048", map[string]string{"resolution": "2K"}, false},
			{"image wide batch", "image", "1536", map[string]string{"resolution": "1.5K", "ratio": "16:9", "count": "4"}, false},
			{"image custom batch", "image", "custom", map[string]string{"width": "960", "height": "1280", "ratio": "3:4", "count": "8"}, false},
			{"video default sound", "video", "720p-landscape", nil, true},
			{"video explicit silence", "video", "720p-landscape", map[string]string{"ratio": "16:9", "audio": "false"}, false},
			{"video 720p portrait", "video", "720p-portrait", map[string]string{"resolution": "720p", "orientation": "portrait", "ratio": "9:16"}, true},
		} {
			t.Run(environment+"/"+tc.name, func(t *testing.T) { testFluxChatConfirmedDelivery(t, environment, tc.kind, tc.tier, tc.spec, tc.audio) })
		}
	}
}

func testFluxChatConfirmedDelivery(t *testing.T, environment, kind, tier string, spec map[string]string, wantAudio bool) {
	t.Helper()
	ctx := context.Background()
	s := devServer(&fakeAgent{})
	defer s.workspace.Close()
	s.cfg.Environment = environment
	s.cfg.KubernetesNamespace = "tugantry"
	t.Setenv("NIUFLUX_ENABLED", "true")
	serviceToken := strings.Repeat("z", 32)
	t.Setenv("NIUFLUX_DELIVERY_TOKEN", serviceToken)
	var err error
	s.videoObjects, err = videoobjects.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := localDevPrincipal("alice")
	if err = s.workspace.UpsertDirectoryUser(ctx, directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	project, err := s.workspace.CreateProject(ctx, p.ResourceKey, "生成作品")
	if err != nil {
		t.Fatal(err)
	}
	task := project.Tasks[0].ID
	first, next := strings.Repeat("a", 32), strings.Repeat("b", 32)
	start := func(id, subject string) {
		t.Helper()
		if _, err := s.workspace.RegisterActiveTaskRun(ctx, task, id, subject, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	end := func(id string) {
		t.Helper()
		if err := s.workspace.EndActiveTaskRun(ctx, task, id); err != nil {
			t.Fatal(err)
		}
	}
	start(first, p.Subject)

	const employeeToken = "delegated-fixture-only"
	s.niuFluxDelegate = func(_ context.Context, user auth.Principal, source *oauth2.Token) (*oauth2.Token, auth.DelegatedToken, error) {
		if user.Subject != p.Subject {
			t.Fatal("wrong employee")
		}
		return source, auth.DelegatedToken{AccessToken: employeeToken, Expiry: time.Now().Add(time.Minute)}, nil
	}
	session := s.sessions.CreateOIDC(p, &oauth2.Token{AccessToken: "source-fixture-only"})
	bob := s.sessions.Create(localDevPrincipal("bob"))
	const remoteID = "cb276e83-b87b-4867-8081-55ced8cf09c7"
	const prompt = "private fixture prompt about a lake"
	proof := strings.Repeat("d", 64)
	payload := []byte("local media transport fixture " + kind)
	mime := map[string]string{"image": "image/png", "video": "video/mp4"}[kind]
	extendedImage := kind == "image" && spec["count"] != ""
	imageCount, imageWidth, imageHeight := 1, 0, 0
	if extendedImage {
		imageCount, _ = strconv.Atoi(spec["count"])
		imageWidth, imageHeight = 2048, 1152
		if tier == "custom" {
			imageWidth, _ = strconv.Atoi(spec["width"])
			imageHeight, _ = strconv.Atoi(spec["height"])
		}
		payload = fluxArchiveFixture(t, imageWidth, imageHeight, imageCount)
		mime = "application/zip"
	}
	removedCount := false
	key := ""
	submits := 0
	acked := false
	capsStatus := 200
	capsAudio, capsDefaultAudio := true, true
	capsDurations := []int{4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	capsDefaultDuration := 10
	wantDuration := 5
	if spec["duration"] != "" {
		wantDuration, _ = strconv.Atoi(spec["duration"])
	}
	oldClient := fluxRequests
	defer func() { fluxRequests = oldClient }()
	fluxRequests = &http.Client{Transport: fluxTransport(func(r *http.Request) (*http.Response, error) {
		h := make(http.Header)
		status := 200
		body := ""
		if r.URL.Scheme != "https" || r.URL.Host != "niuflux.example.test" {
			t.Fatalf("unexpected target %s", r.URL.Host)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /niuflux/v1/capabilities":
			if r.Header.Get("Authorization") != "Bearer "+employeeToken {
				t.Fatal("capabilities identity")
			}
			status = capsStatus
			durationJSON, _ := json.Marshal(capsDurations)
			body = fmt.Sprintf(`{"api_version":"v1","idempotency_ttl_seconds":604800,"kinds":{"image":{"resolutions":["1024","2048"]},"video":{"resolutions":["low","high","720p-portrait","480p-21x9","720p-21x9","480p-landscape","720p-landscape","480p-4x3","720p-4x3","480p-1x1","720p-1x1","480p-3x4","720p-3x4","480p-portrait"],"audio":%t,"default_audio":%t,"durations":%s,"default_duration":%d}}}`, capsAudio, capsDefaultAudio, durationJSON, capsDefaultDuration)
			if extendedImage {
				body = string(fluxImageCapsFixture(t))
				if removedCount {
					var parsed map[string]any
					json.Unmarshal([]byte(body), &parsed)
					parsed["kinds"].(map[string]any)["image"].(map[string]any)["counts"] = []int{1}
					changed, _ := json.Marshal(parsed)
					body = string(changed)
				}
			}
		case "POST /niuflux/v1/jobs":
			submits++
			if r.Header.Get("Authorization") != "Bearer "+employeeToken || r.Header.Get("Idempotency-Key") != key || key == "" {
				t.Fatal("changed submission identity")
			}
			var wire map[string]any
			fields := 3
			if kind == "video" {
				fields = 5
			}
			if extendedImage {
				fields = 5
				if tier == "custom" {
					fields = 6
				}
			}
			if json.NewDecoder(r.Body).Decode(&wire) != nil || len(wire) != fields || wire["prompt"] != prompt || wire["kind"] != kind || wire["resolution"] != tier {
				t.Fatal("changed submission or downgraded format")
			}
			if kind == "video" {
				if wire["duration"] != float64(wantDuration) {
					t.Fatal("confirmed duration was omitted or changed", wire)
				}
				if audio, ok := wire["audio"].(bool); !ok || audio != wantAudio {
					t.Fatal("confirmed audio choice was omitted or changed")
				}
			}
			if extendedImage {
				if wire["count"] != float64(imageCount) {
					t.Fatal("image count changed")
				}
				if tier == "custom" {
					if wire["width"] != float64(imageWidth) || wire["height"] != float64(imageHeight) || wire["aspect_ratio"] != nil {
						t.Fatal("custom wire changed")
					}
				} else if wire["aspect_ratio"] != "16:9" || wire["width"] != nil {
					t.Fatal("preset wire changed")
				}
			}
			if submits == 1 {
				return nil, errors.New("connection closed after accepting job")
			}
			h.Set("X-NiuFlux-Delivery-Proof", proof)
			body = fmt.Sprintf(`{"id":%q,"state":"queued","kind":%q}`, remoteID, kind)
		case "GET /niuflux/v1/jobs/" + remoteID, "GET /niuflux/v1/jobs/" + remoteID + "/result", "POST /niuflux/v1/jobs/" + remoteID + "/ack":
			if r.Header.Get("Authorization") != "Bearer "+serviceToken || r.Header.Get("X-NiuFlux-Delivery-Proof") != proof {
				t.Fatal("delivery identity")
			}
			body = fmt.Sprintf(`{"id":%q,"state":"ready","kind":%q,"result":{"sha256":%q,"bytes":%d,"content_type":%q}}`, remoteID, kind, fluxHash(payload), len(payload), mime)
			if extendedImage {
				body = fmt.Sprintf(`{"id":%q,"state":"ready","kind":"image","parameters":{"count":%d,"width":%d,"height":%d},"result":{"sha256":%q,"bytes":%d,"content_type":"application/zip"}}`, remoteID, imageCount, imageWidth, imageHeight, fluxHash(payload), len(payload))
			}
			if strings.HasSuffix(r.URL.Path, "/result") {
				body = string(payload)
				h.Set("Content-Type", mime)
			}
			if strings.HasSuffix(r.URL.Path, "/ack") {
				acked = true
			}
		default:
			t.Fatalf("unexpected NiuFlux call %s %s", r.Method, r.URL.Path)
		}
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	var logs bytes.Buffer
	originalLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(originalLogger)

	admin := func(input taskAdminInput, want int) map[string]any {
		t.Helper()
		input.Principal = p.ResourceKey
		input.TaskID = task
		raw, _ := json.Marshal(input)
		r := httptest.NewRequest("POST", "/internal/v1/task-admin/execute", bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("action %s got %d want %d: %s", input.Action, w.Code, want, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	read := func(path, cookie, rangeHeader string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(&http.Cookie{Name: "tugantry_session", Value: cookie})
		r.Header.Set("Range", rangeHeader)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("read got %d want %d: %s", w.Code, want, w.Body.String())
		}
		return w
	}
	in := taskAdminInput{Action: "niuflux_prepare", RunID: first, Prompt: prompt, FluxKind: kind, FluxSpec: map[string]string{"ratio": "9:16", "resolution": "2K", "duration": "15"}}
	t.Setenv("NIUFLUX_ENABLED", "false")
	if admin(in, 503)["error"] != "niuflux_chat_disabled" {
		t.Fatal("chat preview accepted without the NiuFlux service")
	}
	t.Setenv("NIUFLUX_ENABLED", "true")
	capsStatus = 403
	if admin(in, 403)["error"] != "niuflux_authorization_required" {
		t.Fatal("upstream auth error classified as a spec gap")
	}
	capsStatus = 200
	initial := admin(in, 200)
	if initial["status"] != "unsupported" || initial["confirmationKey"] != nil || initial["operationId"] != nil || initial["artifacts"] != nil {
		t.Fatal("unsupported request submitted")
	}
	independent := in
	independent.FluxItem = 2
	if admin(independent, 200)["requestId"] == initial["requestId"] {
		t.Fatal("distinct intent lost")
	}
	in.FluxRequestID = initial["requestId"].(string)
	in.FluxRevision = 2
	in.FluxSpec = spec
	prepared := admin(in, 200)
	op := prepared["operationId"].(string)
	path := fluxCardPath(task, op)
	if prepared["status"] != "submitting" || prepared["confirmationKey"] != nil || !strings.Contains(read(path, session, "", 200).Body.String(), `"state":"executing"`) {
		t.Fatal("missing submitting card", prepared)
	}
	if kind == "video" {
		orientation, sound := "横版", "有声"
		if strings.HasSuffix(tier, "-portrait") || strings.HasSuffix(tier, "-3x4") {
			orientation = "竖版"
		} else if strings.HasSuffix(tier, "-1x1") {
			orientation = "方形"
		}
		if !wantAudio {
			sound = "静音"
		}
		if !strings.Contains(prepared["preview"].(string), orientation+sound) {
			t.Fatal("preview differs from the selected orientation or audio")
		}
	}
	artifacts, ok := prepared["artifacts"].([]any)
	if !ok || len(artifacts) != 1 {
		t.Fatalf("missing generation card on submit: %#v", prepared["artifacts"])
	}
	artifact := artifacts[0].(map[string]any)
	if artifact["version"] != float64(1) || artifact["url"] != path || artifact["kind"] != "generated-media" || artifact["title"] != "NiuFlux 生成作品" {
		t.Fatalf("wrong chat anchor on submit: %#v", artifact)
	}
	if replay := admin(in, 200); replay["operationId"] != op || replay["status"] != "submitting" || replay["confirmationKey"] != nil {
		t.Fatal("submit replay changed state")
	}
	read(path, bob, "", 404)
	read(fluxCardPath(strings.Repeat("f", 32), op), session, "", 404)
	storedOp, err := s.workspace.IntegrationOperation(ctx, p.ResourceKey, task, op)
	if err != nil {
		t.Fatal(err)
	}
	confirm := taskAdminInput{Action: "integration_confirmation_decide", RunID: next, Decision: "confirm", ConfirmationKey: storedOp.ConfirmationKey}
	end(first)
	start(next, "collaborator")
	inNext := in
	inNext.RunID = next
	if admin(inNext, 403)["error"] != "niuflux_owner_turn_required" {
		t.Fatal("collaborator triggered niuflux generation")
	}
	admin(confirm, 409)
	end(next)
	start(next, p.Subject)
	admin(confirm, 409)
	if again := admin(inNext, 200); again["operationId"] != op || again["artifacts"] != nil {
		t.Fatal("duplicate card in later turn")
	}
	_ = capsAudio
	_ = capsDefaultAudio
	_ = capsDurations
	_ = capsDefaultDuration
	_ = removedCount
	if err = s.workspace.SetSkillEnabled(ctx, p.ResourceKey, "niuflux", false); err != nil {
		t.Fatal(err)
	}
	if admin(inNext, 503)["error"] != "niuflux_chat_disabled" {
		t.Fatal("new generation accepted after the employee disabled the skill")
	}
	end(next)
	if submits != 0 {
		t.Fatal("submitted before dispatcher")
	}
	due, err := s.workspace.DueFluxSubmissions(ctx)
	if err != nil || len(due) != 1 {
		t.Fatal(due, err)
	}
	key = workspace.FluxChatKey(op)
	if err = s.dispatchFluxSubmission(ctx, due[0], time.Now()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(path, session, "", 200).Body.String(), "submission_unconfirmed") {
		t.Fatal("lost unknown receipt")
	}
	if err = s.dispatchFluxSubmission(ctx, due[0], time.Now()); err != nil || submits != 1 {
		t.Fatal("stale dispatcher ignored backoff", err)
	}
	if err = s.dispatchFluxSubmission(ctx, due[0], time.Now().Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err = s.dispatchFluxSubmission(ctx, due[0], time.Now().Add(3*time.Minute)); err != nil || submits != 2 {
		t.Fatal("duplicate dispatch", err)
	}
	j, err := s.workspace.FluxJob(ctx, p.ResourceKey, remoteID)
	if err != nil {
		t.Fatal(err)
	}
	s.sessions.Delete(session)
	if err = s.syncFlux(ctx, j); err != nil {
		t.Fatal(err)
	}
	if err = s.syncFlux(ctx, j); err != nil || !acked {
		t.Fatal("offline delivery", err)
	}
	complete, err := s.workspace.IntegrationOperation(ctx, p.ResourceKey, task, op)
	if err != nil || complete.Status != "success" {
		t.Fatal("integration operation lost its terminal state", err)
	}
	after := s.sessions.Create(p)
	raw := read(path, after, "", 200).Body.String()
	if !strings.Contains(raw, path+"/content") || strings.Contains(raw, proof) || strings.Contains(raw, prompt) {
		t.Fatal("unsafe result projection")
	}
	objects := s.videoObjects
	s.videoObjects = nil
	read(path, after, "", http.StatusServiceUnavailable)
	read(path+"/content", after, "", http.StatusServiceUnavailable)
	s.videoObjects = objects
	if media := read(path+"/content", after, "", 200); !bytes.Equal(media.Body.Bytes(), payload) || media.Header().Get("Content-Type") != mime {
		t.Fatal("wrong chat media")
	}
	partial := read(path+"/content", after, "bytes=0-3", 206)
	if !bytes.Equal(partial.Body.Bytes(), payload[:4]) {
		t.Fatal("invalid partial read")
	}
	read(path+"/content", bob, "", 404)
	if extendedImage {
		var state map[string]any
		json.Unmarshal([]byte(raw), &state)
		if len(state["images"].([]any)) != imageCount || state["contentType"] != "application/zip" {
			t.Fatal("missing batch card manifest")
		}
		for index := 1; index <= imageCount; index++ {
			query := "?image=" + strconv.Itoa(index)
			image := read(path+"/content"+query, after, "", 200)
			if image.Header().Get("Content-Type") != "image/png" || !bytes.Equal(image.Body.Bytes(), fluxPNGFixture(t, imageWidth, imageHeight, index)) {
				t.Fatal("wrong batch image")
			}
			read(path+"/content"+query, bob, "", 404)
		}
	}
	got := logs.String()
	if !strings.Contains(got, `"requested_portrait":true`) || !strings.Contains(got, `"requested_2k":true`) || !strings.Contains(got, `"outcome":"unsupported"`) || !strings.Contains(got, `"msg":"niuflux_chat_delivery"`) {
		t.Fatal("missing spec or delivery evidence")
	}
	for _, sensitive := range []string{prompt, proof, serviceToken, employeeToken, storedOp.ConfirmationKey, "niuflux/" + remoteID + "/"} {
		if strings.Contains(got, sensitive) {
			t.Fatal("private data in generation logs")
		}
	}
}

func TestFluxChatDailyLimitReturns429WithoutLeavingOperation(t *testing.T) {
	ctx := context.Background()
	s := devServer(&fakeAgent{})
	defer s.workspace.Close()
	s.cfg.Environment = "vat"
	s.cfg.KubernetesNamespace = "tugantry"
	t.Setenv("NIUFLUX_ENABLED", "true")
	t.Setenv("NIUFLUX_DELIVERY_TOKEN", strings.Repeat("z", 32))
	var err error
	s.videoObjects, err = videoobjects.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := localDevPrincipal("alice")
	if err := s.workspace.UpsertDirectoryUser(ctx, directoryUser(p)); err != nil {
		t.Fatal(err)
	}
	project, err := s.workspace.CreateProject(ctx, p.ResourceKey, "额度测试")
	if err != nil {
		t.Fatal(err)
	}
	task := project.Tasks[0].ID
	runID := strings.Repeat("a", 32)
	if _, err := s.workspace.RegisterActiveTaskRun(ctx, task, runID, p.Subject, time.Hour); err != nil {
		t.Fatal(err)
	}
	s.niuFluxDelegate = func(_ context.Context, _ auth.Principal, source *oauth2.Token) (*oauth2.Token, auth.DelegatedToken, error) {
		return source, auth.DelegatedToken{AccessToken: "daily-limit-token", Expiry: time.Now().Add(time.Minute)}, nil
	}
	s.sessions.CreateOIDC(p, &oauth2.Token{AccessToken: "source-daily-limit"})
	oldClient := fluxRequests
	defer func() { fluxRequests = oldClient }()
	fluxRequests = &http.Client{Transport: fluxTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"api_version":"v1","idempotency_ttl_seconds":604800,"kinds":{"image":{"resolutions":["1024","2048"]}}}`)),
		}, nil
	})}
	for i := 0; i < 24; i++ {
		if ok, err := s.workspace.BeginFluxIntent(ctx, p.ResourceKey, fmt.Sprint(i), "workbench"); err != nil || !ok {
			t.Fatal(i, err)
		}
	}
	raw, _ := json.Marshal(taskAdminInput{
		Principal: p.ResourceKey, TaskID: task, RunID: runID, Action: "niuflux_prepare",
		Prompt: "超额测试", FluxKind: "image", FluxSpec: map[string]string{"resolution": "1K"},
	})
	req := httptest.NewRequest("POST", "/internal/v1/task-admin/execute", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer test-runtime-bridge-token-123456")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "niuflux_daily_limit") {
		t.Fatalf("got %d: %s", w.Code, w.Body.String())
	}
	due, err := s.workspace.DueFluxSubmissions(ctx)
	if err != nil || len(due) != 0 {
		t.Fatalf("daily limit left due submission: %+v err=%v", due, err)
	}
}

func TestFluxChatSixAspectRatios(t *testing.T) {
	for _, ratio := range []struct{ suffix, ratio, orientation string }{
		{"21x9", "21:9", "landscape"}, {"landscape", "16:9", "landscape"},
		{"4x3", "4:3", "landscape"}, {"1x1", "1:1", "square"},
		{"3x4", "3:4", "portrait"}, {"portrait", "9:16", "portrait"},
	} {
		for _, quality := range []string{"480p", "720p"} {
			for _, audio := range []string{"true", "false"} {
				t.Run(quality+"/"+ratio.ratio+"/"+audio, func(t *testing.T) {
					testFluxChatConfirmedDelivery(t, "vat", "video", quality+"-"+ratio.suffix,
						map[string]string{"resolution": quality, "ratio": ratio.ratio, "orientation": ratio.orientation, "audio": audio}, audio == "true")
				})
			}
		}
	}
}

func TestFluxChatAllVideoDurations(t *testing.T) {
	for seconds := 4; seconds <= 15; seconds++ {
		t.Run(strconv.Itoa(seconds), func(t *testing.T) {
			testFluxChatConfirmedDelivery(t, "vat", "video", "720p-landscape", map[string]string{"duration": strconv.Itoa(seconds), "audio": strconv.FormatBool(seconds%2 == 1)}, seconds%2 == 1)
		})
	}
}
