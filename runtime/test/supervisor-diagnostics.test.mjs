import assert from "node:assert/strict";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import test from "node:test";
import { principal, privateMarker, startSupervisor } from "./helpers/supervisor-fixture.mjs";

// The same assertions and snapshots run against the independently fixed A
// baseline. Only the new observability assertions are disabled for that run.
const baseline = process.env.TUGANTRY_TEST_DIAGNOSTICS_BASELINE === "1";
const cases = [
  ["success", "done"], ["http_401", "error", "authentication_or_permission"],
  ["http_429", "error", "rate_limit"], ["context", "error", "context_limit"],
  ["format", "error", "request_format"], ["upstream", "error", "upstream_or_transport"],
  ["unknown", "error", "unclassified"], ["retry_success", "done"],
  ["aborted_without_message", "done"], ["event_buffer", "error"],
  ["logger_throw", "error"], ["journal_late", "done"],
];
async function snapshot(name, value) {
  if (!process.env.TUGANTRY_TEST_SNAPSHOT_DIR) return;
  await mkdir(process.env.TUGANTRY_TEST_SNAPSHOT_DIR, { recursive: true });
  await writeFile(join(process.env.TUGANTRY_TEST_SNAPSHOT_DIR, `${name}.json`), JSON.stringify(value, null, 2));
}

for (const [scenario, expected, category] of cases) {
  test(`Supervisor diagnostics: ${scenario}`, { timeout: 60000 }, async t => {
    const runtime = await startSupervisor(t, scenario);
    const runId = "a".repeat(32);
    assert.equal((await runtime.start(runId)).status, 202);
    const stream = await runtime.events(runId);
    assert.equal(stream.status, 200);
    assert.equal(stream.body.filter(event => event.terminal).length, 1);
    assert.equal(stream.body.at(-1).type, expected);
    if (expected === "error") assert.equal(stream.body.at(-1).data.code, scenario === "event_buffer" ? "event_buffer_limit" : "pi_rejected");
    const replay = await runtime.events(runId, "abcd", stream.body[0].seq);
    assert.deepEqual(replay.body, stream.body.slice(1));
    assert.equal((await runtime.start(runId)).status, 200);
    if (scenario === "journal_late") {
      const next = "b".repeat(32);
      assert.equal((await runtime.start(next)).status, 202);
      assert.equal((await runtime.events(next)).body.at(-1).type, "done");
      if (!baseline) {
        await runtime.waitFor(() => runtime.records().some(record => record.event === "turn_internal_failure"));
        const failures = runtime.records().filter(record => record.event === "turn_internal_failure");
        assert.equal(failures.length, 1);
        assert.equal(failures[0].run_id, runId);
        assert.equal(failures[0].failure_source, "journal_persist_failed");
        assert.equal(failures[0].journal_error_code, "ENOSPC");
      }
    }
    // A terminal stream can precede worker cancellation and slot cleanup.
    // Assert cleanup within a bounded wait rather than racing the HTTP stream.
    await runtime.waitFor(async () => {
      const state = await runtime.api("/readyz");
      return state.body.active === 0 && state.body.queued === 0;
    });
    const ready = await runtime.api("/readyz");
    assert.equal(ready.body.active, 0);
    assert.equal(ready.body.queued, 0);
    await snapshot(scenario, { events: stream.body, active: ready.body.active, queued: ready.body.queued });
    if (!baseline && scenario !== "logger_throw") {
      const endings = runtime.records().filter(record => record.event === "turn_finished" && record.run_id === runId);
      assert.equal(endings.length, 1);
      const final = endings[0];
      assert.equal(final.trace_id, runId);
      assert.equal(final.task_id, "abcd");
      assert.equal(final.state, expected);
      assert.equal(final.terminal_code, expected === "error" ? stream.body.at(-1).data.code : "none");
      assert.equal(final.model_id, "deepseek-flash");
      assert.ok(final.duration_ms >= 0);
      if (category) assert.equal(final.pi_error_category, category);
      if (scenario === "retry_success") {
        assert.ok(final.pi_error_attempts > 0);
        assert.ok(final.pi_recovered_attempts > 0);
        assert.equal(final.pi_error_category, undefined);
      }
      if (scenario === "aborted_without_message") assert.ok(runtime.records().some(record => record.event === "pi_stop_observed" && record.pi_stop_reason === "aborted"));
      if (scenario === "event_buffer") assert.ok(runtime.records().some(record => record.failure_source === "event_buffer_limit"));
    }
    assert.equal(runtime.output().includes(privateMarker), false);
    assert.equal(runtime.output().includes("diagnostics-test-model-key"), false);
    assert.deepEqual(await runtime.stop(), { code: 0, signal: null });
  });
}

