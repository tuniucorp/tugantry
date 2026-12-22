package httpapi

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"tugantry/backend/internal/asr"
)

func TestSpeechHandshakeDiagnosticsArePreciseAndCredentialFree(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	for _, tc := range []struct{ header, value, reason string }{
		{"Connection", "keep-alive", "connection_upgrade_missing"},
		{"Upgrade", "invalid", "websocket_upgrade_missing"},
		{"Sec-WebSocket-Version", "12", "version_invalid"},
		{"Sec-WebSocket-Key", "sensitive-invalid-key", "key_invalid"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			server := devServer(&fakeAgent{})
			provider := &fakeSpeechProvider{}
			server.speech = provider
			request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/asr/stream", nil)
			request.Header.Set("Origin", "http://tugantry.test")
			request.AddCookie(loginCookie(t, server))
			request.Header.Set("Connection", "Upgrade")
			request.Header.Set("Upgrade", "websocket")
			request.Header.Set("Sec-WebSocket-Version", "13")
			request.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
			request.Header.Set("Authorization", "Bearer sensitive-diagnostic-token")
			request.Header.Set(tc.header, tc.value)
			response := httptest.NewRecorder()
			server.Handler().ServeHTTP(response, request)
			wantStatus := http.StatusBadRequest
			if tc.reason == "websocket_upgrade_missing" {
				wantStatus = http.StatusUpgradeRequired
			}
			if response.Code != wantStatus || !strings.Contains(response.Body.String(), tc.reason) {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if provider.session != nil {
				t.Fatal("ASR provider started before valid handshake")
			}
			if !strings.Contains(logs.String(), tc.reason) {
				t.Fatal("missing diagnostic reason")
			}
			for _, secret := range []string{"sensitive-diagnostic-token", "sensitive-invalid-key", request.Header.Get("Cookie"), "dGhlIHNhbXBsZSBub25jZQ=="} {
				if secret != "" && (strings.Contains(logs.String(), secret) || strings.Contains(response.Body.String(), secret)) {
					t.Fatal("handshake diagnostics leaked credential")
				}
			}
		})
	}
}

type fakeSpeechProvider struct {
	sampleRate int
	session    *fakeSpeechSession
	emptyFinal bool
}

func (f *fakeSpeechProvider) Start(_ context.Context, sampleRate int) (asr.Session, error) {
	f.sampleRate = sampleRate
	f.session = &fakeSpeechSession{emptyFinal: f.emptyFinal}
	return f.session, nil
}

type fakeSpeechSession struct {
	audio      []byte
	closed     bool
	emptyFinal bool
}

func (f *fakeSpeechSession) WritePCM(audio []byte) (asr.Result, error) {
	f.audio = append(f.audio, audio...)
	return asr.Result{FullText: "语音"}, nil
}
func (f *fakeSpeechSession) Finish() (asr.Result, error) {
	if f.emptyFinal {
		return asr.Result{Final: true}, nil
	}
	return asr.Result{FullText: "语音输入完成", Final: true}, nil
}
func (f *fakeSpeechSession) Close() error { f.closed = true; return nil }

func TestSpeechWebSocketRequiresSessionAndStreamsFinalText(t *testing.T) {
	server := devServer(&fakeAgent{})
	provider := &fakeSpeechProvider{}
	server.speech = provider
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()

	sessionCookie := loginCookie(t, server)

	headers := http.Header{"Origin": {"http://tugantry.test"}, "Cookie": {sessionCookie.String()}}
	wsURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/api/v1/asr/stream"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, headers)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = conn.WriteJSON(voiceControl{Type: "start", SampleRate: 48000}); err != nil {
		t.Fatal(err)
	}
	var event voiceEvent
	if err = conn.ReadJSON(&event); err != nil || event.Type != "listening" {
		t.Fatalf("listening event=%+v err=%v", event, err)
	}
	if event.MaxDurationSeconds != 300 {
		t.Fatalf("max duration=%d", event.MaxDurationSeconds)
	}
	if err = conn.WriteMessage(websocket.BinaryMessage, make([]byte, 4096)); err != nil {
		t.Fatal(err)
	}
	if err = conn.ReadJSON(&event); err != nil || event.Type != "partial" {
		t.Fatalf("partial event=%+v err=%v", event, err)
	}
	if err = conn.WriteJSON(voiceControl{Type: "stop"}); err != nil {
		t.Fatal(err)
	}
	if err = conn.ReadJSON(&event); err != nil || event.Type != "final" || event.FullText != "语音输入完成" {
		t.Fatalf("final event=%+v err=%v", event, err)
	}
	if provider.sampleRate != 48000 || len(provider.session.audio) != 4096 {
		t.Fatalf("sample rate=%d audio=%d", provider.sampleRate, len(provider.session.audio))
	}
}

func TestSpeechWebSocketRejectsMissingAuthentication(t *testing.T) {
	server := devServer(&fakeAgent{})
	server.speech = &fakeSpeechProvider{}
	request := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/asr/stream", nil)
	request.Header.Set("Origin", "http://tugantry.test")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestSpeechWebSocketTreatsEmptyRecordingAsSuccessfulFinal(t *testing.T) {
	server := devServer(&fakeAgent{})
	server.speech = &fakeSpeechProvider{emptyFinal: true}
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()

	sessionCookie := loginCookie(t, server)
	headers := http.Header{"Origin": {"http://tugantry.test"}, "Cookie": {sessionCookie.String()}}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http")+"/api/v1/asr/stream", headers)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = conn.WriteJSON(voiceControl{Type: "start", SampleRate: 48000}); err != nil {
		t.Fatal(err)
	}
	var event voiceEvent
	if err = conn.ReadJSON(&event); err != nil || event.Type != "listening" {
		t.Fatalf("listening event=%+v err=%v", event, err)
	}
	if err = conn.WriteJSON(voiceControl{Type: "stop"}); err != nil {
		t.Fatal(err)
	}
	if err = conn.ReadJSON(&event); err != nil || event.Type != "final" || event.FullText != "" || event.Message != "" {
		t.Fatalf("empty final event=%+v err=%v", event, err)
	}
}

func TestMeReportsASREnabledOnlyWhenSpeechProviderConfigured(t *testing.T) {
	disabledServer := devServer(&fakeAgent{})
	disabledRec := httptest.NewRecorder()
	disabledReq := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/me", nil)
	disabledReq.AddCookie(loginCookie(t, disabledServer))
	disabledServer.Handler().ServeHTTP(disabledRec, disabledReq)
	if disabledRec.Code != http.StatusOK || !strings.Contains(disabledRec.Body.String(), `"asrEnabled":false`) {
		t.Fatalf("disabled /api/v1/me status=%d body=%s", disabledRec.Code, disabledRec.Body.String())
	}

	enabledServer := devServer(&fakeAgent{})
	enabledServer.speech = &fakeSpeechProvider{}
	enabledRec := httptest.NewRecorder()
	enabledReq := httptest.NewRequest(http.MethodGet, "http://tugantry.test/api/v1/me", nil)
	enabledReq.AddCookie(loginCookie(t, enabledServer))
	enabledServer.Handler().ServeHTTP(enabledRec, enabledReq)
	if enabledRec.Code != http.StatusOK || !strings.Contains(enabledRec.Body.String(), `"asrEnabled":true`) {
		t.Fatalf("enabled /api/v1/me status=%d body=%s", enabledRec.Code, enabledRec.Body.String())
	}
}
