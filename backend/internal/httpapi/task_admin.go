package httpapi

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"tugantry/backend/internal/niuflux"
	"tugantry/backend/internal/runtime"
)

var dingTalkConversationIDPattern = regexp.MustCompile(`^[A-Za-z0-9+/=_-]{8,256}$`)
var taskAdminTaskIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

type taskAdminInput struct {
	FluxRequestID                string                     `json:"fluxRequestId,omitempty"`
	FluxRevision                 int                        `json:"fluxRevision,omitempty"`
	FluxItem                     int                        `json:"fluxItem,omitempty"`
	FluxKind                     string                     `json:"fluxKind,omitempty"`
	FluxSpec                     niuflux.Spec               `json:"fluxSpec,omitempty"`
	PRNumber                     int                        `json:"prNumber,omitempty"`
	HeadSHA                      string                     `json:"headSHA,omitempty"`
	Principal                    string                     `json:"principal"`
	TaskID                       string                     `json:"taskId"`
	RunID                        string                     `json:"runId"`
	Action                       string                     `json:"action"`
	OpenConversationID           string                     `json:"openConversationId,omitempty"`
	ConversationTitle            string                     `json:"conversationTitle,omitempty"`
	RobotCode                    string                     `json:"robotCode,omitempty"`
	RobotConfirmed               bool                       `json:"robotConfirmedInGroup,omitempty"`
	Confirmed                    bool                       `json:"confirmed,omitempty"`
	Reason                       string                     `json:"reason,omitempty"`
	Decision                     string                     `json:"decision,omitempty"`
	ConfirmationKey              string                     `json:"confirmationKey,omitempty"`
	OperationID                  string                     `json:"operationId,omitempty"`
	TimeoutSeconds               int                        `json:"timeoutSeconds,omitempty"`
	Revision                     string                     `json:"revision,omitempty"`
	Mode                         string                     `json:"mode,omitempty"`
	Prompt                       string                     `json:"prompt,omitempty"`
	Model                        string                     `json:"model,omitempty"`
	GenerateType                 string                     `json:"generateType,omitempty"`
	ResultFormat                 string                     `json:"resultFormat,omitempty"`
	EnablePBR                    bool                       `json:"enablePbr"`
	FaceCount                    int64                      `json:"faceCount,omitempty"`
	AspectRatio                  string                     `json:"aspectRatio,omitempty"`
	Count                        int                        `json:"count,omitempty"`
	PromptOptimizer              bool                       `json:"promptOptimizer"`
	Duration                     int                        `json:"duration,omitempty"`
	Resolution                   string                     `json:"resolution,omitempty"`
	Ratio                        string                     `json:"ratio,omitempty"`
	Query                        string                     `json:"query,omitempty"`
	Limit                        int                        `json:"limit,omitempty"`
	WebSearch                    json.RawMessage            `json:"webSearch,omitempty"`
	VideoID                      string                     `json:"videoId,omitempty"`
	ImageID                      string                     `json:"imageId,omitempty"`
	AttachmentID                 string                     `json:"attachmentId,omitempty"`
	AttachmentIDs                []string                   `json:"attachmentIds,omitempty"`
	ScheduleID                   string                     `json:"scheduleId,omitempty"`
	Name                         string                     `json:"name,omitempty"`
	Target                       string                     `json:"target,omitempty"`
	Command                      string                     `json:"command,omitempty"`
	ChatName                     string                     `json:"chatName,omitempty"`
	Content                      string                     `json:"content,omitempty"`
	BrowserOperation             string                     `json:"browserOperation,omitempty"`
	BrowserURL                   string                     `json:"browserUrl,omitempty"`
	BrowserTab                   string                     `json:"browserTab,omitempty"`
	BrowserSelector              string                     `json:"browserSelector,omitempty"`
	BrowserRowSelector           string                     `json:"browserRowSelector,omitempty"`
	BrowserTargetSelector        string                     `json:"browserTargetSelector,omitempty"`
	BrowserDesiredState          string                     `json:"browserDesiredState,omitempty"`
	BrowserCheckedSelector       string                     `json:"browserCheckedSelector,omitempty"`
	BrowserUncheckedSelector     string                     `json:"browserUncheckedSelector,omitempty"`
	BrowserIndeterminateSelector string                     `json:"browserIndeterminateSelector,omitempty"`
	BrowserAncestors             []string                   `json:"browserAncestors,omitempty"`
	BrowserFrameRef              string                     `json:"browserFrameRef,omitempty"`
	BrowserFrameDocument         string                     `json:"browserFrameDocument,omitempty"`
	BrowserText                  string                     `json:"browserText,omitempty"`
	BrowserKey                   string                     `json:"browserKey,omitempty"`
	BrowserValues                []string                   `json:"browserValues,omitempty"`
	BrowserDirection             string                     `json:"browserDirection,omitempty"`
	BrowserPixels                int                        `json:"browserPixels,omitempty"`
	BrowserFiles                 []string                   `json:"browserFiles,omitempty"`
	BrowserFilename              string                     `json:"browserFilename,omitempty"`
	BrowserFull                  bool                       `json:"browserFull,omitempty"`
	BrowserAnnotate              bool                       `json:"browserAnnotate,omitempty"`
	BrowserProperty              string                     `json:"browserProperty,omitempty"`
	FileOperation                string                     `json:"fileOperation,omitempty"`
	TransferID                   string                     `json:"transferId,omitempty"`
	FileName                     string                     `json:"fileName,omitempty"`
	FileData                     string                     `json:"fileData,omitempty"`
	Cron                         string                     `json:"cron,omitempty"`
	RunAt                        string                     `json:"runAt,omitempty"`
	DelaySeconds                 int                        `json:"delaySeconds,omitempty"`
	CancelOnEvent                string                     `json:"cancelOnEvent,omitempty"`
	TimerID                      string                     `json:"timerId,omitempty"`
	BackgroundTaskID             string                     `json:"backgroundTaskId,omitempty"`
	BackgroundEventKind          string                     `json:"backgroundEventKind,omitempty"`
	BackgroundEventSeq           int                        `json:"backgroundEventSeq,omitempty"`
	BackgroundCommand            string                     `json:"backgroundCommand,omitempty"`
	BackgroundLabel              string                     `json:"backgroundLabel,omitempty"`
	BackgroundStatus             string                     `json:"backgroundStatus,omitempty"`
	BackgroundExitCode           *int                       `json:"backgroundExitCode,omitempty"`
	BackgroundSignal             string                     `json:"backgroundSignal,omitempty"`
	BackgroundDurationMs         int64                      `json:"backgroundDurationMs,omitempty"`
	BackgroundOutputTail         string                     `json:"backgroundOutputTail,omitempty"`
	BackgroundRemaining          int                        `json:"backgroundRemaining,omitempty"`
	Project                      runtime.SCMProjectSettings `json:"project,omitempty"`
}

