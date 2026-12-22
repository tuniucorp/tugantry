package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/niuflux"
	"tugantry/backend/internal/workspace"
)

type fluxChatPayload struct {
	RequestID  string                `json:"requestId"`
	Revision   int                   `json:"revision"`
	Kind       string                `json:"kind"`
	Prompt     string                `json:"prompt"`
	Resolution string                `json:"resolution"`
	Audio      *bool                 `json:"audio,omitempty"`
	Duration   *int                  `json:"duration,omitempty"`
	Image      *niuflux.ImageRequest `json:"image,omitempty"`
	ImageSize  *niuflux.ImageSize    `json:"imageSize,omitempty"`
}

func (p fluxChatPayload) wireBody() []byte {
	// Preserve absent fields in old persisted requests so recovery cannot change
	// their upstream idempotency digest or their original duration.
	body := map[string]any{"kind": p.Kind, "prompt": p.Prompt, "resolution": p.Resolution}
	if p.Audio != nil {
		body["audio"] = *p.Audio
	}
	if p.Duration != nil {
		body["duration"] = *p.Duration
	}
	if p.Image != nil {
		if p.Image.Count != nil {
			body["count"] = *p.Image.Count
		}
		if p.Image.AspectRatio != "" {
			body["aspect_ratio"] = p.Image.AspectRatio
		}
		if p.Image.Width != nil {
			body["width"] = *p.Image.Width
		}
		if p.Image.Height != nil {
			body["height"] = *p.Image.Height
		}
	}
	b, _ := json.Marshal(body)
	return b
}

func fluxHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (s *Server) fluxChatOpen(ctx context.Context, owner string) bool {
	if !s.cfg.NiuFluxChatEnabled() || !s.fluxEnabled() {
		return false
	}
	disabled, err := s.workspace.DisabledSkills(ctx, owner)
	return err == nil && !slices.Contains(disabled, "niuflux")
}

var errFluxAuthorization = errors.New("niuflux_authorization_required")

func (s *Server) fluxEmployeeToken(ctx context.Context, owner string) (string, error) {
	_, token, active, err := s.sessions.DelegateResourceToken(ctx, owner, "niuflux-api/generate-own", s.niuFluxDelegate)
	if err != nil || !active || token == "" {
		return "", errFluxAuthorization
	}
	return token, nil
}

func fluxChatCapabilities(ctx context.Context, endpoint, token, kind string) (niuflux.Capabilities, error) {
	var caps niuflux.Capabilities
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint == "" {
		return caps, errors.New("niuflux not configured")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint+"/capabilities", nil)
	if err != nil {
		return caps, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := fluxRequests.Do(req)
	if err != nil {
		return caps, err
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return caps, errFluxAuthorization
	}
	if res.StatusCode != 200 {
		return caps, fmt.Errorf("capabilities HTTP %d", res.StatusCode)
	}
	var v struct {
		Version string `json:"api_version"`
		TTL     int    `json:"idempotency_ttl_seconds"`
		Kinds   map[string]struct {
			niuflux.Capabilities
			Audio           *bool           `json:"audio"`
			DefaultAudio    *bool           `json:"default_audio"`
			Durations       json.RawMessage `json:"durations"`
			DefaultDuration json.RawMessage `json:"default_duration"`
		} `json:"kinds"`
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 32<<10)).Decode(&v)
	if err != nil || v.Version != "v1" || v.TTL < int((workspace.FluxRetryWindow+time.Minute).Seconds()) {
		return caps, errors.New("invalid capabilities contract")
	}
	available := v.Kinds[kind]
	caps = available.Capabilities
	if kind == "video" {
		if available.Audio == nil || available.DefaultAudio == nil || (*available.DefaultAudio && !*available.Audio) {
			return caps, errors.New("unrecognized audio capabilities")
		}
		caps.Audio, caps.DefaultAudio = *available.Audio, *available.DefaultAudio
		if len(available.Durations) > 0 || len(available.DefaultDuration) > 0 {
			if len(available.Durations) == 0 || string(available.Durations) == "null" ||
				json.Unmarshal(available.Durations, &caps.Durations) != nil {
				return caps, errors.New("unrecognized duration capabilities")
			}
			if len(available.DefaultDuration) > 0 {
				var seconds int
				if string(available.DefaultDuration) == "null" || json.Unmarshal(available.DefaultDuration, &seconds) != nil {
					return caps, errors.New("unrecognized duration default")
				}
				caps.DefaultDuration = &seconds
			}
		}
		if _, err := niuflux.VideoDurations(caps); err != nil {
			return caps, err
		}
	}
	return caps, nil
}

