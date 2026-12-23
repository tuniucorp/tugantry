package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestDelegationRefreshFailureRevokesOnlySelectedSession(t *testing.T) {
	store := NewStore(time.Hour, 8*time.Hour)
	principal := Principal{Subject: "employee", ResourceKey: "employee-resource"}
	selected := store.CreateOIDC(principal, &oauth2.Token{AccessToken: "selected", RefreshToken: "expired"})
	time.Sleep(time.Millisecond)
	other := store.CreateOIDC(principal, &oauth2.Token{AccessToken: "other", RefreshToken: "valid"})
	// Make selected the newest source chosen by DelegateResourceToken.
	store.mu.Lock()
	selectedSession := store.sessions[selected]
	selectedSession.LastSeen = time.Now().Add(time.Minute)
	store.sessions[selected] = selectedSession
	store.mu.Unlock()

	_, _, active, err := store.DelegateResourceToken(context.Background(), principal.ResourceKey, "resource", func(context.Context, Principal, *oauth2.Token) (*oauth2.Token, DelegatedToken, error) {
		return nil, DelegatedToken{}, ErrSourceReauthenticationRequired
	})
	if !active || !errors.Is(err, ErrSourceReauthenticationRequired) {
		t.Fatalf("active=%v err=%v", active, err)
	}
	if _, ok := store.Peek(selected); ok {
		t.Fatal("selected session remained active")
	}
	if _, ok := store.Peek(other); !ok {
		t.Fatal("unrelated browser session was revoked")
	}
}

func TestDeleteWithSourceTokenAtomicallyRemovesSession(t *testing.T) {
	store := NewStore(time.Hour, 8*time.Hour)
	id := store.CreateOIDC(Principal{ResourceKey: "employee"}, &oauth2.Token{AccessToken: "access", RefreshToken: "offline-refresh"})
	token, ok := store.DeleteWithSourceToken(id)
	if !ok || token == nil || token.RefreshToken != "offline-refresh" {
		t.Fatalf("token=%+v ok=%v", token, ok)
	}
	if _, ok = store.Get(id); ok {
		t.Fatal("deleted session remains active")
	}
}

func TestDelegatedTokenIsReusedUntilItApproachesExpiry(t *testing.T) {
	store := NewStore(time.Hour, 8*time.Hour)
	principal := Principal{Subject: "employee", ResourceKey: "employee-resource"}
	sessionID := store.CreateOIDC(principal, &oauth2.Token{AccessToken: "source", RefreshToken: "refresh", Expiry: time.Now().Add(time.Minute)})
	const cacheKey = "customer-communication\x00read-own\x00v1"
	delegations := 0
	delegate := func(context.Context, Principal, *oauth2.Token) (*oauth2.Token, DelegatedToken, error) {
		delegations++
		return &oauth2.Token{AccessToken: "source", RefreshToken: "refresh", Expiry: time.Now().Add(time.Minute)}, DelegatedToken{
			AccessToken: "delegated", Expiry: time.Now().Add(10 * time.Minute),
		}, nil
	}

	for range 2 {
		_, token, active, err := store.DelegateResourceToken(context.Background(), principal.ResourceKey, cacheKey, delegate)
		if err != nil || !active || token != "delegated" {
			t.Fatalf("active=%v token=%q err=%v", active, token, err)
		}
	}
	if delegations != 1 {
		t.Fatalf("delegate called %d times, want one exchange while cached token is valid", delegations)
	}

	store.mu.Lock()
	credentials := store.sessions[sessionID].credentials
	credentials.delegated[cacheKey] = DelegatedToken{AccessToken: "expiring", Expiry: time.Now().Add(10 * time.Second)}
	store.mu.Unlock()
	if _, _, _, err := store.DelegateResourceToken(context.Background(), principal.ResourceKey, cacheKey, delegate); err != nil {
		t.Fatal(err)
	}
	if delegations != 2 {
		t.Fatalf("delegate called %d times, want a new exchange for an expiring token", delegations)
	}
}

func TestDelegatedTokenCanBeInvalidatedWithoutRemovingSourceSession(t *testing.T) {
	store := NewStore(time.Hour, 8*time.Hour)
	principal := Principal{Subject: "employee", ResourceKey: "employee-resource"}
	store.CreateOIDC(principal, &oauth2.Token{AccessToken: "source", RefreshToken: "refresh", Expiry: time.Now().Add(time.Hour)})
	delegations := 0
	delegate := func(context.Context, Principal, *oauth2.Token) (*oauth2.Token, DelegatedToken, error) {
		delegations++
		return &oauth2.Token{AccessToken: "source", RefreshToken: "refresh", Expiry: time.Now().Add(time.Hour)}, DelegatedToken{AccessToken: "delegated", Expiry: time.Now().Add(5 * time.Minute)}, nil
	}
	if _, _, _, err := store.DelegateResourceToken(t.Context(), principal.ResourceKey, "auc", delegate); err != nil {
		t.Fatal(err)
	}
	if err := store.InvalidateDelegatedResourceToken(t.Context(), principal.ResourceKey, "auc"); err != nil {
		t.Fatal(err)
	}
	if _, _, active, err := store.DelegateResourceToken(t.Context(), principal.ResourceKey, "auc", delegate); err != nil || !active {
		t.Fatalf("active=%v err=%v", active, err)
	}
	if delegations != 2 {
		t.Fatalf("delegations=%d, want fresh exchange after invalidation", delegations)
	}
}

