export class HistoryReadError extends Error {
  constructor(code = "history_unavailable", status = 0) {
    super(historyErrorMessage(code));
    this.code = code;
    this.name = "HistoryReadError";
    this.status = status;
  }
}

export function historyErrorMessage(code) {
  if (["task_not_found", "unauthorized", "forbidden"].includes(code)) return "历史记录已不可访问，请重新选择任务。";
  if (code === "history_runtime_update_required") return "历史记录暂时无法可靠读取。请在设置中检查运行环境更新，再重新读取。";
  if (code === "history_snapshot_expired") return "历史记录在读取期间发生变化，请重新读取最新记录。";
  if (code === "history_indexing") return "历史记录仍在整理，请稍后重新读取。";
  return "历史记录读取失败。请重新读取，当前内容会保留。";
}

let activeReads = 0;
const waitingReads = [];
function pumpHistoryReads() {
  while (activeReads < 2 && waitingReads.length) {
    const item = waitingReads.shift();
    item.signal?.removeEventListener("abort", item.abort);
    if (item.signal?.aborted) { item.reject(new DOMException("Aborted", "AbortError")); continue; }
    activeReads++;
    Promise.resolve().then(item.action).then(item.resolve, item.reject).finally(() => { activeReads--; pumpHistoryReads(); });
  }
}

function withHistoryRead(action, signal) {
  if (signal?.aborted) return Promise.reject(new DOMException("Aborted", "AbortError"));
  return new Promise((resolve, reject) => {
    const item = { action, signal, resolve, reject, abort: null };
    item.abort = () => {
      const index = waitingReads.indexOf(item);
      if (index >= 0) waitingReads.splice(index, 1);
      reject(new DOMException("Aborted", "AbortError"));
    };
    signal?.addEventListener("abort", item.abort, { once: true });
    waitingReads.push(item); pumpHistoryReads();
  });
}

export async function historyInputDigest(message) {
  if (!globalThis.crypto?.subtle) return "";
  const bytes = new Uint8Array(message.length * 2);
  const view = new DataView(bytes.buffer);
  for (let index = 0; index < message.length; index += 1) view.setUint16(index * 2, message.charCodeAt(index), true);
  const hash = await globalThis.crypto.subtle.digest("SHA-256", bytes);
  return Array.from(new Uint8Array(hash), (byte) => byte.toString(16).padStart(2, "0")).join("");
}

function pause(milliseconds, signal) {
  return new Promise((resolve, reject) => {
    const abort = () => { clearTimeout(timer); reject(new DOMException("Aborted", "AbortError")); };
    const timer = setTimeout(() => { signal?.removeEventListener("abort", abort); resolve(); }, milliseconds);
    signal?.addEventListener("abort", abort, { once: true });
    if (signal?.aborted) abort();
  });
}

