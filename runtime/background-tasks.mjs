import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { join, resolve as resolvePath } from "node:path";
import { ownerCommandViolation } from "./owner-policy.mjs";
import { finalizeRuntimeEnvironment } from "./runtime-environment.mjs";

const SECRET_ENV_PATTERN = /(?:_TOKEN|_SECRET|_PASSWORD|_API_KEY|_PRIVATE_KEY|_ACCESS_KEY)$/iu;
const INTERNAL_ENV_PATTERN = /^(?:BRIDGE_|TUGANTRY_.*(?:TOKEN|SECRET|KEY|ADMIN|BRIDGE|GIT_URL))/iu;

export function sanitizeBackgroundEnv(baseEnv = process.env) {
  const env = {};
  for (const [key, value] of Object.entries(baseEnv || {})) {
    if (typeof value !== "string") continue;
    if (SECRET_ENV_PATTERN.test(key) || INTERNAL_ENV_PATTERN.test(key)) continue;
    env[key] = value;
  }
  finalizeRuntimeEnvironment("", env);
  return env;
}

function appendRingBuffer(current, chunk, maxBytes) {
  const incoming = Buffer.isBuffer(chunk) ? chunk : Buffer.from(String(chunk), "utf8");
  if (incoming.length === 0) return current;
  if (incoming.length >= maxBytes) {
    return incoming.subarray(incoming.length - maxBytes);
  }
  const combined = Buffer.concat([current, incoming]);
  if (combined.length <= maxBytes) return combined;
  return combined.subarray(combined.length - maxBytes);
}

function tailUTF8(buffer, maxBytes) {
  if (!buffer || buffer.length === 0) return "";
  const slice = buffer.length > maxBytes ? buffer.subarray(buffer.length - maxBytes) : buffer;
  return slice.toString("utf8");
}

function commandPreview(command) {
  const compact = String(command || "").replace(/\s+/gu, " ").trim();
  return compact.length > 200 ? `${compact.slice(0, 200)}...` : compact;
}

function killProcessGroup(pid, signal) {
  if (!Number.isInteger(pid) || pid <= 0) return;
  try {
    process.kill(-pid, signal);
  } catch (err) {
    if (err && err.code !== "ESRCH") {
      try {
        process.kill(pid, signal);
      } catch {
        // Ignore already-exited process.
      }
    }
  }
}

export class BackgroundTaskManager {
  constructor(options = {}) {
    this.bootId = options.bootId || randomBytes(8).toString("hex");
    this.maxRunningPerTask = options.maxRunningPerTask ?? 3;
    this.maxRunningPerPod = options.maxRunningPerPod ?? 6;
    this.maxHistoryPerTask = options.maxHistoryPerTask ?? 20;
    this.defaultTimeoutMs = options.defaultTimeoutMs ?? 30 * 60 * 1000;
    this.maxTimeoutMs = options.maxTimeoutMs ?? 60 * 60 * 1000;
    this.minTimeoutMs = options.minTimeoutMs ?? 10 * 1000;
    this.minNotifyMs = options.minNotifyMs ?? 10 * 1000;
    this.maxOutputBytes = options.maxOutputBytes ?? 64 * 1024;
    this.killGraceMs = options.killGraceMs ?? 2000;
    this.heartbeatIntervalMs = options.heartbeatIntervalMs ?? 20 * 60 * 1000;
    this.stateFileName = options.stateFileName ?? ".tugantry-bg-tasks.json";
    this.shell = options.shell ?? "/bin/bash";
    this.onEvent = typeof options.onEvent === "function" ? options.onEvent : null;
    this.onHeartbeat = typeof options.onHeartbeat === "function" ? options.onHeartbeat : null;
    this.onIdle = typeof options.onIdle === "function" ? options.onIdle : null;
    this.shuttingDown = false;
    /** @type {Map<string, Map<string, any>>} */
    this.scopes = new Map();
    /** @type {Set<string>} */
    this.hydratedScopes = new Set();
  }

