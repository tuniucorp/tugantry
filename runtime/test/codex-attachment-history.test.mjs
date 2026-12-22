import assert from "node:assert/strict";
import test from "node:test";
import { startSupervisor, principal } from "./helpers/supervisor-fixture.mjs";

test("actual Supervisor persists accepted Codex failure attachments and replaces only that Turn", { timeout: 60000 }, async t => {
  const runtime = await startSupervisor(t, "codex_attachment_failure", {
    TUGANTRY_RUNTIME_ENGINE: "codex", TUGANTRY_LITELLM_CODEX_API_KEY: "fixture-codex-key",
  });
  const project = await runtime.api("/v1/navigation/projects", { method: "POST", body: { name: "Fixture", engine: "codex", modelId: "deepseek-flash" } });
  assert.equal(project.status, 201);
  const task = await runtime.api(`/v1/navigation/projects/${project.body.id}/tasks`, { method: "POST", body: { name: "Images", engine: "codex", modelId: "deepseek-flash" } });
  assert.equal(task.status, 201);
  const path = `/v1/projects/${project.body.key}/tasks/${task.body.key}`;
  const file = await runtime.api(path + "/attachments", { method: "POST", body: {
    name: "image.png", mimeType: "image/png", width: 1, height: 1,
    data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=",
  } });
  assert.equal(file.status, 201);
  for (const [index, message, replaceLatest, count] of [[1, "success", false, 1], [2, "fail original", false, 2], [3, "fail edited", true, 2], [4, "success edited", true, 2], [5, "reject input", false, 2]]) {
    const runId = String(index).repeat(32);
    const started = await runtime.api(path + "/turns", { method: "POST", body: {
      principal, actor: principal, message, runId, traceId: runId, replaceLatest, attachmentIds: [file.body.id],
    } });
    assert.equal(started.status, 202);
    const events = await runtime.api(path + `/turns/${runId}/events`);
    assert.equal(events.status, 200);
    assert.equal(events.body.at(-1).type, message.startsWith("success") ? "done" : "error");
    await runtime.waitFor(() => runtime.records().some(record => record.run_id === runId && record.event === "turn_finished"));
    const history = await runtime.api(path + "/history");
    assert.equal(history.status, 200);
    assert.equal(history.body.turns.length, count);
    assert.equal(history.body.turns[0].message, "success");
    assert.equal(history.body.turns.at(-1).message, message.startsWith("reject") ? "success edited" : message);
    for (const turn of history.body.turns) assert.equal(turn.attachments[0].id, file.body.id);
  }
  assert.doesNotMatch(runtime.output(), /ReferenceError|UnhandledPromiseRejection/);
});
