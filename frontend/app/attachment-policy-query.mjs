import { effectiveAttachmentPolicy, legacyAttachmentPolicy } from "./composer-attachments.mjs";

export const attachmentPolicyQueryTimeoutMs = 4000;
const fallback = (state, reason) => ({ state, reason, policy: legacyAttachmentPolicy });

export function attachmentPolicyResponse(response, body) {
  if (response.status === 403 || body?.error === "task_not_found") return fallback("forbidden");
  if (body?.error === "runtime_engine_mismatch") return fallback("engine-mismatch");
  if (["runtime_not_ready", "navigation_not_ready"].includes(body?.reason)) return fallback("waiting-runtime", body.reason);
  if (body?.reason === "capacity_pending_validation") return fallback("capacity-pending", body.reason);
  if (body?.reason === "backend_legacy") return fallback("backend-legacy", body.reason);
  if (response.ok && ["legacy", "enhanced"].includes(body?.state)) {
    const policy = effectiveAttachmentPolicy(body);
    if (body.state === "enhanced" && policy === legacyAttachmentPolicy) return fallback("failed", "attachment_policy_unavailable");
    const extensions = Array.isArray(body.extensions) ? body.extensions.filter(item => typeof item === "string") : undefined;
    return extensions && extensions.length > 0 ? { state: body.state, reason: body.reason, policy, extensions } : { state: body.state, reason: body.reason, policy };
  }
  return fallback("failed", body?.reason === "attachment_policy_timeout" ? body.reason : "attachment_policy_unavailable");
}

// Cancellation belongs to this read only. It never owns an upload controller.
export function startAttachmentPolicyQuery(taskId, { fetch: fetcher = globalThis.fetch, onChange, onUnauthorized = () => {}, timeoutMs = attachmentPolicyQueryTimeoutMs }) {
  const controller = new AbortController();
  let cancelled = false, settled = false;
  const publish = value => { if (!cancelled) onChange(value); };
  publish(fallback("loading"));
  const timer = setTimeout(() => {
    if (cancelled || settled) return;
    settled = true;
    controller.abort();
    publish(fallback("failed", "attachment_policy_timeout"));
  }, timeoutMs);
  let request;
  try { request = fetcher(`/api/v1/tasks/${encodeURIComponent(taskId)}/attachment-policy`, { credentials: "include", signal: controller.signal, cache: "no-store" }); }
  catch (error) { request = Promise.reject(error); }
  const finished = Promise.resolve(request).then(async response => {
    const body = await response.json().catch(() => null);
    if (cancelled || settled) return;
    settled = true;
    clearTimeout(timer);
    if (response.status === 401) { onUnauthorized(); return; }
    publish(attachmentPolicyResponse(response, body));
  }).catch(() => {
    if (cancelled || settled) return;
    settled = true;
    clearTimeout(timer);
    publish(fallback("failed", "attachment_policy_unavailable"));
  });
  return { finished, cancel() { cancelled = true; clearTimeout(timer); controller.abort(); } };
}

export function attachmentPolicyNotice(capability) {
  const state = capability?.state || "waiting-runtime";
  if (["legacy", "enhanced"].includes(state)) {
    return capability.reason === "runtime_update_required" ? { message: "当前按现有限制上传，可在设置中更新运行环境。", retry: false, loading: false, blocked: false } : null;
  }
  const message = ({
    loading: "正在检查上传限制…",
    "waiting-runtime": capability?.reason ? "运行环境暂未就绪，当前按原规则上传。" : "运行环境恢复后将检查上传限制，当前按原规则上传。",
    forbidden: "当前任务访问权限已变更，请重新选择任务。",
    "engine-mismatch": "当前任务与运行环境不匹配，请在设置中切换运行环境。",
    "capacity-pending": "当前按原规则上传，新额度将在验收后开放。",
    "backend-legacy": "当前按原规则上传，扩容尚未开放。",
  })[state] || "上传限制检查失败，当前按原规则上传。";
  return { message, retry: ["failed", "unconfirmed", "backend-legacy", "capacity-pending"].includes(state) || (state === "waiting-runtime" && Boolean(capability?.reason)), loading: state === "loading", blocked: ["forbidden", "engine-mismatch"].includes(state) };
}
