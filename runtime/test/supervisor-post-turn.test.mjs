import assert from "node:assert/strict";
import test from "node:test";
import { principal, startSupervisor } from "./helpers/supervisor-fixture.mjs";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";

for (const [scenario, expected] of [["continuation_after", "done"], ["continuation_before", "error"]]) {
  test(`Supervisor preserves ${expected} and remains available after ${scenario}`, { timeout: 60000 }, async t => {
    const runtime = await startSupervisor(t, scenario);
    for (const runId of ["a".repeat(32), "b".repeat(32)]) {
      assert.equal((await runtime.start(runId)).status, 202);
      const stream = await runtime.events(runId);
      assert.equal(stream.status, 200);
      assert.equal(stream.body.filter(event => event.terminal).length, 1);
      assert.equal(stream.body.at(-1).type, expected);
      if (expected === "error") assert.equal(stream.body.at(-1).data.code, "pi_rejected");
      else assert.ok(stream.body.some(event => event.type === "text_delta" && event.data === "Fixture answer"));
      const ready = await runtime.api("/readyz");
      assert.equal(ready.body.active, 0);
      assert.equal(ready.body.queued, 0);
      assert.equal(runtime.child.exitCode, null);
    }
    assert.doesNotMatch(runtime.output(), /ReferenceError|UnhandledPromiseRejection/);
    assert.deepEqual(await runtime.stop(), { code: 0, signal: null });
  });
}

test("Supervisor cancellation survives native history refresh and the next Run", { timeout: 60000 }, async t => {
  const runtime = await startSupervisor(t, "delayed");
  const project = await runtime.api("/v1/navigation/projects", { method: "POST", body: { name: "History fixture", engine: "pi", modelId: "deepseek-flash" } });
  assert.equal(project.status, 201);
  const task = await runtime.api(`/v1/navigation/projects/${project.body.id}/tasks`, { method: "POST", body: { name: "History task", engine: "pi", modelId: "deepseek-flash" } });
  assert.equal(task.status, 201);
  const route = `/v1/projects/${project.body.key}/tasks/${task.body.key}`;
  const start = runId => runtime.api(`${route}/turns`, { method: "POST", body: { principal, actor: principal, message: "fixture request", runId, traceId: runId } });
  const events = runId => runtime.api(`${route}/turns/${runId}/events`);
  const cancelled = "a".repeat(32), next = "b".repeat(32);
  assert.equal((await start(cancelled)).status, 202);
  await runtime.waitFor(() => runtime.records().some(record => record.event === "model_http_started"));
  assert.equal((await runtime.api(`${route}/abort`, { method: "POST", headers: { "x-tugantry-run-id": cancelled } })).status, 202);
  const journal = await events(cancelled);
  assert.equal(journal.body.at(-1).data.code, "aborted");
  const stopped = await runtime.api(`${route}/history`);
  assert.equal(stopped.status, 200);
  assert.deepEqual(stopped.body.turns[0].events.at(-1), { type: "error", data: { code: "aborted" } });
  assert.equal(stopped.body.turns[0].events.some(event => event.data?.code === "pi_rejected"), false);
  await writeFile(join(runtime.root, "release-model"), "ready");
  assert.equal((await start(next)).status, 202);
  assert.equal((await events(next)).body.at(-1).type, "done");
  const history = await runtime.api(`${route}/history`);
  assert.equal(history.body.turns.length, 2);
  assert.equal(history.body.turns[0].events.at(-1).data.code, "aborted");
  assert.equal(history.body.turns[1].events.at(-1).type, "done");
});

test("Supervisor persists a genuine final model failure as a confirmed history error", { timeout: 60000 }, async t => {
  const runtime = await startSupervisor(t, "http_401");
  const runId = "a".repeat(32);
  assert.equal((await runtime.start(runId)).status, 202);
  assert.equal((await runtime.events(runId)).body.at(-1).data.code, "pi_rejected");
  const history = await runtime.api("/v1/tasks/abcd/history");
  assert.deepEqual(history.body.turns[0].events.at(-1), { type: "error", data: { code: "pi_rejected" } });
});
