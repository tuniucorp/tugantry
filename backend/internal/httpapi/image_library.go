package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/videoindex"
	"tugantry/backend/internal/workspace"
)

const imageMaxBytes int64 = 20 << 20

var allowedImageLibraryTypes = map[string]bool{"image/jpeg": true, "image/png": true, "image/webp": true}

type imageAssetView struct {
	ID              string   `json:"id"`
	Filename        string   `json:"filename"`
	MIMEType        string   `json:"mimeType"`
	SizeBytes       int64    `json:"sizeBytes"`
	SHA256          string   `json:"sha256,omitempty"`
	Width           int      `json:"width"`
	Height          int      `json:"height"`
	Title           string   `json:"title,omitempty"`
	Summary         string   `json:"summary,omitempty"`
	OCRText         string   `json:"ocrText,omitempty"`
	Labels          []string `json:"labels,omitempty"`
	Confidence      float64  `json:"confidence,omitempty"`
	SemanticGroup   string   `json:"semanticGroup,omitempty"`
	Status          string   `json:"status"`
	PipelineVersion string   `json:"pipelineVersion"`
	ErrorCode       string   `json:"errorCode,omitempty"`
	ContentPath     string   `json:"contentPath"`
	CreatedAt       string   `json:"createdAt"`
	UpdatedAt       string   `json:"updatedAt"`
}

type imageSearchResultView struct {
	imageAssetView
	Score float64 `json:"score"`
}

func imageContentPath(id string) string { return "/api/v1/images/" + id + "/content" }
func imageAssetForAPI(asset workspace.ImageAsset) imageAssetView {
	return imageAssetView{ID: asset.ID, Filename: filepath.Base(filepath.ToSlash(asset.Filename)), MIMEType: asset.MIMEType, SizeBytes: asset.SizeBytes, SHA256: asset.SHA256, Width: asset.Width, Height: asset.Height, Title: asset.Title, Summary: asset.Summary, OCRText: asset.OCRText, Labels: asset.Labels, Confidence: asset.Confidence, SemanticGroup: asset.SemanticGroup, Status: asset.Status, PipelineVersion: asset.PipelineVersion, ErrorCode: asset.ErrorCode, ContentPath: imageContentPath(asset.ID), CreatedAt: asset.CreatedAt, UpdatedAt: asset.UpdatedAt}
}
func imageAssetsForAPI(assets []workspace.ImageAsset) []imageAssetView {
	result := make([]imageAssetView, 0, len(assets))
	for _, asset := range assets {
		result = append(result, imageAssetForAPI(asset))
	}
	return result
}

func (s *Server) imageAvailable(w http.ResponseWriter) bool {
	if !s.cfg.VideoLibraryEnabled || s.videoObjects == nil || s.imageAnalyzer == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "image_library_unavailable"})
		return false
	}
	return true
}

func (s *Server) imageLibraryStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": s.cfg.VideoLibraryEnabled && s.videoObjects != nil && s.imageAnalyzer != nil})
}

func (s *Server) listImages(w http.ResponseWriter, r *http.Request) {
	if !s.imageAvailable(w) {
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	assets, err := s.workspace.ListImageAssets(r.Context(), owner)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "image_library_failed"})
		return
	}
	writeJSON(w, 200, map[string]any{"images": imageAssetsForAPI(assets)})
}

func (s *Server) getImage(w http.ResponseWriter, r *http.Request) {
	if !s.imageAvailable(w) {
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	asset, err := s.workspace.ImageAsset(r.Context(), owner, r.PathValue("imageID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "image_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "image_library_failed"})
		return
	}
	writeJSON(w, 200, imageAssetForAPI(asset))
}

func (s *Server) searchImages(w http.ResponseWriter, r *http.Request) {
	if !s.imageAvailable(w) {
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" || len(query) > 4096 {
		writeJSON(w, 400, map[string]string{"error": "invalid_image_query"})
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	embedding, err := s.imageAnalyzer.Embed(s.volcArkContext(r.Context(), owner), query)
	if err != nil {
		if errors.Is(err, videoindex.ErrNotAuthorized) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "ark_not_authorized"})
			return
		}
		writeJSON(w, 502, map[string]string{"error": "image_search_unavailable"})
		return
	}
	results, err := s.workspace.SearchImages(r.Context(), owner, query, embedding, 20)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "image_library_failed"})
		return
	}
	views := make([]imageSearchResultView, 0, len(results))
	for _, result := range results {
		views = append(views, imageSearchResultView{imageAssetView: imageAssetForAPI(result.ImageAsset), Score: result.Score})
	}
	writeJSON(w, 200, map[string]any{"results": views})
}

func (s *Server) imageContent(w http.ResponseWriter, r *http.Request) {
	if !s.imageAvailable(w) {
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	asset, err := s.workspace.ImageAsset(r.Context(), owner, r.PathValue("imageID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "image_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "image_library_failed"})
		return
	}
	object, err := s.videoObjects.Open(r.Context(), asset.ObjectKey, nil)
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "image_content_unavailable"})
		return
	}
	defer object.Body.Close()
	w.Header().Set("Content-Type", asset.MIMEType)
	w.Header().Set("Content-Length", strconv.FormatInt(object.Size, 10))
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(200)
	_, _ = copyMediaStream(w, object.Body)
}

