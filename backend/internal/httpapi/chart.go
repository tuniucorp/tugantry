package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strconv"
	"strings"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/chart"
	"tugantry/backend/internal/runtime"
)

const chartArtifactMIMEType = "application/vnd.tugantry.echarts+json"

type chartProxyResult struct {
	Format        string   `json:"format"`
	MIMEType      string   `json:"mimeType"`
	Width         int      `json:"width"`
	Height        int      `json:"height"`
	Data          string   `json:"data"`
	Warnings      []string `json:"warnings,omitempty"`
	AttachmentURL string   `json:"attachmentUrl,omitempty"`
	ChartURL      string   `json:"chartUrl,omitempty"`
}

type chartArtifact struct {
	Version              int             `json:"version"`
	Width                int             `json:"width"`
	Height               int             `json:"height"`
	FallbackAttachmentID string          `json:"fallbackAttachmentId"`
	Option               json.RawMessage `json:"option"`
}

type inlineChartRequest struct {
	InlineFallback bool            `json:"inlineFallback"`
	Format         string          `json:"format"`
	Width          int             `json:"width"`
	Height         int             `json:"height"`
	Option         json.RawMessage `json:"option"`
}

func renderInlineFallbackPNG(width, height int) ([]byte, error) {
	w := min(max(width, 160), 800)
	h := min(max(height, 120), 600)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bg := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, bg)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (s *Server) renderChart(w http.ResponseWriter, r *http.Request) {
	principal := strings.TrimSpace(r.Header.Get("X-TuGantry-Principal"))
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	authenticator, ok := s.agent.(runtime.ChartRuntimeAuthenticator)
	if !ok || !authenticator.AuthenticateChartRuntime(r.Context(), principal, token) {
		if !s.chart.Enabled() {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "chart_unavailable"})
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	taskID := strings.TrimSpace(r.Header.Get("X-TuGantry-Task-ID"))
	if !attachmentIDPattern.MatchString(taskID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_task"})
		return
	}
	task, err := s.resolveTask(r.Context(), principal, taskID)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "task_forbidden"})
		return
	}
	store, ok := s.agent.(runtime.TaskAttachmentStore)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "attachments_unavailable"})
		return
	}
	select {
	case s.chartSlots <- struct{}{}:
		defer func() { <-s.chartSlots }()
	default:
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "chart_busy"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, chart.MaxRequestBytes+1))
	if err != nil || len(body) == 0 || len(body) > chart.MaxRequestBytes || !json.Valid(body) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_chart"})
		return
	}
	var result chart.Result
	if s.chart.Enabled() {
		result, err = s.chart.Render(r.Context(), body)
		if err != nil {
			if errors.Is(err, chart.ErrBusy) {
				writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "chart_busy"})
				return
			}
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "chart_failed"})
			return
		}
	} else {
		var inline inlineChartRequest
		if json.Unmarshal(body, &inline) != nil || !inline.InlineFallback || (inline.Format != "" && inline.Format != "png") || !validEChartsOption(inline.Option) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "chart_unavailable"})
			return
		}
		pngBytes, pngErr := renderInlineFallbackPNG(inline.Width, inline.Height)
		if pngErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "chart_failed"})
			return
		}
		width := min(max(inline.Width, 160), 2000)
		height := min(max(inline.Height, 120), 2000)
		result = chart.Result{
			Format:        "png",
			MIMEType:      "image/png",
			Width:         width,
			Height:        height,
			Data:          base64.StdEncoding.EncodeToString(pngBytes),
			EChartsOption: inline.Option,
			Warnings:      []string{"Chart worker unavailable; stored interactive ECharts option with inline PNG fallback."},
		}
	}
	data, err := base64.StdEncoding.DecodeString(result.Data)
	if err != nil || len(data) == 0 || len(data) > 7*1024*1024 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_chart_output"})
		return
	}
	response := chartProxyResult{Format: result.Format, MIMEType: result.MIMEType, Width: result.Width, Height: result.Height, Data: result.Data, Warnings: result.Warnings}
	if result.Format == "png" && result.MIMEType == "image/png" {
		if len(result.EChartsOption) > 0 && !validEChartsOption(result.EChartsOption) {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_chart_output"})
			return
		}
		metadata, sanitized, code := sanitizeImageAttachment("chart.png", data)
		if code != "" {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_chart_output"})
			return
		}
		ref := runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine}
		attachment, createErr := store.CreateTaskAttachment(r.Context(), principal, ref, metadata, sanitized)
		if createErr != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "chart_attachment_failed"})
			return
		}
		response.Data = base64.StdEncoding.EncodeToString(sanitized)
		response.Width, response.Height = metadata.Width, metadata.Height
		response.AttachmentURL = taskAttachmentURL(task.ID, attachment.ID)
		if len(result.EChartsOption) > 0 {
			artifactData, marshalErr := json.Marshal(chartArtifact{Version: 1, Width: metadata.Width, Height: metadata.Height, FallbackAttachmentID: attachment.ID, Option: result.EChartsOption})
			artifactMetadata := runtime.Attachment{Name: "chart.echarts.json", MIMEType: chartArtifactMIMEType, Width: metadata.Width, Height: metadata.Height}
			artifact, artifactErr := store.CreateTaskAttachment(r.Context(), principal, ref, artifactMetadata, artifactData)
			if marshalErr != nil || artifactErr != nil {
				_ = store.DeleteTaskAttachment(r.Context(), principal, ref, attachment.ID)
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "chart_attachment_failed"})
				return
			}
			response.ChartURL = taskChartURL(task.ID, artifact.ID)
		}
	} else if result.Format != "svg" || result.MIMEType != "image/svg+xml" || len(data) > 2*1024*1024 || !strings.Contains(string(data[:min(len(data), 1024)]), "<svg") {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "invalid_chart_output"})
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) getTaskChart(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	access, store, ref, ok := s.taskAttachmentAccess(w, r, p)
	if !ok {
		return
	}
	chartID := r.PathValue("chartID")
	if !attachmentIDPattern.MatchString(chartID) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "chart_not_found"})
		return
	}
	content, err := store.TaskAttachment(r.Context(), access.OwnerResource, ref, chartID, true)
	if err != nil || content.MIMEType != chartArtifactMIMEType || len(content.Data) == 0 || len(content.Data) > 1024*1024 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "chart_not_found"})
		return
	}
	var artifact chartArtifact
	if json.Unmarshal(content.Data, &artifact) != nil || artifact.Version != 1 || artifact.Width < 1 || artifact.Height < 1 || !attachmentIDPattern.MatchString(artifact.FallbackAttachmentID) || !validEChartsOption(artifact.Option) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "chart_not_found"})
		return
	}
	format := r.URL.Query().Get("format")
	if format == "echarts" {
		response, _ := json.Marshal(struct {
			Version int             `json:"version"`
			Width   int             `json:"width"`
			Height  int             `json:"height"`
			Option  json.RawMessage `json:"option"`
		}{Version: artifact.Version, Width: artifact.Width, Height: artifact.Height, Option: artifact.Option})
		w.Header().Set("Content-Type", chartArtifactMIMEType)
		w.Header().Set("Content-Length", strconv.Itoa(len(response)))
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(response)
		return
	}
	if format != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_chart_format"})
		return
	}
	fallback, err := store.TaskAttachment(r.Context(), access.OwnerResource, ref, artifact.FallbackAttachmentID, true)
	if err != nil || fallback.MIMEType != "image/png" || len(fallback.Data) == 0 || len(fallback.Data) > 7*1024*1024 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "chart_not_found"})
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(fallback.Data)))
	w.Header().Set("Content-Disposition", `inline; filename="chart.png"`)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(fallback.Data)
}

