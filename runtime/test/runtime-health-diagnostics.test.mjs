import assert from "node:assert/strict";
import { constants } from "node:perf_hooks";
import { setTimeout as delay } from "node:timers/promises";
import test from "node:test";
import { RuntimeHealthDiagnostics } from "../runtime-health-diagnostics.mjs";

function fixture(t, write) {
  let time = 0;
  const records = [];
  const histogram = { max: 0, enabled: false, enable() { this.enabled = true; }, disable() { this.enabled = false; }, percentile() { return this.max; }, reset() { this.max = 0; } };
  const diagnostics = new RuntimeHealthDiagnostics({ engine: "pi", now: () => time, histogram,
    write: write || ((event, fields, ids) => records.push({ event, ...fields, ...ids })),
  });
  t.after(() => diagnostics.stop());
  return { diagnostics, records, histogram, advance(ms) { time += ms; } };
}

test("a delayed first timer is observable even without a histogram sample", t => {
  const f = fixture(t);
  f.advance(6500);
  f.diagnostics.sample();
  const sample = f.records.find(r => r.event === "runtime_health_sample");
  assert.equal(sample.delayed, true);
  assert.equal(sample.timer_delay_ms, 1500);
  assert.equal(sample.event_loop_max_ms, 0);
  assert.ok(sample.heap_used_bytes > 0);
  assert.equal(sample.runId, undefined);
});

test("concurrent Runs and a completed slow operation share a sample without causal attribution", t => {
  const f = fixture(t);
  const a = f.diagnostics.begin("turn", { runId: "a".repeat(32), taskId: "one" });
  a.phase("model_waiting");
  const b = f.diagnostics.begin("turn", { runId: "b".repeat(32), taskId: "two" });
  b.phase("tool_running");
  f.diagnostics.begin("turn", { runId: "c".repeat(32), taskId: "three" }).phase("post_turn");
  f.advance(1200);
  a.phase("model_streaming");
  b.end();
  f.histogram.max = 1_100_000_000;
  f.diagnostics.sample();
  const rows = f.records.filter(r => r.event === "runtime_health_activity");
  assert.equal(rows.length, 3);
  assert.equal(new Set(rows.map(r => r.sample_sequence)).size, 1);
  assert.equal(rows.find(r => r.taskId === "one").previous_phase, "model_waiting");
  assert.equal(rows.find(r => r.taskId === "two").state, "completed");
  assert.equal(rows.find(r => r.taskId === "three").phase, "post_turn");
  assert.equal(f.records.some(r => r.event === "runtime_operation_finished"), false);
  b.end();
  assert.equal(f.diagnostics.active.size, 2);
});

test("sync observation preserves receiver, values, arguments and the original error", t => {
  const f = fixture(t);
  const error = new Error("private-error-and-file-path");
  const value = {};
  const target = { appendMessage(arg) { assert.equal(this, target); assert.equal(arg, value); f.advance(400); return arg; }, getBranch() { f.advance(300); throw error; } };
  f.diagnostics.observeSync(target, { appendMessage: "pi_session_append", getBranch: "pi_session_branch" }, () => ({ runId: "a".repeat(32), path: "/private-path" }));
  assert.equal(target.appendMessage(value), value);
  assert.throws(() => target.getBranch(), actual => actual === error);
  assert.equal(f.diagnostics.active.size, 0);
  assert.deepEqual(f.records.map(r => [r.phase, r.outcome]), [["pi_session_append", "ok"], ["pi_session_branch", "error"]]);
  assert.doesNotMatch(JSON.stringify(f.records), /private/);
});

test("logger and metadata failures cannot change sync or async operation results", async t => {
  const f = fixture(t, () => { throw new Error("logger-private-error"); });
  const result = {};
  const failure = new Error("operation-private-error");
  assert.equal(f.diagnostics.measureSync("engine_load", () => result), result);
  assert.equal(await f.diagnostics.measure("worker_initialize", async () => result), result);
  await assert.rejects(f.diagnostics.measure("worker_initialize", async () => { throw failure; }), e => e === failure);
  const ids = { get runId() { throw failure; } };
  assert.equal(f.diagnostics.measureSync("pi_session_append", () => result, ids), result);
  assert.doesNotThrow(() => f.diagnostics.sample(true));
  assert.equal(f.diagnostics.active.size, 0);
});

test("collection, recent records and log volume are bounded and disclose dropped observations", t => {
  const f = fixture(t);
  const handles = Array.from({ length: 100 }, (_, i) => f.diagnostics.begin("pi_session_append", { taskId: String(i), traceId: "/private-url", body: "private-body" }));
  assert.equal(f.diagnostics.active.size, 32);
  f.advance(1000);
  for (const handle of handles) handle.end();
  f.diagnostics.begin("private-phase", { taskId: "private-value" }).end();
  f.diagnostics.sample(true);
  assert.equal(f.records.filter(r => r.event === "runtime_operation_finished").length, 8);
  assert.ok(f.records.filter(r => r.event === "runtime_health_activity").length <= 8);
  const sample = f.records.find(r => r.event === "runtime_health_sample");
  assert.equal(sample.observations_dropped, 68);
  assert.equal(sample.operation_logs_dropped, 24);
  assert.doesNotMatch(JSON.stringify(f.records), /private/);
  assert.equal(f.diagnostics.recent.length, 0);
});

test("GC summaries are numeric, reset per window, and shutdown removes observers", t => {
  const f = fixture(t);
  f.diagnostics.observer.disconnect();
  f.diagnostics.recordGC([{ duration: 120, detail: { kind: constants.NODE_PERFORMANCE_GC_MAJOR }, private: "secret" }, { duration: 5, detail: { kind: constants.NODE_PERFORMANCE_GC_MINOR } }]);
  f.advance(5000);
  f.diagnostics.sample();
  const sample = f.records.find(r => r.event === "runtime_health_sample");
  assert.equal(sample.gc_count, 2);
  assert.equal(sample.gc_duration_ms, 125);
  assert.equal(sample.gc_max_ms, 120);
  assert.equal(sample.gc_major_count, 1);
  assert.equal(sample.delayed, true);
  assert.equal(f.diagnostics.timer.hasRef(), false);
  f.diagnostics.stop();
  assert.equal(f.histogram.enabled, false);
  const count = f.records.length;
  f.diagnostics.stop(); f.diagnostics.sample(true);
  assert.equal(f.records.length, count);
  assert.equal(f.records.at(-1).gc_count, 0);
});

test("a real synchronous stall produces both event-loop and exact operation evidence", { timeout: 5000 }, async t => {
  const records = [];
  const diagnostics = new RuntimeHealthDiagnostics({ engine: "pi", intervalMs: 50, write: (event, fields, ids) => records.push({ event, ...fields, ...ids }) });
  t.after(() => diagnostics.stop());
  await delay(40);
  diagnostics.measureSync("pi_session_append", () => {
    const end = performance.now() + 350;
    while (performance.now() < end) {}
  }, { runId: "a".repeat(32) });
  await delay(80);
  assert.ok(records.some(r => r.event === "runtime_operation_finished" && r.phase === "pi_session_append" && r.duration_ms >= 300));
  assert.ok(records.some(r => r.event === "runtime_health_sample" && r.delayed && (r.event_loop_max_ms >= 250 || r.timer_delay_ms >= 250)));
  assert.ok(records.some(r => r.event === "runtime_health_activity" && r.phase === "pi_session_append" && r.state === "completed"));
});
