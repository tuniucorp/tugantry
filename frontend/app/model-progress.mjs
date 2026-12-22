import { updateLastAssistant } from "./process-records.mjs";

const phases = new Set(["model_waiting", "model_retrying", "model_compacting"]);
export function modelProgress(value) {
  if (!value || value.state !== "running" || !phases.has(value.phase) || typeof value.startedAt !== "string" || value.startedAt.length > 64 || !Number.isFinite(Date.parse(value.startedAt))) return null;
  if (value.phase === "model_retrying" && (!Number.isInteger(value.retryAttempt) || !Number.isInteger(value.retryMax) || value.retryAttempt < 1 || value.retryAttempt > value.retryMax || value.retryMax > 100)) return null;
  return { phase: value.phase, startedAt: value.startedAt, ...(value.phase === "model_retrying" ? { retryAttempt: value.retryAttempt, retryMax: value.retryMax } : {}) };
}

export function modelProgressText(progress, now = Date.now()) {
  if (progress?.phase === "model_retrying") return `模型响应异常，正在第 ${progress.retryAttempt}/${progress.retryMax} 次重试`;
  if (progress?.phase === "model_compacting") return "正在整理对话上下文…";
  if (progress?.phase !== "model_waiting") return "";
  return Math.max(0, now - Date.parse(progress.startedAt)) >= 30_000 ? "模型响应较慢，仍在等待；可停止本次任务。" : "正在等待模型响应…";
}

export function isModelRequestTooLarge(data) {
  return data?.code === "pi_rejected" && data.reason === "model_request_too_large" &&
    ["local", "upstream"].includes(data.source) && data.retryable === false;
}

export function applyModelProgress(messages, event) {
  if (event.type === "status") {
    const progress = modelProgress(event.data);
    return progress ? updateLastAssistant(messages, message => ({ ...message, modelProgress: progress, modelOutcome: undefined })) : messages;
  }
  if (["text_delta", "thinking_delta"].includes(event.type) && (typeof event.data !== "string" || !event.data)) return messages;
  if (!["text_delta", "thinking_delta", "tool_start", "done", "error"].includes(event.type)) return messages;
  const latest = messages.at(-1);
  const outcome = event.type !== "error" ? undefined : event.data?.code === "aborted" && latest?.engine !== "codex" ? "stopped"
    : isModelRequestTooLarge(event.data) ? "request_too_large"
    : event.data?.code === "scm_pr_preparation_incomplete" ? "scm_incomplete"
    : event.data?.code === "pi_rejected" ? (event.data.historyOnly === true ? "unconfirmed" : "failed") : undefined;
  if (!latest?.modelProgress && !latest?.modelOutcome && !outcome) return messages;
  return updateLastAssistant(messages, message => ({ ...message, modelProgress: undefined, modelOutcome: outcome }), false);
}

export function modelOutcomeText(outcome) {
  if (outcome === "stopped") return "本轮已停止。";
  if (outcome === "unconfirmed") return "本轮记录包含异常，最终状态待确认。请核对已有结果后再决定是否重试。";
  if (outcome === "request_too_large") return "本步内容超过模型请求大小上限，本轮已结束。可先查看已有文件，再指定要继续处理的图片、页码或局部区域。";
  if (outcome === "failed") return "模型调用失败，本轮已结束。请核对已有结果后再决定是否重试。";
  if (outcome === "scm_incomplete") return "PR 准备尚未完成，本轮已结束。请核对阅读进度和错误信息后继续准备。";
  return "";
}

export function finishModelProgress(messages) {
  return updateLastAssistant(messages, message => message.modelProgress ? { ...message, modelProgress: undefined } : message, false);
}