export async function loadPiHistory(taskId, fetcher, signal, before = "", detail = false, { now = Date.now, wait = pause, timeoutMs = 30000, formatVersion = 2, preferV3 = false, section = "", retryInitialSnapshot = false } = {}) {
  const route = detail ? `/history/detail?cursor=${encodeURIComponent(before)}${formatVersion === 3 ? `&format=cursor-v3&section=${section}` : ""}`
    : `/history?limit=6&format=cursor-v${formatVersion}${preferV3 ? "&prefer=cursor-v3" : ""}${before ? `&before=${encodeURIComponent(before)}` : ""}`;
  const deadline = now() + timeoutMs;
  let canRetrySnapshot = retryInitialSnapshot && !before && !detail;
  const fetchPage = async () => {
    const response = await fetcher(`/api/v1/tasks/${encodeURIComponent(taskId)}${route}`, { credentials: "include", signal });
    return { response, data: await response.json() };
  };
  for (;;) {
    let page;
    try {
      page = await withHistoryRead(fetchPage, signal);
      if (canRetrySnapshot && page.response.status === 409 && page.data?.error === "history_snapshot_expired") {
        canRetrySnapshot = false;
        // Another task may use the available slot before this retry runs.
        const conflict = page;
        const canRetryNow = () => now() < deadline && globalThis.document?.visibilityState !== "hidden";
        if (canRetryNow()) page = await withHistoryRead(() => canRetryNow() ? fetchPage() : conflict, signal);
      }
    } catch (error) {
      if (error?.name === "AbortError") throw error;
      throw new HistoryReadError();
    }
    if (signal?.aborted) throw new DOMException("Aborted", "AbortError");
    const { response, data } = page;
    if (!response.ok) throw new HistoryReadError(data?.error, response.status);
    if (data?.formatVersion !== formatVersion && !(preferV3 && data?.formatVersion === 3)) throw new HistoryReadError("history_runtime_update_required");
    if (response.status === 202 && data.state === "indexing") {
      if (now() >= deadline) throw new HistoryReadError("history_indexing");
      await wait(Math.min(2000, deadline - now()), signal);
      continue;
    }
    if (!["ready", "empty"].includes(data.state) || !Array.isArray(data.turns) ||
        (data.state === "empty") !== (data.turns.length === 0) || typeof data.snapshot !== "string" || !data.snapshot) throw new HistoryReadError();
    if (data.turns.some((turn) => !turn || typeof turn.id !== "string" || typeof turn.message !== "string" || !Array.isArray(turn.events))) throw new HistoryReadError();
    if (data.formatVersion === 3 && data.turns.some(turn => ["contentCursor", "inputCursor", "detailCursor", "readCursor"].some(field =>
      turn[field] !== undefined && (typeof turn[field] !== "string" || turn[field].length > 512 || /[\r\n\0]/u.test(turn[field]))))) throw new HistoryReadError();
    const hasMore = data.hasMore === true;
    const nextCursor = typeof data.nextCursor === "string" ? data.nextCursor : "";
    if (hasMore && (!nextCursor || nextCursor === before) || detail && (hasMore || data.turns.length === 0)) throw new HistoryReadError();
    if (data.formatVersion === 3 && detail && (data.turns.length !== 1 || data.turns[0].readCursor !== before)) throw new HistoryReadError();
    return {
      turns: data.turns,
      nextCursor,
      hasMore,
      formatVersion: data.formatVersion,
      snapshot: data.snapshot,
      ...(!before && !detail && data.contextUsage ? { contextUsage: data.contextUsage } : {}),
    };
  }
}

export function loadPiConversation(taskId, fetcher, signal, before = "", formatVersion, retryInitialSnapshot = false) {
  return loadPiHistory(taskId, fetcher, signal, before, false, { formatVersion: formatVersion || 2, preferV3: !formatVersion, retryInitialSnapshot });
}

export function loadPiConversationDetail(taskId, fetcher, signal, cursor, section = "content") {
  return loadPiHistory(taskId, fetcher, signal, cursor, true, { formatVersion: 3, section });
}

export function appendHistoryDetail(turn, pieces) {
  const next = { ...turn, events: turn.events.map(copyEvent) };
  for (const piece of pieces) {
    if (piece.id !== next.id || !Number.isSafeInteger(next.fragment?.position) ||
        piece.fragment?.position !== next.fragment.position + 1) throw new HistoryReadError();
    next.message += piece.message;
    next.fragment = piece.fragment;
    next.detailCursor = piece.detailCursor;
    for (const event of piece.events) {
      const last = next.events.at(-1);
      if (event.type === "user_guidance" && last?.type === event.type && last.data?.id === event.data?.id) {
        last.data = { ...last.data, message: last.data.message + event.data.message };
      } else next.events.push(copyEvent(event));
    }
  }
  return next;
}

function copyEvent(event) {
  return event.type === "user_guidance" ? { ...event, data: { ...event.data } } : event;
}
