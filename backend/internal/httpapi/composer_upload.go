package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"tugantry/backend/internal/attachmentpolicy"
	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/runtime"
)

type uploadAdmissionKey struct{}

func (s *Server) admitAttachmentUpload(w http.ResponseWriter, r *http.Request, automation bool) (func(), bool) {
	if r.Context().Value(uploadAdmissionKey{}) == true {
		return func() {}, true
	}
	userKey := ""
	if p, ok := r.Context().Value(principalKey).(auth.Principal); ok {
		userKey = p.ResourceKey
	}
	release, ok := s.attachmentAdmission.acquire(userKey, automation)
	if !ok {
		attachmentError(w, 429, "attachment_busy")
		return nil, false
	}
	return release, true
}
func attachmentError(w http.ResponseWriter, status int, reason string) {
	attachmentErrorWithDetails(w, status, reason, nil)
}

func attachmentErrorWithDetails(w http.ResponseWriter, status int, reason string, imageDetails *imageValidationDetails) {
	body := map[string]any{"error": reason, "reason": reason}
	if reason == "model_image_input_unsupported" {
		body["supportedModelIds"] = taskImageModelIDs()
	}
	if reason == "attachment_busy" {
		w.Header().Set("Retry-After", "1")
	}
	if reason == "invalid_attachment_dimensions" {
		if imageDetails != nil {
			body["details"] = imageDetails
		} else {
			body["details"] = map[string]any{"maxPixels": attachmentpolicy.MaxImagePixels(), "maxDimension": attachmentpolicy.MaxImageDimension()}
		}
	}
	writeJSON(w, status, body)
}

func logRejectedImageAttachment(ctx context.Context, reason string, inputBytes int64, details *imageValidationDetails) {
	if details == nil {
		return
	}
	slog.WarnContext(ctx, "composer image attachment rejected",
		"event", "attachment_image_rejected",
		"reason", reason,
		"sub_reason", details.SubReason,
		"input_bytes", inputBytes,
		"width", details.Width,
		"height", details.Height,
		"pixels", details.Pixels,
		"max_pixels", details.MaxPixels,
		"max_dimension", details.MaxDimension,
		"decode_stage", details.DecodeStage,
		"decode_failed", details.DecodeFailed,
	)
}
func (s *Server) attachmentPolicy(ctx context.Context, owner string, ref runtime.TaskRef) runtime.AttachmentPolicy {
	reader, ok := s.agent.(runtime.AttachmentPolicyReader)
	if !ok {
		return runtime.LegacyAttachmentPolicy("legacy")
	}
	policy, err := reader.TaskAttachmentPolicy(ctx, owner, ref)
	if err != nil {
		return runtime.LegacyAttachmentPolicy("unconfirmed")
	}
	return policy
}

var uploadScratch struct {
	sync.Once
	directory string
	err       error
}

func newAttachmentSpool() (*os.File, error) {
	uploadScratch.Do(func() {
		parent := os.Getenv("TUGANTRY_UPLOAD_TMP_DIR")
		if parent != "" {
			if err := os.MkdirAll(parent, 0700); err != nil {
				uploadScratch.err = err
				return
			}
			// The configured volume belongs to this Backend replica. Only our
			// unpublished scratch directories are removed after a restart.
			entries, err := os.ReadDir(parent)
			if err != nil {
				uploadScratch.err = err
				return
			}
			for _, entry := range entries {
				if entry.IsDir() && strings.HasPrefix(entry.Name(), "tugantry-attachments-") {
					_ = os.RemoveAll(filepath.Join(parent, entry.Name()))
				}
			}
		}
		uploadScratch.directory, uploadScratch.err = os.MkdirTemp(parent, "tugantry-attachments-")
	})
	if uploadScratch.err != nil {
		return nil, uploadScratch.err
	}
	return os.CreateTemp(uploadScratch.directory, "pending-")
}
func removeAttachmentSpool(file *os.File) { _ = file.Close(); _ = os.Remove(file.Name()) }

