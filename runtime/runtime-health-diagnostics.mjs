import { constants, monitorEventLoopDelay, performance, PerformanceObserver } from "node:perf_hooks";

const phases = new Set([
  "engine_load", "worker_initialize", "pi_resources_load", "pi_session_restore",
  "pi_session_append", "pi_session_branch", "navigation_list", "navigation_task", "history_read",
  "turn", "admission", "input_prepare", "agent_prompt", "model_waiting", "model_streaming",
  "model_compacting", "model_retrying", "tool_running", "post_turn",
]);
const noopActivity = Object.freeze({ phase() {}, progress() {}, end() {} });
const safely = (action, fallback) => { try { return action(); } catch { return fallback; } };
const number = value => Number.isFinite(value) ? Math.max(0, Math.round(value * 1000) / 1000) : 0;
function safeIDs(ids) {
  const result = {};
  for (const key of ["traceId", "runId", "taskId"]) {
    const value = ids?.[key];
    if (typeof value === "string" && /^[A-Za-z0-9._:-]{1,128}$/.test(value)) result[key] = value;
  }
  return result;
}

// Process observations are not causal assignments to the reported Runs.
// Store only bounded metadata, never operation arguments, results or errors.
export class RuntimeHealthDiagnostics {
  constructor({ write, engine, intervalMs = 5000, now = () => performance.now(), histogram } = {}) {
    this.write = write;
    this.engine = engine === "codex" ? "codex" : "pi";
    this.now = now;
    this.intervalMs = intervalMs;
    this.active = new Map();
    this.recent = [];
    this.sequence = this.logs = this.dropped = this.untracked = 0;
    this.closed = false;
    this.gc = { count: 0, total: 0, max: 0, major: 0, maxEnd: 0 };
    safely(() => {
      this.lastSample = this.lastEmission = this.now();
      this.lastELU = performance.eventLoopUtilization();
      this.lastCPU = process.cpuUsage();
      this.histogram = histogram || monitorEventLoopDelay({ resolution: 20 });
      this.histogram.enable();
      this.observer = new PerformanceObserver(list => this.recordGC(list.getEntries()));
      this.observer.observe({ entryTypes: ["gc"] });
      this.timer = setInterval(() => this.sample(), intervalMs);
      this.timer.unref();
    });
  }

  emit(event, fields, ids = {}) {
    safely(() => this.write(event, { diagnostic_version: 1, engine: this.engine, ...fields }, safeIDs(ids)));
  }

  recordGC(entries) {
    safely(() => {
      if (this.closed) return;
      for (const entry of entries) {
        const duration = number(entry.duration);
        this.gc.count++;
        this.gc.total += duration;
        if (duration >= this.gc.max) {
          this.gc.max = duration;
          this.gc.maxEnd = number(entry.startTime) + duration;
        }
        if (entry.detail?.kind === constants.NODE_PERFORMANCE_GC_MAJOR) this.gc.major++;
      }
    });
  }

  begin(phase, ids = {}) {
    return safely(() => {
      if (this.closed || !phases.has(phase)) return noopActivity;
      if (this.active.size >= 32) { this.untracked++; return noopActivity; }
      const started = this.now();
      const entry = { phase, previous: "", previousMs: 0, started, phaseAt: started, progressAt: started, ids: safeIDs(ids) };
      const key = Symbol();
      this.active.set(key, entry);
      return {
        phase: next => safely(() => {
          if (!this.active.has(key) || !phases.has(next) || entry.phase === next) return;
          const now = this.now();
          entry.previous = entry.phase;
          entry.previousMs = number(now - entry.phaseAt);
          entry.phase = next;
          entry.phaseAt = entry.progressAt = now;
        }),
        progress: () => safely(() => { if (this.active.has(key)) entry.progressAt = this.now(); }),
        end: (outcome = "ok") => safely(() => {
          if (!this.active.delete(key)) return;
          const ended = this.now();
          const duration = number(ended - started);
          // A stall may end before the timer can run. Retain its bounded
          // metadata until the next sample; rate-limit slow-operation logs.
          if (duration >= 250) {
            if (this.recent.length === 8) this.recent.shift();
            this.recent.push({ ...entry, ended });
          }
          if (phase !== "turn" && (duration >= 250 || phase === "engine_load" || phase === "worker_initialize")) {
            if (this.logs++ < 8) this.emit("runtime_operation_finished", {
              phase: entry.phase, operation: phase, duration_ms: duration, outcome: outcome === "ok" ? "ok" : "error",
            }, entry.ids);
            else this.dropped++;
          }
        }),
      };
    }, noopActivity);
  }

