import { createHash, randomUUID } from "node:crypto";
import { mkdir, mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

const fault = (status, code) => Object.assign(new Error(code), { status, code });

// One browser admission slot; terminal results are bounded and never contain a
// browser process. This is not a queue and is not shared across Worker replicas.
export class AuthSessions {
  constructor({ createAuth, browserReady = () => true, log = (event) => console.log(JSON.stringify(event)), observeResources = () => undefined, ttlMs = 300_000, maxEntries = 64, removeDirectory = (path) => rm(path, { recursive: true, force: true }) }) {
    this.createAuth = createAuth;
    this.browserReady = browserReady;
    this.log = log;
    this.observeResources = observeResources;
    this.ttlMs = ttlMs;
    this.maxEntries = maxEntries;
    this.removeDirectory = removeDirectory;
    this.entries = new Map();
    this.active = null;
    this.stopping = false;
  }

  async start(principal, correlation = {}) {
    if (this.stopping) throw fault(503, "worker_stopping");
    let entry = this.entries.get(principal);
    if (entry && (this.active === entry || entry.qr?.status().state === "persisting")) {
      await entry.started;
      return this.snapshot(entry);
    }
    if (this.active) throw fault(429, "worker_busy");
    if (entry) this.forget(entry);
    if (this.entries.size >= this.maxEntries) throw fault(429, "worker_busy");
    entry = { principal, attemptId: randomUUID(), authorizationId: randomUUID(), correlation: safeCorrelation(correlation), root: null, qr: null, timer: null, result: { state: "starting" } };
    // Reserve synchronously before the first mkdir/spawn await (including repeat
    // requests from different Backend replicas for the same employee).
    this.entries.set(principal, entry);
    this.active = entry;
    this.record(entry, "xhs_auth_started", { resources: this.observeResources() });
    entry.started = this.initialize(entry);
    await entry.started;
    return this.snapshot(entry);
  }

  async initialize(entry) {
    try {
      if (!this.browserReady()) {
        entry.result = { state: "failed", error: "browser_unavailable", stage: "checking_browser" };
        this.terminal(entry, entry.result);
        await this.cleanup(entry);
        return;
      }
      entry.root = await mkdtemp(join(tmpdir(), "tugantry-xhs-auth-"));
      for (const name of [".xiaohongshu-cli", ".cache", "runtime", "tmp"]) await mkdir(join(entry.root, name), { mode: 0o700 });
      if (this.stopping) throw fault(503, "worker_stopping");
      entry.qr = this.createAuth({
        home: entry.root,
        cookiePath: join(entry.root, ".xiaohongshu-cli", "cookies.json"),
        tempDir: join(entry.root, "tmp"),
        onExit: () => this.cleanup(entry),
        onTerminal: (result) => this.terminal(entry, result),
        onSMSDelivered: result => this.record(entry, "xhs_sms_delivered", result),
        onSMSCheckStarted: result => this.record(entry, "xhs_sms_check_started", result),
        onSMSChecked: result => this.record(entry, "xhs_sms_checked", result),
        onSMSLoginCheckpoint: result => this.record(entry, "xhs_sms_login_checkpoint", result),
        onSMSDispatchStarted: result => this.record(entry, "xhs_sms_dispatch_started", { ...result, resources: this.observeResources() }),
        onSMSDispatched: result => this.record(entry, "xhs_sms_dispatched", { ...result, resources: this.observeResources() }),
      });
      await entry.qr.start();
    } catch {
      entry.result = { state: "failed", error: "browser_launch_failed", stage: "starting_browser" };
      this.terminal(entry, entry.result);
      if (entry.qr?.running) await entry.qr.shutdown();
      else await this.cleanup(entry);
    }
  }

  record(entry, event, fields = {}) {
    this.log({ event, attemptId: entry.attemptId, resource_key_hash: createHash("sha256").update(entry.principal).digest("hex").slice(0, 24), ...entry.correlation, ...fields });
  }

  terminal(entry, result) {
    if (entry.terminalLogged) return;
    entry.terminalLogged = true;
    this.record(entry, "xhs_auth_finished", { state: result.state, error: result.error, stage: result.stage, ...(result.diagnostics ? { diagnostics: result.diagnostics } : {}) });
  }

  snapshot(entry, includeBundle = false) {
    return { ...(entry.qr ? entry.qr.status(includeBundle) : entry.result), attemptId: entry.attemptId, authorizationId: entry.authorizationId };
  }

  status(principal) {
    const entry = this.entries.get(principal);
    if (!entry || entry.qr?.status().state === "authorized") return null;
    return this.snapshot(entry, true);
  }

  observation(principal, authorizationId) {
    const entry = this.entries.get(principal);
    if (!entry || entry.authorizationId !== authorizationId) throw fault(404, "authorization_not_found");
    if (this.active !== entry) return { authorizationId, available: false, readOnly: true, ...(entry.qr?.status().smsDispatch ? { smsDispatch: entry.qr.status().smsDispatch } : {}) };
    if (Date.now() - (entry.lastObservationRead || 0) < 500) throw fault(429, "worker_busy");
    entry.lastObservationRead = Date.now();
    return { ...(entry.qr?.verificationObservation?.() || { available: false, readOnly: true }), authorizationId };
  }

  submitSMS(principal, input) {
    const entry = this.entries.get(principal);
    if (!entry || entry.authorizationId !== input.authorizationId) throw fault(404, "authorization_not_found");
    if (this.active !== entry || typeof entry.qr?.submitSMS !== "function") throw fault(409, "verification_unavailable");
    return { ...entry.qr.submitSMS(input), authorizationId: entry.authorizationId };
  }

  acknowledge(principal, attemptId, retain) {
    const entry = this.entries.get(principal);
    if (!entry || entry.attemptId !== attemptId) throw fault(409, "authorization_attempt_changed");
    const current = this.snapshot(entry, true);
    if (current.state === "authorized") return this.snapshot(entry);
    if (current.state !== "persisting" || !current.bundle) throw fault(409, "authorization_not_ready");
    // The local Bridge keeps the existing in-memory bundle behavior. Production
    // calls this only after the Backend has persisted the owned Secret.
    retain?.(current.bundle);
    entry.qr.acknowledge();
    return this.snapshot(entry);
  }

  cleanup(entry) {
    if (entry.cleanup) return entry.cleanup;
    entry.cleanup = (async () => {
      if (entry.root) await this.removeDirectory(entry.root);
      entry.root = null;
      this.record(entry, "xhs_auth_cleaned", { resources: this.observeResources() });
      if (this.active === entry) this.active = null;
      if (!this.stopping && this.entries.get(entry.principal) === entry) {
        entry.timer = setTimeout(() => this.forget(entry), this.ttlMs);
        entry.timer.unref?.();
      }
    })();
    // A failed cleanup keeps the admission slot occupied, never silently allowing
    // more sensitive directories to accumulate. Do not log the temporary path.
    entry.cleanup.catch(() => this.record(entry, "xhs_auth_cleanup_failed"));
    return entry.cleanup;
  }

  forget(entry) {
    clearTimeout(entry.timer);
    if (this.entries.get(entry.principal) === entry) this.entries.delete(entry.principal);
    if (entry.qr) entry.qr.bundle = "";
  }

  async close() {
    this.stopping = true;
    const entries = [...this.entries.values()];
    for (const entry of entries) clearTimeout(entry.timer);
    await Promise.allSettled(entries.map(async (entry) => {
      entry.qr?.shutdown();
      await entry.started;
      await entry.qr?.closed();
      await this.cleanup(entry);
      this.forget(entry);
    }));
  }
}

function safeCorrelation(value) {
  const result = {};
  if (typeof value.traceID === "string" && /^[0-9a-f]{32}$/.test(value.traceID)) result.trace_id = value.traceID;
  if (typeof value.username === "string" && /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(value.username)) result.username = value.username;
  return result;
}
