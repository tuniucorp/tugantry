package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/personalskillpolicy"
	"tugantry/backend/internal/runtime"
)

var transferableSkillName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

type skillImportPolicy struct {
	Available bool                        `json:"available"`
	Version   int                         `json:"version,omitempty"`
	Limits    *personalskillpolicy.Policy `json:"limits,omitempty"`
	Fields    []string                    `json:"fields,omitempty"`
}

func (s *Server) effectiveSkillPolicy(ctx context.Context, owner string) (personalskillpolicy.Policy, error) {
	if reader, ok := s.agent.(runtime.PersonalSkillPolicyReader); ok {
		return reader.PersonalSkillTransferPolicy(ctx, owner)
	}
	return personalskillpolicy.Legacy(), nil
}
func (s *Server) personalSkillImportPolicy(ctx context.Context, owner string) skillImportPolicy {
	if _, ok := s.agent.(runtime.PersonalSkillTransferer); !ok {
		return skillImportPolicy{}
	}
	policy, err := s.effectiveSkillPolicy(ctx, owner)
	if err != nil {
		return skillImportPolicy{}
	}
	return skillImportPolicy{Available: true, Version: policy.Version, Limits: &policy, Fields: policy.Fields}
}

func decodeSkillZIPWithPolicy(data []byte, policy personalskillpolicy.Policy) ([]runtime.SkillPackageFile, error) {
	if len(data) > policy.ZIPBytes {
		return nil, personalskillpolicy.Limit("zip_too_large", "ZIP", policy.ZIPBytes, len(data), "bytes", false)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, personalskillpolicy.Invalid("invalid_zip")
	}
	if len(z.File) > policy.ArchiveEntries {
		return nil, personalskillpolicy.Limit("too_many_entries", "archiveEntries", policy.ArchiveEntries, len(z.File), "count", false)
	}
	prefix := ""
	roots := 0
	for _, f := range z.File {
		if !f.FileInfo().IsDir() && path.Base(f.Name) == "SKILL.md" {
			roots++
			prefix = strings.TrimSuffix(f.Name, "SKILL.md")
		}
	}
	if roots == 0 {
		return nil, personalskillpolicy.Invalid("missing_document")
	}
	if roots != 1 || strings.Count(strings.TrimSuffix(prefix, "/"), "/") > 0 {
		return nil, personalskillpolicy.Invalid("multiple_roots")
	}
	files := []runtime.SkillPackageFile{}
	paths := []string{}
	total := 0
	for _, f := range z.File {
		rawName := strings.TrimSuffix(f.Name, "/")
		if !personalskillpolicy.SafePath(rawName) {
			return nil, personalskillpolicy.Invalid("unsafe_path")
		}
		if policy.Version == 1 {
			if err := personalskillpolicy.ValidatePath(rawName, policy); err != nil {
				return nil, err
			}
		}
		if f.Mode().Type() != 0 && !f.FileInfo().IsDir() {
			return nil, personalskillpolicy.Invalid("unsafe_file_type")
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if !strings.HasPrefix(f.Name, prefix) {
			return nil, personalskillpolicy.Invalid("multiple_roots")
		}
		name := strings.TrimPrefix(f.Name, prefix)
		paths = append(paths, name)
		if err := personalskillpolicy.ValidatePaths(paths, policy); err != nil {
			return nil, err
		}
		if f.UncompressedSize64 > uint64(policy.ContentBytes-total) {
			return nil, personalskillpolicy.Limit("content_too_large", "content", policy.ContentBytes, policy.ContentBytes+1, "bytes", true)
		}
		if name == "SKILL.md" && f.UncompressedSize64 > uint64(policy.DocumentBytes) {
			return nil, personalskillpolicy.Limit("document_too_large", "SKILL.md", policy.DocumentBytes, policy.DocumentBytes+1, "bytes", true)
		}
		reader, err := f.Open()
		if err != nil {
			return nil, personalskillpolicy.Invalid("invalid_zip")
		}
		max := policy.ContentBytes - total
		if name == "SKILL.md" {
			max = min(max, policy.DocumentBytes)
		}
		body, err := io.ReadAll(io.LimitReader(reader, int64(max)+1))
		reader.Close()
		if len(body) > max {
			if name == "SKILL.md" && max == policy.DocumentBytes {
				return nil, personalskillpolicy.Limit("document_too_large", "SKILL.md", policy.DocumentBytes, len(body), "bytes", true)
			}
			return nil, personalskillpolicy.Limit("content_too_large", "content", policy.ContentBytes, total+len(body), "bytes", true)
		}
		if err != nil {
			return nil, personalskillpolicy.Invalid("invalid_zip")
		}
		total += len(body)
		files = append(files, runtime.SkillPackageFile{Path: name, Data: body})
	}
	return files, nil
}

func skillFailure(w http.ResponseWriter, r *http.Request, f *personalskillpolicy.Failure, version int) {
	status := http.StatusBadRequest
	switch f.ErrorCode {
	case "skill_package_too_large":
		status = 413
	case "runtime_busy", "skill_already_exists", "skill_changed":
		status = 409
	case "skill_not_found":
		status = 404
	case "skill_transfer_busy":
		status = 429
	case "skill_policy_unavailable", "skill_transfer_unavailable", "skill_policy_unsupported":
		status = 503
	case "skill_transfer_failed":
		status = 502
	}
	fields := []any{"operation", r.Method, "reason", f.Reason, "policy_version", version}
	if f.Details != nil {
		fields = append(fields, "limit", f.Details.Limit, "observed", f.Details.Observed, "unit", f.Details.Unit, "at_least", f.Details.AtLeast)
	}
	slog.InfoContext(r.Context(), "personal_skill_transfer_failed", fields...)
	writeJSON(w, status, f)
}
func (s *Server) transferPersonalSkill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p := r.Context().Value(principalKey).(auth.Principal)
	bridge, ok := s.agent.(runtime.PersonalSkillTransferer)
	if !ok {
		skillFailure(w, r, &personalskillpolicy.Failure{ErrorCode: "skill_transfer_unavailable"}, 0)
		return
	}
	// Bound aggregate memory before policy calls or reading any upload body.
	if r.Method != http.MethodDelete {
		select {
		case s.skillTransferSlots <- struct{}{}:
			defer func() { <-s.skillTransferSlots }()
		default:
			skillFailure(w, r, &personalskillpolicy.Failure{ErrorCode: "skill_transfer_busy"}, 0)
			return
		}
	}
	policy, err := s.effectiveSkillPolicy(r.Context(), p.ResourceKey)
	if err != nil {
		skillFailure(w, r, &personalskillpolicy.Failure{ErrorCode: "skill_policy_unavailable"}, 0)
		return
	}
	input := runtime.SkillPackage{Action: "export", Name: r.PathValue("skillName")}
	if policy.Version >= 2 {
		input.PolicyVersion = policy.Version
	}
	fail := func(err error) {
		var f *personalskillpolicy.Failure
		if !errors.As(err, &f) {
			f = personalskillpolicy.Invalid("invalid_zip")
		}
		skillFailure(w, r, f, policy.Version)
	}
	if r.Method == http.MethodPost {
		input.Action = "import"
		limit := policy.ZIPBytes
		if r.Header.Get("Content-Type") == "text/markdown" {
			limit = policy.DocumentBytes
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, int64(limit)+1))
		if err != nil {
			skillFailure(w, r, &personalskillpolicy.Failure{ErrorCode: "skill_transfer_failed", Reason: "request_interrupted"}, policy.Version)
			return
		}
		if len(raw) > limit {
			reason, field := "zip_too_large", "ZIP"
			if limit == policy.DocumentBytes {
				reason, field = "document_too_large", "SKILL.md"
			}
			fail(personalskillpolicy.Limit(reason, field, limit, len(raw), "bytes", true))
			return
		}
		if r.Header.Get("Content-Type") == "text/markdown" {
			input.Files = []runtime.SkillPackageFile{{Path: "SKILL.md", Data: raw}}
		} else {
			input.Files, err = decodeSkillZIPWithPolicy(raw, policy)
			if err != nil {
				fail(err)
				return
			}
		}
	} else if len(input.Name) > 64 || !transferableSkillName.MatchString(input.Name) {
		fail(personalskillpolicy.Invalid("invalid_name"))
		return
	}
	if r.Method == http.MethodDelete {
		input.Action = "delete"
	}
	result, err := bridge.TransferPersonalSkill(r.Context(), p.ResourceKey, input)
	if err != nil {
		skillFailure(w, r, &personalskillpolicy.Failure{ErrorCode: "skill_transfer_failed", Reason: "result_unknown"}, policy.Version)
		return
	}
	if result.Error != "" {
		allowed := map[string]bool{"invalid_skill_package": true, "skill_package_too_large": true, "runtime_busy": true, "skill_already_exists": true, "skill_not_found": true, "skill_changed": true, "skill_policy_unsupported": true, "skill_transfer_failed": true}
		if !allowed[result.Error] {
			result.Error = "skill_transfer_failed"
			result.Reason = "invalid_response"
			result.Details = nil
		}
		// Never expose raw storage/parser messages returned by a future Runtime.
		reasons := map[string]bool{"": true, "invalid_entry": true, "invalid_json": true, "invalid_base64": true, "invalid_utf8": true, "invalid_frontmatter": true, "invalid_yaml": true, "unsupported_yaml": true, "unsupported_field": true, "missing_field": true, "invalid_field_type": true, "invalid_field": true, "invalid_version": true, "invalid_name": true, "name_mismatch": true, "missing_document": true, "legacy_format": true, "unsafe_path": true, "unsafe_file_type": true, "duplicate_path": true, "path_too_long": true, "directory_too_deep": true, "too_many_files": true, "too_many_nodes": true, "too_many_skills": true, "document_too_large": true, "content_too_large": true, "message_too_large": true, "content_changed": true, "request_interrupted": true, "storage_failed": true, "policy_version": true, "invalid_response": true}
		if !reasons[result.Reason] {
			result.Reason = "invalid_response"
			result.Details = nil
		}
		if d := result.Details; d != nil {
			fields := map[string]bool{"": true, "name": true, "description": true, "version": true, "license": true, "compatibility": true, "metadata": true, "SKILL.md": true, "content": true, "files": true, "nodes": true, "depth": true, "path": true, "skills": true}
			if !fields[d.Field] {
				d.Field = ""
			}
			if d.Limit < 0 || d.Observed < 0 || d.Limit > personalskillpolicy.Latest().MessageBytes || d.Observed > personalskillpolicy.Latest().MessageBytes+1 || d.Unit != "" && d.Unit != "bytes" && d.Unit != "count" && d.Unit != "components" {
				result.Details = nil
			}
		}
		skillFailure(w, r, &personalskillpolicy.Failure{ErrorCode: result.Error, Reason: result.Reason, Details: result.Details}, policy.Version)
		return
	}
	if result.Name != input.Name && input.Action != "import" || len(result.Name) > 64 || !transferableSkillName.MatchString(result.Name) {
		skillFailure(w, r, &personalskillpolicy.Failure{ErrorCode: "skill_transfer_failed", Reason: "invalid_response"}, policy.Version)
		return
	}
	if input.Action == "import" || input.Action == "delete" {
		count, content := result.FileCount, result.ContentBytes
		if input.Action == "import" && policy.Version == 1 {
			count = len(input.Files)
			for _, f := range input.Files {
				content += len(f.Data)
			}
		}
		writeJSON(w, 200, map[string]any{"name": result.Name, "fileCount": count, "contentBytes": content, "policyVersion": policy.Version})
		return
	}
	paths := []string{}
	total := 0
	for _, f := range result.Files {
		paths = append(paths, f.Path)
		total += len(f.Data)
		if f.Path == "SKILL.md" && len(f.Data) > policy.DocumentBytes {
			total = policy.ContentBytes + 1
		}
	}
	valid := len(paths) > 0 && total <= policy.ContentBytes && personalskillpolicy.ValidatePaths(paths, policy) == nil
	found := false
	for _, p := range paths {
		if p == "SKILL.md" {
			found = true
		}
	}
	if !valid || !found {
		skillFailure(w, r, &personalskillpolicy.Failure{ErrorCode: "skill_transfer_failed", Reason: "invalid_response"}, policy.Version)
		return
	}
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	for _, f := range result.Files {
		modified, err := time.Parse(time.RFC3339Nano, f.ModifiedAt)
		if err != nil || modified.Year() < 1980 || modified.Year() > 2107 {
			modified = time.Now().UTC()
		}
		entry, err := zw.CreateHeader(&zip.FileHeader{Name: input.Name + "/" + f.Path, Method: zip.Deflate, Modified: modified})
		if err != nil {
			skillFailure(w, r, &personalskillpolicy.Failure{ErrorCode: "skill_transfer_failed", Reason: "archive_failed"}, policy.Version)
			return
		}
		if _, err = entry.Write(f.Data); err != nil {
			skillFailure(w, r, &personalskillpolicy.Failure{ErrorCode: "skill_transfer_failed", Reason: "archive_failed"}, policy.Version)
			return
		}
	}
	if err := zw.Close(); err != nil || archive.Len() > policy.ZIPBytes {
		skillFailure(w, r, &personalskillpolicy.Failure{ErrorCode: "skill_transfer_failed", Reason: "archive_failed"}, policy.Version)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+input.Name+`.zip"`)
	w.Write(archive.Bytes())
}
