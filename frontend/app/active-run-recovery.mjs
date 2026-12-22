import { isModelRequestTooLarge } from "./model-progress.mjs";
import { attachmentFailureMessage, isAttachmentFailureReason } from "./composer-attachments.mjs";
import { workspaceDiskFullMessage } from "./workspace-storage.mjs";
import { updateLastAssistant } from "./process-records.mjs";
const activeHistoryClockSkewMs = 30_000;

export function isProcessFoldedEvent(eventType, data) {
  return eventType === "process_folded" && data?.reason === "process_window";
}

export function markProcessFolded(messages) {
  return updateLastAssistant(messages, (message) => (message.processFolded ? message : { ...message, processFolded: true }), false);
}

/** An absent observation index requires native history, not a new Turn. */
export function taskRunNeedsHistory(status, code, observing) {
  return observing && status === 404 && code === "active_run_not_found";
}

function belongsToActiveRunWindow(historyCreatedAt, runStartedAt) {
  const historyTime = Date.parse(historyCreatedAt || "");
  const runTime = Date.parse(runStartedAt || "");
  return Number.isFinite(historyTime) &&
    Number.isFinite(runTime) &&
    historyTime >= runTime - activeHistoryClockSkewMs;
}

/**
 * Reuse a partially persisted active Turn when native history already contains
 * it. The run journal is replayed from sequence zero, so clear the incomplete
 * assistant projection before applying journal events.
 *
 * @param {Array<Record<string, any>>} messages
 * @param {{ taskId: string, runId: string, message: string, startedAt: string, engine: string, actorUsername?: string }} active
 * @returns {Array<Record<string, any>>}
 */
export function beginActiveRunReplay(messages, active) {
  // A projected turn can include guidance messages and several assistant
  // sections. The journal replaces that whole tail, not just the last pair.
  const turnID = messages.at(-1)?.historyTurnId;
  const projectedStart = turnID ? messages.findLastIndex(message => message.historyTurnId === turnID && message.id === `${turnID}:user`) : -1;
  const turnStart = projectedStart >= 0 && messages.slice(projectedStart).every(message => message.historyTurnId === turnID) ? projectedStart : messages.length - 2;
  const user = messages[turnStart];
  const assistant = projectedStart === turnStart
    ? messages.slice(turnStart + 1).find(message => message.role === "assistant") || { id: `${turnID}:assistant`, role: "assistant", kind: "agent", text: "", createdAt: user?.createdAt, engine: user?.engine }
    : messages.at(-1);
  const actorMatches = !active.actorUsername || !user?.actorUsername || user.actorUsername === active.actorUsername;
  const matchesPersistedTail = user?.role === "user" &&
    user.kind !== "chat" &&
    assistant?.role === "assistant" &&
    (user.text === active.message || Boolean(active.inputDigest && user.inputDigest === active.inputDigest)) &&
    actorMatches &&
    belongsToActiveRunWindow(user.createdAt, active.startedAt);

  if (matchesPersistedTail) {
    return [
      ...messages.slice(0, turnStart),
      {
        ...user,
        text: active.message,
        ...(user.historyDetail ? { historyDetail: undefined } : {}),
        ...(user.historyContent ? { historyContent: undefined } : {}),
        actorUsername: active.actorUsername || user.actorUsername,
      },
      {
        ...assistant,
        text: "",
        process: [],
        ...(assistant.historyContent ? { historyContent: undefined } : {}),
        ...(assistant.modelProgress ? { modelProgress: undefined } : {}),
        ...(assistant.modelOutcome ? { modelOutcome: undefined } : {}),
      },
    ];
  }

  return [
    ...messages,
    {
      id: `${active.taskId}:${active.runId}:user`,
      role: "user",
      kind: "agent",
      text: active.message,
      createdAt: active.startedAt,
      engine: active.engine,
      actorUsername: active.actorUsername || undefined,
    },
    {
      id: `${active.taskId}:${active.runId}:assistant`,
      role: "assistant",
      kind: "agent",
      text: "",
      createdAt: active.startedAt,
      engine: active.engine,
    },
  ];
}

/**
 * The Backend active-run index is authoritative once no local stream
 * controller owns the task. Use an explicit inactive response to reconcile a
 * browser-only running marker left behind by a terminal-frame race.
 *
 * @param {{ active?: boolean, runId?: string } | null | undefined} active
 * @param {boolean} hasLocalController
 * @returns {boolean}
 */
export function shouldClearStaleRunState(active, hasLocalController) {
  return !hasLocalController && (active?.active !== true || !active.runId);
}

export function isWorkspaceDiskFullCode(code) {
  return code === "workspace_disk_full";
}

/**
 * Runtime reports an accepted user cancellation as an `error` terminal event
 * with code `aborted`. It ends the Run but is not an Agent failure and must not
 * surface the generic failure banner.
 *
 * @param {unknown} code
 * @param {unknown} [data]
 * @param {{ shared?: boolean }} [options]
 * @returns {string | null}
 */
export function taskRunTerminalErrorMessage(code, data, options) {
  if (isModelRequestTooLarge(data)) return "请缩小本步所需的材料范围后继续。";
  if (code === "aborted") return null;
  if (code === "workspace_disk_full") return workspaceDiskFullMessage({ shared: Boolean(options?.shared) });
  if (isAttachmentFailureReason(code)) return attachmentFailureMessage(code);
  if (code === "task_busy") return "已有成员正在运行这个任务，请等待当前 Turn 完成。";
  if (code === "event_buffer_limit") return "本轮处理步骤过多，已停止。请先检查已有文件，再分步继续未完成的部分。";
  if (code === "journal_persist_failed") return "任务记录保存失败，本次结果不明确，请先检查已有结果。";
  if (code === "runtime_restarted") return "运行环境在任务执行期间重启，本次结果不明确，请检查任务输出后再决定是否重试。";
  if (code === "codex_retry_failed") return "无法准备重试，原会话已保留。请发送一条新消息继续，或联系管理员。";
  if (code === "scm_pr_preparation_incomplete") return "PR 准备尚未完成，本轮已结束。请核对阅读进度和错误信息后继续准备，当前不能确认创建。";
  return "Agent 运行失败，请稍后重试";
}

/**
 * A transport failure after Runtime advertised resumable delivery is safe to
 * retry with the same run id and event cursor. Before that capability is
 * observed, or after bounded retries are exhausted, surface a deterministic
 * message instead of leaking browser-specific errors such as Safari's
 * `Load failed`.
 *
 * @param {boolean} resumable
 * @param {number} reconnects
 * @param {number} [maximumReconnects]
 * @returns {string | null}
 */
export function taskRunTransportFailureMessage(resumable, reconnects, maximumReconnects = 20) {
  if (!resumable) {
    return "实时连接已中断，当前运行环境尚未确认安全续传；请重新打开任务检查结果，不要直接重复请求。";
  }
  if (reconnects >= maximumReconnects) {
    return "实时连接多次中断，任务仍由运行环境保留；请稍后重新打开任务查看结果。";
  }
  return null;
}