  async measure(phase, action, ids) {
    const activity = this.begin(phase, ids);
    let outcome = "error";
    try { const result = await action(); outcome = "ok"; return result; }
    finally { activity.end(outcome); }
  }

  measureSync(phase, action, ids) {
    const activity = this.begin(phase, ids);
    let outcome = "error";
    try { const result = action(); outcome = "ok"; return result; }
    finally { activity.end(outcome); }
  }

  observeSync(target, methods, getIDs = () => ({})) {
    safely(() => {
      const observer = this;
      for (const [method, phase] of Object.entries(methods)) {
        const original = target[method];
        if (typeof original !== "function" || !phases.has(phase)) continue;
        target[method] = function (...args) {
          return observer.measureSync(phase, () => original.apply(this, args), safely(getIDs, {}));
        };
      }
    });
  }

  sample(force = false) {
    safely(() => {
      if (this.closed) return;
      const now = this.now();
      const window = number(now - this.lastSample);
      const timerDelay = number(window - this.intervalMs);
      const delayMax = number((this.histogram?.max || 0) / 1e6);
      const delayP99 = number((this.histogram?.percentile(99) || 0) / 1e6);
      const elu = performance.eventLoopUtilization(this.lastELU);
      this.lastELU = performance.eventLoopUtilization();
      const cpu = process.cpuUsage(this.lastCPU);
      this.lastCPU = process.cpuUsage();
      const gc = this.gc;
      this.gc = { count: 0, total: 0, max: 0, major: 0, maxEnd: 0 };
      this.histogram?.reset();
      this.lastSample = now;
      const recent = this.recent;
      this.recent = [];
      const dropped = this.dropped, untracked = this.untracked;
      this.logs = this.dropped = this.untracked = 0;
      const delayed = delayMax >= 250 || timerDelay >= 250 || gc.max >= 100;
      if (!force && !delayed && !this.active.size && !recent.length && !dropped && !untracked && now - this.lastEmission < 60_000) return;
      this.lastEmission = now;
      const memory = process.memoryUsage();
      const sample = ++this.sequence;
      this.emit("runtime_health_sample", {
        sample_sequence: sample, window_ms: window, timer_delay_ms: timerDelay,
        event_loop_max_ms: delayMax, event_loop_p99_ms: delayP99,
        event_loop_utilization: Math.min(1, number(elu.utilization)),
        process_cpu_user_ms: number(cpu.user / 1000), process_cpu_system_ms: number(cpu.system / 1000),
        gc_count: gc.count, gc_duration_ms: number(gc.total), gc_max_ms: gc.max, gc_major_count: gc.major,
        gc_max_end_age_ms: gc.count ? number(now - gc.maxEnd) : 0,
        rss_bytes: memory.rss, heap_used_bytes: memory.heapUsed, heap_total_bytes: memory.heapTotal,
        active_observations: this.active.size, recent_observations: recent.length,
        reported_observations: Math.min(8, this.active.size + recent.length),
        operation_logs_dropped: dropped, observations_dropped: untracked, delayed,
      });
      for (const entry of [...this.active.values(), ...recent].slice(0, 8)) {
        this.emit("runtime_health_activity", {
          sample_sequence: sample, phase: entry.phase, previous_phase: entry.previous, previous_phase_ms: entry.previousMs,
          state: entry.ended === undefined ? "active" : "completed",
          ended_age_ms: entry.ended === undefined ? 0 : number(now - entry.ended),
          elapsed_ms: number((entry.ended ?? now) - entry.started),
          phase_age_ms: number((entry.ended ?? now) - entry.phaseAt),
          progress_age_ms: number((entry.ended ?? now) - entry.progressAt),
        }, entry.ids);
      }
    });
  }

  stop() {
    safely(() => clearInterval(this.timer));
    this.sample(true);
    this.closed = true;
    safely(() => this.observer?.disconnect());
    safely(() => this.histogram?.disable());
    this.active.clear();
    this.recent = [];
  }
}
