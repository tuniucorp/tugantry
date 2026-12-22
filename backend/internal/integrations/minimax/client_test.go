package minimax

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDirectImageAndVideoExecutionWithAPISIXHeaders(t *testing.T) {
	var seenPaths []string
	var seenAuth, seenGatewayKey string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		seenAuth = r.Header.Get("Authorization")
		seenGatewayKey = r.Header.Get("apikey")
		switch r.URL.Path {
		case "/egress/minimax/v1/image_generation":
			_, _ = w.Write([]byte(`{"id":"img-req-1","data":{"image_urls":["https://cdn.example/a.png","https://cdn.example/b.png"]},"metadata":{"success_count":"2","failed_count":"0"},"base_resp":{"status_code":0}}`))
		case "/egress/minimax/v2/video_generation":
			_, _ = w.Write([]byte(`{"task_id":"vid-task-1"}`))
		case "/egress/minimax/v2/query/video_generation/vid-task-1":
			_, _ = w.Write([]byte(`{"task":{"id":"vid-task-1","status":"succeeded","content":{"url":"https://cdn.example/out.mp4"},"resolution":"2K","duration":5,"ratio":"16:9","task_type":"generation","usage":{"total_seconds":5,"output_seconds":5,"total_tokens":100}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client := New(Config{
		BaseURL:      server.URL + "/egress/minimax",
		GatewayKey:   "apisix-gw-key-1234",
		AllowPrivate: true,
		Timeout:      time.Second,
	})
	ctx := WithCredential(context.Background(), "minimax-personal-key")

	imgRaw, err := client.Execute(ctx, "employee", "image.generate", ImagePayload{Prompt: "cat", AspectRatio: "16:9", Count: 2})
	if err != nil {
		t.Fatalf("image.generate failed: %v", err)
	}
	var imgResp struct {
		RequestID        string   `json:"requestId"`
		ImageCount       int      `json:"imageCount"`
		FailedImageCount int      `json:"failedImageCount"`
		ImageURLs        []string `json:"imageUrls"`
	}
	if err := json.Unmarshal(imgRaw, &imgResp); err != nil {
		t.Fatal(err)
	}
	if imgResp.RequestID != "img-req-1" || imgResp.ImageCount != 2 || len(imgResp.ImageURLs) != 2 {
		t.Fatalf("unexpected image response: %+v", imgResp)
	}
	if seenAuth != "Bearer minimax-personal-key" || seenGatewayKey != "apisix-gw-key-1234" {
		t.Fatalf("unexpected headers auth=%q apikey=%q", seenAuth, seenGatewayKey)
	}

	vidRaw, err := client.Execute(ctx, "employee", "video.generate", VideoPayload{Prompt: "waves", Duration: 5, Resolution: "2K", Ratio: "16:9"})
	if err != nil || !strings.Contains(string(vidRaw), `"taskId":"vid-task-1"`) {
		t.Fatalf("video.generate failed: %s %v", vidRaw, err)
	}
	statusRaw, err := client.Execute(ctx, "employee", "video.status", map[string]string{"taskId": "vid-task-1"})
	if err != nil || !strings.Contains(string(statusRaw), `"downloadUrl":"https://cdn.example/out.mp4"`) {
		t.Fatalf("video.status failed: %s %v", statusRaw, err)
	}
	if len(seenPaths) != 3 {
		t.Fatalf("unexpected call sequence: %v", seenPaths)
	}
}

func TestClientPreservesUnknownResultOnUpstream5xx(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer 01234567890123456789012345678901" {
			t.Fatal("upstream token missing")
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()

	client := New(Config{
		BaseURL:      server.URL,
		APIKey:       "01234567890123456789012345678901",
		AllowPrivate: true,
		Timeout:      time.Second,
	})
	_, err := client.Execute(context.Background(), "employee", "video.generate", VideoPayload{Prompt: "test", Duration: 5, Resolution: "2K", Ratio: "16:9"})
	if !errors.Is(err, ErrResultUnknown) {
		t.Fatalf("expected ErrResultUnknown, got %v", err)
	}
}

func TestClientFailsClosedAndRejectsInsecureImageURL(t *testing.T) {
	unauthClient := New(Config{})
	if _, err := unauthClient.Execute(context.Background(), "employee", "image.generate", ImagePayload{Prompt: "cat"}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("expected ErrNotAuthorized, got %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"req-1","data":{"image_urls":["http://insecure.example/a.png"]},"base_resp":{"status_code":0}}`))
	}))
	defer server.Close()

	client := New(Config{BaseURL: server.URL, APIKey: "secret-key-1234", AllowPrivate: true, Timeout: time.Second})
	if _, err := client.Execute(context.Background(), "employee", "image.generate", ImagePayload{Prompt: "cat"}); err == nil {
		t.Fatal("expected non-HTTPS image URL to be rejected")
	}
}

func TestMiniMaxEgressKeyAuthAndEnvConfigured(t *testing.T) {
	var seenAuth, seenAPIKey string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenAPIKey = r.Header.Get("apikey")
		_, _ = w.Write([]byte(`{"id":"req-1","data":{"image_urls":["https://cdn.example/cat.png"]},"base_resp":{"status_code":0}}`))
	}))
	defer server.Close()

	client := New(Config{BaseURL: server.URL + "/egress/minimax", EgressKey: "egress-key-minimax", AllowPrivate: true, Timeout: time.Second})
	if !client.Enabled() || client.EnvConfigured() || client.GatewayConfigured() {
		t.Fatalf("egress-only MiniMax client must not appear authorized")
	}
	if _, err := client.Execute(context.Background(), "employee", "image.generate", ImagePayload{Prompt: "cat"}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("expected ErrNotAuthorized without user/platform key, got %v", err)
	}
	if _, err := client.Execute(WithCredential(context.Background(), "mm-user-key-999"), "employee", "image.generate", ImagePayload{Prompt: "cat"}); err != nil {
		t.Fatalf("Execute with user credential failed: %v", err)
	}
	if seenAuth != "Bearer mm-user-key-999" || seenAPIKey != "egress-key-minimax" {
		t.Fatalf("unexpected headers: auth=%q apikey=%q", seenAuth, seenAPIKey)
	}
}
