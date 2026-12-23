package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

type Principal struct {
	Issuer, Subject, ResourceKey, Username, DisplayName, Email string
	Roles                                                      []string
}
type Session struct {
	Principal           Principal
	CreatedAt, LastSeen time.Time
	ExpiresAt           time.Time
	Initialization      InitializationTrace
	credentials         *sessionCredentials
}
type InitializationTrace struct {
	TraceID     string
	RootSpanID  string
	StartedAt   time.Time
	CompletedAt time.Time
}
type sessionCredentials struct {
	mu        sync.Mutex
	source    *oauth2.Token
	delegated map[string]DelegatedToken
}

type Store struct {
	mu             sync.Mutex
	sessions       map[string]Session
	idle, absolute time.Duration
}

type InitializationSessionManager interface {
	CreateWithInitialization(Principal, *oauth2.Token, InitializationTrace) string
	CompleteInitialization(string) (InitializationTrace, bool)
}

func NewStore(idle, absolute time.Duration) *Store {
	return &Store{sessions: map[string]Session{}, idle: idle, absolute: absolute}
}
func (s *Store) Create(p Principal) string {
	return s.create(p, nil)
}
func (s *Store) CreateOIDC(p Principal, token *oauth2.Token) string {
	return s.create(p, token)
}
func (s *Store) CreateWithInitialization(p Principal, token *oauth2.Token, trace InitializationTrace) string {
	return s.createWithInitialization(p, token, trace)
}
func (s *Store) create(p Principal, token *oauth2.Token) string {
	return s.createWithInitialization(p, token, InitializationTrace{})
}
func (s *Store) createWithInitialization(p Principal, token *oauth2.Token, trace InitializationTrace) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := random(32)
	now := time.Now()
	var credentials *sessionCredentials
	if token != nil {
		credentials = &sessionCredentials{source: token, delegated: map[string]DelegatedToken{}}
	}
	s.sessions[id] = Session{
		Principal: p, CreatedAt: now, LastSeen: now, ExpiresAt: now.Add(s.absolute),
		Initialization: trace, credentials: credentials,
	}
	return id
}
func (s *Store) Get(id string) (Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.sessions[id]
	if !ok {
		return Session{}, false
	}
	now := time.Now()
	if now.Sub(v.LastSeen) > s.idle || now.Sub(v.CreatedAt) > s.absolute {
		delete(s.sessions, id)
		return Session{}, false
	}
	v.LastSeen = now
	s.sessions[id] = v
	return v, true
}

// Peek validates and reads a session without refreshing LastSeen.
func (s *Store) Peek(id string) (Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.sessions[id]
	if !ok {
		return Session{}, false
	}
	now := time.Now()
	if now.Sub(v.LastSeen) > s.idle || now.Sub(v.CreatedAt) > s.absolute {
		delete(s.sessions, id)
		return Session{}, false
	}
	return v, true
}
func (s *Store) Delete(id string) { s.mu.Lock(); defer s.mu.Unlock(); delete(s.sessions, id) }

func (s *Store) DeleteForResource(resourceKey string) {
	s.DeleteForResourceExcept(resourceKey, "")
}

func (s *Store) DeleteForResourceExcept(resourceKey, keepSessionID string) {
	if resourceKey == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, session := range s.sessions {
		if session.Principal.ResourceKey == resourceKey && id != keepSessionID {
			delete(s.sessions, id)
		}
	}
}

func (s *Store) DeleteWithSourceToken(id string) (*oauth2.Token, bool) {
	s.mu.Lock()
	session, ok := s.sessions[id]
	delete(s.sessions, id)
	s.mu.Unlock()
	if !ok || session.credentials == nil {
		return nil, false
	}
	session.credentials.mu.Lock()
	defer session.credentials.mu.Unlock()
	if session.credentials.source == nil {
		return nil, false
	}
	copy := *session.credentials.source
	return &copy, true
}

