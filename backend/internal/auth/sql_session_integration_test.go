package auth

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestSQLStoreSharesSessionsAndLoginFlows(t *testing.T) {
	postgresURL := strings.TrimSpace(os.Getenv("TEST_AUTH_POSTGRES_URL"))
	if postgresURL == "" {
		t.Skip("TEST_AUTH_POSTGRES_URL is not configured")
	}
	secret := strings.Repeat("s", 32)
	first, err := OpenSQLStore(postgresURL, secret, 30*time.Minute, 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := OpenSQLStore(postgresURL, secret, 30*time.Minute, 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	principal := Principal{Subject: "subject-1", ResourceKey: "resource-1", Username: "employee.one"}
	id := first.CreateOIDC(principal, &oauth2.Token{AccessToken: "access", RefreshToken: "refresh", Expiry: time.Now().Add(time.Hour)})
	if id == "" {
		t.Fatal("session creation failed")
	}
	var encrypted []byte
	if err = first.db.QueryRow(`SELECT credentials_cipher FROM browser_sessions WHERE id=$1`, id).Scan(&encrypted); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encrypted, []byte("access")) || bytes.Contains(encrypted, []byte("refresh")) {
		t.Fatal("OIDC credentials were stored in plaintext")
	}
	if session, ok := second.Get(id); !ok || session.Principal.Subject != principal.Subject {
		t.Fatalf("cross-instance session=%+v ok=%v", session, ok)
	}
	ctx := context.Background()
	expires := time.Now().Add(5 * time.Minute).UTC()
	trace := InitializationTrace{TraceID: "0123456789abcdef0123456789abcdef", RootSpanID: "0123456789abcdef", StartedAt: time.Now().UTC()}
	if err = first.PutLoginFlow(ctx, "state-1", "verifier-1", "nonce-1", expires, trace); err != nil {
		t.Fatal(err)
	}
	verifier, nonce, _, restoredTrace, ok, err := second.TakeLoginFlow(ctx, "state-1")
	if err != nil || !ok || verifier != "verifier-1" || nonce != "nonce-1" || restoredTrace.TraceID != trace.TraceID || restoredTrace.RootSpanID != trace.RootSpanID {
		t.Fatalf("login flow verifier=%q nonce=%q trace=%+v ok=%v err=%v", verifier, nonce, restoredTrace, ok, err)
	}
	if _, _, _, _, ok, err = first.TakeLoginFlow(ctx, "state-1"); err != nil || ok {
		t.Fatalf("login flow was not one-time: ok=%v err=%v", ok, err)
	}
	deletedToken, deleted := second.DeleteWithSourceToken(id)
	if !deleted || deletedToken == nil || deletedToken.RefreshToken != "refresh" {
		t.Fatalf("deleted token=%+v deleted=%v", deletedToken, deleted)
	}
}