func (s *Server) fluxAuthorizedCapabilities(ctx context.Context, owner, kind string) (niuflux.Capabilities, error) {
	token, err := s.fluxEmployeeToken(ctx, owner)
	if err != nil {
		return niuflux.Capabilities{}, err
	}
	return fluxChatCapabilities(ctx, s.fluxEndpoint(), token, kind)
}

func fluxAvailabilityError(err error) (string, int) {
	if errors.Is(err, errFluxAuthorization) {
		return "niuflux_authorization_required", 403
	}
	return "niuflux_capabilities_unavailable", 503
}

func recordFluxSpec(ctx context.Context, id string, revision int, kind, outcome, reason string, a niuflux.Assessment, defaulted niuflux.Spec) {
	slog.InfoContext(ctx, "niuflux_chat_spec", "request_id", id, "revision", revision, "kind", kind,
		"capability_version", niuflux.Version, "requested", a.Requested, "requested_portrait", a.Requested.Portrait(),
		"requested_2k", a.Requested.TwoK(), "defaulted", defaulted, "selected", a.Selected,
		"missing", strings.Join(a.Missing, ","), "outcome", outcome, "reason", reason)
}

func (s *Server) fluxOwnerTurn(ctx context.Context, in taskAdminInput) (workspace.DirectoryUser, bool) {
	user, err := s.workspace.DirectoryUserByResourceKey(ctx, in.Principal)
	if err != nil || !taskAdminTaskIDPattern.MatchString(in.RunID) {
		return user, false
	}
	run, err := s.workspace.ActiveTaskRun(ctx, in.TaskID)
	return user, err == nil && run.RunID == in.RunID && run.ActorSubject == user.Subject
}