func (s *Store) CompleteInitialization(id string) (InitializationTrace, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	if !ok || session.Initialization.TraceID == "" || !session.Initialization.CompletedAt.IsZero() {
		return InitializationTrace{}, false
	}
	session.Initialization.CompletedAt = time.Now().UTC()
	s.sessions[id] = session
	return session.Initialization, true
}

// FindResource does not refresh the browser session. Runtime proxy traffic
// must stop when the employee session expires or is revoked.
func (s *Store) FindResource(resource string) (Principal, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var selected Principal
	var selectedLastSeen time.Time
	for id, session := range s.sessions {
		if now.Sub(session.LastSeen) > s.idle || now.Sub(session.CreatedAt) > s.absolute {
			delete(s.sessions, id)
			continue
		}
		if session.Principal.ResourceKey == resource && (selected.ResourceKey == "" || session.LastSeen.After(selectedLastSeen)) {
			selected = session.Principal
			selectedLastSeen = session.LastSeen
		}
	}
	return selected, selected.ResourceKey != ""
}

var ErrSessionTokenUnavailable = errors.New("OIDC session token unavailable")

type TokenDelegate func(context.Context, Principal, *oauth2.Token) (*oauth2.Token, DelegatedToken, error)

func (s *Store) DelegateResourceToken(ctx context.Context, resource, cacheKey string, delegate TokenDelegate) (Principal, string, bool, error) {
	s.mu.Lock()
	now := time.Now()
	var principal Principal
	var credentials *sessionCredentials
	var sessionID string
	var selectedLastSeen time.Time
	for id, session := range s.sessions {
		if now.Sub(session.LastSeen) > s.idle || now.Sub(session.CreatedAt) > s.absolute {
			delete(s.sessions, id)
			continue
		}
		if session.Principal.ResourceKey == resource {
			principal = session.Principal
			if session.credentials != nil && (sessionID == "" || session.LastSeen.After(selectedLastSeen)) {
				credentials = session.credentials
				sessionID = id
				selectedLastSeen = session.LastSeen
			}
		}
	}
	s.mu.Unlock()
	if credentials == nil {
		if principal.ResourceKey == "" {
			return Principal{}, "", false, nil
		}
		return principal, "", true, ErrSessionTokenUnavailable
	}

	credentials.mu.Lock()
	defer credentials.mu.Unlock()
	if cached, ok := credentials.delegated[cacheKey]; ok && time.Until(cached.Expiry) > 30*time.Second {
		return principal, cached.AccessToken, true, nil
	}
	refreshed, delegated, err := delegate(ctx, principal, credentials.source)
	if err != nil {
		if errors.Is(err, ErrSourceReauthenticationRequired) {
			s.mu.Lock()
			delete(s.sessions, sessionID)
			s.mu.Unlock()
		}
		return principal, "", true, err
	}
	if refreshed == nil || delegated.AccessToken == "" || !delegated.Expiry.After(time.Now()) {
		return principal, "", true, errors.New("invalid delegated token")
	}
	credentials.source = refreshed
	credentials.delegated[cacheKey] = delegated
	return principal, delegated.AccessToken, true, nil
}

func (s *Store) InvalidateDelegatedResourceToken(_ context.Context, resource, cacheKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, session := range s.sessions {
		if session.Principal.ResourceKey != resource || session.credentials == nil {
			continue
		}
		session.credentials.mu.Lock()
		delete(session.credentials.delegated, cacheKey)
		session.credentials.mu.Unlock()
		s.sessions[id] = session
	}
	return nil
}
func ResourceKey(issuer, sub string) string {
	h := sha256.Sum256([]byte(issuer + "\x00" + sub))
	key := base64.RawURLEncoding.EncodeToString(h[:18])
	// URL-safe base64 permits '-' and '_' at either boundary, while
	// Kubernetes label values must start and end with an alphanumeric
	// character. Preserve every already-valid key for compatibility.
	if key[0] == '-' || key[0] == '_' || key[len(key)-1] == '-' || key[len(key)-1] == '_' {
		return "r" + key + "r"
	}
	return key
}
func random(n int) string {
	b := make([]byte, n)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