func validEChartsOption(raw json.RawMessage) bool {
	if len(raw) == 0 || len(raw) > 1024*1024 || !json.Valid(raw) {
		return false
	}
	var option map[string]any
	if json.Unmarshal(raw, &option) != nil || option == nil {
		return false
	}
	nodes := 0
	var walk func(any, string, int) bool
	walk = func(value any, key string, depth int) bool {
		nodes++
		if nodes > 100000 || depth > 30 {
			return false
		}
		switch current := value.(type) {
		case nil, bool, float64:
			return true
		case string:
			lower := strings.ToLower(strings.TrimSpace(current))
			if strings.Contains(lower, "javascript:") || strings.Contains(lower, "<script") {
				return false
			}
			if (key == "image" || key == "url" || key == "source") && (strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "file:") || strings.HasPrefix(lower, "//")) {
				return false
			}
			return key != "symbol" || (!strings.HasPrefix(lower, "image://") && !strings.HasPrefix(lower, "path://"))
		case []any:
			for _, child := range current {
				if !walk(child, key, depth+1) {
					return false
				}
			}
			return true
		case map[string]any:
			for childKey, child := range current {
				if childKey == "__proto__" || childKey == "prototype" || childKey == "constructor" || childKey == "formatter" || childKey == "renderItem" {
					return false
				}
				if !walk(child, childKey, depth+1) {
					return false
				}
			}
			return true
		default:
			return false
		}
	}
	for key, value := range option {
		if strings.HasPrefix(key, "_") || !walk(value, key, 0) {
			return false
		}
	}
	return true
}