test("Supervisor cancellation targets one Run and does not affect another worker", { timeout: 60000 }, async t => {
  const runtime = await startSupervisor(t, "delayed");
  const project = await runtime.api("/v1/navigation/projects", { method: "POST", body: { name: "Fixture", engine: "pi", modelId: "deepseek-flash" } });
  assert.equal(project.status, 201);
  const tasks = [];
  for (const name of ["First", "Other"]) {
    const task = await runtime.api(`/v1/navigation/projects/${project.body.id}/tasks`, { method: "POST", body: { name, engine: "pi", modelId: "deepseek-flash" } });
    assert.equal(task.status, 201);
    tasks.push(task.body);
  }
  const route = task => `/v1/projects/${project.body.key}/tasks/${task.key}`;
  const start = (runId, task) => runtime.api(`${route(task)}/turns`, { method: "POST", body: { principal, actor: principal, message: privateMarker, runId, traceId: runId } });
  const events = (runId, task) => runtime.api(`${route(task)}/turns/${runId}/events`);
  const abort = runId => runtime.api(`${route(tasks[0])}/abort`, { method: "POST", headers: { "x-tugantry-run-id": runId } });
  const first = "a".repeat(32), other = "b".repeat(32), busy = "c".repeat(32);
  assert.equal((await start(first, tasks[0])).status, 202);
  assert.equal((await start(other, tasks[1])).status, 202);
  await start(busy, tasks[0]);
  const rejected = await events(busy, tasks[0]);
  assert.equal(rejected.body.at(-1).data.code, "task_busy");
  const cancel = await abort(first);
  assert.equal(cancel.status, 202);
  const stopped = await events(first, tasks[0]);
  await writeFile(join(runtime.root, "release-model"), "ready");
  const completed = await events(other, tasks[1]);
  assert.equal(stopped.body.at(-1).data.code, "aborted");
  assert.equal(completed.body.at(-1).type, "done");
  assert.equal((await abort(first)).status, 200);
  assert.equal((await runtime.api("/readyz")).body.active, 0);
  await snapshot("cancellation", { rejected: rejected.body, stopped: stopped.body, completed: completed.body });
  if (!baseline) {
    const cancellations = runtime.records().filter(record => record.event === "turn_cancel_requested");
    assert.equal(cancellations.length, 1);
    assert.equal(cancellations[0].run_id, first);
    assert.equal(cancellations[0].cancellation_source, "backend_abort_request");
    assert.ok(runtime.records().some(record => record.event === "turn_rejected" && record.run_id === busy && record.stage === "admission"));
  }
});

test("Supervisor queue admission rejects overflow and releases all slots", { timeout: 60000 }, async t => {
  const runtime = await startSupervisor(t, "delayed", { MAX_CONCURRENT_TURNS: "1", MAX_QUEUED_TURNS: "1" });
  const first = "a".repeat(32), queued = "b".repeat(32), rejected = "c".repeat(32);
  assert.equal((await runtime.start(first)).status, 202);
  assert.equal((await runtime.start(queued, "bcde")).body.state, "queued");
  assert.equal((await runtime.start(rejected, "cdef")).status, 429);
  const rejectedEvents = await runtime.events(rejected, "cdef");
  assert.equal(rejectedEvents.body.at(-1).data.code, "runtime_queue_full");
  await writeFile(join(runtime.root, "release-model"), "ready");
  assert.equal((await runtime.events(first)).body.at(-1).type, "done");
  assert.equal((await runtime.events(queued, "bcde")).body.at(-1).type, "done");
  assert.equal((await runtime.api("/readyz")).body.active, 0);
  await snapshot("admission", rejectedEvents.body);
  if (!baseline) assert.ok(runtime.records().some(record => record.event === "turn_rejected" && record.run_id === rejected && record.terminal_code === "runtime_queue_full"));
});

test("Supervisor graceful shutdown records its actual cancellation source", { timeout: 60000 }, async t => {
  const runtime = await startSupervisor(t, "delayed");
  const runId = "a".repeat(32);
  await runtime.start(runId);
  await runtime.waitFor(() => runtime.records().some(record => record.event === "turn_started"));
  assert.deepEqual(await runtime.stop(), { code: 0, signal: null });
  if (!baseline) assert.ok(runtime.records().some(record => record.event === "turn_cancel_requested" && record.run_id === runId && record.cancellation_source === "supervisor_shutdown" && record.stage === "shutdown"));
});
