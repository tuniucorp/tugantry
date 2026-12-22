package httpapi

import (
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"tugantry/backend/internal/markitdown"
	"tugantry/backend/internal/runtime"
)

var markitdownExtensionPattern = regexp.MustCompile(`^\.[a-z0-9]{1,8}$`)

func (s *Server) convertMarkItDown(w http.ResponseWriter, r *http.Request) {
	if !s.markitdown.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "markitdown_unavailable"})
		return
	}
	principal := strings.TrimSpace(r.Header.Get("X-TuGantry-Principal"))
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	authenticator, ok := s.agent.(runtime.MarkItDownRuntimeAuthenticator)
	if !ok || !authenticator.AuthenticateMarkItDownRuntime(r.Context(), principal, token) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	extension := strings.ToLower(strings.TrimSpace(r.Header.Get("X-TuGantry-Input-Extension")))
	if !markitdownExtensionPattern.MatchString(extension) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	select {
	case s.markitdownSlots <- struct{}{}:
		defer func() { <-s.markitdownSlots }()
	default:
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "markitdown_busy"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, markitdown.MaxInputBytes+1))
	if err != nil || len(body) == 0 || len(body) > markitdown.MaxInputBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "invalid_document"})
		return
	}
	output, err := s.markitdown.Convert(r.Context(), extension, body)
	if err != nil {
		if errors.Is(err, markitdown.ErrBusy) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "markitdown_busy"})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "markitdown_failed"})
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Length", stringInt(len(output)))
	_, _ = w.Write(output)
}
