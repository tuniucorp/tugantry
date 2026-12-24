package httpapi

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"time"

	"tugantry/backend/internal/dingtalkbot"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func (s *Server) processDingTalkPersonalMessage(ctx context.Context, message dingtalkbot.Message, progress func(dingtalkbot.Progress) error) (string, error) {
	if !s.dingTalkIdentityLinkingAvailable() {
		return "钉钉机器人单聊绑定暂不可用。", errors.New("DingTalk identity linking unavailable")
	}
	if message.HasImages() {
		return "钉钉机器人单聊当前只支持文本消息；图片请在 TuGantry 工作区发送。", nil
	}
	if code, ok := dingTalkPairingCodeFromMessage(message); ok {
		return s.completeDingTalkPairing(ctx, message.SenderCorpID, message.SenderStaffID, code)
	}
	lookup := s.dingTalkIdentityCodec.Lookup(message.SenderCorpID, message.SenderStaffID)
	owner, err := s.workspace.DingTalkOwnerByLookup(ctx, lookup)
	if errors.Is(err, sql.ErrNoRows) {
		return "尚未识别到你的 TuGantry 帐号。请在 TuGantry 的钉钉授权页生成绑定码，再在这里发送“绑定 XXXXX-XXXXX”。", err
	}
	if err != nil {
		return "暂时无法验证钉钉身份，请稍后重试。", err
	}
	binding, err := s.workspace.DingTalkPersonalTaskBinding(ctx, owner.ResourceKey)
	if errors.Is(err, sql.ErrNoRows) {
		return "尚未绑定任务。请在 TuGantry 任务中输入“将当前任务绑定到我的钉钉”。", err
	}
	if err != nil {
		return "暂时无法读取任务绑定，请稍后重试。", err
	}
	task, err := s.resolveTask(ctx, owner.ResourceKey, binding.TaskID)
	if err != nil {
		return "绑定的任务当前不可用，请回到 TuGantry 重新绑定。", err
	}
	runBytes := make([]byte, 16)
	if _, err = rand.Read(runBytes); err != nil {
		return "暂时无法创建任务执行标识，请稍后再试。", err
	}
	runID := hex.EncodeToString(runBytes)
	if _, err = s.workspace.RegisterActiveTaskRun(ctx, task.ID, runID, owner.Subject, 2*s.cfg.RequestTimeout+time.Minute); errors.Is(err, workspace.ErrTaskRunActive) {
		item, queueErr := s.workspace.EnqueueTaskTurn(ctx, workspace.TaskTurnQueueItem{TaskID: task.ID, Owner: owner.ResourceKey, ActorResource: owner.ResourceKey, ActorSubject: owner.Subject, ExecutionProfile: "owner_normal", Source: "dingtalk", Message: strings.TrimSpace(message.Text)})
		if queueErr != nil {
			return "当前任务正在执行，等待队列也暂时不可用，请稍后再试。", queueErr
		}
		slog.InfoContext(ctx, "DingTalk personal turn queued", "resource_key", owner.ResourceKey, "task_id", task.ID, "queue_id", item.ID)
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
					return progress(dingtalkbot.Progress{Content: answer.String(), Status: dingtalkbot.StatusInputting})
				}
			}
		}
		return nil
	})
	if errors.Is(err, runtime.ErrRuntimeStreamInterrupted) {
		keepActive = !terminalSeen
		return "连接暂时中断，任务仍在执行；可以在 TuGantry 工作区查看并继续接收进度。", nil
	}
	if err != nil {
		return "本次任务执行失败，请稍后重试。", err
	}
	_ = s.workspace.TouchSharedTask(context.WithoutCancel(ctx), task.ID)
	return answer.String(), nil
}

func dingTalkPairingCodeFromMessage(message dingtalkbot.Message) (string, bool) {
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

func (s *Server) completeDingTalkPairing(ctx context.Context, corpID, staffID, code string) (string, error) {
	lookup := s.dingTalkIdentityCodec.Lookup(corpID, staffID)
	allowed, err := s.workspace.AllowDingTalkPairingAttempt(ctx, lookup)
	if err != nil {
		return "暂时无法完成钉钉身份绑定，请稍后重试。", err
	}
	if !allowed {
		return "绑定尝试过于频繁，请稍后重新生成绑定码。", errors.New("DingTalk pairing rate limited")
	}
	pairing, err := s.workspace.TakeDingTalkPairingCode(ctx, s.dingTalkIdentityCodec.PairingCodeHash(code))
	if errors.Is(err, sql.ErrNoRows) {
		return "绑定码无效或已过期。请回到 TuGantry 钉钉授权页重新生成。", err
	}
	if err != nil {
		return "暂时无法完成钉钉身份绑定，请稍后重试。", err
	}
	user, err := s.workspace.DirectoryUserByResourceKey(ctx, pairing.Owner)
	if err != nil {
		return "暂时无法验证 TuGantry 员工身份，请重新登录后生成绑定码。", err
	}
	ciphertext, err := s.dingTalkIdentityCodec.Encrypt(staffID)
	if err == nil {
		err = s.workspace.UpsertDingTalkIdentity(ctx, workspace.DingTalkIdentity{Owner: pairing.Owner, CorpID: corpID, StaffLookup: lookup, StaffCiphertext: ciphertext, DisplayName: user.DisplayName})
	}
	if err == nil {
		_ = s.workspace.ClearDingTalkPairingAttempts(ctx, lookup)
	}
	if err != nil {
		slog.WarnContext(ctx, "DingTalk employee pairing failed", "resource_key", pairing.Owner, "error", err)
		return "钉钉身份绑定失败。该钉钉身份可能已绑定其他 TuGantry 帐号，请先解除原绑定。", err
	}
	slog.InfoContext(ctx, "DingTalk employee identity linked", "resource_key", pairing.Owner)
	return "钉钉身份绑定成功。现在可以回到 TuGantry，把当前任务绑定到钉钉单聊。", nil
}
