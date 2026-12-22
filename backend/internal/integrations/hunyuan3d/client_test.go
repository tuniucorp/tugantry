package hunyuan3d

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHunyuan3DRawAuthHeaderAndSubmitQueryViaAPISIX(t *testing.T) {
	var seenAuth, seenGatewayKey, seenImageDataURI string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenGatewayKey = r.Header.Get("apikey")
		switch r.URL.Path {
		case "/egress/hunyuan3d/v1/ai3d/submit":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if img, ok := body["ImageUrl"].(map[string]any); ok {
				seenImageDataURI, _ = img["Url"].(string)
			}
			_, _ = w.Write([]byte(`{"Response":{"JobId":"job-3d-1","RequestId":"req-1"}}`))
		case "/egress/hunyuan3d/v1/ai3d/query":
			_, _ = w.Write([]byte(`{"Response":{"Status":"DONE","RequestId":"req-2","ResultFile3Ds":[{"Type":"OBJ","Url":"https://cdn.example/model.obj","PreviewImageUrl":"https://cdn.example/preview.png"},{"Type":"GLB","Url":"http://insecure.example/model.glb"}]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := New(Config{
		BaseURL:      server.URL + "/egress/hunyuan3d",
		GatewayKey:   "apisix-gw-key-3d",
		AllowPrivate: true,
		Timeout:      time.Second,
	})
	ctx := WithCredential(context.Background(), "hy-raw-secret-1234")

	subRaw, err := client.Execute(ctx, "employee", "model.generate", map[string]any{
		"mode":        "pro",
		"imageBase64": "YWJj",
		"imageMime":   "image/png",
	})
	if err != nil {
		t.Fatalf("submit failed: %v", err)
	}
	if seenAuth != "hy-raw-secret-1234" || seenGatewayKey != "apisix-gw-key-3d" {
		t.Fatalf("unexpected headers: auth=%q apikey=%q", seenAuth, seenGatewayKey)
	}
	if seenImageDataURI != "data:image/png;base64,YWJj" {
		t.Fatalf("unexpected ImageUrl payload: %q", seenImageDataURI)
	}
	var subResp map[string]string
	_ = json.Unmarshal(subRaw, &subResp)
	if subResp["jobId"] != "job-3d-1" || subResp["status"] != "WAIT" {
		t.Fatalf("unexpected submit response: %+v", subResp)
	}

	queryRaw, err := client.Execute(ctx, "employee", "model.status", map[string]string{"jobId": "job-3d-1"})
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	var queryResp struct {
		Status string              `json:"status"`
		Files  []map[string]string `json:"files"`
	}
	_ = json.Unmarshal(queryRaw, &queryResp)
	if queryResp.Status != "DONE" || len(queryResp.Files) != 1 || queryResp.Files[0]["url"] != "https://cdn.example/model.obj" {
		t.Fatalf("expected only HTTPS files kept: %+v", queryResp)
	}
}

func TestHunyuan3DFailsClosedWithoutCredentialAndPreservesUnknownOn5xx(t *testing.T) {
	unauth := New(Config{})
	if _, err := unauth.Execute(context.Background(), "employee", "model.generate", map[string]any{"prompt": "小牛"}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("expected ErrNotAuthorized, got %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	client := New(Config{BaseURL: srv.URL, APIKey: "hy-raw-key", AllowPrivate: true, Timeout: time.Second})
	if _, err := client.Execute(context.Background(), "employee", "model.generate", map[string]any{"prompt": "小牛"}); !errors.Is(err, ErrResultUnknown) {
		t.Fatalf("expected ErrResultUnknown on 502, got %v", err)
	}
}

func TestHunyuan3DEgressKeyAuthAndEnvConfigured(t *testing.T) {
	var seenAuth, seenAPIKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenAPIKey = r.Header.Get("apikey")
		_, _ = w.Write([]byte(`{"Response":{"JobId":"job-egress-1","RequestId":"req-egress-1"}}`))
	}))
	defer srv.Close()

	client := New(Config{BaseURL: srv.URL + "/egress/hunyuan-3d", EgressKey: "egress-key-hy", AllowPrivate: true, Timeout: time.Second})
	if !client.Enabled() || client.EnvConfigured() || client.GatewayConfigured() {
		t.Fatalf("egress-only Hunyuan 3D client must not appear authorized")
	}
	if _, err := client.Execute(context.Background(), "employee", "model.generate", map[string]any{"prompt": "小牛"}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("expected ErrNotAuthorized without user/platform key, got %v", err)
	}
	if _, err := client.Execute(WithCredential(context.Background(), "hy-user-raw-key"), "employee", "model.generate", map[string]any{"prompt": "小牛"}); err != nil {
		t.Fatalf("Execute with user credential failed: %v", err)
	}
	if seenAuth != "hy-user-raw-key" || seenAPIKey != "egress-key-hy" {
		t.Fatalf("unexpected headers: auth=%q apikey=%q", seenAuth, seenAPIKey)
	}
}
