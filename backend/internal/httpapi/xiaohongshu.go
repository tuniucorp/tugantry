package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/xhsworker"
)

func (s *Server) submitXiaohongshuSMS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	var input xhsworker.SMSSubmissionRequest
	defer func() { input.Code = "" }()
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || !xhsworker.ValidSMSRequest(input) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	verifier, ok := s.agent.(runtime.XiaohongshuSMSVerifier)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "xiaohongshu_verification_unavailable"})
		return
	}
	principal := r.Context().Value(principalKey).(auth.Principal)
	value, err := verifier.SubmitXiaohongshuSMS(r.Context(), principal.ResourceKey, input)
	if err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, xhsworker.ErrAuthorizationNotFound) {
			status = http.StatusNotFound
		}
		if errors.Is(err, xhsworker.ErrBusy) {
			status = http.StatusTooManyRequests
		}
		if errors.Is(err, xhsworker.ErrVerificationChanged) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]string{"error": "xiaohongshu_verification_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) xiaohongshuAuthorizationObservation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	var input struct {
		AuthorizationID string `json:"authorizationId"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || !xhsworker.ValidAttemptID(input.AuthorizationID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	observer, ok := s.agent.(runtime.XiaohongshuObserver)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "xiaohongshu_observation_unavailable"})
		return
	}
	principal := r.Context().Value(principalKey).(auth.Principal)
	value, err := observer.XiaohongshuAuthorizationObservation(r.Context(), principal.ResourceKey, input.AuthorizationID)
	if err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, xhsworker.ErrBusy) {
			status = http.StatusTooManyRequests
		}
		if errors.Is(err, xhsworker.ErrAuthorizationNotFound) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": "xiaohongshu_observation_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) executeXiaohongshu(w http.ResponseWriter, r *http.Request) {
	principal := strings.TrimSpace(r.Header.Get("X-TuGantry-Principal"))
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	executor, ok := s.agent.(runtime.XiaohongshuRuntimeAuthenticator)
	if !ok || !executor.AuthenticateXiaohongshuRuntime(r.Context(), principal, token) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var input xhsworker.ExecuteRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 49<<20)).Decode(&input); err != nil || len(input.Argv) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	input.Principal, input.Bundle = principal, ""
	result, err := executor.ExecuteXiaohongshu(r.Context(), principal, input)
	if err != nil {
		if errors.Is(err, xhsworker.ErrBusy) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "xiaohongshu_busy"})
			return
		}
		if errors.Is(err, xhsworker.ErrNotAuthorized) || errors.Is(err, xhsworker.ErrInvalidAuthorization) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "xiaohongshu_not_authorized"})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "xiaohongshu_failed"})
		return
	}
	writeJSON(w, http.StatusOK, result)
}