  #scopeKey(principal, taskId) {
    return `${String(principal || "")}::${String(taskId || "")}`;
  }

  #getScope(principal, taskId, stateDir = "") {
    const key = this.#scopeKey(principal, taskId);
    let tasks = this.scopes.get(key);
    if (!tasks) {
      tasks = new Map();
      this.scopes.set(key, tasks);
    }
    if (stateDir && !this.hydratedScopes.has(key)) {
      this.hydratedScopes.add(key);
      this.#hydrateFromDisk(tasks, stateDir);
    }
    return tasks;
  }

  #hydrateFromDisk(tasks, cwd) {
    const filePath = join(resolvePath(cwd), this.stateFileName);
    let parsed;
    try {
      parsed = JSON.parse(readFileSync(filePath, "utf8"));
    } catch {
      return;
    }
    if (!parsed || typeof parsed !== "object" || !Array.isArray(parsed.tasks)) return;
    const sameBoot = parsed.bootId === this.bootId;
    let mutated = false;
    for (const item of parsed.tasks) {
      if (!item || typeof item !== "object" || typeof item.id !== "string" || tasks.has(item.id)) continue;
      let status = typeof item.status === "string" ? item.status : "failed";
      let finishedAt = typeof item.finishedAt === "string" ? item.finishedAt : "";
      if (!sameBoot && status === "running") {
        status = "interrupted_by_pod_restart";
        finishedAt = finishedAt || new Date().toISOString();
        mutated = true;
      }
      tasks.set(item.id, {
        id: item.id,
        label: typeof item.label === "string" ? item.label : item.id,
        command: typeof item.commandPreview === "string" ? item.commandPreview : "",
        commandPreview: typeof item.commandPreview === "string" ? item.commandPreview : "",
        cwd: resolvePath(cwd),
        status,
        pid: null,
        startedAt: typeof item.startedAt === "string" ? item.startedAt : "",
        startedAtMs: Date.parse(item.startedAt || "") || 0,
        finishedAt,
        durationMs: Number.isFinite(item.durationMs) ? item.durationMs : 0,
        exitCode: Number.isInteger(item.exitCode) ? item.exitCode : null,
        signal: typeof item.signal === "string" ? item.signal : "",
        output: Buffer.alloc(0),
        totalOutputBytes: 0,
        child: null,
        killedByUser: false,
        timedOut: false,
        eventSeq: 0,
      });
    }
    if (mutated) {
      this.#persistScope(tasks, cwd);
    }
  }

  #persistScope(tasks, cwd) {
    if (!cwd) return;
    this.#pruneHistory(tasks);
    const records = [...tasks.values()]
      .sort((a, b) => (b.startedAtMs || 0) - (a.startedAtMs || 0))
      .slice(0, this.maxHistoryPerTask)
      .map((entry) => ({
        id: entry.id,
        label: entry.label,
        commandPreview: entry.commandPreview,
        status: entry.status,
        startedAt: entry.startedAt,
        finishedAt: entry.finishedAt || "",
        durationMs: entry.durationMs || 0,
        exitCode: entry.exitCode,
        signal: entry.signal || "",
      }));
    const filePath = join(resolvePath(cwd), this.stateFileName);
    try {
      writeFileSync(filePath, JSON.stringify({ bootId: this.bootId, updatedAt: new Date().toISOString(), tasks: records }, null, 2));
    } catch {
      // Non-fatal: task workspace may have been archived or removed.
    }
  }

  #pruneHistory(tasks) {
    if (tasks.size <= this.maxHistoryPerTask) return;
    const finished = [...tasks.values()]
      .filter((entry) => entry.status !== "running")
      .sort((a, b) => (a.startedAtMs || 0) - (b.startedAtMs || 0));
    while (tasks.size > this.maxHistoryPerTask && finished.length > 0) {
      const oldest = finished.shift();
      tasks.delete(oldest.id);
    }
  }

  runningCount() {
    let total = 0;
    for (const tasks of this.scopes.values()) {
      for (const entry of tasks.values()) {
        if (entry.status === "running") total += 1;
      }
    }
    return total;
  }

  runningCountForTask(principal, taskId) {
    const tasks = this.scopes.get(this.#scopeKey(principal, taskId));
    if (!tasks) return 0;
    return this.#runningCountForScope(tasks);
  }

  #runningCountForScope(tasks) {
    let count = 0;
    for (const entry of tasks.values()) {
      if (entry.status === "running") count += 1;
    }
    return count;
  }

  start({ principal, taskId, cwd, stateDir = "", command, label = "", timeoutSeconds, notifyAfterSeconds, meta = null }) {
    if (!principal || !taskId || !cwd) {
      throw new Error("invalid_background_task_operation");
    }
    const rawCommand = String(command || "").trim();
    if (!rawCommand || rawCommand.length > 16000) {
      throw new Error("invalid_background_task_command");
    }
    const violation = ownerCommandViolation(rawCommand);
    if (violation) {
      throw new Error(violation);
    }

    let timeoutMs = this.defaultTimeoutMs;
    if (timeoutSeconds !== undefined && timeoutSeconds !== null) {
      const numeric = Number(timeoutSeconds);
      if (!Number.isFinite(numeric) || numeric * 1000 < this.minTimeoutMs || numeric * 1000 > this.maxTimeoutMs) {
        throw new Error("invalid_background_task_timeout");
      }
      timeoutMs = Math.round(numeric * 1000);
    }

    let notifyAfterMs = 0;
    if (notifyAfterSeconds !== undefined && notifyAfterSeconds !== null) {
      const numeric = Number(notifyAfterSeconds);
      if (!Number.isFinite(numeric) || numeric * 1000 < this.minNotifyMs || numeric * 1000 > timeoutMs) {
        throw new Error("invalid_background_task_notify");
      }
      notifyAfterMs = Math.round(numeric * 1000);
    }

    const resolvedCwd = resolvePath(String(cwd));
    const resolvedStateDir = resolvePath(String(stateDir || cwd));
    const tasks = this.#getScope(principal, taskId, resolvedStateDir);
    if (this.#runningCountForScope(tasks) >= this.maxRunningPerTask || this.runningCount() >= this.maxRunningPerPod) {
      throw new Error("background_task_limit_reached");
    }

    const id = `bg_${randomBytes(6).toString("hex")}`;
    const cleanLabel = String(label || "").trim().slice(0, 80) || id;
    const startedAtMs = Date.now();
    const startedAt = new Date(startedAtMs).toISOString();

    const child = spawn(this.shell, ["-lc", rawCommand], {
      cwd: resolvedCwd,
      env: sanitizeBackgroundEnv(process.env),
      detached: true,
      stdio: ["pipe", "pipe", "pipe"],
    });

    const entry = {
      id,
      principal,
      taskId,
      meta,
      label: cleanLabel,
      command: rawCommand,
      commandPreview: commandPreview(rawCommand),
      cwd: resolvedCwd,
      stateDir: resolvedStateDir,
      status: "running",
      pid: child.pid ?? null,
      startedAt,
      startedAtMs,
      finishedAt: "",
      durationMs: 0,
      exitCode: null,
      signal: "",
      timeoutSeconds: Math.round(timeoutMs / 1000),
      notifyAfterSeconds: notifyAfterMs > 0 ? Math.round(notifyAfterMs / 1000) : 0,
      output: Buffer.alloc(0),
      totalOutputBytes: 0,
      child,
      killedByUser: false,
      timedOut: false,
      eventSeq: 0,
      timeoutTimer: null,
      notifyTimer: null,
      heartbeatTimer: null,
      killTimer: null,
      finalized: false,
    };

    const appendOutput = (chunk) => {
      if (!chunk) return;
      entry.totalOutputBytes += Buffer.isBuffer(chunk) ? chunk.length : Buffer.byteLength(String(chunk), "utf8");
      entry.output = appendRingBuffer(entry.output, chunk, this.maxOutputBytes);
    };
    child.stdout?.on("data", appendOutput);
    child.stderr?.on("data", appendOutput);

    const emitEvent = (kind) => {
      if (!this.onEvent || this.shuttingDown) return;
      entry.eventSeq += 1;
      const payload = {
        principal: entry.principal,
        taskId: entry.taskId,
        meta: entry.meta,
        backgroundTaskId: entry.id,
        backgroundEventKind: kind,
        backgroundEventSeq: entry.eventSeq,
        backgroundLabel: entry.label,
        backgroundCommand: entry.commandPreview,
        backgroundStatus: entry.status,
        backgroundExitCode: entry.exitCode,
        backgroundSignal: entry.signal,
        backgroundDurationMs: Math.max(0, Date.now() - entry.startedAtMs),
        backgroundOutputTail: tailUTF8(entry.output, 4096),
        backgroundRemaining: this.#runningCountForScope(tasks),
      };
      Promise.resolve()
        .then(() => this.onEvent(payload))
        .catch(() => {});
    };

    const clearTimers = () => {
      if (entry.timeoutTimer) { clearTimeout(entry.timeoutTimer); entry.timeoutTimer = null; }
      if (entry.notifyTimer) { clearTimeout(entry.notifyTimer); entry.notifyTimer = null; }
      if (entry.heartbeatTimer) { clearInterval(entry.heartbeatTimer); entry.heartbeatTimer = null; }
      if (entry.killTimer) { clearTimeout(entry.killTimer); entry.killTimer = null; }
    };

    const finalize = (code, signal) => {
      if (entry.finalized) return;
      entry.finalized = true;
      clearTimers();
      entry.child = null;
      entry.finishedAt = new Date().toISOString();
      entry.durationMs = Math.max(0, Date.now() - entry.startedAtMs);
      entry.exitCode = typeof code === "number" ? code : null;
      entry.signal = signal ? String(signal) : "";
      if (entry.killedByUser) {
        entry.status = "killed";
      } else if (entry.timedOut) {
        entry.status = "timed_out";
      } else if (code === 0) {
        entry.status = "completed";
      } else {
        entry.status = "failed";
      }
      this.#persistScope(tasks, entry.stateDir);
      const remaining = this.#runningCountForScope(tasks);
      if (!entry.killedByUser && !this.shuttingDown) {
        emitEvent(entry.timedOut ? "timed_out" : "exited");
      } else if (entry.killedByUser && remaining === 0 && this.onIdle && !this.shuttingDown) {
        Promise.resolve()
          .then(() => this.onIdle({ principal: entry.principal, taskId: entry.taskId }))
          .catch(() => {});
      }
    };

    entry.timeoutTimer = setTimeout(() => {
      if (entry.finalized || entry.status !== "running") return;
      entry.timedOut = true;
      killProcessGroup(entry.pid, "SIGTERM");
      entry.killTimer = setTimeout(() => {
        if (!entry.finalized) killProcessGroup(entry.pid, "SIGKILL");
      }, this.killGraceMs);
      entry.killTimer.unref?.();
    }, timeoutMs);
    entry.timeoutTimer.unref?.();

    if (notifyAfterMs > 0) {
      entry.notifyTimer = setTimeout(() => {
        if (entry.finalized || entry.status !== "running") return;
        emitEvent("still_running");
      }, notifyAfterMs);
      entry.notifyTimer.unref?.();
    }

    if (this.onHeartbeat && timeoutMs > this.heartbeatIntervalMs) {
      entry.heartbeatTimer = setInterval(() => {
        if (entry.finalized || entry.status !== "running" || this.shuttingDown) return;
        const remainingSec = Math.max(60, Math.ceil((entry.startedAtMs + timeoutMs - Date.now()) / 1000));
        Promise.resolve()
          .then(() => this.onHeartbeat({ principal: entry.principal, taskId: entry.taskId, meta: entry.meta, timeoutSeconds: remainingSec }))
          .catch(() => {});
      }, this.heartbeatIntervalMs);
      entry.heartbeatTimer.unref?.();
    }

    child.once("error", (err) => {
      appendOutput(`\n[spawn error] ${err?.message || "failed to spawn"}\n`);
      finalize(127, "");
    });
    child.once("close", (code, signal) => {
      finalize(code, signal);
    });

    tasks.set(id, entry);
    this.#persistScope(tasks, resolvedStateDir);
    return this.#summary(entry);
  }

  list(principal, taskId, cwd = "") {
    const tasks = this.#getScope(principal, taskId, cwd);
    return [...tasks.values()]
      .sort((a, b) => {
        if (a.status === "running" && b.status !== "running") return -1;
        if (b.status === "running" && a.status !== "running") return 1;
        return (b.startedAtMs || 0) - (a.startedAtMs || 0);
      })
      .map((entry) => this.#summary(entry));
  }

  status(principal, taskId, id, { cwd = "", tailBytes = 8192 } = {}) {
    const tasks = this.#getScope(principal, taskId, cwd);
    const entry = tasks.get(String(id || ""));
    if (!entry) throw new Error("background_task_not_found");
    const boundedTail = Math.max(256, Math.min(Number(tailBytes) || 8192, this.maxOutputBytes));
    return {
      ...this.#summary(entry),
      outputTail: tailUTF8(entry.output, boundedTail),
      outputTruncated: entry.totalOutputBytes > entry.output.length,
    };
  }

  sendInput(principal, taskId, id, input, { cwd = "" } = {}) {
    const tasks = this.#getScope(principal, taskId, cwd);
    const entry = tasks.get(String(id || ""));
    if (!entry) throw new Error("background_task_not_found");
    if (entry.status !== "running" || !entry.child || !entry.child.stdin || !entry.child.stdin.writable) {
      throw new Error("background_task_not_running");
    }
    const text = String(input ?? "");
    if (!text || Buffer.byteLength(text, "utf8") > 16384) {
      throw new Error("invalid_background_task_input");
    }
    entry.child.stdin.write(text);
    return { ok: true, id: entry.id, bytesWritten: Buffer.byteLength(text, "utf8") };
  }

  kill(principal, taskId, id, { cwd = "" } = {}) {
    const tasks = this.#getScope(principal, taskId, cwd);
    const entry = tasks.get(String(id || ""));
    if (!entry) throw new Error("background_task_not_found");
    if (entry.status !== "running") {
      return { ok: true, id: entry.id, status: entry.status, alreadyStopped: true };
    }
    entry.killedByUser = true;
    const pid = entry.pid;
    killProcessGroup(pid, "SIGTERM");
    entry.killTimer = setTimeout(() => {
      if (!entry.finalized) killProcessGroup(pid, "SIGKILL");
    }, this.killGraceMs);
    entry.killTimer.unref?.();
    return { ok: true, id: entry.id, status: "killing" };
  }

  killAll() {
    this.shuttingDown = true;
    for (const tasks of this.scopes.values()) {
      for (const entry of tasks.values()) {
        if (entry.timeoutTimer) { clearTimeout(entry.timeoutTimer); entry.timeoutTimer = null; }
        if (entry.notifyTimer) { clearTimeout(entry.notifyTimer); entry.notifyTimer = null; }
        if (entry.heartbeatTimer) { clearInterval(entry.heartbeatTimer); entry.heartbeatTimer = null; }
        if (entry.killTimer) { clearTimeout(entry.killTimer); entry.killTimer = null; }
        if (entry.status === "running" && entry.pid) {
          killProcessGroup(entry.pid, "SIGTERM");
        }
      }
    }
  }

  #summary(entry) {
    const durationMs = entry.status === "running" && entry.startedAtMs
      ? Math.max(0, Date.now() - entry.startedAtMs)
      : (entry.durationMs || 0);
    return {
      id: entry.id,
      label: entry.label,
      command: entry.commandPreview,
      status: entry.status,
      startedAt: entry.startedAt,
      finishedAt: entry.finishedAt || undefined,
      durationMs,
      exitCode: entry.exitCode,
      signal: entry.signal || undefined,
      timeoutSeconds: entry.timeoutSeconds || undefined,
      outputBytes: entry.totalOutputBytes || 0,
    };
  }
}
