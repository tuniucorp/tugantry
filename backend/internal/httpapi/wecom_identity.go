package httpapi

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/workspace"
)

const (
	weComIdentityScope = "tugantry-aibot-v1"
	weComPairingTTL    = 5 * time.Minute
	weComPairingChars  = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
)

func (s *Server) weComIdentityLinkingAvailable() bool {
	return s.weComIdentityCodec != nil && s.cfg.WeComWorkerURL != "" && s.cfg.WeComWorkerToken != ""
}

func (s *Server) getWeComAuthorization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	if !s.weComIdentityLinkingAvailable() {
		writeJSON(w, http.StatusOK, map[string]string{"state": "unavailable"})
		return
	}
	if pending, pendingErr := s.workspace.WeComPairingCodeForOwner(r.Context(), p.ResourceKey); pendingErr == nil {
		writeJSON(w, http.StatusOK, map[string]string{"state": "pending", "expiresAt": pending.ExpiresAt})
		return
	}
	identity, err := s.workspace.WeComIdentity(r.Context(), p.ResourceKey)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]string{"state": "not_authorized"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wecom_authorization_unavailable"})
		return
	}
	if identity.CorpID != weComIdentityScope {
		writeJSON(w, http.StatusOK, map[string]string{"state": "not_authorized"})
		return
	}
	result := map[string]string{"state": "authorized", "verifiedAt": identity.VerifiedAt}
	if binding, bindErr := s.workspace.WeComTaskBinding(r.Context(), p.ResourceKey); bindErr == nil {
		result["taskId"], result["taskName"] = binding.TaskID, binding.TaskName
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) startWeComAuthorization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	sessionID, _ := r.Context().Value(sessionIDKey).(string)
	if !s.weComIdentityLinkingAvailable() || sessionID == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wecom_authorization_unavailable"})
		return
	}
	code, err := newWeComPairingCode()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wecom_authorization_unavailable"})
		return
	}
	expiresAt := time.Now().UTC().Add(weComPairingTTL).Format(time.RFC3339Nano)
	if err = s.workspace.PutWeComPairingCode(r.Context(), workspace.WeComPairingCode{
		CodeHash: s.weComIdentityCodec.PairingCodeHash(normalizeWeComPairingCode(code)),
		Owner:    p.ResourceKey, SessionID: sessionID, ExpiresAt: expiresAt,
	}); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wecom_authorization_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"state": "pending", "pairingCode": code, "expiresAt": expiresAt})
}

func newWeComPairingCode() (string, error) {
	random := make([]byte, 10)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	for index := range random {
		random[index] = weComPairingChars[int(random[index])&31]
	}
	return string(random[:5]) + "-" + string(random[5:]), nil
}

func normalizeWeComPairingCode(code string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
}

func (s *Server) deleteWeComAuthorization(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	if err := s.workspace.DeleteWeComIdentity(r.Context(), p.ResourceKey); err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wecom_authorization_unavailable"})
		return
	}
	slog.InfoContext(r.Context(), "WeCom employee identity unlinked", "resource_key", p.ResourceKey)
	w.WriteHeader(http.StatusNoContent)
}
