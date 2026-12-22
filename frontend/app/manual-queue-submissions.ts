type Scope = { username: string; taskId: string };
export type QueueDraft<A> = { text: string; attachments: A[] };
type Receipt = { id: string; status: string };
type Callbacks<A> = {
  detach: (draft: QueueDraft<A>) => void;
  accepted: (receipt: Receipt, draft?: QueueDraft<A>) => void;
  rejected: (reason: string, draft: QueueDraft<A>, id: string) => void;
};
type Attempt<A> = {
  id: string;
  draft?: QueueDraft<A>;
  phase: "writing" | "checking" | "unknown";
  notice?: string;
  reentered?: boolean;
};

const idPattern = /^[0-9a-f]{32}$/;
const statuses = new Set(["waiting", "dispatching", "running", "steering", "steered", "completed", "failed", "canceled"]);
const unsupported = "当前服务版本暂时无法查询入队结果，请稍后重查。刷新前请先保存草稿和附件。";
const missing = "尚未查到这次提交。可以再次查询，或使用原编号重试。";

function snapshotDraft<A extends { id: string }>(draft: QueueDraft<A>): QueueDraft<A> {
  return { text: draft.text, attachments: draft.attachments.map(file => ({ ...file })) };
}

function storageKey(scope: Scope) {
  return "tugantry.queue-submission.v1/" + encodeURIComponent(scope.username) + "/" + encodeURIComponent(scope.taskId);
}

function storedID(scope: Scope) {
  if (!scope.username) return;
  try {
    const id = sessionStorage.getItem(storageKey(scope));
    if (id && idPattern.test(id)) return id;
  } catch { /* The current page can still reconcile in memory. */ }
}

function remember(scope: Scope, id: string, finished = false) {
  if (!scope.username) return;
  const key = storageKey(scope);
  try {
    if (!finished) sessionStorage.setItem(key, id);
    else if (sessionStorage.getItem(key) === id) sessionStorage.removeItem(key);
  } catch { /* Storage is optional. */ }
}

type Result = { receipt: Receipt } | { rejected: string } | { uncertain: string };

export class ManualQueueSubmissions<A extends { id: string }> {
  private pending = new Map<string, Attempt<A>>();
  private fetcher: typeof fetch;
  private changed: () => void;

  constructor(fetcher: typeof fetch, changed: () => void) {
    this.fetcher = fetcher;
    this.changed = changed;
  }

  current(scope: Scope) { return this.pending.get(storageKey(scope)); }

  // Guard the form even in the brief interval before the recovery effect runs.
  blocked(scope: Scope) { return !!this.current(scope) || !!storedID(scope); }

  start(scope: Scope, draft: QueueDraft<A>, callbacks: Callbacks<A>) {
    if (this.blocked(scope)) return;
    const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, "0")).join("");
    const attempt: Attempt<A> = { id, phase: "writing", draft: snapshotDraft(draft) };
    this.pending.set(storageKey(scope), attempt);
    remember(scope, id);
    callbacks.detach(draft);
    this.changed();
    return this.write(scope, attempt, callbacks, false);
  }

  recover(scope: Scope, callbacks: Callbacks<A>) {
    if (this.current(scope)) return;
    const id = storedID(scope);
    if (!id) return;
    const attempt: Attempt<A> = { id, phase: "checking" };
    this.pending.set(storageKey(scope), attempt);
    return this.check(scope, attempt, callbacks);
  }

  recheck(scope: Scope, callbacks: Callbacks<A>) {
    const attempt = this.current(scope);
    if (attempt?.phase === "unknown") return this.check(scope, attempt, callbacks);
  }

  retry(scope: Scope, reentered: QueueDraft<A> | undefined, callbacks: Callbacks<A>) {
    const attempt = this.current(scope);
    if (attempt?.phase !== "unknown" || (!attempt.draft && !reentered)) return;
    attempt.phase = "writing";
    if (!attempt.draft && reentered) {
      attempt.draft = snapshotDraft(reentered);
      attempt.reentered = true;
      callbacks.detach(reentered);
    }
    this.changed();
    return this.write(scope, attempt, callbacks, true);
  }

  private async request(scope: Scope, attempt: Attempt<A>, write: boolean): Promise<Result> {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 30_000);
    try {
      const path = "/api/v1/tasks/" + encodeURIComponent(scope.taskId) + "/queue/submissions/" + attempt.id;
      const draft = write ? attempt.draft : undefined;
      const response = await this.fetcher(path, {
        method: write ? "PUT" : "GET", credentials: "include", cache: "no-store", signal: controller.signal,
        ...(draft && { headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ message: draft.text.trim(), attachmentIds: draft.attachments.map(item => item.id) }) }),
      });
      const data = await response.json().catch(() => null);
      if ((response.status === 200 || (write && response.status === 202)) &&
          typeof data?.id === "string" && idPattern.test(data.id) && statuses.has(data.status)) {
        return { receipt: { id: data.id, status: data.status } };
      }
      if (response.status === 404 && data?.error === "queue_submission_not_found") return { uncertain: missing };
      if (response.status === 405 || (response.status === 404 && data?.error !== "task_not_found")) {
        return write ? { rejected: "queue_submission_unsupported" } : { uncertain: unsupported };
      }
      if (!write && (response.status === 403 || data?.error === "task_not_found")) {
        return { uncertain: "当前账号无法查询这条请求，请检查任务访问权限。" };
      }
      if (write && response.status >= 400 && response.status < 500 && response.status !== 408 && typeof data?.error === "string") {
        return { rejected: data.error };
      }
    } catch { /* A failed or interrupted exchange may already have committed. */ }
    finally { clearTimeout(timer); }
    return { uncertain: "暂时无法确认入队结果，请再次查询或使用原编号重试。" };
  }

  private finish(scope: Scope, attempt: Attempt<A>) {
    this.pending.delete(storageKey(scope));
    remember(scope, attempt.id, true);
    this.changed();
  }

  private async write(scope: Scope, attempt: Attempt<A>, callbacks: Callbacks<A>, retry: boolean) {
    const result = await this.request(scope, attempt, true);
    if ("receipt" in result) {
      this.finish(scope, attempt);
      callbacks.accepted(result.receipt, attempt.draft);
    } else if ("rejected" in result && !(retry && result.rejected === "queue_submission_unsupported")) {
      this.finish(scope, attempt);
      callbacks.rejected(result.rejected, attempt.draft!, attempt.id);
    } else {
      await this.check(scope, attempt, callbacks);
    }
  }

  private async check(scope: Scope, attempt: Attempt<A>, callbacks: Callbacks<A>) {
    attempt.phase = "checking";
    this.changed();
    const result = await this.request(scope, attempt, false);
    if ("receipt" in result && attempt.reentered) {
      // A GET proves the original intent exists, but cannot compare text re-entered after a reload.
      attempt.phase = "unknown";
      attempt.notice = "已查到原提交。请使用原编号重试，以核对重新输入的内容。";
      this.changed();
      return;
    }
    if ("receipt" in result) {
      this.finish(scope, attempt);
      callbacks.accepted(result.receipt, attempt.draft);
    } else {
      attempt.phase = "unknown";
      attempt.notice = "uncertain" in result ? result.uncertain : missing;
      this.changed();
    }
  }
}
