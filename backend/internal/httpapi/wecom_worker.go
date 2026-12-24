package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

const weComWorkerProtocolVersion = 1

type weComInboundMessage struct {
	MessageID    string `json:"messageID"`
	SenderUserID string `json:"senderUserID"`
	ChatID       string `json:"chatID"`
	ChatType     string `json:"chatType"`
	MessageType  string `json:"messageType"`
	Text         string `json:"text"`
}

type weComWorkerRequest struct {
	Version int                 `json:"version"`
	Message weComInboundMessage `json:"message"`
}

type weComWorkerEvent struct {
	Version int    `json:"version"`
	Type    string `json:"type"`
	Content string `json:"content,omitempty"`
	Failed  bool   `json:"failed,omitempty"`
}

func (s *Server) processWeComWorkerMessage(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if len(token) == 0 || len(token) != len(s.cfg.WeComWorkerToken) || subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.WeComWorkerToken)) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var input weComWorkerRequest
	decoder := json.NewDecoder(io.LimitReader(r.Body, 64*1024+1))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || input.Version != weComWorkerProtocolVersion || !validWeComInboundMessage(input.Message) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_wecom_message"})
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	encoder := json.NewEncoder(w)
	emit := func(event weComWorkerEvent) error {
		event.Version = weComWorkerProtocolVersion
		if err := encoder.Encode(event); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}
	reply, err := s.processWeComMessage(r.Context(), input.Message, func(content string) error {
		return emit(weComWorkerEvent{Type: "progress", Content: content})
	})
	_ = emit(weComWorkerEvent{Type: "result", Content: reply, Failed: err != nil})
}

func validWeComInboundMessage(message weComInboundMessage) bool {
	return message.ChatType == "single" && message.ChatID != "" && len(message.ChatID) <= 256 &&
		message.MessageID != "" && len(message.MessageID) <= 256 && message.SenderUserID != "" && len(message.SenderUserID) <= 256 &&
		(message.MessageType == "text" || message.MessageType == "voice" || message.MessageType == "mixed") &&
		strings.TrimSpace(message.Text) != "" && len(message.Text) <= 64*1024 &&
		!hasControlCharacter(message.MessageID) && !hasControlCharacter(message.SenderUserID) && !hasControlCharacter(message.ChatID) && !strings.ContainsRune(message.Text, '\x00')
}