func (s *Server) createImage(w http.ResponseWriter, r *http.Request) {
	if !s.imageAvailable(w) {
		return
	}
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	contentType = strings.ToLower(contentType)
	filename := strings.TrimSpace(r.URL.Query().Get("filename"))
	if !validImageFilename(filename) || filepath.Base(filename) != filename || !allowedImageLibraryTypes[contentType] {
		writeJSON(w, 400, map[string]string{"error": "invalid_image"})
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	s.ingestImage(w, r, owner, filename, contentType)
}

func (s *Server) importProjectImage(w http.ResponseWriter, r *http.Request) {
	if !s.authenticateTaskAdminRuntime(r, strings.TrimSpace(r.Header.Get("X-TuGantry-Principal"))) {
		writeJSON(w, 401, map[string]string{"error": "unauthorized"})
		return
	}
	if !s.imageAvailable(w) {
		return
	}
	owner, taskID, runID := strings.TrimSpace(r.Header.Get("X-TuGantry-Principal")), strings.TrimSpace(r.Header.Get("X-TuGantry-Task-ID")), strings.TrimSpace(r.Header.Get("X-TuGantry-Run-ID"))
	if owner == "" || len(owner) > 256 || !taskAdminTaskIDPattern.MatchString(taskID) || !taskAdminTaskIDPattern.MatchString(runID) {
		writeJSON(w, 400, map[string]string{"error": "invalid_image_import"})
		return
	}
	task, err := s.resolveTask(r.Context(), owner, taskID)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	active, err := s.workspace.ActiveTaskRun(r.Context(), task.ID)
	if err != nil || active.RunID != runID {
		writeJSON(w, 409, map[string]string{"error": "invalid_integration_run"})
		return
	}
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	contentType = strings.ToLower(contentType)
	filename := strings.TrimSpace(r.URL.Query().Get("filename"))
	clean := filepath.ToSlash(filepath.Clean(filename))
	if !allowedImageLibraryTypes[contentType] || !validImageFilename(filename) || clean != filename || filepath.IsAbs(filename) || strings.HasPrefix(filename, "../") || strings.Contains(filename, "\\") {
		writeJSON(w, 400, map[string]string{"error": "invalid_image_path"})
		return
	}
	asset, ok := s.ingestImage(w, r, owner, filename, contentType)
	if ok {
		slog.InfoContext(r.Context(), "project image imported for semantic indexing", "resource_key", owner, "task_id", task.ID, "run_id", runID, "image_id", asset.ID, "size_bytes", asset.SizeBytes)
	}
}

func (s *Server) ingestImage(w http.ResponseWriter, r *http.Request, owner, filename, contentType string) (workspace.ImageAsset, bool) {
	if r.ContentLength <= 0 || r.ContentLength > imageMaxBytes {
		writeJSON(w, 413, map[string]string{"error": "invalid_image_size"})
		return workspace.ImageAsset{}, false
	}
	header := make([]byte, 16)
	read, err := io.ReadFull(r.Body, header)
	if err != nil || !validImageLibraryMagic(contentType, header[:read]) {
		writeJSON(w, 415, map[string]string{"error": "unsupported_image"})
		return workspace.ImageAsset{}, false
	}
	objectID := make([]byte, 16)
	if _, err = rand.Read(objectID); err != nil {
		writeJSON(w, 500, map[string]string{"error": "image_library_failed"})
		return workspace.ImageAsset{}, false
	}
	objectKey := "images/originals/" + hex.EncodeToString(objectID) + strings.ToLower(filepath.Ext(filename))
	hasher := sha256.New()
	reader := io.MultiReader(strings.NewReader(string(header[:read])), r.Body)
	if err = s.videoObjects.Put(r.Context(), objectKey, io.TeeReader(reader, hasher), r.ContentLength, contentType); err != nil {
		writeJSON(w, 502, map[string]string{"error": "image_upload_failed"})
		return workspace.ImageAsset{}, false
	}
	asset, created, err := s.workspace.CreateImageAsset(r.Context(), owner, filename, contentType, r.ContentLength, hex.EncodeToString(hasher.Sum(nil)), objectKey)
	if err != nil {
		delCtx, cancelDel := detachedWriteContext(r.Context())
		_ = s.videoObjects.Delete(delCtx, objectKey)
		cancelDel()
		writeJSON(w, 500, map[string]string{"error": "image_library_failed"})
		return workspace.ImageAsset{}, false
	}
	if !created {
		delCtx, cancelDel := detachedWriteContext(r.Context())
		_ = s.videoObjects.Delete(delCtx, objectKey)
		cancelDel()
		writeJSON(w, 200, imageAssetForAPI(asset))
		return asset, true
	}
	writeJSON(w, 202, imageAssetForAPI(asset))
	return asset, true
}

func validImageFilename(filename string) bool {
	return filename != "" && len(filename) <= 240 && filename != "." && !strings.ContainsAny(filename, "\x00\r\n")
}
func validImageLibraryMagic(contentType string, header []byte) bool {
	switch contentType {
	case "image/jpeg":
		return len(header) >= 3 && header[0] == 0xff && header[1] == 0xd8 && header[2] == 0xff
	case "image/png":
		return len(header) >= 8 && string(header[:8]) == "\x89PNG\r\n\x1a\n"
	case "image/webp":
		return len(header) >= 12 && string(header[:4]) == "RIFF" && string(header[8:12]) == "WEBP"
	}
	return false
}

func (s *Server) imageLibraryAgentOwner(w http.ResponseWriter, r *http.Request, input taskAdminInput) (string, bool) {
	if !s.imageAvailable(w) {
		return "", false
	}
	if _, err := s.resolveTask(r.Context(), input.Principal, input.TaskID); err != nil {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return "", false
	}
	return input.Principal, true
}
func (s *Server) imageLibraryListForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	owner, ok := s.imageLibraryAgentOwner(w, r, input)
	if !ok {
		return
	}
	assets, err := s.workspace.ListImageAssets(r.Context(), owner)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "image_library_failed"})
		return
	}
	writeJSON(w, 200, map[string]any{"images": imageAssetsForAPI(assets)})
}
func (s *Server) imageLibraryGetForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	owner, ok := s.imageLibraryAgentOwner(w, r, input)
	if !ok {
		return
	}
	if !taskAdminTaskIDPattern.MatchString(input.ImageID) {
		writeJSON(w, 400, map[string]string{"error": "invalid_image_id"})
		return
	}
	asset, err := s.workspace.ImageAsset(r.Context(), owner, input.ImageID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, 404, map[string]string{"error": "image_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "image_library_failed"})
		return
	}
	writeJSON(w, 200, map[string]any{"image": imageAssetForAPI(asset)})
}
func (s *Server) imageLibrarySearchForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	owner, ok := s.imageLibraryAgentOwner(w, r, input)
	if !ok {
		return
	}
	query := strings.TrimSpace(input.Query)
	if query == "" || len(query) > 4096 {
		writeJSON(w, 400, map[string]string{"error": "invalid_image_query"})
		return
	}
	embedding, err := s.imageAnalyzer.Embed(s.volcArkContext(r.Context(), owner), query)
	if err != nil {
		if errors.Is(err, videoindex.ErrNotAuthorized) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "ark_not_authorized"})
			return
		}
		writeJSON(w, 502, map[string]string{"error": "image_search_unavailable"})
		return
	}
	results, err := s.workspace.SearchImages(r.Context(), owner, query, embedding, 20)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "image_library_failed"})
		return
	}
	views := make([]imageSearchResultView, 0, len(results))
	for _, result := range results {
		views = append(views, imageSearchResultView{imageAssetView: imageAssetForAPI(result.ImageAsset), Score: result.Score})
	}
	writeJSON(w, 200, map[string]any{"results": views})
}

