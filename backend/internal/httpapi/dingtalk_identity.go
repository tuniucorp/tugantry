package httpapi

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/workspace"
)

const dingTalkPairingTTL = 5 * time.Minute

func (s *Server) dingTalkIdentityLinkingAvailable() bool {
	return s.dingTalkIdentityCodec != nil && s.cfg.DingTalkBotClientID != "" && s.cfg.DingTalkWorkerToken != ""
}

func (s *Server) getDingTalkBotAuthorization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	if !s.dingTalkIdentityLinkingAvailable() {
		writeJSON(w, http.StatusOK, map[string]string{"state": "unavailable"})
		return
	}
	if pending, err := s.workspace.DingTalkPairingCodeForOwner(r.Context(), p.ResourceKey); err == nil {
		writeJSON(w, http.StatusOK, map[string]string{"state": "pending", "expiresAt": pending.ExpiresAt})
		return
	}
	identity, err := s.workspace.DingTalkIdentity(r.Context(), p.ResourceKey)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]string{"state": "not_authorized"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dingtalk_bot_authorization_unavailable"})
		return
	}
	result := map[string]string{"state": "authorized", "verifiedAt": identity.VerifiedAt}
	if binding, bindErr := s.workspace.DingTalkPersonalTaskBinding(r.Context(), p.ResourceKey); bindErr == nil {
		result["taskId"], result["taskName"] = binding.TaskID, binding.TaskName
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) startDingTalkBotAuthorization(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	sessionID, _ := r.Context().Value(sessionIDKey).(string)
	if !s.dingTalkIdentityLinkingAvailable() || sessionID == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dingtalk_bot_authorization_unavailable"})
		return
	}
	code, err := newWeComPairingCode()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dingtalk_bot_authorization_unavailable"})
		return
	}
	expiresAt := time.Now().UTC().Add(dingTalkPairingTTL).Format(time.RFC3339Nano)
	if err = s.workspace.PutDingTalkPairingCode(r.Context(), workspace.DingTalkPairingCode{
		CodeHash: s.dingTalkIdentityCodec.PairingCodeHash(normalizeWeComPairingCode(code)),
		Owner:    p.ResourceKey, SessionID: sessionID, ExpiresAt: expiresAt,
	}); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dingtalk_bot_authorization_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"state": "pending", "pairingCode": code, "expiresAt": expiresAt})
}

func (s *Server) deleteDingTalkBotAuthorization(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	if err := s.workspace.DeleteDingTalkIdentity(r.Context(), p.ResourceKey); err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dingtalk_bot_authorization_unavailable"})
		return
	}
	slog.InfoContext(r.Context(), "DingTalk employee identity unlinked", "resource_key", p.ResourceKey)
	w.WriteHeader(http.StatusNoContent)
}
