import { authenticationRedirectPath } from "../session-monitor.mjs";
import { APP_BRAND_NAME } from "../brand.mjs";

const unknownMessage = "初始化结果暂时无法确认。请重新查询状态或联系管理员，不要重复初始化。";
const attemptPattern = /^[a-f0-9]{32}$/;

// The URL carries no identity, attempt, or authorization. All state comes from
// the signed-in employee's existing APIs; checks never warm or initialize.
export function createInitializationFlow(request, onChange, brandName = APP_BRAND_NAME) {
  let current = { phase: "loading" };
  let revision = 0, disposed = false, busy = false;
  let readController;
  const attempted = new Set();
  const publish = (state) => {
    current = state;
    if (!disposed) onChange(state);
  };
  const live = (version) => !disposed && version === revision;
  async function api(path, init = {}) {
    const response = await request(path, { credentials: "include", cache: "no-store", redirect: "error", ...init });
    const body = await response.json().catch(() => null);
    if (!response.ok) throw Object.assign(new Error("request_failed"), { status: response.status, body });
    if (!body || typeof body !== "object" || Array.isArray(body)) throw new Error("invalid_response");
    return body;
  }
  function loginState(error) {
    if (error.status !== 401) return null;
    const loginPath = authenticationRedirectPath(error.body?.error);
    return loginPath ? { phase: "login", loginPath } : null;
  }
  async function check() {
    if (busy || disposed) return;
    const version = ++revision;
    readController?.abort();
    const controller = new AbortController();
    readController = controller;
    const timer = setTimeout(() => controller.abort(), 15_000);
    publish({ phase: "loading" });
    try {
      const me = await api("/api/v1/me", { signal: controller.signal });
      if (!live(version)) return;
      if (typeof me.username !== "string" || !me.username.trim()) throw new Error("identity_unavailable");
      const account = typeof me.displayName === "string" && me.displayName.trim()
        ? `${me.displayName}（${me.username}）` : me.username;
      const status = await api("/api/v1/runtime/status", { signal: controller.signal });
      if (!live(version)) return;
      if (status.state === "ready") {
        publish({ phase: "ready", account, message: `当前工作空间已就绪，无需初始化。可以返回 ${brandName} 继续使用。` });
      } else if (status.state === "failed" && status.errorCode === "navigation_missing" && attemptPattern.test(status.attemptId || "")) {
        if (attempted.has(status.attemptId)) publish({ phase: "unknown", account, message: unknownMessage });
        else publish({ phase: "eligible", account, attemptId: status.attemptId });
      } else {
        publish({ phase: "blocked", account, message: `当前工作空间不符合此入口的处理条件。请返回 ${brandName} 查看启动状态，或联系管理员核对。` });
      }
    } catch (error) {
      if (live(version)) publish(loginState(error) || { phase: "error", message: "暂时无法读取账号或工作空间状态，请重新检查。" });
    } finally {
      clearTimeout(timer);
    }
  }
  async function initialize(confirmedAttempt) {
    if (busy || disposed || current.phase !== "eligible" || confirmedAttempt !== current.attemptId || attempted.has(confirmedAttempt)) return;
    const { account, attemptId } = current;
    const version = ++revision;
    busy = true;
    attempted.add(attemptId);
    publish({ phase: "initializing", account, attemptId });
    try {
      const body = await api("/api/v1/runtime/initialize-empty", {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ attemptId, noticeVersion: 1, confirmed: true }),
      });
      if (!live(version)) return;
      if (body.state !== "ready" || body.attemptId !== attemptId) throw new Error("invalid_initialization_response");
      publish({ phase: "ready", account, message: "初始化已完成，默认项目和任务已准备好。可以进入工作空间开始使用。" });
    } catch (error) {
      if (!live(version)) return;
      const login = loginState(error);
      if (login) publish(login);
      else if (error.status >= 400 && error.status < 500) publish({ phase: "blocked", account,
        message: typeof error.body?.message === "string" ? error.body.message : "初始化未通过检查，现有文件和备份保留。请联系管理员核对。" });
      else publish({ phase: "unknown", account, message: unknownMessage });
    } finally {
      busy = false;
    }
  }
  return { check, initialize, dispose() { disposed = true; revision++; readController?.abort(); } };
}