func (s *Server) createTaskAttachment(w http.ResponseWriter, r *http.Request) {
	release, ok := s.admitAttachmentUpload(w, r, false)
	if !ok {
		return
	}
	defer release()
	// No discovery dependency for any pre-existing client/request. Enhanced
	// clients opt in, but the header never grants capacity without verification.
	if r.Header.Get("X-TuGantry-Attachment-Policy") != "2" {
		s.createLegacyTaskAttachment(w, r)
		return
	}
	p := r.Context().Value(principalKey).(auth.Principal)
	access, _, ref, ok := s.taskAttachmentAccess(w, r, p)
	if !ok {
		return
	}
	capability := s.attachmentPolicy(r.Context(), access.OwnerResource, ref)
	streamStore, supportsStream := s.agent.(runtime.AttachmentStreamStore)
	if capability.State != "enhanced" || !supportsStream {
		// Select the old validator/protocol before issuing any write. This is
		// not a retry: discovery failure must not break legacy-safe uploads.
		w.Header().Set("X-TuGantry-Attachment-Policy", "1")
		s.createLegacyTaskAttachment(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, attachmentpolicy.RequestBytes)
	reader, err := r.MultipartReader()
	if err != nil {
		attachmentError(w, 400, "invalid_attachment")
		return
	}
	part, err := reader.NextPart()
	if err != nil || part.FormName() != "file" || part.FileName() == "" {
		attachmentError(w, 400, "invalid_attachment")
		return
	}
	defer part.Close()
	name := part.FileName()
	spool, err := newAttachmentSpool()
	if err != nil {
		attachmentError(w, 503, "attachment_busy")
		return
	}
	defer removeAttachmentSpool(spool)
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(spool, hash), io.LimitReader(part, capability.Policy.DocumentBytes+1))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, 413, map[string]any{"error": "attachment_too_large", "reason": "attachment_too_large", "details": map[string]any{"limit": capability.Policy.DocumentBytes, "observed": size, "unit": "bytes"}})
			return
		}
		attachmentError(w, 400, "invalid_attachment")
		return
	}
	if size == 0 {
		attachmentError(w, 400, "attachment_empty")
		return
	}
	if size > capability.Policy.DocumentBytes {
		writeJSON(w, 413, map[string]any{"error": "attachment_too_large", "reason": "attachment_too_large", "details": map[string]any{"limit": capability.Policy.DocumentBytes, "observed": size, "unit": "bytes"}})
		return
	}
	if _, err = reader.NextPart(); err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSON(w, 413, map[string]any{"error": "attachment_too_large", "reason": "attachment_too_large", "details": map[string]any{"limit": capability.Policy.DocumentBytes, "observed": size, "unit": "bytes"}})
			return
		}
		attachmentError(w, 400, "invalid_attachment")
		return
	}
	var metadata runtime.Attachment
	var reason string
	var imageDetails *imageValidationDetails
	if _, document := composerFileTypes[strings.ToLower(filepath.Ext(name))]; document {
		metadata, reason = validateComposerDocument(spool, name, size)
		if reason == "" {
			metadata.SHA256 = hex.EncodeToString(hash.Sum(nil))
		}
	} else {
		if size > capability.Policy.ImageBytes {
			writeJSON(w, 413, map[string]any{"error": "attachment_too_large", "reason": "attachment_too_large", "details": map[string]any{"limit": capability.Policy.ImageBytes, "observed": size, "unit": "bytes"}})
			return
		}
		select {
		case s.attachmentImageSlots <- struct{}{}:
		case <-r.Context().Done():
			return
		}
		func() {
			defer func() { <-s.attachmentImageSlots }()
			_, _ = spool.Seek(0, io.SeekStart)
			data, readErr := io.ReadAll(io.LimitReader(spool, capability.Policy.ImageBytes+1))
			if readErr != nil {
				reason = "invalid_attachment"
				return
			}
			metadata, data, reason, imageDetails = sanitizeImageAttachmentDetailed(name, data, int(capability.Policy.ImageBytes), capability.Policy.ImagePixels, capability.Policy.ImageDimension)
			if reason == "" {
				metadata.Name = safeComposerName(name)
				sum := sha256.Sum256(data)
				metadata.SHA256 = hex.EncodeToString(sum[:])
				if spool.Truncate(0) != nil {
					reason = "attachment_busy"
					return
				}
				_, _ = spool.Seek(0, io.SeekStart)
				if _, writeErr := spool.Write(data); writeErr != nil {
					reason = "attachment_busy"
				}
			}
		}()
	}
	if reason != "" {
		logRejectedImageAttachment(r.Context(), reason, size, imageDetails)
		attachmentErrorWithDetails(w, 400, reason, imageDetails)
		return
	}
	_, _ = spool.Seek(0, io.SeekStart)
	attachment, err := streamStore.CreateTaskAttachmentStream(r.Context(), access.OwnerResource, ref, metadata, spool, capability)
	if err != nil {
		if errors.Is(err, runtime.ErrWorkspaceDiskFull) {
			attachmentError(w, http.StatusInsufficientStorage, "workspace_disk_full")
			return
		}
		attachmentError(w, 503, "attachment_upload_failed")
		return
	}
	attachment.URL = taskAttachmentURL(access.Task.ID, attachment.ID)
	if strings.HasPrefix(r.URL.Path, "/api/v1/automation/") {
		attachment.URL = automationTaskAttachmentURL(access.Task.ID, attachment.ID)
	}
	writeJSON(w, 201, attachment)
}