func (s *Server) executeTaskAdmin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	var input taskAdminInput
	body, err := io.ReadAll(io.LimitReader(r.Body, 140*1024*1024+1))
	if err != nil || len(body) > 140*1024*1024 || json.Unmarshal(body, &input) != nil ||
		(len(body) > 28*1024*1024 && (input.Action != "local_computer_files" || input.FileOperation != "export")) ||
		input.Principal == "" || !taskAdminTaskIDPattern.MatchString(input.TaskID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_task_admin_request"})
		return
	}
	if !s.authenticateTaskAdminRuntime(r, input.Principal) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if len(input.AttachmentIDs) > 4 || !validAttachmentIDs(input.AttachmentIDs) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_task_admin_request"})
		return
	}
	switch input.Action {
	case "tencent_web_search":
		s.searchWebForAgent(w, r, input)
	case "integration_confirmation_decide":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) || strings.TrimSpace(input.ConfirmationKey) == "" || (input.Decision != "confirm" && input.Decision != "reject") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_confirmation"})
			return
		}
		s.decideConversationalConfirmation(w, r, input)
	case "wecom_message_prepare":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_run"})
			return
		}
		if _, ok := s.integrationRegistry.Resolve("wecom", "message.send"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.prepareWeComMessage(w, r, input)
	case "wecom_message_send":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) || !input.Confirmed || strings.TrimSpace(input.ConfirmationKey) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_confirmation"})
			return
		}
		if _, ok := s.integrationRegistry.Resolve("wecom", "message.send"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.sendWeComMessage(w, r, input)
	case "wecom_file_prepare_self", "wecom_file_send_self_direct":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_run"})
			return
		}
		if _, ok := s.integrationRegistry.Resolve("wecom", "file.send_self"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.sendWeComFileDirectToSelf(w, r, input)
	case "wecom_file_send_self":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) || !input.Confirmed || strings.TrimSpace(input.ConfirmationKey) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_confirmation"})
			return
		}
		if _, ok := s.integrationRegistry.Resolve("wecom", "file.send_self"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.sendWeComFileToSelf(w, r, input)
	case "scheduled_tasks_list":
		if _, ok := s.integrationRegistry.Resolve("scheduled-task", "schedules.list"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.listScheduledTasksForAgent(w, r, input)
	case "scheduled_task_runs_list":
		if _, ok := s.integrationRegistry.Resolve("scheduled-task", "runs.list"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.listScheduledTaskRunsForAgent(w, r, input)
	case "scheduled_task_create_prepare", "scheduled_task_pause_prepare", "scheduled_task_resume_prepare", "scheduled_task_delete_prepare":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_run"})
			return
		}
		operations := map[string]string{"scheduled_task_create_prepare": "schedules.create", "scheduled_task_pause_prepare": "schedules.pause", "scheduled_task_resume_prepare": "schedules.resume", "scheduled_task_delete_prepare": "schedules.delete"}
		operation := operations[input.Action]
		if _, ok := s.integrationRegistry.Resolve("scheduled-task", operation); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.prepareScheduledTaskChange(w, r, input, operation)
	case "wakeup_timer_create":
		s.createWakeupTimerForAgent(w, r, input)
	case "wakeup_timer_list":
		s.listWakeupTimersForAgent(w, r, input)
	case "wakeup_timer_cancel":
		s.cancelWakeupTimerForAgent(w, r, input)
	case "background_task_lease":
		s.leaseBackgroundTaskForAgent(w, r, input)
	case "background_task_event":
		s.handleBackgroundTaskEventForAgent(w, r, input)
	case "image_library_list":
		if _, ok := s.integrationRegistry.Resolve("image-library", "assets.list"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.imageLibraryListForAgent(w, r, input)
	case "image_library_get":
		if _, ok := s.integrationRegistry.Resolve("image-library", "assets.get"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.imageLibraryGetForAgent(w, r, input)
	case "image_library_search":
		if _, ok := s.integrationRegistry.Resolve("image-library", "assets.search"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.imageLibrarySearchForAgent(w, r, input)
	case "video_library_list":
		if _, ok := s.integrationRegistry.Resolve("video-library", "assets.list"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.videoLibraryListForAgent(w, r, input)
	case "video_library_get":
		if _, ok := s.integrationRegistry.Resolve("video-library", "assets.get"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.videoLibraryGetForAgent(w, r, input)
	case "video_library_search":
		if _, ok := s.integrationRegistry.Resolve("video-library", "segments.search"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.videoLibrarySearchForAgent(w, r, input)
	case "niuflux_prepare", "niuflux_status":
		s.fluxChatForAgent(w, r, input)
	case "minimax_image_prepare":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_run"})
			return
		}
		if _, ok := s.integrationRegistry.Resolve("minimax", "image.prepare"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.prepareMiniMaxImage(w, r, input)
	case "minimax_image_generate":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) || !input.Confirmed || strings.TrimSpace(input.ConfirmationKey) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_confirmation"})
			return
		}
		if _, ok := s.integrationRegistry.Resolve("minimax", "image.generate"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.generateMiniMax(w, r, input, "image.generate")
	case "minimax_video_prepare":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_run"})
			return
		}
		if _, ok := s.integrationRegistry.Resolve("minimax", "video.prepare"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.prepareMiniMaxVideo(w, r, input)
	case "minimax_video_generate":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) || !input.Confirmed || strings.TrimSpace(input.ConfirmationKey) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_confirmation"})
			return
		}
		if _, ok := s.integrationRegistry.Resolve("minimax", "video.generate"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.generateMiniMax(w, r, input, "video.generate")
	case "minimax_video_status":
		if _, ok := s.integrationRegistry.Resolve("minimax", "video.status"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.miniMaxVideoStatus(w, r, input)
	case "minimax_image_retrieve":
		if _, ok := s.integrationRegistry.Resolve("minimax", "image.retrieve"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.miniMaxImageRetrieve(w, r, input)
	case "minimax_video_retrieve":
		if _, ok := s.integrationRegistry.Resolve("minimax", "video.retrieve"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.miniMaxVideoRetrieve(w, r, input)
	case "hunyuan_3d_prepare":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_run"})
			return
		}
		if _, ok := s.integrationRegistry.Resolve("hunyuan-3d", "model.prepare"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.prepareHunyuan3D(w, r, input)
	case "hunyuan_3d_generate":
		if !taskAdminTaskIDPattern.MatchString(input.RunID) || !input.Confirmed || strings.TrimSpace(input.ConfirmationKey) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_integration_confirmation"})
			return
		}
		if _, ok := s.integrationRegistry.Resolve("hunyuan-3d", "model.generate"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.generateHunyuan3D(w, r, input)
	case "hunyuan_3d_status":
		if _, ok := s.integrationRegistry.Resolve("hunyuan-3d", "model.status"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.hunyuan3DStatus(w, r, input)
	case "hunyuan_3d_retrieve":
		if _, ok := s.integrationRegistry.Resolve("hunyuan-3d", "model.retrieve"); !ok {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.hunyuan3DRetrieve(w, r, input)
	case "gitea_pr_edit_prepare", "gitea_pr_edit_status":
		if _, ok := s.integrationRegistry.Resolve("gitea", "pulls.edit"); !ok {
			writeJSON(w, 403, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		s.prepareOrInspectPREdit(w, r, input)
	case "gitea_issue_prepare", "gitea_issue_status":
		if _, ok := s.integrationRegistry.Resolve("gitea", "issues.create"); !ok {
			writeJSON(w, 403, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		if input.Action == "gitea_issue_prepare" {
			s.prepareGiteaIssue(w, r, input)
		} else {
			s.giteaIssueStatus(w, r, input)
		}
	case "gitea_pr_inspect", "gitea_review_prepare", "gitea_review_status":
		operation := "reviews.approve"
		if input.Action == "gitea_pr_inspect" {
			operation = "pulls.inspect"
		}
		if _, ok := s.integrationRegistry.Resolve("gitea", operation); !ok {
			writeJSON(w, 403, map[string]string{"error": "integration_operation_disabled"})
			return
		}
		switch input.Action {
		case "gitea_pr_inspect":
			s.inspectGiteaPR(w, r, input)
		case "gitea_review_prepare":
			s.prepareGiteaApproval(w, r, input)
		case "gitea_review_status":
			s.giteaApprovalStatus(w, r, input)
		}
	case "gitea_context", "gitea_create_pull_request", "scm_pr_status", "scm_merge_pr":
		s.giteaTaskOperation(w, r, input)
	case "bind_dingtalk_group":
		input.OpenConversationID = strings.TrimSpace(input.OpenConversationID)
		input.ConversationTitle = strings.TrimSpace(input.ConversationTitle)
		input.RobotCode = strings.TrimSpace(input.RobotCode)
		if !dingTalkConversationIDPattern.MatchString(input.OpenConversationID) || input.ConversationTitle == "" || len(input.ConversationTitle) > 200 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_dingtalk_binding"})
			return
		}
		if !input.RobotConfirmed {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_dingtalk_robot_confirmation"})
			return
		}
		if s.cfg.DingTalkBotClientID == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dingtalk_bot_not_configured"})
			return
		}
		if subtle.ConstantTimeCompare([]byte(input.RobotCode), []byte(s.cfg.DingTalkBotClientID)) != 1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_dingtalk_robot_confirmation"})
			return
		}
		owner, err := s.workspace.DirectoryUserByResourceKey(r.Context(), input.Principal)
		if err != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "task_binding_owner_not_found"})
			return
		}
		task, err := s.resolveTask(r.Context(), input.Principal, input.TaskID)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_binding_task_not_found"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_binding_workspace_unavailable"})
			return
		}
		project, err := s.resolveProject(r.Context(), input.Principal, task.ProjectID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_binding_workspace_unavailable"})
			return
		}
		if err = s.workspace.RegisterSharedTask(r.Context(), owner, project, task); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_binding_registration_failed"})
			return
		}
		binding, err := s.workspace.BindDingTalkTaskFromRuntime(
			r.Context(), input.Principal, input.TaskID, input.OpenConversationID, input.ConversationTitle,
		)
		if err != nil {
			switch {
			case strings.Contains(strings.ToLower(err.Error()), "unique"):
				writeJSON(w, http.StatusConflict, map[string]string{"error": "dingtalk_group_already_bound"})
			default:
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_binding_failed"})
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"binding": binding})
	case "unbind_dingtalk_group":
		binding, revokedSubjects, err := s.workspace.UnbindDingTalkTaskFromRuntime(r.Context(), input.Principal, input.TaskID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "dingtalk_binding_not_found"})
			return
		}
		for _, subject := range revokedSubjects {
			runKey := input.TaskID + "\x00" + subject
			s.cancelSharedRun(r.Context(), runKey)
		}
		writeJSON(w, http.StatusOK, map[string]any{"unbound": true, "binding": binding, "membersRevoked": len(revokedSubjects)})
	case "bind_dingtalk_personal_task":
		owner, err := s.workspace.DirectoryUserByResourceKey(r.Context(), input.Principal)
		if err != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "task_binding_owner_not_found"})
			return
		}
		if _, err = s.workspace.DingTalkIdentity(r.Context(), input.Principal); errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "dingtalk_not_authorized"})
			return
		} else if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dingtalk_authorization_unavailable"})
			return
		}
		task, err := s.resolveTask(r.Context(), input.Principal, input.TaskID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_binding_task_not_found"})
			return
		}
		project, err := s.resolveProject(r.Context(), input.Principal, task.ProjectID)
		if err != nil || s.workspace.RegisterSharedTask(r.Context(), owner, project, task) != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_binding_registration_failed"})
			return
		}
		binding, err := s.workspace.BindDingTalkPersonalTask(r.Context(), input.Principal, input.TaskID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_binding_failed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"binding": binding})
	case "unbind_dingtalk_personal_task":
		binding, err := s.workspace.DingTalkPersonalTaskBinding(r.Context(), input.Principal)
		if err != nil || binding.TaskID != input.TaskID {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "dingtalk_personal_binding_not_found"})
			return
		}
		if err = s.workspace.UnbindDingTalkPersonalTask(r.Context(), input.Principal); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_binding_failed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"unbound": true, "binding": binding})
	case "bind_wecom_task":
		owner, err := s.workspace.DirectoryUserByResourceKey(r.Context(), input.Principal)
		if err != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "task_binding_owner_not_found"})
			return
		}
		if _, err = s.workspace.WeComIdentity(r.Context(), input.Principal); errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "wecom_not_authorized"})
			return
		} else if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "wecom_authorization_unavailable"})
			return
		}
		task, err := s.resolveTask(r.Context(), input.Principal, input.TaskID)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "task_binding_task_not_found"})
			return
		}
		project, err := s.resolveProject(r.Context(), input.Principal, task.ProjectID)
		if err != nil || s.workspace.RegisterSharedTask(r.Context(), owner, project, task) != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_binding_registration_failed"})
			return
		}
		binding, err := s.workspace.BindWeComTask(r.Context(), input.Principal, input.TaskID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_binding_failed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"binding": binding})
	case "unbind_wecom_task":
		binding, err := s.workspace.WeComTaskBinding(r.Context(), input.Principal)
		if err != nil || binding.TaskID != input.TaskID {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "wecom_binding_not_found"})
			return
		}
		if err = s.workspace.UnbindWeComTask(r.Context(), input.Principal); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "task_binding_failed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"unbound": true, "binding": binding})
	case "local_browser":
		s.executeLocalBrowser(w, r, input)
	case "local_computer_files":
		s.executeLocalComputerFiles(w, r, input)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_task_admin_action"})
	}
}

// Authenticate before resolving any caller-supplied task, identity or credential.
func (s *Server) authenticateTaskAdminRuntime(r *http.Request, principal string) bool {
	authenticator, ok := s.agent.(runtime.TaskAdminRuntimeAuthenticator)
	header := r.Header.Get("Authorization")
	if !ok || !strings.HasPrefix(header, "Bearer ") || principal == "" || len(principal) > 256 {
		return false
	}
	return authenticator.AuthenticateTaskAdminRuntime(r.Context(), principal, strings.TrimPrefix(header, "Bearer "))
}

// validAttachmentIDs validates caller-supplied attachment IDs for the supply
// upload flow: each must be a 32-hex lowercase ID and the set must be unique.
// Empty slices are valid (the caller is not uploading).
func validAttachmentIDs(ids []string) bool {
	seen := map[string]bool{}
	for _, id := range ids {
		if !attachmentIDPattern.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}