func (s *Server) StartImageJobs(ctx context.Context) {
	if !s.cfg.VideoLibraryEnabled || s.videoObjects == nil || s.imageAnalyzer == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			if err := s.processOneImageJob(ctx); err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, context.Canceled) {
				slog.WarnContext(ctx, "image index job failed", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}
func (s *Server) processOneImageJob(ctx context.Context) error {
	select {
	case s.mediaIndexSlots <- struct{}{}:
		defer func() { <-s.mediaIndexSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	job, err := s.workspace.ClaimImageJob(ctx, s.videoWorkerID, s.cfg.VideoIndexTimeout+5*time.Minute)
	if err != nil {
		return err
	}
	failImageJob := func(reason string, retryable bool) {
		failCtx, cancelFail := detachedWriteContext(ctx)
		_ = s.workspace.FailImageJob(failCtx, job, reason, retryable)
		cancelFail()
	}
	asset, err := s.workspace.ImageAsset(ctx, job.Owner, job.AssetID)
	if err != nil {
		failImageJob("asset_unavailable", false)
		return err
	}
	object, err := s.videoObjects.Open(ctx, asset.ObjectKey, nil)
	if err != nil {
		failImageJob("object_unavailable", true)
		return err
	}
	defer object.Body.Close()
	result, err := s.imageAnalyzer.AnalyzeImage(s.volcArkContext(ctx, job.Owner), object.Body, object.Size, asset.MIMEType, asset.Filename)
	if err != nil {
		if errors.Is(err, videoindex.ErrNotAuthorized) {
			failImageJob("ark_not_authorized", true)
			return err
		}
		failImageJob("analysis_failed", true)
		return err
	}
	if err = s.workspace.CompleteImageJob(ctx, job, result.Width, result.Height, result.Title, result.Summary, result.OCRText, result.Labels, result.VisualEmbedding, result.TextEmbedding, result.Confidence, result.SemanticGroup); err != nil {
		failImageJob("persist_failed", true)
		return err
	}
	return nil
}
