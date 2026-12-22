package tencentsearch

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const testKey = "unit-test-key-not-a-real-secret-1234"

func reply(body string, status int, kind string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {kind}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestValidation(t *testing.T) {
	for _, input := range []Input{{Query: ""}, {Query: strings.Repeat("中", 501)}, {Query: "a\nb"}, {Query: "a", Site: "https://example.com"}, {Query: "a", Site: "localhost"}, {Query: "a", Site: "a.com/path"}, {Query: "a", Freshness: "d31"}, {Query: "a", Freshness: "m13"}} {
		if _, err := Validate(input); err != ErrInvalid {
			t.Fatal("invalid input accepted")
		}
	}
	for _, freshness := range []string{"", "d1", "d30", "m12", "y5"} {
		_, err := Validate(Input{Query: "天气", Site: "example.com", Freshness: freshness})
		if err != nil {
			t.Fatal("valid request rejected")
		}
	}
	for _, key := range []string{"", "API KEY: labeled-value", "bad\nheader", strings.Repeat("a", 257)} {
		if New(key) != nil {
			t.Fatal("invalid key accepted")
		}
	}
}

func TestParseKeySafely(t *testing.T) {
	for _, raw := range []string{testKey, "API KEY: " + testKey + "\nKeyName: tugantry"} {
		key, err := ParseKey(raw)
		if err != nil || key != testKey {
			t.Fatal("supported format rejected")
		}
	}
	for _, raw := range []string{"API KEY: " + testKey + "\nAPI KEY: " + testKey, testKey + "\nInjected: header", "API KEY: invalid", strings.Repeat("x", 5000)} {
		_, err := ParseKey(raw)
		if err == nil || strings.Contains(err.Error(), testKey) {
			t.Fatal("unsafe credential handling")
		}
	}
}

func TestProtocolAndRedaction(t *testing.T) {
	for _, sse := range []bool{false, true} {
		t.Run(fmt.Sprint(sse), func(t *testing.T) {
			c := New(testKey)
			endpoint := Endpoint
			calls := 0
			c.http.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.String() != endpoint {
					t.Fatal("incorrect trusted endpoint or credential")
				}
				if r.Header.Get("Authorization") != "Bearer "+testKey || r.Header.Get("apikey") != "" {
					t.Fatal("direct credential boundary")
				}
				var body struct {
					ID     int             `json:"id"`
					Method string          `json:"method"`
					Params json.RawMessage `json:"params"`
				}
				json.NewDecoder(r.Body).Decode(&body)
				switch body.Method {
				case "initialize":
					res := reply(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}`, 200, "application/json")
					res.Header.Set("Mcp-Session-Id", "test-session")
					return res, nil
				case "notifications/initialized":
					if r.Header.Get("Mcp-Session-Id") != "test-session" {
						t.Fatal("session missing")
					}
					return reply("", 202, "application/json"), nil
				case "tools/call":
					var params struct {
						Name      string `json:"name"`
						Arguments Input  `json:"arguments"`
					}
					json.Unmarshal(body.Params, &params)
					if params.Name != "SearchPro" || strings.Contains(string(body.Params), `"Cnt"`) || strings.Contains(string(body.Params), `"Industry"`) || r.Header.Get("MCP-Protocol-Version") != "2025-06-18" {
						t.Fatal("unreviewed tool or incorrect arguments")
					}
					data := `{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"` + testKey + `"}],"structuredContent":{"results":[]}}}`
					if sse {
						return reply("event: message\ndata: "+data+"\n\n", 200, "text/event-stream"), nil
					}
					return reply(data, 200, "application/json"), nil
				}
				t.Fatal("unexpected method")
				return nil, nil
			})
			result, err := c.Search(context.Background(), Input{Query: "天气"})
			if err != nil || calls != 3 || strings.Contains(string(result), testKey) || !strings.Contains(string(result), "[REDACTED]") {
				t.Fatal("protocol or redaction failed")
			}
		})
	}
}

func TestSafeErrorsNoRetry(t *testing.T) {
	for _, status := range []int{401, 403, 429, 302, 500} {
		c := New(testKey)
		calls := 0
		c.http.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			return reply(testKey, status, "text/plain"), nil
		})
		_, err := c.Search(context.Background(), Input{Query: "天气"})
		if err == nil || strings.Contains(err.Error(), testKey) || calls != 1 {
			t.Fatal("unsafe error or retry")
		}
	}
	for _, body := range []string{testKey, `{"jsonrpc":"2.0","id":99,"result":{}}`, `{"jsonrpc":"2.0","id":1,"error":{"message":"` + testKey + `"}}`, strings.Repeat("x", maxResponse+1)} {
		c := New(testKey)
		c.http.Transport = transportFunc(func(r *http.Request) (*http.Response, error) { return reply(body, 200, "application/json"), nil })
		if _, err := c.Search(context.Background(), Input{Query: "天气"}); err != ErrUpstream {
			t.Fatal("invalid upstream response accepted")
		}
	}
	c := New(testKey)
	c.slots <- struct{}{}
	c.slots <- struct{}{}
	if _, err := c.Search(context.Background(), Input{Query: "天气"}); err != ErrBusy {
		t.Fatal("concurrency gate missing")
	}
	c = New(testKey)
	c.http.Transport = transportFunc(func(r *http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded })
	if _, err := c.Search(context.Background(), Input{Query: "天气"}); err != ErrTimeout {
		t.Fatal("timeout not classified")
	}
}

func TestAPISIXEgressKeyRoutingAndEnvConfigured(t *testing.T) {
	testKey := "wsa-test-key-0123456789abcdef"
	egressKey := "apisix-egress-key-0123456789"
	gwKey := "wsa-gateway-key-0123456789"

	// EgressKey alone must NOT make the client configured or non-nil.
	if onlyEgress := NewWithConfig(Config{
		BaseURL:      "http://apisix-gateway.ingress-apisix.svc/egress/tencent-web-search",
		EgressKey:    egressKey,
		AllowPrivate: true,
	}); onlyEgress != nil || onlyEgress.EnvConfigured() {
		t.Fatalf("expected egress-only client to remain unconfigured: %v", onlyEgress)
	}

	var seenPath, seenAuth, seenAPIKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seenAuth = r.Header.Get("Authorization")
		seenAPIKey = r.Header.Get("apikey")
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-1")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}`))
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/call":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"ok %s %s"}]}}`, testKey, egressKey)
		}
	}))
	defer srv.Close()

	client := NewWithConfig(Config{
		BaseURL:      srv.URL + "/egress/tencent-web-search",
		EgressKey:    egressKey,
		Key:          testKey,
		AllowPrivate: true,
		Timeout:      2 * time.Second,
	})
	if client == nil || !client.Enabled() || !client.EnvConfigured() || client.GatewayConfigured() {
		t.Fatalf("unexpected client flags: enabled=%v env=%v gw=%v", client.Enabled(), client.EnvConfigured(), client.GatewayConfigured())
	}
	res, err := client.Search(context.Background(), Input{Query: "APISIX"})
	if err != nil {
		t.Fatalf("egress search failed: %v", err)
	}
	if seenPath != "/egress/tencent-web-search/Mcp" || seenAuth != "Bearer "+testKey || seenAPIKey != egressKey {
		t.Fatalf("unexpected upstream request: path=%q auth=%q apikey=%q", seenPath, seenAuth, seenAPIKey)
	}
	if strings.Contains(string(res), testKey) || strings.Contains(string(res), egressKey) {
		t.Fatalf("secret leaked in search output: %s", string(res))
	}

	// GatewayKey alone works and counts as EnvConfigured.
	gwOnly := NewWithConfig(Config{
		BaseURL:      srv.URL + "/egress/tencent-web-search",
		GatewayKey:   gwKey,
		EgressKey:    egressKey,
		AllowPrivate: true,
	})
	if gwOnly == nil || !gwOnly.EnvConfigured() || !gwOnly.GatewayConfigured() {
		t.Fatalf("expected GatewayKey client to be configured")
	}
	seenAuth, seenAPIKey = "", ""
	if _, err := gwOnly.Search(context.Background(), Input{Query: "APISIX"}); err != nil {
		t.Fatalf("gateway search failed: %v", err)
	}
	if seenAuth != "" || seenAPIKey != gwKey {
		t.Fatalf("unexpected gateway-only headers: auth=%q apikey=%q", seenAuth, seenAPIKey)
	}

	// EgressKey MUST NOT be sent to DefaultBaseURL.
	var defaultSeenAPIKey string
	directClient := NewWithConfig(Config{
		EgressKey: egressKey,
		Key:       testKey,
	})
	directClient.http.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		defaultSeenAPIKey = r.Header.Get("apikey")
		var req struct {
			Method string `json:"method"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &req)
		switch req.Method {
		case "initialize":
			return reply(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}`, 200, "application/json"), nil
		case "notifications/initialized":
			return reply("", 202, "application/json"), nil
		default:
			return reply(`{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"direct"}]}}`, 200, "application/json"), nil
		}
	})
	if _, err := directClient.Search(context.Background(), Input{Query: "direct"}); err != nil {
		t.Fatalf("direct search failed: %v", err)
	}
	if defaultSeenAPIKey != "" {
		t.Fatalf("egress key leaked to default upstream: %q", defaultSeenAPIKey)
	}
}

// Explicit opt-in only; never prints response bodies or key-containing exceptions.
func TestLiveSearch(t *testing.T) {
	path := os.Getenv("TUGANTRY_WSA_LIVE_KEY_FILE")
	if path == "" {
		t.Skip("live test disabled")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("cannot read credential file")
	}
	key := strings.TrimSpace(string(raw))
	for _, line := range strings.Split(key, "\n") {
		if strings.HasPrefix(line, "API KEY:") {
			key = strings.TrimSpace(strings.TrimPrefix(line, "API KEY:"))
			break
		}
	}
	if !ValidKey(key) {
		t.Fatal("invalid credential format")
	}
	result, err := New(key).Search(context.Background(), Input{Query: "腾讯云 联网搜索 API"})
	if err != nil {
		t.Fatalf("live search failed: %s", err)
	}
	if len(result) == 0 || strings.Contains(string(result), key) {
		t.Fatal("invalid live result")
	}
	t.Log("live SearchPro succeeded; result and credentials suppressed")
}
