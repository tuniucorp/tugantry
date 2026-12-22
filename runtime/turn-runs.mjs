import { appendFile, mkdir, readFile, readdir, stat, unlink, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { isDiskFullError } from "./workspace-storage.mjs";

const runIDPattern = /^[a-f0-9]{32}$/;
const processEventTypes = new Set(["thinking_start", "thinking_delta", "thinking_end", "tool_update", "status", "context_usage"]);
const defaultMaxEssentialEvents = 32768;
const defaultMaxEssentialBytes = 6 * 1024 * 1024;
const defaultMaxProcessDiskBytes = 2 * 1024 * 1024;
const defaultTerminalDiskReserveBytes = 4 * 1024;
const defaultMaxMemoryEvents = 8192;
const defaultMaxMemoryBytes = 2 * 1024 * 1024;
const maxJournalToolOutputRunes = 12000;
const defaultRetentionMs = 24 * 60 * 60 * 1000;
const defaultMaxRunFiles = 100;
const defaultMaxMemoryRuns = 32;
const defaultMemoryIdleMs = 10 * 60 * 1000;

export function validTurnRunID(value) {
  return typeof value === "string" && runIDPattern.test(value);
}

export function isProcessEventType(type) {
  return processEventTypes.has(type);
}

export function abortTurnRun(run) {
  if (run?.terminal) return { status: 200, body: { ok: true, state: "finished" } };
  if (typeof run?.cancel !== "function") return { status: 409, body: { error: "task_not_running" } };
  run.cancel("backend_abort_request");
  return { status: 202, body: { ok: true, state: "cancelling" } };
}

export function terminalAfterCancellation(terminal, cancellationRequested) {
  if (!cancellationRequested || terminal?.type === "done") return terminal;
  return { type: "error", data: { code: "aborted" } };
}

function abortError() {
  const error = new Error("subscription aborted");
  error.name = "AbortError";
  return error;
}

function truncateRunes(value, maxRunes) {
  if (value.length <= maxRunes) return { text: value, truncated: false };
  let count = 0;
  let index = 0;
  for (const point of value) {
    if (count >= maxRunes) return { text: value.slice(0, index), truncated: true };
    index += point.length;
    count++;
  }
  return { text: value, truncated: false };
}

function normalizeJournalEvent(event) {
  if (event?.type !== "tool_end" || !event.data || typeof event.data !== "object" || typeof event.data.output !== "string") {
    return event;
  }
  const limited = truncateRunes(event.data.output, maxJournalToolOutputRunes);
  if (!limited.truncated) return event;
  return {
    type: event.type,
    data: {
      ...event.data,
      output: limited.text,
      truncated: true,
    },
  };
}

function parseJournalRecords(raw) {
  const lines = raw.split("\n").filter(Boolean);
  const records = [];
  for (let index = 0; index < lines.length; index++) {
    try {
      records.push(JSON.parse(lines[index]));
    } catch (error) {
      if (index !== lines.length - 1) throw error;
    }
  }
  return records;
}

class TurnRun {
  constructor(path, header, loadedEvents, terminal, options) {
    this.path = path;
    this.id = header.runId;
    this.fingerprint = header.fingerprint;
    this.terminal = terminal;
    this.maxEssentialEvents = options.maxEssentialEvents;
    this.maxEssentialBytes = options.maxEssentialBytes;
    this.maxProcessDiskBytes = options.maxProcessDiskBytes;
    this.terminalDiskReserveBytes = options.terminalDiskReserveBytes;
    this.maxMemoryEvents = options.maxMemoryEvents;
    this.maxMemoryBytes = options.maxMemoryBytes;

    this.events = [];
    this.eventMeta = [];
    this.memoryBytes = 0;
    this.sequence = loadedEvents.at(-1)?.seq || 0;
    this.persistedSeq = this.sequence;
    this.evictedDiskThroughSeq = 0;
    this.foldedProcessCount = 0;
    this.totalEventCount = 0;
    this.totalEventBytes = 0;
    this.essentialEventCount = 0;
    this.essentialBytes = 0;
    this.processDiskBytes = 0;
    this.bytes = 0;

    for (const entry of loadedEvents) {
      const size = Buffer.byteLength(JSON.stringify(entry) + "\n");
      const essential = !isProcessEventType(entry.type);
      this.totalEventCount++;
      this.totalEventBytes += size;
      this.bytes += size;
      if (essential) {
        this.essentialEventCount++;
        this.essentialBytes += size;
      } else {
        this.processDiskBytes += size;
      }
      this.events.push(entry);
      this.eventMeta.push({ size, essential, onDisk: true });
      this.memoryBytes += size;
    }
    this.trimMemoryWindow();

    this.listeners = new Set();
    this.persist = Promise.resolve();
    this.pendingDiskQueue = [];
    this.diskFlushScheduled = false;
    this.persistenceError = null;
    this.cancel = null;
    this.onDiagnostic = null;
    this.diagnosticSources = new Set();
    this.lastUsedAt = Date.now();
    this.onTerminalSettled = options.onTerminalSettled || null;
  }

  touch() {
    this.lastUsedAt = Date.now();
  }

  get maxEvents() {
    return this.maxEssentialEvents;
  }

  set maxEvents(value) {
    this.maxEssentialEvents = value;
  }

  get maxBytes() {
    return this.maxEssentialBytes;
  }

  set maxBytes(value) {
    this.maxEssentialBytes = value;
  }

  append(event) {
    if (this.terminal) return false;
    this.touch();
    const normalized = normalizeJournalEvent(event);
    const entry = { seq: this.sequence + 1, type: normalized.type, data: normalized.data };
    const encoded = JSON.stringify(entry) + "\n";
    const size = Buffer.byteLength(encoded);
    const essential = !isProcessEventType(entry.type);

    if (essential) {
      if (this.essentialEventCount >= this.maxEssentialEvents || this.essentialBytes + size > this.maxEssentialBytes) {
        this.diagnose("event_buffer_limit");
        this.cancel?.("event_buffer_limit");
        return this.finish({ type: "error", data: { code: "event_buffer_limit" } }, true);
      }
    }

    this.sequence = entry.seq;
    this.totalEventCount++;
    this.totalEventBytes += size;
    this.bytes += size;

    let onDisk = false;
    if (essential) {
      this.essentialEventCount++;
      this.essentialBytes += size;
      onDisk = true;
      this.queuePersist(entry.seq, encoded);
    } else if (this.processDiskBytes + size <= this.maxProcessDiskBytes) {
      this.processDiskBytes += size;
      onDisk = true;
      this.queuePersist(entry.seq, encoded);
    }

    this.events.push(entry);
    this.eventMeta.push({ size, essential, onDisk });
    this.memoryBytes += size;
    this.trimMemoryWindow();
    this.notify();
    return true;
  }

  finish(event, forced = false, options = {}) {
    if (this.terminal) return false;
    const entry = { seq: this.sequence + 1, type: event.type, data: event.data, terminal: true };
    const encoded = JSON.stringify(entry) + "\n";
    const size = Buffer.byteLength(encoded);
    if (!forced && (this.essentialEventCount >= this.maxEssentialEvents || this.essentialBytes + size > this.maxEssentialBytes)) {
      this.diagnose("event_buffer_limit");
      return this.finish({ type: "error", data: { code: "event_buffer_limit" } }, true);
    }
    this.sequence = entry.seq;
    this.totalEventCount++;
    this.totalEventBytes += size;
    this.essentialEventCount++;
    this.essentialBytes += size;
    this.bytes += size;
    this.terminal = entry;
    this.touch();

    const persistTerminal = options.persist !== false && !this.persistenceError;
    const fitsReserve = !forced || size <= this.terminalDiskReserveBytes;
    const onDisk = persistTerminal && fitsReserve;
    if (onDisk) {
      this.queuePersist(entry.seq, encoded);
    }

    this.events.push(entry);
    this.eventMeta.push({ size, essential: true, onDisk });
    this.memoryBytes += size;
    this.trimMemoryWindow();
    this.notify();
    if (this.onTerminalSettled) {
      this.persist.finally(() => this.onTerminalSettled?.(this));
    }
    return true;
  }

  trimMemoryWindow() {
    while (this.events.length > this.maxMemoryEvents || this.memoryBytes > this.maxMemoryBytes) {
      let evictIndex = -1;
      for (let index = 0; index < this.events.length; index++) {
        const entry = this.events[index];
        const meta = this.eventMeta[index];
        if (entry.terminal) continue;
        if (!meta.essential) {
          evictIndex = index;
          break;
        }
        if (meta.onDisk && entry.seq <= this.persistedSeq) {
          evictIndex = index;
          break;
        }
      }
      if (evictIndex < 0) break;
      const [removedEntry] = this.events.splice(evictIndex, 1);
      const [removedMeta] = this.eventMeta.splice(evictIndex, 1);
      this.memoryBytes -= removedMeta.size;
      if (removedMeta.onDisk) {
        this.evictedDiskThroughSeq = Math.max(this.evictedDiskThroughSeq, removedEntry.seq);
      } else if (!removedMeta.essential) {
        this.foldedProcessCount++;
      }
    }
  }

  after(sequence) {
    this.touch();
    return this.events.filter((entry) => entry.seq > sequence);
  }

  async readAfter(sequence) {
    this.touch();
    if (sequence >= this.evictedDiskThroughSeq) {
      return this.events.filter((entry) => entry.seq > sequence);
    }
    await this.persist;
    let raw = "";
    try {
      raw = await readFile(this.path, "utf8");
    } catch (error) {
      if (error?.code !== "ENOENT") throw error;
    }
    const bySeq = new Map();
    if (raw) {
      const records = parseJournalRecords(raw);
      // Skip header at index 0.
      for (let index = 1; index < records.length; index++) {
        const entry = records[index];
        if (Number.isSafeInteger(entry?.seq) && entry.seq > sequence && typeof entry.type === "string") {
          bySeq.set(entry.seq, entry);
        }
      }
    }
    for (const entry of this.events) {
      if (entry.seq > sequence) bySeq.set(entry.seq, entry);
    }
    return [...bySeq.values()].sort((left, right) => left.seq - right.seq);
  }

  wait(sequence, signal) {
    this.touch();
    if (this.sequence > sequence || this.terminal) return Promise.resolve();
    if (signal?.aborted) return Promise.reject(abortError());
    return new Promise((resolve, reject) => {
      const listener = () => {
        cleanup();
        resolve();
      };
      const aborted = () => {
        cleanup();
        reject(abortError());
      };
      const cleanup = () => {
        this.listeners.delete(listener);
        signal?.removeEventListener("abort", aborted);
      };
      this.listeners.add(listener);
      signal?.addEventListener("abort", aborted, { once: true });
    });
  }

  notify() {
    for (const listener of [...this.listeners]) listener();
  }

  diagnose(source, error) {
    if (this.diagnosticSources.has(source)) return;
    this.diagnosticSources.add(source);
    try { this.onDiagnostic?.(source, error); } catch {}
  }

  queuePersist(seq, encoded) {
    this.pendingDiskQueue.push({ seq, encoded });
    if (this.diskFlushScheduled) return;
    this.diskFlushScheduled = true;
    this.persist = this.persist
      .then(async () => {
        while (this.pendingDiskQueue.length > 0) {
          const batch = this.pendingDiskQueue.splice(0, this.pendingDiskQueue.length);
          const payload = batch.map((item) => item.encoded).join("");
          const lastSeq = batch[batch.length - 1].seq;
          await appendFile(this.path, payload, { mode: 0o600 });
          this.persistedSeq = Math.max(this.persistedSeq, lastSeq);
          this.trimMemoryWindow();
        }
      })
      .catch((error) => {
        this.pendingDiskQueue.length = 0;
        this.persistenceError = error;
        const diskFull = isDiskFullError(error);
        const code = diskFull ? "workspace_disk_full" : "journal_persist_failed";
        this.diagnose("journal_persist_failed", error);
        this.finish({ type: "error", data: { code } }, true, { persist: false });
        this.cancel?.(diskFull ? "workspace_disk_full" : "journal_persist_failed");
      })
      .finally(() => {
        this.diskFlushScheduled = false;
        if (this.pendingDiskQueue.length > 0 && !this.persistenceError) {
          const next = this.pendingDiskQueue.shift();
          this.pendingDiskQueue.unshift(next);
          this.queuePersistBatch();
        }
      });
  }

  queuePersistBatch() {
    if (this.diskFlushScheduled || this.pendingDiskQueue.length === 0) return;
    const item = this.pendingDiskQueue.pop();
    this.queuePersist(item.seq, item.encoded);
  }
}

export class TurnRunRegistry {
  constructor(options = {}) {
    this.runs = new Map();
    this.opening = new Map();
    this.maxEssentialEvents = options.maxEssentialEvents || options.maxEvents || defaultMaxEssentialEvents;
    this.maxEssentialBytes = options.maxEssentialBytes || options.maxBytes || defaultMaxEssentialBytes;
    this.maxProcessDiskBytes = options.maxProcessDiskBytes ?? defaultMaxProcessDiskBytes;
    this.terminalDiskReserveBytes = options.terminalDiskReserveBytes || defaultTerminalDiskReserveBytes;
    this.maxMemoryEvents = options.maxMemoryEvents || defaultMaxMemoryEvents;
    this.maxMemoryBytes = options.maxMemoryBytes || defaultMaxMemoryBytes;
    this.retentionMs = options.retentionMs || defaultRetentionMs;
    this.maxRunFiles = options.maxRunFiles || defaultMaxRunFiles;
    this.maxMemoryRuns = options.maxMemoryRuns || defaultMaxMemoryRuns;
    this.memoryIdleMs = options.memoryIdleMs ?? defaultMemoryIdleMs;
    this.prunedDirectories = new Set();
    this.evictTimers = new Map();
  }

  key(directory, runID) {
    return `${directory}\0${runID}`;
  }

  scheduleEviction(key, run) {
    if (!run.terminal) return;
    const prev = this.evictTimers.get(key);
    if (prev) clearTimeout(prev);
    const delay = Math.max(1, this.memoryIdleMs - Math.max(0, Date.now() - run.lastUsedAt));
    const timer = setTimeout(() => {
      if (this.evictTimers.get(key) === timer) this.evictTimers.delete(key);
      if (this.runs.get(key) !== run || !run.terminal || run.listeners.size > 0) return;
      if (Date.now() - run.lastUsedAt >= this.memoryIdleMs) {
        this.runs.delete(key);
      } else {
        this.scheduleEviction(key, run);
      }
    }, delay);
    timer.unref();
    this.evictTimers.set(key, timer);
  }

  trimMemoryRuns(keepKey = "") {
    const now = Date.now();
    const candidates = [];
    for (const [key, run] of this.runs.entries()) {
      if (key === keepKey || !run.terminal || run.listeners.size > 0) continue;
      if (now - run.lastUsedAt >= this.memoryIdleMs) {
        this.runs.delete(key);
        const timer = this.evictTimers.get(key);
        if (timer) { clearTimeout(timer); this.evictTimers.delete(key); }
      } else {
        candidates.push([key, run]);
      }
    }
    if (this.runs.size <= this.maxMemoryRuns) return;
    candidates.sort((left, right) => left[1].lastUsedAt - right[1].lastUsedAt);
    for (const [key] of candidates) {
      if (this.runs.size <= this.maxMemoryRuns) break;
      this.runs.delete(key);
      const timer = this.evictTimers.get(key);
      if (timer) { clearTimeout(timer); this.evictTimers.delete(key); }
    }
  }

  runOptions(key) {
    return {
      maxEssentialEvents: this.maxEssentialEvents,
      maxEssentialBytes: this.maxEssentialBytes,
      maxProcessDiskBytes: this.maxProcessDiskBytes,
      terminalDiskReserveBytes: this.terminalDiskReserveBytes,
      maxMemoryEvents: this.maxMemoryEvents,
      maxMemoryBytes: this.maxMemoryBytes,
      onTerminalSettled: (run) => {
        if (this.runs.get(key) !== run) return;
        this.scheduleEviction(key, run);
        this.trimMemoryRuns();
      },
    };
  }

  async open(directory, runID, fingerprint = "") {
    if (!validTurnRunID(runID)) throw new Error("invalid_run_id");
    const key = this.key(directory, runID);
    const existing = this.runs.get(key);
    if (existing) {
      if (fingerprint && existing.fingerprint !== fingerprint) throw new Error("run_id_conflict");
      existing.touch();
      if (existing.terminal) this.scheduleEviction(key, existing);
      return { run: existing, created: false };
    }

    const opening = this.opening.get(key);
    if (opening) {
      const { run } = await opening;
      if (fingerprint && run.fingerprint !== fingerprint) throw new Error("run_id_conflict");
      return { run, created: false };
    }

    const pending = this.openFromDisk(directory, runID, fingerprint, key);
    this.opening.set(key, pending);
    try {
      return await pending;
    } finally {
      if (this.opening.get(key) === pending) this.opening.delete(key);
    }
  }

  async openFromDisk(directory, runID, fingerprint, key) {
    await mkdir(directory, { recursive: true, mode: 0o700 });
    if (!this.prunedDirectories.has(directory)) {
      this.prunedDirectories.add(directory);
      await this.prune(directory);
    }
    const path = join(directory, `${runID}.jsonl`);
    let raw = "";
    try {
      raw = await readFile(path, "utf8");
    } catch (error) {
      if (error?.code !== "ENOENT") throw error;
    }

    if (raw) {
      const records = parseJournalRecords(raw);
      const header = records.shift();
      if (header?.version !== 1 || header.runId !== runID || typeof header.fingerprint !== "string") throw new Error("invalid_run_journal");
      if (fingerprint && header.fingerprint !== fingerprint) throw new Error("run_id_conflict");
      const events = records.filter((entry) => Number.isSafeInteger(entry.seq) && entry.seq > 0 && typeof entry.type === "string");
      const terminal = events.findLast((entry) => entry.terminal === true) || null;
      const run = new TurnRun(path, header, events, terminal, this.runOptions(key));
      this.runs.set(key, run);
      if (!terminal) run.finish({ type: "error", data: { code: "runtime_restarted" } });
      else this.scheduleEviction(key, run);
      this.trimMemoryRuns(key);
      return { run, created: false };
    }

    if (!fingerprint) throw new Error("run_not_found");
    const header = { version: 1, runId: runID, fingerprint, createdAt: new Date().toISOString() };
    await writeFile(path, JSON.stringify(header) + "\n", { mode: 0o600, flag: "wx" });
    const run = new TurnRun(path, header, [], null, this.runOptions(key));
    this.runs.set(key, run);
    this.trimMemoryRuns(key);
    return { run, created: true };
  }

  async prune(directory) {
    const now = Date.now();
    const names = (await readdir(directory)).filter((name) => /^[a-f0-9]{32}\.jsonl$/.test(name));
    const files = (await Promise.all(names.map(async (name) => {
      const path = join(directory, name);
      const info = await stat(path);
      return { path, modified: info.mtimeMs };
    }))).sort((left, right) => right.modified - left.modified);
    await Promise.all(files.filter((file, index) => index >= this.maxRunFiles || now - file.modified > this.retentionMs)
      .map((file) => unlink(file.path).catch(() => {})));
  }
}
