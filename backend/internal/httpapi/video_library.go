package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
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
	"tugantry/backend/internal/videoobjects"
	"tugantry/backend/internal/workspace"
)

var allowedVideoTypes = map[string]bool{
	"video/mp4": true, "video/quicktime": true, "video/webm": true,
}

type videoAssetView struct {
	ID              string `json:"id"`
	Filename        string `json:"filename"`
	MIMEType        string `json:"mimeType"`
	SizeBytes       int64  `json:"sizeBytes"`
	SHA256          string `json:"sha256,omitempty"`
	DurationMS      int64  `json:"durationMs"`
	Width           int    `json:"width"`
	Height          int    `json:"height"`
	Status          string `json:"status"`
	PipelineVersion string `json:"pipelineVersion"`
	ErrorCode       string `json:"errorCode,omitempty"`
	ContentPath     string `json:"contentPath"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt       string `json:"updatedAt"`
}

type videoSearchResultView struct {
	workspace.VideoSegment
	Filename    string  `json:"filename"`
	ContentPath string  `json:"contentPath"`
	Score       float64 `json:"score"`
}

func videoAssetForAPI(asset workspace.VideoAsset) videoAssetView {
	return videoAssetView{
		ID: asset.ID, Filename: filepath.Base(filepath.ToSlash(asset.Filename)), MIMEType: asset.MIMEType,
		SizeBytes: asset.SizeBytes, SHA256: asset.SHA256, DurationMS: asset.DurationMS, Width: asset.Width,
		Height: asset.Height, Status: asset.Status, PipelineVersion: asset.PipelineVersion,
		ErrorCode: asset.ErrorCode, ContentPath: videoContentPath(asset.ID), CreatedAt: asset.CreatedAt,
		UpdatedAt: asset.UpdatedAt,
	}
}

func videoAssetsForAPI(assets []workspace.VideoAsset) []videoAssetView {
	result := make([]videoAssetView, 0, len(assets))
	for _, asset := range assets {
		result = append(result, videoAssetForAPI(asset))
	}
	return result
}

func videoSearchResultsForAPI(results []workspace.VideoSearchResult) []videoSearchResultView {
	views := make([]videoSearchResultView, 0, len(results))
	for _, result := range results {
		views = append(views, videoSearchResultView{
			VideoSegment: result.VideoSegment,
			Filename:     filepath.Base(filepath.ToSlash(result.Filename)),
			ContentPath:  videoContentPath(result.AssetID),
			Score:        result.Score,
		})
	}
	return views
}

func videoContentPath(videoID string) string {
	return "/api/v1/videos/" + videoID + "/content"
}

func (s *Server) videoLibraryStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": s.cfg.VideoLibraryEnabled && s.videoObjects != nil && s.videoAnalyzer != nil && s.videoSpeech != nil})
}

func (s *Server) recognizeVideoAudio(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if len(token) != len(s.cfg.VideoIndexWorkerToken) || subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.VideoIndexWorkerToken)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !s.cfg.VideoLibraryEnabled || s.videoSpeech == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "video_asr_unavailable"})
		return
	}
	if r.ContentLength <= 0 || r.ContentLength > 100<<20 || r.Header.Get("Content-Type") != "audio/mpeg" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_audio"})
		return
	}
	result, err := s.videoSpeech.Recognize(r.Context(), io.LimitReader(r.Body, r.ContentLength), r.ContentLength, "mp3")
	if err != nil {
		slog.WarnContext(r.Context(), "video audio recognition failed", "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "video_asr_failed"})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) listVideos(w http.ResponseWriter, r *http.Request) {
	if !s.videoAvailable(w) {
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	assets, err := s.workspace.ListVideoAssets(r.Context(), owner)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"videos": videoAssetsForAPI(assets)})
}

func (s *Server) videoLibraryAgentOwner(w http.ResponseWriter, r *http.Request, input taskAdminInput) (string, bool) {
	if !s.videoAvailable(w) {
		return "", false
	}
	if _, err := s.resolveTask(r.Context(), input.Principal, input.TaskID); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return "", false
	}
	return input.Principal, true
}

func (s *Server) videoLibraryListForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	owner, ok := s.videoLibraryAgentOwner(w, r, input)
	if !ok {
		return
	}
	assets, err := s.workspace.ListVideoAssets(r.Context(), owner)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"videos": videoAssetsForAPI(assets)})
}

func (s *Server) videoLibraryGetForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	owner, ok := s.videoLibraryAgentOwner(w, r, input)
	if !ok {
		return
	}
	videoID := strings.TrimSpace(input.VideoID)
	if !taskAdminTaskIDPattern.MatchString(videoID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_video_id"})
		return
	}
	asset, err := s.workspace.VideoAsset(r.Context(), owner, videoID)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "video_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return
	}
	segments, err := s.workspace.VideoSegments(r.Context(), owner, videoID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"video": videoAssetForAPI(asset), "segments": segments})
}

func (s *Server) videoLibrarySearchForAgent(w http.ResponseWriter, r *http.Request, input taskAdminInput) {
	owner, ok := s.videoLibraryAgentOwner(w, r, input)
	if !ok {
		return
	}
	query := strings.TrimSpace(input.Query)
	if query == "" || len(query) > 4096 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_video_query"})
		return
	}
	embedding, err := s.videoAnalyzer.Embed(s.volcArkContext(r.Context(), owner), query)
	if err != nil {
		if errors.Is(err, videoindex.ErrNotAuthorized) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "ark_not_authorized"})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "video_search_unavailable"})
		return
	}
	results, err := s.workspace.SearchVideoSegments(r.Context(), owner, query, embedding, 20)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": videoSearchResultsForAPI(results)})
}

func (s *Server) getVideo(w http.ResponseWriter, r *http.Request) {
	if !s.videoAvailable(w) {
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	asset, err := s.workspace.VideoAsset(r.Context(), owner, r.PathValue("videoID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "video_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return
	}
	writeJSON(w, http.StatusOK, videoAssetForAPI(asset))
}

func (s *Server) createVideo(w http.ResponseWriter, r *http.Request) {
	if !s.videoAvailable(w) {
		return
	}
	if r.ContentLength <= 0 || r.ContentLength > s.cfg.VideoMaxBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "invalid_video_size"})
		return
	}
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	contentType = strings.ToLower(contentType)
	filename := strings.TrimSpace(r.URL.Query().Get("filename"))
	if !allowedVideoTypes[contentType] || filename == "" || len(filename) > 240 || filepath.Base(filename) != filename || strings.ContainsAny(filename, "\x00\r\n") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_video"})
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	s.ingestVideo(w, r, owner, filename, contentType)
}

func (s *Server) importProjectVideo(w http.ResponseWriter, r *http.Request) {
	if !s.authenticateTaskAdminRuntime(r, strings.TrimSpace(r.Header.Get("X-TuGantry-Principal"))) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if !s.videoAvailable(w) {
		return
	}
	owner := strings.TrimSpace(r.Header.Get("X-TuGantry-Principal"))
	taskID := strings.TrimSpace(r.Header.Get("X-TuGantry-Task-ID"))
	runID := strings.TrimSpace(r.Header.Get("X-TuGantry-Run-ID"))
	if owner == "" || len(owner) > 256 || !taskAdminTaskIDPattern.MatchString(taskID) || !taskAdminTaskIDPattern.MatchString(runID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_video_import"})
		return
	}
	task, err := s.resolveTask(r.Context(), owner, taskID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	active, err := s.workspace.ActiveTaskRun(r.Context(), task.ID)
	if err != nil || active.RunID != runID {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "invalid_integration_run"})
		return
	}
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	contentType = strings.ToLower(contentType)
	filename := strings.TrimSpace(r.URL.Query().Get("filename"))
	cleanFilename := filepath.ToSlash(filepath.Clean(filename))
	if !allowedVideoTypes[contentType] || filename == "" || len(filename) > 240 || cleanFilename != filename || filepath.IsAbs(filename) || filename == "." || strings.HasPrefix(filename, "../") || strings.ContainsAny(filename, "\x00\r\n\\") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_video_path"})
		return
	}
	asset, ok := s.ingestVideo(w, r, owner, filename, contentType)
	if ok {
		slog.InfoContext(r.Context(), "project video imported for semantic indexing", "resource_key", owner, "task_id", task.ID, "run_id", runID, "video_id", asset.ID, "size_bytes", asset.SizeBytes)
	}
}

func (s *Server) ingestVideo(w http.ResponseWriter, r *http.Request, owner, filename, contentType string) (workspace.VideoAsset, bool) {
	if r.ContentLength <= 0 || r.ContentLength > s.cfg.VideoMaxBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "invalid_video_size"})
		return workspace.VideoAsset{}, false
	}
	buffer := make([]byte, 16)
	read, err := io.ReadFull(r.Body, buffer)
	if err != nil || !validVideoMagic(contentType, buffer[:read]) {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "unsupported_video"})
		return workspace.VideoAsset{}, false
	}
	objectID := make([]byte, 16)
	if _, err = rand.Read(objectID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return workspace.VideoAsset{}, false
	}
	objectKey := "originals/" + hex.EncodeToString(objectID) + strings.ToLower(filepath.Ext(filename))
	hasher := sha256.New()
	reader := io.MultiReader(strings.NewReader(string(buffer[:read])), r.Body)
	if err = s.videoObjects.Put(r.Context(), objectKey, io.TeeReader(reader, hasher), r.ContentLength, contentType); err != nil {
		slog.WarnContext(r.Context(), "video object upload failed", "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "video_upload_failed"})
		return workspace.VideoAsset{}, false
	}
	asset, created, err := s.workspace.CreateVideoAsset(r.Context(), owner, filename, contentType, r.ContentLength, hex.EncodeToString(hasher.Sum(nil)), objectKey)
	if err != nil {
		delCtx, cancelDel := detachedWriteContext(r.Context())
		_ = s.videoObjects.Delete(delCtx, objectKey)
		cancelDel()
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return workspace.VideoAsset{}, false
	}
	if !created {
		delCtx, cancelDel := detachedWriteContext(r.Context())
		_ = s.videoObjects.Delete(delCtx, objectKey)
		cancelDel()
		writeJSON(w, http.StatusOK, videoAssetForAPI(asset))
		return asset, true
	}
	writeJSON(w, http.StatusAccepted, videoAssetForAPI(asset))
	return asset, true
}

func (s *Server) videoSegments(w http.ResponseWriter, r *http.Request) {
	if !s.videoAvailable(w) {
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	if _, err := s.workspace.VideoAsset(r.Context(), owner, r.PathValue("videoID")); errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "video_not_found"})
		return
	} else if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return
	}
	segments, err := s.workspace.VideoSegments(r.Context(), owner, r.PathValue("videoID"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"segments": segments})
}

func (s *Server) searchVideos(w http.ResponseWriter, r *http.Request) {
	if !s.videoAvailable(w) {
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" || len(query) > 4096 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_video_query"})
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	embedding, err := s.videoAnalyzer.Embed(s.volcArkContext(r.Context(), owner), query)
	if err != nil {
		if errors.Is(err, videoindex.ErrNotAuthorized) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "ark_not_authorized"})
			return
		}
		slog.WarnContext(r.Context(), "video search embedding failed", "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "video_search_unavailable"})
		return
	}
	results, err := s.workspace.SearchVideoSegments(r.Context(), owner, query, embedding, 20)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) videoContent(w http.ResponseWriter, r *http.Request) {
	if !s.videoAvailable(w) {
		return
	}
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	asset, err := s.workspace.VideoAsset(r.Context(), owner, r.PathValue("videoID"))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "video_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "video_library_failed"})
		return
	}
	requested, err := parseSingleRange(r.Header.Get("Range"), asset.SizeBytes)
	if err != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", asset.SizeBytes))
		writeJSON(w, http.StatusRequestedRangeNotSatisfiable, map[string]string{"error": "invalid_range"})
		return
	}
	object, err := s.videoObjects.Open(r.Context(), asset.ObjectKey, requested)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "video_content_unavailable"})
		return
	}
	defer object.Body.Close()
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", asset.MIMEType)
	w.Header().Set("Content-Length", strconv.FormatInt(object.Size, 10))
	w.Header().Set("Content-Disposition", "inline")
	status := http.StatusOK
	if object.Range != nil {
		status = http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", object.Range.Start, object.Range.End, object.TotalSize))
	}
	w.WriteHeader(status)
	_, _ = copyMediaStream(w, object.Body)
}

func (s *Server) videoAvailable(w http.ResponseWriter) bool {
	if !s.cfg.VideoLibraryEnabled || s.videoObjects == nil || s.videoAnalyzer == nil || s.videoSpeech == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "video_library_unavailable"})
		return false
	}
	return true
}

func validVideoMagic(contentType string, header []byte) bool {
	if contentType == "video/webm" {
		return len(header) >= 4 && header[0] == 0x1a && header[1] == 0x45 && header[2] == 0xdf && header[3] == 0xa3
	}
	return len(header) >= 12 && string(header[4:8]) == "ftyp"
}

func parseSingleRange(header string, size int64) (*videoobjects.ByteRange, error) {
	if header == "" {
		return nil, nil
	}
	if !strings.HasPrefix(header, "bytes=") || strings.Contains(header, ",") || size <= 0 {
		return nil, errors.New("invalid range")
	}
	parts := strings.Split(strings.TrimPrefix(header, "bytes="), "-")
	if len(parts) != 2 {
		return nil, errors.New("unsupported range")
	}
	if parts[0] == "" {
		suffix, parseErr := strconv.ParseInt(parts[1], 10, 64)
		if parseErr != nil || suffix <= 0 {
			return nil, errors.New("invalid range")
		}
		return &videoobjects.ByteRange{Start: max(0, size-suffix), End: size - 1}, nil
	}
	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || start < 0 || start >= size {
		return nil, errors.New("invalid range")
	}
	end := size - 1
	if parts[1] != "" {
		end, err = strconv.ParseInt(parts[1], 10, 64)
		if err != nil || end < start {
			return nil, errors.New("invalid range")
		}
		end = min(end, size-1)
	}
	return &videoobjects.ByteRange{Start: start, End: end}, nil
}

func (s *Server) StartVideoJobs(ctx context.Context) {
	if !s.cfg.VideoLibraryEnabled || s.videoObjects == nil || s.videoAnalyzer == nil || s.videoSpeech == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			if err := s.processOneVideoJob(ctx); err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, context.Canceled) {
				slog.WarnContext(ctx, "video index job failed", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Server) processOneVideoJob(ctx context.Context) error {
	select {
	case s.mediaIndexSlots <- struct{}{}:
		defer func() { <-s.mediaIndexSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	job, err := s.workspace.ClaimVideoJob(ctx, s.videoWorkerID, s.cfg.VideoIndexTimeout+5*time.Minute)
	if err != nil {
		return err
	}
	failVideoJob := func(reason string, retryable bool) {
		failCtx, cancelFail := detachedWriteContext(ctx)
		_ = s.workspace.FailVideoJob(failCtx, job, reason, retryable)
		cancelFail()
	}
	asset, err := s.workspace.VideoAsset(ctx, job.Owner, job.AssetID)
	if err != nil {
		failVideoJob("asset_unavailable", false)
		return err
	}
	object, err := s.videoObjects.Open(ctx, asset.ObjectKey, nil)
	if err != nil {
		failVideoJob("object_unavailable", true)
		return err
	}
	defer object.Body.Close()
	result, err := s.videoAnalyzer.Analyze(s.volcArkContext(ctx, job.Owner), object.Body, object.Size, asset.MIMEType, asset.Filename)
	if err != nil {
		if errors.Is(err, videoindex.ErrNotAuthorized) {
			failVideoJob("ark_not_authorized", true)
			return err
		}
		failVideoJob("analysis_failed", true)
		return err
	}
	segments := make([]workspace.VideoSegment, len(result.Segments))
	for index, segment := range result.Segments {
		segments[index] = workspace.VideoSegment{StartMS: segment.StartMS, EndMS: segment.EndMS, Title: segment.Title, Summary: segment.Summary, Transcript: segment.Transcript, OCRText: segment.OCRText, Labels: segment.Labels, VisualEmbedding: segment.VisualEmbedding, TextEmbedding: segment.TextEmbedding, Confidence: segment.Confidence, SemanticGroup: segment.SemanticGroup}
	}
	if err = s.workspace.CompleteVideoJob(ctx, job, result.DurationMS, result.Width, result.Height, segments); err != nil {
		failVideoJob("persist_failed", true)
		return err
	}
	return nil
}