func (s *Server) processWeComMessage(ctx context.Context, message weComInboundMessage, progress func(string) error) (string, error) {
	if !s.weComIdentityLinkingAvailable() {
		return "企业微信身份绑定暂不可用。", errors.New("WeCom identity linking unavailable")
	}
	claimed, err := s.workspace.ClaimWeComMessage(ctx, message.MessageID)
	if err != nil || !claimed {
		return "", err
	}
	if code, ok := weComPairingCodeFromMessage(message); ok {
		return s.completeWeComPairing(ctx, message.SenderUserID, message.ChatID, code)
	}
	owner, err := s.workspace.WeComOwnerByLookup(ctx, s.weComIdentityCodec.Lookup(weComIdentityScope, message.SenderUserID))
	if errors.Is(err, sql.ErrNoRows) {
		return "尚未识别到你的 TuGantry 帐号。请在企业微信 Skill 页面生成绑定码，再在这里发送“绑定 XXXXX-XXXXX”。", err
	}
	if err != nil {
		return "暂时无法验证企微身份，请稍后重试。", err
	}
	if err = s.refreshWeComChatID(ctx, owner.ResourceKey, message.ChatID); err != nil {
		slog.WarnContext(ctx, "refresh WeCom personal chat route failed", "resource_key", owner.ResourceKey, "error", err)
		return "暂时无法更新企微单聊路由，请稍后重试。", err
	}
	binding, err := s.workspace.WeComTaskBinding(ctx, owner.ResourceKey)
	if errors.Is(err, sql.ErrNoRows) {
		return "尚未绑定任务。请在 TuGantry 任务中输入“将当前任务绑定到我的企微”。", err
	}
	if err != nil {
		return "暂时无法读取任务绑定，请稍后重试。", err
	}
	navigator, err := s.navigation(ctx, owner.ResourceKey)
	if err != nil {
		slog.WarnContext(ctx, "resolve WeCom bound task failed", "error", err, "resource_key", owner.ResourceKey, "task_id", binding.TaskID, "reason", "workspace_unavailable")
		if errors.Is(err, runtime.ErrRuntimeUnavailable) || errors.Is(err, context.DeadlineExceeded) {
			return "当前任务运行环境暂时不可用，企微绑定仍然有效，无需调整绑定，请稍后重试。", err
		}
		return "暂时无法读取企微绑定的任务，绑定关系仍然有效，请稍后重试。", err
	}
	task, err := navigator.ResolveTask(ctx, owner.ResourceKey, binding.TaskID)
	if errors.Is(err, sql.ErrNoRows) {
		archived, archivedErr := navigator.ResolveArchivedTask(ctx, owner.ResourceKey, binding.TaskID)
		switch {
		case archivedErr == nil:
			slog.WarnContext(ctx, "WeCom message rejected because bound task is archived", "resource_key", owner.ResourceKey, "task_id", binding.TaskID, "reason", "task_archived")
			return "企微当前绑定的任务“" + archived.Name + "”已归档，无法接收新消息。请在 TuGantry 打开要使用的新任务，输入“将当前任务绑定到我的企微”。", err
		case errors.Is(archivedErr, sql.ErrNoRows):
			slog.WarnContext(ctx, "WeCom message rejected because bound task no longer exists", "resource_key", owner.ResourceKey, "task_id", binding.TaskID, "reason", "task_not_found")
			return "企微当前绑定的任务已被删除或已不在当前工作区，无法接收新消息。请在 TuGantry 打开要使用的任务，输入“将当前任务绑定到我的企微”。", err
		default:
			slog.WarnContext(ctx, "resolve archived WeCom bound task failed", "error", archivedErr, "resource_key", owner.ResourceKey, "task_id", binding.TaskID, "reason", "archive_status_unavailable")
			return "暂时无法确认企微绑定任务的状态，绑定关系仍然有效，请稍后重试。", archivedErr
		}
	}
	if err != nil {
		slog.WarnContext(ctx, "resolve WeCom bound task failed", "error", err, "resource_key", owner.ResourceKey, "task_id", binding.TaskID, "reason", "task_lookup_failed")
		return "暂时无法读取企微绑定的任务，绑定关系仍然有效，请稍后重试。", err
	}
	runBytes := make([]byte, 16)
	if _, err = rand.Read(runBytes); err != nil {
		return "暂时无法创建任务执行标识，请稍后重试。", err
	}
	runID := hex.EncodeToString(runBytes)
	if _, err = s.workspace.RegisterActiveTaskRun(ctx, task.ID, runID, owner.Subject, 2*s.cfg.RequestTimeout+time.Minute); errors.Is(err, workspace.ErrTaskRunActive) {
		item, queueErr := s.workspace.EnqueueTaskTurn(ctx, workspace.TaskTurnQueueItem{TaskID: task.ID, Owner: owner.ResourceKey, ActorResource: owner.ResourceKey, ActorSubject: owner.Subject, ExecutionProfile: "owner_normal", Source: "wecom", Message: strings.TrimSpace(message.Text)})
		if queueErr != nil {
			return "当前任务正在执行，等待队列也暂时不可用，请稍后再试。", queueErr
		}
		slog.InfoContext(ctx, "WeCom turn queued", "resource_key", owner.ResourceKey, "task_id", task.ID, "queue_id", item.ID)
		return "当前任务正在执行，这条消息已加入等待队列。结果会保留在 TuGantry 任务中。", nil
	}
	if err != nil {
		return "暂时无法启动任务，请稍后重试。", err
	}
	keepActive := false
	defer s.keepActiveTaskRun(ctx, task.ID, runID)()
	defer func() {
		if !keepActive {
			_ = s.workspace.EndActiveTaskRun(context.WithoutCancel(ctx), task.ID, runID)
		}
	}()
	traceID := observability.NewTraceID()
	ctx = observability.WithCorrelation(ctx, observability.Correlation{TraceID: traceID, TaskID: task.ID, RunID: runID, Username: owner.Username})
	disabledSkills, err := s.workspace.DisabledSkills(ctx, owner.ResourceKey)
	if err != nil {
		return "暂时无法读取 Skill 设置，请稍后重试。", err
	}
	disabledSkills, err = s.disableLocalComputerForSharedTask(ctx, owner.Subject, task.ID, disabledSkills)
	if err != nil {
		return "暂时无法读取任务共享状态，请稍后重试。", err
	}
	prompter, ok := s.agent.(runtime.TaskPrompter)
	if !ok {
		return "Agent Runtime 暂不可用。", errors.New("task prompter unavailable")
	}
	ref := runtime.TaskRef{ProjectKey: task.ProjectKey, Key: task.Key, LegacyID: task.ID, Engine: task.Engine, ModelID: task.ModelID, OwnerUsername: owner.Username, Actor: owner.ResourceKey, ExecutionProfile: "owner_normal", DisabledSkills: disabledSkills, TraceID: traceID, RunID: runID}
	var answer strings.Builder
	terminalSeen := false
	err = prompter.PromptTask(ctx, owner.ResourceKey, ref, strings.TrimSpace(message.Text), func(event runtime.Event) error {
		s.recordSkillUsage(ctx, task.ID, runID, event)
		if event.Type == "done" || event.Type == "error" {
			terminalSeen = true
		}
		if event.Type == "text_delta" {
			if text, ok := event.Data.(string); ok {
				answer.WriteString(text)
				if progress != nil && answer.Len() > 0 {
					return progress(answer.String())
				}
			}
		}
		return nil
	})
	if errors.Is(err, runtime.ErrRuntimeStreamInterrupted) {
		keepActive = !terminalSeen
		return "连接暂时中断，任务仍在执行；可以在 TuGantry 工作区查看并继续接收进度。", nil
	}
	if errors.Is(err, runtime.ErrRuntimeEngineMismatch) {
		currentEngine := ""
		if controller, ok := s.agent.(runtime.RuntimeEngineController); ok {
			currentEngine, _ = controller.RuntimeEngine(ctx, owner.ResourceKey)
		}
		slog.WarnContext(ctx, "WeCom turn rejected because task and Runtime engines differ", "resource_key", owner.ResourceKey, "task_id", task.ID, "task_engine", task.Engine, "runtime_engine", currentEngine, "reason", "runtime_engine_mismatch")
		message := "企微绑定的任务“" + task.Name + "”使用 " + weComRuntimeEngineName(task.Engine) + "，与当前运行环境不一致，暂时无法执行。"
		if currentEngine != "" {
			message = "企微绑定的任务“" + task.Name + "”使用 " + weComRuntimeEngineName(task.Engine) + "，当前运行环境是 " + weComRuntimeEngineName(currentEngine) + "，暂时无法执行。"
		}
		return message + "请在 TuGantry 切换到该任务所需的运行环境后重试，或在当前运行环境中打开要使用的任务并重新绑定企微。", err
	}
	if err != nil {
		slog.WarnContext(ctx, "WeCom turn failed", "error", err, "resource_key", owner.ResourceKey, "task_id", task.ID, "reason", "turn_failed")
		return "本次任务执行失败，请稍后重试。", err
	}
	_ = s.workspace.TouchSharedTask(context.WithoutCancel(ctx), task.ID)
	return answer.String(), nil
}

