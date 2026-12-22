package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

var emptyWorkspaceAttemptIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

// Browser-session-only action. Ordinary warmup and Automation never call it.
func (s *Server) initializeEmptyWorkspace(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AttemptID     string `json:"attemptId"`
		NoticeVersion int    `json:"noticeVersion"`
		Confirmed     bool   `json:"confirmed"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	var extra any
	if decoder.Decode(&input) != nil || decoder.Decode(&extra) != io.EOF || !input.Confirmed || input.NoticeVersion != 1 || !emptyWorkspaceAttemptIDPattern.MatchString(input.AttemptID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "workspace_initialization_invalid"})
		return
	}
	initializer, ok := s.agent.(runtime.EmptyWorkspaceInitializer)
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "restore_upgrade_required", "message": "运行环境暂不支持此初始化操作，请联系管理员。"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	ctx, cancel := context.WithTimeout(r.Context(), runtimeWarmupTimeout(s.cfg))
	defer cancel()
	status, err := initializer.InitializeEmptyWorkspace(ctx, workspace.WorkspaceInitializationIdentity{ResourceKey: p.ResourceKey, Subject: p.Subject, Username: p.Username}, input.AttemptID)
	if err != nil {
		code, message := runtime.EmptyWorkspaceInitializationFailure(err)
		writeJSON(w, http.StatusConflict, map[string]string{"error": code, "message": message})
		return
	}
	writeJSON(w, http.StatusOK, status)
}