func (s *Server) fluxChatForAgent(w http.ResponseWriter, r *http.Request, in taskAdminInput) {
	ctx := r.Context()
	task, err := s.resolveTask(ctx, in.Principal, in.TaskID)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "task_not_found"})
		return
	}
	actor, ownerTurn := s.fluxOwnerTurn(ctx, in)
	if !ownerTurn {
		writeJSON(w, 403, map[string]string{"error": "niuflux_owner_turn_required"})
		return
	}
	if in.Action == "niuflux_status" {
		s.writeFluxChatStatus(w, r, in.Principal, in.TaskID, in.OperationID, false)
		return
	}
	if !s.fluxChatOpen(ctx, in.Principal) {
		writeJSON(w, 503, map[string]string{"error": "niuflux_chat_disabled"})
		return
	}
	id := in.FluxRequestID
	if id == "" {
		id = fluxHash([]byte(strings.Join([]string{in.Principal, in.TaskID, in.RunID, strconv.Itoa(in.FluxItem)}, "\x00")))[:32]
	}
	if in.FluxRevision == 0 {
		in.FluxRevision = 1
	}
	if !taskAdminTaskIDPattern.MatchString(id) || in.FluxRevision < 1 || in.FluxRevision > 10000 || in.FluxItem < 0 || in.FluxItem > 1000 ||
		(in.FluxKind != "image" && in.FluxKind != "video") || strings.TrimSpace(in.Prompt) == "" || utf8.RuneCountInString(in.Prompt) > 12000 {
		writeJSON(w, 400, map[string]string{"error": "invalid_niuflux_request"})
		return
	}
	requested, err := niuflux.Normalize(in.FluxSpec)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid_niuflux_spec"})
		return
	}
	caps, err := s.fluxAuthorizedCapabilities(ctx, in.Principal, in.FluxKind)
	if err != nil || len(caps.Resolutions) == 0 {
		code, status := fluxAvailabilityError(err)
		recordFluxSpec(ctx, id, in.FluxRevision, in.FluxKind, "unavailable", code, niuflux.Assessment{Requested: requested}, nil)
		writeJSON(w, status, map[string]string{"error": code, "requestId": id})
		return
	}
	a, err := niuflux.Assess(in.FluxKind, requested, caps)
	if err != nil {
		recordFluxSpec(ctx, id, in.FluxRevision, in.FluxKind, "unavailable", "unrecognized_capabilities", a, nil)
		writeJSON(w, 503, map[string]string{"error": "niuflux_capabilities_unavailable"})
		return
	}
	p := fluxChatPayload{RequestID: id, Revision: in.FluxRevision, Kind: in.FluxKind, Prompt: in.Prompt}
	var preview string
	defaulted := a.Defaulted
	if defaulted == nil {
		defaulted = niuflux.Spec{}
	}
	if f := a.Selected; f != nil {
		p.Resolution = f.Tier
		for k, v := range f.Spec {
			if _, given := a.Requested[k]; !given {
				defaulted[k] = v
			}
		}
		preview = fmt.Sprintf("公司 GPU 生成 %s 张 %s 图片（%s）", f.Spec["count"], f.Spec["resolution"], f.Spec["ratio"])
		if p.Kind == "image" {
			image, size, err := niuflux.ImageRequestForFormat(*f, caps)
			if err != nil {
				writeJSON(w, 503, map[string]string{"error": "niuflux_capabilities_unavailable"})
				return
			}
			p.Image, p.ImageSize = &image, &size
		}
		if p.Kind == "video" {
			audio := f.Spec["audio"] == "true"
			p.Audio = &audio
			seconds, _ := strconv.Atoi(f.Spec["duration"])
			p.Duration = niuflux.VideoRequestDuration(seconds, caps)
			direction, sound := "横版", "有声"
			if f.Spec["orientation"] == "portrait" {
				direction = "竖版"
			} else if f.Spec["orientation"] == "square" {
				direction = "方形"
			}
			if !audio {
				sound = "静音"
			}
			preview = fmt.Sprintf("公司 GPU 生成 %s 秒%s%s视频，%s（%s），%s fps", f.Spec["duration"], direction, sound, f.Spec["resolution"], f.Spec["ratio"], f.Spec["fps"])
		}
		summary := []rune(in.Prompt)
		if len(summary) > 320 {
			summary = append(summary[:320], '…')
		}
		preview += fmt.Sprintf("，占用 1 个生成名额。内容预览 %q", string(summary))
	}
	body, _ := json.Marshal(p)
	spec, _ := json.Marshal(a.Requested)
	envelope, _ := json.Marshal([]json.RawMessage{body, spec})
	digest := fluxHash(envelope)
	draft := workspace.IntegrationOperation{Owner: in.Principal, ActorUsername: actor.Username, TaskID: task.ID, ProjectID: task.ProjectID, PreparedRunID: in.RunID, Provider: "niuflux", Operation: p.Kind + ".generate", Risk: "write", InputDigest: fluxHash(body), PayloadJSON: string(body), SanitizedPreview: preview, CredentialVersion: niuflux.Version}
	op, err := s.workspace.SubmitFluxChat(ctx, id, p.Revision, digest, string(spec), draft, a.Selected != nil, fluxHash(p.wireBody()))
	if errors.Is(err, workspace.ErrFluxRevision) {
		writeJSON(w, 409, map[string]string{"error": "niuflux_revision_conflict"})
		return
	}
	if errors.Is(err, workspace.ErrCapabilityDailyLimit) {
		slog.WarnContext(ctx, "niuflux_chat_runtime", "request_id", p.RequestID, "revision", p.Revision, "reason", "daily_limit")
		writeJSON(w, 429, map[string]string{"error": "niuflux_daily_limit"})
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "niuflux_storage_unavailable"})
		return
	}
	outcome := "supported"
	if a.Selected == nil {
		outcome = "unsupported"
	}
	recordFluxSpec(ctx, id, p.Revision, p.Kind, outcome, "", a, defaulted)
	reply := map[string]any{"requestId": id, "revision": p.Revision, "assessment": a, "status": outcome}
	if op.ID != "" {
		reply["operationId"] = op.ID
		reply["preview"] = op.SanitizedPreview
		state := fluxLocalState(op)
		if state == "executing" {
			reply["status"] = "submitting"
			reply["message"] = "已提交给 NiuFlux，作品会显示在当前聊天。"
		} else {
			reply["status"] = state
		}
		if op.PreparedRunID == in.RunID {
			reply["artifacts"] = []map[string]any{{"version": 1, "kind": "generated-media", "title": "NiuFlux 生成作品", "url": fluxCardPath(in.TaskID, op.ID)}}
			slog.InfoContext(ctx, "niuflux_chat_submitted", "request_id", p.RequestID, "revision", p.Revision, "kind", p.Kind, "tier", p.Resolution, "operation_id", op.ID)
		}
	}
	writeJSON(w, 200, reply)
}

