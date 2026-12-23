package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/workspace"
)

func (s *Server) authMode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	needsSetup := false
	if s.cfg.AuthMode == "builtin" {
		hasUsers, err := s.workspace.HasBuiltinUsers(r.Context())
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth_unavailable"})
			return
		}
		needsSetup = !hasUsers
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mode":       s.cfg.AuthMode,
		"needsSetup": needsSetup,
	})
}

func (s *Server) issueBuiltinSession(w http.ResponseWriter, r *http.Request, user workspace.BuiltinUser) {
	trace := auth.InitializationTrace{
		TraceID:    observability.FromContext(r.Context()).TraceID,
		RootSpanID: observability.NewSpanID(),
		StartedAt:  time.Now().UTC(),
	}
	roles := []string{"tugantry-user"}
	if user.Role == "admin" {
		roles = append(roles, "admin")
	}
	principal := auth.Principal{
		Issuer:      "builtin",
		Subject:     "builtin:" + user.Username,
		ResourceKey: auth.ResourceKey("builtin", user.Username),
		Username:    user.Username,
		DisplayName: user.DisplayName,
		Email:       user.Email,
		Roles:       roles,
	}
	ctx := observability.WithRemoteParent(r.Context(), trace.TraceID, trace.RootSpanID)
	if err := s.prepareLogin(ctx, principal); err != nil {
		slog.ErrorContext(ctx, "prepare builtin login failed", "error", err, "resource_key", principal.ResourceKey)
		writeJSON(w, http.StatusServiceUnavailable, modelProvisioningFailure(ctx, "login_provisioning_unavailable", err))
		return
	}
	id := s.createInitializationSession(principal, nil, trace)
	if id == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "session_unavailable"})
		return
	}
	s.cookie(w, id)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"user": user,
	})
}

func (s *Server) setupBuiltinAdmin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.AuthMode != "builtin" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "builtin_auth_disabled"})
		return
	}
	var in struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
		Email       string `json:"email"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	user, err := s.workspace.SetupFirstAdmin(r.Context(), in.Username, in.Password, in.DisplayName, in.Email)
	if err != nil {
		switch {
		case errors.Is(err, workspace.ErrAlreadyInitialized):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "already_initialized"})
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_admin_credentials"})
		}
		return
	}
	s.issueBuiltinSession(w, r, user)
}

func (s *Server) loginPost(w http.ResponseWriter, r *http.Request) {
	if s.cfg.AuthMode != "builtin" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "builtin_auth_disabled"})
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_credentials"})
		return
	}
	user, err := s.workspace.AuthenticateBuiltinUser(r.Context(), in.Username, in.Password)
	if err != nil {
		switch {
		case errors.Is(err, workspace.ErrInvalidCredentials):
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_credentials"})
		case errors.Is(err, workspace.ErrBuiltinUserDisabled):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "user_disabled"})
		default:
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth_unavailable"})
		}
		return
	}
	s.issueBuiltinSession(w, r, user)
}

func (s *Server) changeBuiltinPassword(w http.ResponseWriter, r *http.Request) {
	if s.cfg.AuthMode != "builtin" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "builtin_auth_disabled"})
		return
	}
	var in struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.CurrentPassword == "" || in.NewPassword == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_password_request"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	err := s.workspace.ChangeBuiltinPassword(r.Context(), p.Username, in.CurrentPassword, in.NewPassword)
	if err != nil {
		switch {
		case errors.Is(err, workspace.ErrInvalidCredentials):
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_credentials"})
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_password_request"})
		}
		return
	}
	keepSessionID := ""
	if c, cookieErr := r.Cookie("tugantry_session"); cookieErr == nil {
		keepSessionID = c.Value
	}
	s.revokeBuiltinSessions(p.Username, keepSessionID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) revokeBuiltinSessions(username, keepSessionID string) {
	revoker, ok := s.sessions.(auth.ResourceSessionRevoker)
	if !ok {
		return
	}
	normalized := workspace.NormalizeBuiltinUsername(username)
	if normalized == "" {
		return
	}
	resourceKey := auth.ResourceKey("builtin", normalized)
	if keepSessionID == "" {
		revoker.DeleteForResource(resourceKey)
		return
	}
	revoker.DeleteForResourceExcept(resourceKey, keepSessionID)
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.Context().Value(principalKey).(auth.Principal)
		if s.cfg.AuthMode != "builtin" || !principalHasRole(p, "admin") {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin_required"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) listBuiltinUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.workspace.ListBuiltinUsers(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "users_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) createBuiltinUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username    string `json:"username"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
		Email       string `json:"email"`
		Role        string `json:"role"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_user_request"})
		return
	}
	if strings.TrimSpace(in.Role) == "" {
		in.Role = "member"
	}
	user, err := s.workspace.CreateBuiltinUser(r.Context(), in.Username, in.Password, in.DisplayName, in.Email, in.Role)
	if err != nil {
		switch {
		case errors.Is(err, workspace.ErrBuiltinUserExists):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "user_exists"})
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_user_request"})
		}
		return
	}
	writeJSON(w, http.StatusCreated, user)
}

func (s *Server) updateBuiltinUser(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	var patch workspace.BuiltinUserUpdate
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_user_request"})
		return
	}
	user, err := s.workspace.UpdateBuiltinUser(r.Context(), username, patch)
	if err != nil {
		switch {
		case errors.Is(err, workspace.ErrBuiltinUserNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "user_not_found"})
		case errors.Is(err, workspace.ErrLastAdmin):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "last_admin"})
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_user_request"})
		}
		return
	}
	passwordReset := patch.Password != nil && strings.TrimSpace(*patch.Password) != ""
	if user.Disabled || patch.Role != nil || passwordReset {
		keepSessionID := ""
		p := r.Context().Value(principalKey).(auth.Principal)
		if !user.Disabled && patch.Role == nil && strings.EqualFold(user.Username, p.Username) {
			if c, cookieErr := r.Cookie("tugantry_session"); cookieErr == nil {
				keepSessionID = c.Value
			}
		}
		s.revokeBuiltinSessions(user.Username, keepSessionID)
	}
	writeJSON(w, http.StatusOK, user)
}

func (s *Server) deleteBuiltinUser(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	p := r.Context().Value(principalKey).(auth.Principal)
	if strings.EqualFold(workspace.NormalizeBuiltinUsername(username), p.Username) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "cannot_delete_self"})
		return
	}
	err := s.workspace.DeleteBuiltinUser(r.Context(), username)
	if err != nil {
		switch {
		case errors.Is(err, workspace.ErrBuiltinUserNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "user_not_found"})
		case errors.Is(err, workspace.ErrLastAdmin):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "last_admin"})
		default:
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "user_delete_failed"})
		}
		return
	}
	s.revokeBuiltinSessions(username, "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
