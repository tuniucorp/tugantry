package httpapi

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/objectstore"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func (s *Server) SetObjectStore(store objectstore.Store) {
	if s != nil {
		s.objectStore = store
	}
}

func (s *Server) listTaskArtifacts(w http.ResponseWriter, r *http.Request) {
	p := r.Context().Value(principalKey).(auth.Principal)
	access, err := s.accessibleTask(r.Context(), p, strings.TrimSpace(r.PathValue("taskID")))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
		return
	}
	items, err := s.workspace.ListTaskArtifacts(r.Context(), access.OwnerResource, access.Task.ID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "artifacts_unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":   s.objectStore != nil,
		"artifacts": items,
	})
}

func (s *Server) uploadTaskArtifact(w http.ResponseWriter, r *http.Request) {
	if s.objectStore == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "object_storage_not_configured"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	access, err := s.accessibleTask(r.Context(), p, strings.TrimSpace(r.PathValue("taskID")))
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "workspace_unavailable"})
		return
	}

	maxBytes := s.cfg.ObjectStorageMaxBytes
	if maxBytes <= 0 {
		maxBytes = 50 << 20
	}
	filename := sanitizeArtifactFilename(r.URL.Query().Get("filename"))
	contentType := strings.TrimSpace(r.Header.Get("Content-Type"))
	var payload []byte
	if strings.HasPrefix(strings.ToLower(contentType), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes+1<<20)
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_multipart_upload"})
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing_file"})
			return
		}
		defer file.Close()
		if filename == "" && hdr != nil {
			filename = sanitizeArtifactFilename(hdr.Filename)
		}
		if hdr != nil && hdr.Header.Get("Content-Type") != "" {
			contentType = strings.TrimSpace(hdr.Header.Get("Content-Type"))
		} else {
			contentType = "application/octet-stream"
		}
		payload, err = readBoundedArtifactBytes(file, maxBytes)
		if err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "artifact_too_large"})
			return
		}
	} else {
		payload, err = readBoundedArtifactBytes(r.Body, maxBytes)
		if err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "artifact_too_large"})
			return
		}
		if contentType == "" {
			contentType = "application/octet-stream"
		}
	}
	if filename == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_filename"})
		return
	}
	if mediaType, _, parseErr := mime.ParseMediaType(contentType); parseErr == nil && mediaType != "" {
		contentType = mediaType
	} else {
		contentType = "application/octet-stream"
	}

	artifactID := randomArtifactID()
	storageKey, err := objectstore.OwnerScopedKey(access.OwnerResource, access.Task.ID, artifactID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_artifact_scope"})
		return
	}
	sum := sha256.Sum256(payload)
	if err := s.objectStore.Put(r.Context(), storageKey, bytes.NewReader(payload), int64(len(payload)), contentType); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "object_storage_write_failed"})
		return
	}
	created, err := s.workspace.CreateTaskArtifact(r.Context(), workspace.TaskArtifact{
		ID:          artifactID,
		Owner:       access.OwnerResource,
		TaskID:      access.Task.ID,
		Filename:    filename,
		ContentType: contentType,
		SizeBytes:   int64(len(payload)),
		SHA256:      hex.EncodeToString(sum[:]),
		StorageKey:  storageKey,
	})
	if err != nil {
		_ = s.objectStore.Delete(r.Context(), storageKey)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "artifact_metadata_failed"})
		return
	}

	resp := map[string]any{"artifact": created}
	if syncFlag := strings.TrimSpace(r.URL.Query().Get("syncWorkspace")); syncFlag == "1" || strings.EqualFold(syncFlag, "true") {
		if attStore, ok := s.agent.(runtime.TaskAttachmentStore); ok {
			if meta, cleanBytes, reason := sanitizeComposerAttachment(filename, payload); reason == "" {
				ref := runtime.TaskRef{
					ProjectKey:    access.Task.ProjectKey,
					Key:           access.Task.Key,
					LegacyID:      access.Task.ID,
					Engine:        access.Task.Engine,
					OwnerUsername: access.OwnerUsername,
				}
				if staged, stageErr := attStore.CreateTaskAttachment(r.Context(), access.OwnerResource, ref, meta, cleanBytes); stageErr == nil {
					staged.URL = taskAttachmentURL(access.Task.ID, staged.ID)
					resp["workspaceSynced"] = true
					resp["workspaceAttachment"] = staged
				} else {
					resp["workspaceSynced"] = false
				}
			} else {
				resp["workspaceSynced"] = false
			}
		}
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) downloadTaskArtifact(w http.ResponseWriter, r *http.Request) {
	if s.objectStore == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "object_storage_not_configured"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	artifactID := strings.TrimSpace(r.PathValue("artifactID"))
	art, ok, err := s.workspace.GetTaskArtifactByID(r.Context(), artifactID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "artifacts_unavailable"})
		return
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "artifact_not_found"})
		return
	}
	access, accessErr := s.accessibleTask(r.Context(), p, art.TaskID)
	if accessErr != nil || access.OwnerResource != art.Owner {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "artifact_not_found"})
		return
	}

	var requested *objectstore.ByteRange
	if rawRange := strings.TrimSpace(r.Header.Get("Range")); rawRange != "" {
		parsed, valid := parseSingleByteRange(rawRange, art.SizeBytes)
		if !valid {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", art.SizeBytes))
			writeJSON(w, http.StatusRequestedRangeNotSatisfiable, map[string]string{"error": "invalid_range"})
			return
		}
		requested = parsed
	}

	obj, err := s.objectStore.Open(r.Context(), art.StorageKey, requested)
	if err != nil {
		if errors.Is(err, objectstore.ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "artifact_not_found"})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "object_storage_read_failed"})
		return
	}
	defer obj.Body.Close()

	ct := art.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": art.Filename}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Accept-Ranges", "bytes")
	if obj.Size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(obj.Size, 10))
	}
	if obj.Range != nil {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", obj.Range.Start, obj.Range.End, obj.TotalSize))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	_, _ = io.Copy(w, obj.Body)
}