func fluxCardPath(task, id string) string { return "/api/v1/tasks/" + task + "/generations/" + id }

func fluxLocalState(op workspace.IntegrationOperation) string {
	if op.Status == "pending" {
		if until, err := time.Parse(time.RFC3339Nano, op.ExpiresAt); err == nil && !time.Now().Before(until) {
			return "expired"
		}
	}
	return op.Status
}

func (s *Server) fluxChatCard(w http.ResponseWriter, r *http.Request) {
	owner := r.Context().Value(principalKey).(auth.Principal).ResourceKey
	s.writeFluxChatStatus(w, r, owner, r.PathValue("taskID"), r.PathValue("operationID"), strings.HasSuffix(r.URL.Path, "/content"))
}

func (s *Server) writeFluxChatStatus(w http.ResponseWriter, r *http.Request, owner, task, id string, content bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Server-Time", strconv.FormatInt(time.Now().Unix(), 10))
	if !taskAdminTaskIDPattern.MatchString(id) || !taskAdminTaskIDPattern.MatchString(task) {
		http.NotFound(w, r)
		return
	}
	// The immutable operation records owner/task at admission. Reading it does
	// not initialize navigation or activate an idle employee Runtime.
	op, err := s.workspace.IntegrationOperation(r.Context(), owner, task, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (op.ID != id || op.Provider != "niuflux")) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "niuflux_storage_unavailable"})
		return
	}
	state := fluxLocalState(op)
	out := map[string]any{"operationId": id, "state": state, "kind": strings.TrimSuffix(op.Operation, ".generate"), "error": op.ErrorCode}
	if op.RemoteHandle != "" {
		j, err := s.workspace.FluxJob(r.Context(), owner, op.RemoteHandle)
		if err != nil {
			writeJSON(w, 503, map[string]string{"error": "niuflux_storage_unavailable"})
			return
		}
		out["state"] = j.State
		if j.State == "delivered" && j.ObjectKey == "" {
			out["state"] = "expired"
		}
		if j.ObjectKey == "" && j.State != "delivered" && j.State != "expired" && j.State != "failed" && j.State != "cancelled" {
			var saved fluxSnapshot
			var progress map[string]any
			if json.Unmarshal(j.Snapshot, &saved) == nil && json.Unmarshal(saved.Progress, &progress) == nil && progress != nil {
				out["progress"] = progress
			}
		}
		if j.ObjectKey != "" {
			if s.videoObjects == nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "niuflux_storage_unavailable"})
				return
			}
			if content {
				s.fluxResult(w, r, owner, "jobs/"+j.ID+"/result")
				return
			}
			out["contentUrl"] = fluxCardPath(task, id) + "/content"
			var saved fluxSnapshot
			if json.Unmarshal(j.Snapshot, &saved) == nil {
				out["contentType"] = saved.Result.Type
				images := make([]map[string]any, 0, len(saved.Images))
				for _, image := range saved.Images {
					images = append(images, map[string]any{"index": image.Index, "filename": image.Filename, "contentUrl": fluxCardPath(task, id) + "/content?image=" + strconv.Itoa(image.Index)})
				}
				if len(images) > 0 {
					out["images"] = images
				}
			}
		}
	}
	if content {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, 200, out)
}
