import assert from "node:assert/strict";
import test from "node:test";
import { privateMarker, startSupervisor } from "./helpers/supervisor-fixture.mjs";

test("a stalled SDK persistence method is attributed without changing terminal or replay", { timeout: 30000 }, async t => {
  const runtime = await startSupervisor(t, "health_sync_pause");
  const runId = "a".repeat(32);
  const records = runtime.records();
  const loaded = records.findIndex(r => r.event === "runtime_operation_finished" && r.phase === "engine_load");
  assert.ok(loaded >= 0 && loaded < records.findIndex(r => r.event === "supervisor_listening"));
  assert.equal((await runtime.start(runId)).status, 202);
  const events = (await runtime.events(runId)).body;
  assert.equal(events.at(-1).type, "done");
  const slow = runtime.records().find(r => r.event === "runtime_operation_finished" && r.phase === "pi_session_append" && r.duration_ms >= 1000);
  assert.ok(slow);
  assert.equal(slow.run_id, runId);
  assert.equal(slow.trace_id, runId);
  assert.equal(slow.task_id, "abcd");
  await runtime.waitFor(() => {
    const current = runtime.records();
    return current.some(r => r.event === "runtime_health_sample" && r.delayed && current.some(a =>
      a.event === "runtime_health_activity" && a.sample_sequence === r.sample_sequence && a.phase === "pi_session_append" && a.state === "completed"));
  });
  const current = runtime.records();
  const sample = current.find(r => r.event === "runtime_health_sample" && r.delayed && current.some(a =>
    a.event === "runtime_health_activity" && a.sample_sequence === r.sample_sequence && a.phase === "pi_session_append" && a.state === "completed"));
  assert.ok(sample.event_loop_max_ms >= 1000 || sample.timer_delay_ms >= 1000);
  assert.deepEqual((await runtime.events(runId)).body, events);
  const ready = await runtime.api("/readyz");
  assert.equal(ready.body.active, 0);
  assert.equal(ready.body.queued, 0);
  assert.doesNotMatch(runtime.output(), new RegExp(privateMarker));
  assert.doesNotMatch(runtime.output(), /diagnostics-test-model-key|synthetic_result|Fixture answer/);
  assert.deepEqual(await runtime.stop(), { code: 0, signal: null });
});