func (s *Server) loadTaskAttachments(ctx context.Context, owner string, ref *runtime.TaskRef, ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	if len(ids) > attachmentpolicy.MaxCount() {
		return "attachment_count_exceeded"
	}
	store, ok := s.agent.(runtime.TaskAttachmentStore)
	if !ok {
		return "attachments_unavailable"
	}
	seen := make(map[string]bool)
	var files []attachmentpolicy.File
	var attachments []runtime.Attachment
	for _, id := range ids {
		if !attachmentIDPattern.MatchString(id) || seen[id] {
			return "invalid_attachment"
		}
		seen[id] = true
		content, err := store.TaskAttachment(ctx, owner, *ref, id, false)
		if err != nil {
			return "attachment_not_found"
		}
		image := content.MIMEType == "image/png" || content.MIMEType == "image/jpeg"
		if image && !modelSupportsTaskImages(ref.ModelID) {
			return "model_image_input_unsupported"
		}
		if !image && !composerFileMIME(content.MIMEType) {
			return "unsupported_attachment_type"
		}
		files = append(files, attachmentpolicy.File{Size: content.Size, Image: image, ExpandedFormat: content.FormatVersion >= 2})
		attachments = append(attachments, content.Attachment)
	}
	// Legacy-safe turns do not wait for, or fail on, capability discovery.
	if attachmentpolicy.Validate(files, attachmentpolicy.Legacy()) != "" {
		policy := s.attachmentPolicy(ctx, owner, *ref)
		if policy.State != "enhanced" {
			return "attachment_policy_unconfirmed"
		}
		if reason := attachmentpolicy.Validate(files, policy.Policy); reason != "" {
			return reason
		}
	}
	ref.Attachments = attachments
	return ""
}

func (s *Server) streamTaskAttachment(w http.ResponseWriter, r *http.Request, store runtime.AttachmentStreamStore, owner string, ref runtime.TaskRef, id string) {
	metadata, body, err := store.OpenTaskAttachment(r.Context(), owner, ref, id)
	if err != nil {
		attachmentError(w, 404, "attachment_not_found")
		return
	}
	defer body.Close()
	if metadata.Size <= 0 || metadata.Size > attachmentpolicy.MaxDocumentBytes() || (!composerFileMIME(metadata.MIMEType) && metadata.MIMEType != "image/png" && metadata.MIMEType != "image/jpeg") {
		attachmentError(w, 404, "attachment_not_found")
		return
	}
	w.Header().Set("Content-Type", metadata.MIMEType)
	w.Header().Set("Content-Disposition", composerDisposition(metadata.Name))
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if metadata.MIMEType == "image/png" || metadata.MIMEType == "image/jpeg" {
		w.Header().Set("Content-Disposition", `inline; filename="`+id+`"`)
	}
	w.WriteHeader(http.StatusOK)
	if _, err := io.CopyN(w, body, metadata.Size); err != nil && !errors.Is(err, context.Canceled) {
		return
	}
}

type attachmentSubmissionError struct{ reason string }

func (e *attachmentSubmissionError) Error() string { return e.reason }