func TestResourceKeyStableAndOpaque(t *testing.T) {
	a := ResourceKey("issuer", "employee@example.com")
	b := ResourceKey("issuer", "employee@example.com")
	if a != b {
		t.Fatal("unstable key")
	}
	if a == "employee@example.com" {
		t.Fatal("PII leaked")
	}
}

func TestResourceKeyHasKubernetesSafeLabelBoundaries(t *testing.T) {
	tests := []struct {
		name string
		sub  string
		want string
	}{
		{name: "valid key remains unchanged", sub: "employee-0", want: "1v8tnFOh82BI0o-OnwgA-mOo"},
		{name: "leading dash", sub: "employee-55", want: "r-nvvrt9Ux0H2fwI-nHQ43Yw5r"},
		{name: "leading underscore", sub: "employee-22", want: "r_YNIU4oSi3So4ZmPK718O-Jdr"},
		{name: "trailing dash", sub: "employee-6", want: "r6KP0OxjUlGvmstDze1eNiW0-r"},
		{name: "trailing underscore", sub: "employee-14", want: "rB1CCWmR3-BUaPfNkLkYbniH_r"},
	}
	isAlphaNumeric := func(value byte) bool {
		return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9'
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := ResourceKey("issuer", test.sub)
			if got != test.want {
				t.Fatalf("ResourceKey()=%q, want %q", got, test.want)
			}
			if !isAlphaNumeric(got[0]) || !isAlphaNumeric(got[len(got)-1]) {
				t.Fatalf("resource key has invalid Kubernetes label boundaries: %q", got)
			}
		})
	}
}

func TestExpiredSessionIsRemoved(t *testing.T) {
	s := NewStore(time.Nanosecond, time.Hour)
	id := s.Create(Principal{Subject: "x"})
	time.Sleep(time.Millisecond)
	if _, ok := s.Get(id); ok {
		t.Fatal("expired session accepted")
	}
}

func TestPeekDoesNotRefreshSessionIdleLifetime(t *testing.T) {
	store := NewStore(time.Hour, 8*time.Hour)
	id := store.Create(Principal{Subject: "x"})
	before, ok := store.Peek(id)
	if !ok {
		t.Fatal("session unavailable")
	}
	after, ok := store.Peek(id)
	if !ok {
		t.Fatal("session unavailable after passive read")
	}
	if !after.LastSeen.Equal(before.LastSeen) {
		t.Fatalf("passive read refreshed last_seen: before=%s after=%s", before.LastSeen, after.LastSeen)
	}
}

func TestInitializationTraceCompletesOnlyOnce(t *testing.T) {
	store := NewStore(30*time.Minute, 8*time.Hour)
	started := time.Now().Add(-time.Minute).UTC()
	id := store.CreateWithInitialization(
		Principal{Subject: "employee-1", ResourceKey: "resource-1"},
		nil,
		InitializationTrace{TraceID: "0123456789abcdef0123456789abcdef", RootSpanID: "0123456789abcdef", StartedAt: started},
	)
	session, ok := store.Get(id)
	if !ok || session.Initialization.TraceID == "" || !session.Initialization.CompletedAt.IsZero() {
		t.Fatalf("pending initialization=%+v ok=%v", session.Initialization, ok)
	}
	completed, ok := store.CompleteInitialization(id)
	if !ok || completed.CompletedAt.IsZero() || !completed.StartedAt.Equal(started) {
		t.Fatalf("completed initialization=%+v ok=%v", completed, ok)
	}
	if _, ok = store.CompleteInitialization(id); ok {
		t.Fatal("initialization completed more than once")
	}
}

func TestSessionTouchIntervalBoundsWritesWhilePreservingShortIdleTimeouts(t *testing.T) {
	if got := sessionTouchInterval(time.Hour); got != time.Minute {
		t.Fatalf("1h idle touch interval=%s, want 1m", got)
	}
	if got := sessionTouchInterval(2 * time.Minute); got != 30*time.Second {
		t.Fatalf("2m idle touch interval=%s, want 30s", got)
	}
	if got := sessionTouchInterval(400 * time.Millisecond); got != 100*time.Millisecond {
		t.Fatalf("400ms idle touch interval=%s, want 100ms", got)
	}
	if got := sessionTouchInterval(0); got != 0 {
		t.Fatalf("0 idle touch interval=%s, want 0", got)
	}
}

func TestDeleteForResourceRevokesOnlyTargetSessions(t *testing.T) {
	store := NewStore(time.Hour, 8*time.Hour)
	aliceOne := store.Create(Principal{Subject: "builtin:alice", ResourceKey: "rk-alice"})
	aliceTwo := store.Create(Principal{Subject: "builtin:alice", ResourceKey: "rk-alice"})
	bobOne := store.Create(Principal{Subject: "builtin:bob", ResourceKey: "rk-bob"})

	store.DeleteForResourceExcept("rk-alice", aliceOne)
	if _, ok := store.Peek(aliceOne); !ok {
		t.Fatal("kept session was unexpectedly revoked")
	}
	if _, ok := store.Peek(aliceTwo); ok {
		t.Fatal("other session for same resource remained active")
	}
	if _, ok := store.Peek(bobOne); !ok {
		t.Fatal("unrelated user session was revoked")
	}

	store.DeleteForResource("rk-alice")
	if _, ok := store.Peek(aliceOne); ok {
		t.Fatal("resource session remained active after DeleteForResource")
	}
	if _, ok := store.Peek(bobOne); !ok {
		t.Fatal("unrelated user session was revoked after DeleteForResource")
	}
}
