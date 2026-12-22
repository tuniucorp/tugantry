package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"tugantry/backend/internal/media"
	"tugantry/backend/internal/runtime"
)

var mediaExtensionPattern = regexp.MustCompile(`^\.[a-z0-9]{1,8}$`)

func (s *Server) processMedia(w http.ResponseWriter, r *http.Request) {
	if !s.media.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "media_unavailable"})
		return
	}
	principal := strings.TrimSpace(r.Header.Get("X-TuGantry-Principal"))
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	authenticator, ok := s.agent.(runtime.MediaRuntimeAuthenticator)
	if !ok || !authenticator.AuthenticateMediaRuntime(r.Context(), principal, token) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	operation := r.Header.Get("X-TuGantry-Media-Operation")
	inputExtension := strings.ToLower(r.Header.Get("X-TuGantry-Input-Extension"))
	outputExtension := strings.ToLower(r.Header.Get("X-TuGantry-Output-Extension"))
	options := r.Header.Get("X-TuGantry-Media-Options")
	if !validMediaRequest(operation, inputExtension, outputExtension, options) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	select {
	case s.mediaSlots <- struct{}{}:
		defer func() { <-s.mediaSlots }()
	default:
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "media_busy"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, media.MaxBytes+1))
	if err != nil || len(body) == 0 || len(body) > media.MaxBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "invalid_media"})
		return
	}
	result, err := s.media.Process(r.Context(), media.Request{
		Operation: operation, InputExtension: inputExtension, OutputExtension: outputExtension,
		Options: options, Input: body,
	})
	if err != nil {
		if errors.Is(err, media.ErrBusy) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "media_busy"})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "media_failed"})
		return
	}
	var contentType string
	if operation == "probe" {
		if !json.Valid(result.Body) {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "media_invalid_response"})
			return
		}
		contentType = "application/json"
	} else {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", stringInt(len(result.Body)))
	_, _ = w.Write(result.Body)
}

func validMediaRequest(operation, inputExtension, outputExtension, options string) bool {
	if operation != "probe" && operation != "transcode" {
		return false
	}
	if !mediaExtensionPattern.MatchString(inputExtension) || (operation == "transcode" && !mediaExtensionPattern.MatchString(outputExtension)) {
		return false
	}
	if len(options) == 0 || len(options) > 4096 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(options)
	return err == nil && len(raw) <= 3072 && json.Valid(raw)
}

func stringInt(value int) string {
	const digits = "0123456789"
	if value == 0 {
		return "0"
	}
	var buffer [20]byte
	index := len(buffer)
	for value > 0 {
		index--
		buffer[index] = digits[value%10]
		value /= 10
	}
	return string(buffer[index:])
}