func weComRuntimeEngineName(engine string) string {
	switch engine {
	case "pi":
		return "Pi Runtime"
	case "codex":
		return "Codex Runtime"
	default:
		return "任务所需 Runtime"
	}
}

func weComPairingCodeFromMessage(message weComInboundMessage) (string, bool) {
	if message.MessageType != "text" {
		return "", false
	}
	fields := strings.Fields(strings.TrimSpace(message.Text))
	if len(fields) != 2 || fields[0] != "绑定" {
		return "", false
	}
	code := normalizeWeComPairingCode(fields[1])
	if len(code) != 10 {
		return "", false
	}
	for _, char := range code {
		if !strings.ContainsRune(weComPairingChars, char) {
			return "", false
		}
	}
	return code, true
}

func (s *Server) completeWeComPairing(ctx context.Context, senderUserID, chatID, code string) (string, error) {
	senderLookup := s.weComIdentityCodec.Lookup(weComIdentityScope, senderUserID)
	allowed, err := s.workspace.AllowWeComPairingAttempt(ctx, senderLookup)
	if err != nil {
		return "暂时无法完成企微身份绑定，请稍后重试。", err
	}
	if !allowed {
		return "绑定尝试过于频繁，请稍后重新生成绑定码。", errors.New("WeCom pairing rate limited")
	}
	pairing, err := s.workspace.TakeWeComPairingCode(ctx, s.weComIdentityCodec.PairingCodeHash(code))
	if errors.Is(err, sql.ErrNoRows) {
		return "绑定码无效或已过期。请回到 TuGantry 企业微信 Skill 页面重新生成。", err
	}
	if err != nil {
		return "暂时无法完成企微身份绑定，请稍后重试。", err
	}
	user, err := s.workspace.DirectoryUserByResourceKey(ctx, pairing.Owner)
	if err != nil {
		return "暂时无法验证 TuGantry 员工身份，请重新登录后生成绑定码。", err
	}
	ciphertext, err := s.weComIdentityCodec.Encrypt(senderUserID)
	var chatCiphertext string
	if err == nil {
		chatCiphertext, err = s.weComIdentityCodec.EncryptChatID(chatID)
	}
	if err == nil {
		err = s.workspace.UpsertWeComIdentity(ctx, workspace.WeComIdentity{
			Owner: pairing.Owner, CorpID: weComIdentityScope,
			UserLookup:     senderLookup,
			UserCiphertext: ciphertext, ChatCiphertext: chatCiphertext, DisplayName: user.DisplayName,
		})
	}
	if err == nil {
		_ = s.workspace.ClearWeComPairingAttempts(ctx, senderLookup)
	}
	if err != nil {
		slog.WarnContext(ctx, "WeCom employee pairing failed", "resource_key", pairing.Owner, "error", err)
		return "企微身份绑定失败。该企微身份可能已绑定其他 TuGantry 帐号，请先解除原绑定。", err
	}
	slog.InfoContext(ctx, "WeCom employee identity linked", "resource_key", pairing.Owner)
	return "企微身份绑定成功。现在可以回到 TuGantry，把当前任务绑定到企微。", nil
}

func (s *Server) refreshWeComChatID(ctx context.Context, owner, chatID string) error {
	identity, err := s.workspace.WeComIdentity(ctx, owner)
	if err != nil {
		return err
	}
	if identity.ChatCiphertext != "" {
		current, decryptErr := s.weComIdentityCodec.DecryptChatID(identity.ChatCiphertext)
		if decryptErr == nil && current == chatID {
			return nil
		}
	}
	ciphertext, err := s.weComIdentityCodec.EncryptChatID(chatID)
	if err != nil {
		return err
	}
	return s.workspace.UpdateWeComIdentityChat(ctx, owner, ciphertext)
}
