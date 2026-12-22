package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"tugantry/backend/internal/ocr"
	"tugantry/backend/internal/runtime"
)

const maxOCRImageBytes = 7 * 1024 * 1024

type ocrInput struct {
	Principal   string `json:"principal"`
	Mode        string `json:"mode"`
	Format      string `json:"format"`
	PDFPage     int    `json:"pdfPage"`
	ImageBase64 string `json:"imageBase64"`
}

func (s *Server) recognizeOCR(w http.ResponseWriter, r *http.Request) {
	if !s.ocr.Enabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ocr_unavailable"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 10*1024*1024+64*1024+1))
	var input ocrInput
	if err != nil || len(body) > 10*1024*1024+64*1024 || json.Unmarshal(body, &input) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	authenticator, ok := s.agent.(runtime.OCRRuntimeAuthenticator)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !authenticator.AuthenticateOCRRuntime(r.Context(), input.Principal, token) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if (input.Mode != "accurate" && input.Mode != "basic") || (input.Format != "json" && input.Format != "text") || input.PDFPage < 0 || input.PDFPage > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	raw, err := base64.StdEncoding.DecodeString(input.ImageBase64)
	if err != nil || len(raw) == 0 || len(raw) > maxOCRImageBytes {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_image"})
		return
	}
	contentType := http.DetectContentType(raw)
	if contentType != "image/png" && contentType != "image/jpeg" && contentType != "image/bmp" && contentType != "application/pdf" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_image"})
		return
	}
	ocrCtx := r.Context()
	if payload, _, _, found := s.resolveIntegrationPayload(r.Context(), input.Principal, "tencent-ocr"); found && payload.SecretID != "" && payload.SecretKey != "" {
		ocrCtx = ocr.WithCredentials(ocrCtx, ocr.Credentials{SecretID: payload.SecretID, SecretKey: payload.SecretKey, Region: payload.Region})
	}
	result, err := s.ocr.Recognize(ocrCtx, ocr.Request{Mode: input.Mode, PDFPage: input.PDFPage, ImageBase64: input.ImageBase64})
	if err != nil {
		if errors.Is(err, ocr.ErrNotAuthorized) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "tencent_ocr_not_authorized"})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "ocr_failed"})
		return
	}
	if input.Format == "text" {
		var response struct {
			TextDetections []struct {
				DetectedText string `json:"DetectedText"`
			} `json:"TextDetections"`
		}
		if json.Unmarshal(result, &response) != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "ocr_invalid_response"})
			return
		}
		lines := make([]string, 0, len(response.TextDetections))
		for _, detection := range response.TextDetections {
			if text := strings.TrimSpace(detection.DetectedText); text != "" {
				lines = append(lines, text)
			}
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(strings.Join(lines, "\n")))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(result)
}
