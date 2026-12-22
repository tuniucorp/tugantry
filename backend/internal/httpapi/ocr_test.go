package httpapi

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/config"
	"tugantry/backend/internal/workspace"
)

func TestOCRUsesAuthenticatedRuntimeAndAdapterWithoutExposingCredential(t *testing.T) {
	adapterToken := "ocr-adapter-token-0123456789012345"
	adapter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+adapterToken {
			t.Fatal("missing adapter authentication")
		}
		if r.URL.Path != "/v1/recognize" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"TextDetections":[{"DetectedText":"第一行"},{"DetectedText":"第二行"}],"RequestId":"request-1"}`))
	}))
	defer adapter.Close()
	store, _ := workspace.Open(":memory:")
	defer store.Close()
	cfg := config.Config{Environment: "test", AuthMode: "dev", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Second, OCRAdapterURL: adapter.URL, OCRAdapterToken: adapterToken}
	server := New(cfg, nil, &fakeAgent{}, store)
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...)
	request := httptest.NewRequest(http.MethodPost, "/internal/v1/ocr/recognize", strings.NewReader(`{"principal":"employee-a","mode":"accurate","format":"text","imageBase64":"`+base64.StdEncoding.EncodeToString(png)+`"}`))
	request.Header.Set("Authorization", "Bearer runtime-ocr-token")
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "第一行\n第二行" {
		t.Fatalf("status=%d body=%q", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), adapterToken) {
		t.Fatal("adapter credential leaked")
	}
}

func TestOCRRejectsUnauthenticatedAndUnsupportedContent(t *testing.T) {
	adapter := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("invalid request reached adapter")
	}))
	defer adapter.Close()
	store, _ := workspace.Open(":memory:")
	defer store.Close()
	server := New(config.Config{Environment: "test", AuthMode: "dev", SessionIdle: time.Hour, SessionAbsolute: time.Hour, RequestTimeout: time.Second, OCRAdapterURL: adapter.URL, OCRAdapterToken: "ocr-adapter-token-0123456789012345"}, nil, &fakeAgent{}, store)
	payload := `{"principal":"employee-a","mode":"accurate","format":"json","imageBase64":"` + base64.StdEncoding.EncodeToString([]byte("plain text")) + `"}`
	for name, token := range map[string]string{"unauthorized": "wrong", "unsupported": "runtime-ocr-token"} {
		request := httptest.NewRequest(http.MethodPost, "/internal/v1/ocr/recognize", strings.NewReader(payload))
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		expected := http.StatusUnauthorized
		if name == "unsupported" {
			expected = http.StatusBadRequest
		}
		if response.Code != expected {
			t.Fatalf("%s status=%d body=%s", name, response.Code, response.Body.String())
		}
	}
}
