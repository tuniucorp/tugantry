package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type stubResolver struct {
	addrs []net.IPAddr
	err   error
}

func (s stubResolver) LookupIPAddr(_ context.Context, _ string) ([]net.IPAddr, error) {
	return s.addrs, s.err
}

func TestIsPrivateOrSpecialIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"10.0.0.1",
		"172.16.5.4",
		"192.168.1.10",
		"169.254.169.254",
		"100.64.0.1",
		"0.0.0.0",
		"224.0.0.1",
		"::1",
		"fe80::1",
		"fc00::1",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if !IsPrivateOrSpecialIP(ip) {
			t.Fatalf("expected IP %s to be blocked", raw)
		}
	}

	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"104.18.10.20",
		"2606:4700:4700::1111",
	}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if IsPrivateOrSpecialIP(ip) {
			t.Fatalf("expected public IP %s to be allowed", raw)
		}
	}
}

func TestDialContextBlocksDNSRebindingAndMetadata(t *testing.T) {
	dial := newDialContextWithResolver(false, &net.Dialer{Timeout: time.Second}, stubResolver{
		addrs: []net.IPAddr{
			{IP: net.ParseIP("8.8.8.8")},
			{IP: net.ParseIP("169.254.169.254")},
		},
	})
	_, err := dial(context.Background(), "tcp", "rebind.example:443")
	if !errors.Is(err, ErrBlockedTarget) {
		t.Fatalf("expected ErrBlockedTarget when any DNS record is private/metadata, got %v", err)
	}

	loopbackDial := NewDialContext(false, &net.Dialer{Timeout: time.Second})
	_, err = loopbackDial(context.Background(), "tcp", "127.0.0.1:80")
	if !errors.Is(err, ErrBlockedTarget) {
		t.Fatalf("expected ErrBlockedTarget for literal loopback IP, got %v", err)
	}
}

func TestNewHTTPClientBlocksLoopbackWhenDisallowedAndAllowsWhenOptedIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	restricted := NewHTTPClient(false, 2*time.Second)
	_, err := restricted.Get(srv.URL)
	if !errors.Is(err, ErrBlockedTarget) {
		t.Fatalf("expected restricted HTTP client to reject loopback test server, got %v", err)
	}

	permitted := NewHTTPClient(true, 2*time.Second)
	resp, err := permitted.Get(srv.URL)
	if err != nil {
		t.Fatalf("expected private-allowed HTTP client to reach test server, got %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status %d", resp.StatusCode)
	}
}

func TestNewHTTPClientRejectsRedirects(t *testing.T) {
	redirected := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/bounce") {
			redirected = true
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/bounce", http.StatusFound)
	}))
	defer srv.Close()

	client := NewHTTPClient(true, 2*time.Second)
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || redirected {
		t.Fatalf("expected redirect not to be followed (status=%d redirected=%v)", resp.StatusCode, redirected)
	}
}

func TestParseIntegrationBaseURLAndResolveGatewayAPIKey(t *testing.T) {
	def := "https://developer.zhihu.com"
	if got := ParseIntegrationBaseURL("", def, false); got == nil || got.String() != def {
		t.Fatalf("expected default base URL, got %v", got)
	}
	if got := ParseIntegrationBaseURL("http://apisix-gateway.ingress-apisix.svc/egress/zhihu/", def, false); got != nil {
		t.Fatalf("expected plaintext http to be rejected when allowPrivate=false, got %v", got)
	}
	egressURL := ParseIntegrationBaseURL("http://apisix-gateway.ingress-apisix.svc/egress/zhihu/", def, true)
	if egressURL == nil || egressURL.String() != "http://apisix-gateway.ingress-apisix.svc/egress/zhihu" {
		t.Fatalf("unexpected parsed egress URL: %v", egressURL)
	}

	// Never send APISIX egress key to the public upstream default origin.
	defaultURL := ParseIntegrationBaseURL("https://developer.zhihu.com:443", def, false)
	if got := ResolveGatewayAPIKey(defaultURL, def, "", "egress-secret-123"); got != "" {
		t.Fatalf("expected empty apikey for default upstream, got %q", got)
	}
	// Send egress key when routing to a non-default origin (e.g. APISIX egress).
	if got := ResolveGatewayAPIKey(egressURL, def, "", "egress-secret-123"); got != "egress-secret-123" {
		t.Fatalf("expected egress key for egress origin, got %q", got)
	}
	// Explicit gateway key overrides egress key.
	if got := ResolveGatewayAPIKey(egressURL, def, "gw-secret-456", "egress-secret-123"); got != "gw-secret-456" {
		t.Fatalf("expected explicit gateway key to take precedence, got %q", got)
	}
}
