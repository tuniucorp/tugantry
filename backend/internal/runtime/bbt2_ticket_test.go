package runtime

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestValidateBBT2GitTicket(t *testing.T) {
	secret := []byte("runtime-ticket-secret-that-is-long-enough")
	now := time.Unix(1785830400, 0)
	principal := "oidc-subject-employee-a"
	repository := "scm/noops/tugantry.git"
	unsigned := strings.Join([]string{"v1", strconv.FormatInt(now.Unix()+60, 10), base64.RawURLEncoding.EncodeToString([]byte(principal)), base64.RawURLEncoding.EncodeToString([]byte(repository)), "read"}, ".")
	signer := hmac.New(sha256.New, secret)
	_, _ = signer.Write([]byte(unsigned))
	ticket := unsigned + "." + base64.RawURLEncoding.EncodeToString(signer.Sum(nil))
	const nodeTicket = "v1.1785830460.b2lkYy1zdWJqZWN0LWVtcGxveWVlLWE.c2NtL25vb3BzL3R1Z2FudHJ5LmdpdA.read.JVnO4evPelGqbsqsWSHMXdD1VEUWCGo0Jmt18N1V8Tg"
	if ticket != nodeTicket {
		t.Fatalf("ticket protocol drifted from Runtime implementation: %q", ticket)
	}

	claims, ok := validateSCMGitTicket(ticket, secret, now)
	if !ok || claims.Principal != principal || claims.RepositoryPath != repository || claims.Access != "read" {
		t.Fatalf("unexpected ticket claims: %#v, %v", claims, ok)
	}
	if _, ok = validateSCMGitTicket(ticket, secret, now.Add(61*time.Second)); ok {
		t.Fatal("expired ticket was accepted")
	}
	if _, ok = validateSCMGitTicket(ticket, []byte("other-runtime-ticket-secret-long-enough"), now); ok {
		t.Fatal("ticket signed by another secret was accepted")
	}
}

func TestLocalBridgeGitTicketCannotChangePrincipal(t *testing.T) {
	secret := "local-runtime-ticket-secret-long-enough"
	b := NewBridge("http://localhost:8787", secret, time.Second)
	b.SetRuntimePrincipal("employee-a")
	for _, principal := range []string{"employee-a", "employee-b"} {
		unsigned := strings.Join([]string{"v1", strconv.FormatInt(time.Now().Unix()+60, 10), base64.RawURLEncoding.EncodeToString([]byte(principal)), base64.RawURLEncoding.EncodeToString([]byte("team/repo.git")), "read"}, ".")
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(unsigned))
		ticket := unsigned + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
		_, ok := b.AuthenticateSCMGitTicket(context.Background(), ticket)
		if ok != (principal == "employee-a") {
			t.Fatal("Git ticket identity binding failed")
		}
	}
}
