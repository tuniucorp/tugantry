package zhihu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExecuteFailsClosedWithoutCredential(t *testing.T) {
	client := New(Config{BaseURL: DefaultBaseURL})
	if !client.Enabled() || client.EnvConfigured() {
		t.Fatalf("unexpected client flags: enabled=%v env=%v", client.Enabled(), client.EnvConfigured())
	}
	_, err := client.Execute(context.Background(), []string{"call", "hot", `{}`})
	if !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("expected ErrNotAuthorized, got %v", err)
	}
}

func TestExecuteRejectsPrivateEndpointWithoutOptIn(t *testing.T) {
	client := New(Config{
		BaseURL:      "http://127.0.0.1:9080/egress/zhihu",
		AccessSecret: "zhihu-secret-1234",
		AllowPrivate: false,
	})
	if client.Enabled() {
		t.Fatal("expected HTTP private URL to be disabled without AllowPrivate")
	}
}

func TestExecuteSSEViaAPISIXPrefixAndRedactsSecrets(t *testing.T) {
	var mu sync.Mutex
	var pushSSE func(string)
	doneCh := make(chan struct{})
	var seenMethod []string
	var seenAuth, seenGatewayKey, seenCount string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/egress/zhihu/api/mcp/zhihu_search/v1/sse":
			seenAuth = r.Header.Get("Authorization")
			seenGatewayKey = r.Header.Get("apikey")
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, ok := w.(http.Flusher)
			if !ok {
				t.Fatal("missing flusher")
			}
			ch := make(chan string, 8)
			mu.Lock()
			pushSSE = func(msg string) { ch <- msg }
			mu.Unlock()
			_, _ = fmt.Fprintf(w, "event: endpoint\ndata: https://developer.zhihu.com/api/mcp/zhihu_search/v1/message?sessionId=sess_123\n\n")
			flusher.Flush()
			for {
				select {
				case frame := <-ch:
					_, _ = fmt.Fprint(w, frame)
					flusher.Flush()
				case <-doneCh:
					return
				case <-r.Context().Done():
					return
				}
			}
		case r.Method == http.MethodPost && r.URL.Path == "/egress/zhihu/api/mcp/zhihu_search/v1/message":
			if r.URL.Query().Get("sessionId") != "sess_123" {
				t.Fatalf("unexpected sessionId: %s", r.URL.RawQuery)
			}
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			method, _ := req["method"].(string)
			seenMethod = append(seenMethod, method)
			if method == "initialize" {
				mu.Lock()
				pushSSE("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"protocolVersion\":\"2024-11-05\"}}\n\n")
				mu.Unlock()
				w.WriteHeader(http.StatusAccepted)
				return
			}
			if method == "notifications/initialized" {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			if method == "tools/call" {
				params := req["params"].(map[string]any)
				args := params["arguments"].(map[string]any)
				seenCount = fmt.Sprint(args["count"])
				mu.Lock()
				pushSSE(`event: message` + "\n" + `data: {"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"echo zhihu-secret-9999 and gw-secret-8888"}]}}` + "\n\n")
				mu.Unlock()
				w.WriteHeader(http.StatusAccepted)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer func() {
		close(doneCh)
		srv.Close()
	}()

	client := New(Config{
		BaseURL:      srv.URL + "/egress/zhihu",
		GatewayKey:   "gw-secret-8888",
		AllowPrivate: true,
		Timeout:      2 * time.Second,
	})
	ctx := WithCredential(context.Background(), "zhihu-secret-9999")
	out, err := client.Execute(ctx, []string{"call", "search-zhihu", `{"query":"APISIX 架构"}`})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if seenAuth != "Bearer zhihu-secret-9999" || seenGatewayKey != "gw-secret-8888" {
		t.Fatalf("unexpected upstream headers: auth=%q apikey=%q", seenAuth, seenGatewayKey)
	}
	if seenCount != "10" {
		t.Fatalf("expected default count=10, got %q", seenCount)
	}
	if len(seenMethod) != 3 || seenMethod[0] != "initialize" || seenMethod[1] != "notifications/initialized" || seenMethod[2] != "tools/call" {
		t.Fatalf("unexpected MCP call order: %v", seenMethod)
	}
	if strings.Contains(out, "zhihu-secret-9999") || strings.Contains(out, "gw-secret-8888") {
		t.Fatalf("secret leaked in output: %s", out)
	}
}

func TestExecuteStreamHTTPAndGatewayOnlyCredential(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/mcp/zhida/v1/stream" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("apikey") != "apisix-gateway-only-key" || r.Header.Get("Authorization") != "" {
			t.Fatalf("unexpected gateway-only headers: auth=%q apikey=%q", r.Header.Get("Authorization"), r.Header.Get("apikey"))
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req["method"] {
		case "initialize":
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("mcp-session-id", "stream-sess-1")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26"}}`))
		case "notifications/initialized":
			if r.Header.Get("mcp-session-id") != "stream-sess-1" {
				t.Fatal("missing session header")
			}
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			if r.Header.Get("mcp-session-id") != "stream-sess-1" {
				t.Fatal("missing session header")
			}
			args := req["params"].(map[string]any)["arguments"].(map[string]any)
			if args["model"] != "zhida-fast-1p5" {
				t.Fatalf("unexpected default model: %v", args["model"])
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"answer\":\"ok\"}}\n\n"))
		}
	}))
	defer srv.Close()

	client := New(Config{
		BaseURL:      srv.URL,
		GatewayKey:   "apisix-gateway-only-key",
		AllowPrivate: true,
		Timeout:      time.Second,
	})
	out, err := client.Execute(context.Background(), []string{"call", "answer", `{"query":"测试"}`})
	if err != nil {
		t.Fatalf("Execute answer failed: %v", err)
	}
	if !strings.Contains(out, `"answer":"ok"`) {
		t.Fatalf("unexpected answer output: %s", out)
	}
}

func TestExecuteRejectsMaliciousSSEEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: endpoint\ndata: https://evil.example/api/mcp/hot_list/v1/message?sessionId=s1\n\n")
	}))
	defer srv.Close()

	client := New(Config{
		BaseURL:      srv.URL,
		AccessSecret: "zhihu-secret-1234",
		AllowPrivate: true,
		Timeout:      time.Second,
	})
	_, err := client.Execute(context.Background(), []string{"call", "hot", `{}`})
	if err == nil || !strings.Contains(err.Error(), "invalid_mcp_endpoint") {
		t.Fatalf("expected invalid_mcp_endpoint rejection, got %v", err)
	}
}

func TestEgressKeyDoesNotImplyEnvConfiguredAndSendsOnEgressURL(t *testing.T) {
	var seenAuth, seenAPIKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenAPIKey = r.Header.Get("apikey")
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req["method"] {
		case "initialize":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-03-26"}}`))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"answer":"egress-secret-123"}}`))
		}
	}))
	defer srv.Close()

	client := New(Config{
		BaseURL:      srv.URL + "/egress/zhihu",
		EgressKey:    "egress-secret-123",
		AllowPrivate: true,
		Timeout:      time.Second,
	})
	if !client.Enabled() || client.EnvConfigured() || client.GatewayConfigured() {
		t.Fatalf("egress-only client must report EnvConfigured=false and GatewayConfigured=false")
	}
	if _, err := client.Execute(context.Background(), []string{"call", "answer", `{"query":"测试"}`}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("expected ErrNotAuthorized without upstream secret, got %v", err)
	}
	out, err := client.Execute(WithCredential(context.Background(), "user-zhihu-secret"), []string{"call", "answer", `{"query":"测试"}`})
	if err != nil {
		t.Fatalf("Execute with user secret failed: %v", err)
	}
	if seenAuth != "Bearer user-zhihu-secret" || seenAPIKey != "egress-secret-123" {
		t.Fatalf("unexpected headers: auth=%q apikey=%q", seenAuth, seenAPIKey)
	}
	if strings.Contains(out, "egress-secret-123") {
		t.Fatalf("egress key leaked in output: %s", out)
	}
}