func (s *Server) deleteTaskArtifact(w http.ResponseWriter, r *http.Request) {
	if s.objectStore == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "object_storage_not_configured"})
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	artifactID := strings.TrimSpace(r.PathValue("artifactID"))
	art, ok, err := s.workspace.GetTaskArtifactByID(r.Context(), artifactID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "artifacts_unavailable"})
		return
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "artifact_not_found"})
		return
	}
	access, accessErr := s.accessibleTask(r.Context(), p, art.TaskID)
	if accessErr != nil || access.OwnerResource != art.Owner {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "artifact_not_found"})
		return
	}
	if err := s.objectStore.Delete(r.Context(), art.StorageKey); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "object_storage_delete_failed"})
		return
	}
	if _, err := s.workspace.DeleteTaskArtifactForOwner(r.Context(), art.Owner, artifactID); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "artifact_metadata_failed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": artifactID})
}

func sanitizeArtifactFilename(raw string) string {
	name := strings.TrimSpace(raw)
	if name == "" {
		return ""
	}
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	if name == "" || name == "." || name == ".." || len(name) > 180 {
		return ""
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '/' {
			return ""
		}
	}
	return name
}

func readBoundedArtifactBytes(r io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errors.New("payload exceeds limit")
	}
	return data, nil
}

func parseSingleByteRange(raw string, totalSize int64) (*objectstore.ByteRange, bool) {
	if totalSize <= 0 || !strings.HasPrefix(raw, "bytes=") {
		return nil, false
	}
	spec := strings.TrimSpace(strings.TrimPrefix(raw, "bytes="))
	if strings.Contains(spec, ",") {
		return nil, false
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return nil, false
	}
	if parts[0] == "" {
		suffix, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || suffix <= 0 {
			return nil, false
		}
		start := totalSize - suffix
		if start < 0 {
			start = 0
		}
		return &objectstore.ByteRange{Start: start, End: totalSize - 1}, true
	}
	start, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || start < 0 || start >= totalSize {
		return nil, false
	}
	end := totalSize - 1
	if parts[1] != "" {
		parsedEnd, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || parsedEnd < start {
			return nil, false
		}
		if parsedEnd < end {
			end = parsedEnd
		}
	}
	return &objectstore.ByteRange{Start: start, End: end}, true
}

func randomArtifactID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
