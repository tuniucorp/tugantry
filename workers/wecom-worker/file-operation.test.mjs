import test from "node:test";
import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { createHash } from "node:crypto";
import { mkdtemp, readdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createFileOperation, fileBudget, fileDiagnostics, checkFileControl } from "./file-operation.mjs";
import { createFileDelivery } from "./file-delivery.mjs";

async function delivery(t, options = {}) {
  const root = await mkdtemp(join(tmpdir(), "wecom-lifetime-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const calls = [];
  const instance = createFileDelivery({ root,
    uploadFile: async (_data, _name, control) => { calls.push(["upload", control]); return { type: "file", media_id: "synthetic" }; },
    sendFile: async (_target, _media, control) => { calls.push(["send", control]); }, ...options,
  });
  const data = Buffer.from("test");
  const file = { name: "test.txt", sha256: createHash("sha256").update(data).digest("hex"), dataBase64: data.toString("base64") };
  const stage = await instance.stage(file);
  return { ...instance, root, calls, file, request: { stageId: stage.stageId, targetId: "user", name: file.name, sha256: file.sha256 } };
}

test("old Backend defaults to fifty seconds; only valid positive bounded budgets accepted", () => {
  assert.equal(fileBudget(undefined), 50000);
  assert.equal(fileBudget("1000"), 1000);
  assert.equal(fileBudget("99999999"), 50000);
  for (const value of ["", "0", "-1", "1.2", "1e4", " 15000", "001", ["15000", "1000"]]) assert.throws(() => fileBudget(value), /invalid_wecom_budget/);
});

test("request completion does not cancel; disconnected response and deadline do", async () => {
  for (const finished of [false, true]) {
    const req = new EventEmitter(), res = new EventEmitter();
    const op = createFileOperation({ req, res });
    req.emit("close"); assert.equal(op.signal.aborted, false);
    res.writableFinished = finished; res.emit("close"); assert.equal(op.signal.aborted, !finished);
    op.dispose(); assert.equal(req.listenerCount("aborted"), 0); assert.equal(res.listenerCount("close"), 0);
  }
  const expired = createFileOperation({ startedAt: performance.now() - 100, budgetMs: 10 });
  assert.throws(() => checkFileControl(expired), e => e.kind === "budget_exhausted");
  await new Promise(resolve => setTimeout(resolve, 5));
  assert.equal(expired.signal.reason.kind, "budget_exhausted"); expired.dispose();
});

test("upload and send share one shrinking deadline with reserved cleanup time", async t => {
  const d = await delivery(t);
  const operation = createFileOperation();
  t.after(operation.dispose);
  await d.send(d.request, operation);
  assert.deepEqual(d.calls.map(c => [c[0], c[1].deadlineAt]), [["upload", operation.deadlineAt - 10000], ["send", operation.deadlineAt - 5000]]);
  assert.equal(d.calls[0][1].signal, d.calls[1][1].signal);
  assert.deepEqual(await readdir(d.root), []);
});

for (const stop of ["budget", "cancel", "after-upload"]) test(`${stop} consumes stage and prevents the final message`, async t => {
  const operation = createFileOperation({ budgetMs: stop === "budget" ? 9000 : 50000 });
  t.after(operation.dispose);
  const d = await delivery(t, stop === "after-upload" ? { uploadFile: async () => { operation.abort(); return { type: "file", media_id: "m" }; } } : {});
  if (stop === "cancel") operation.abort();
  await assert.rejects(d.send(d.request, operation), e => e.code === "wecom_media_upload_failed");
  assert.equal(d.calls.filter(c => c[0] === "send").length, 0);
  assert.deepEqual(await readdir(d.root), []);
  await assert.rejects(d.send(d.request), /wecom_file_stage_not_found/);
});

test("expired stages cannot send and an existing cleanup failure is observable", async t => {
  let now = 0, failed = 0;
  const d = await delivery(t, { now: () => now, stageTTL: 1000, removeDirectory: async () => { throw new Error("private path"); }, onCleanupFailure: () => { failed++; } });
  now = 1001;
  await assert.rejects(d.send(d.request), /wecom_file_stage_not_found/);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(d.calls.length, 0); assert.equal(failed, 1);
});

test("phase telemetry allows only bounded fields without content or destination", () => {
  const lines = [];
  const log = fileDiagnostics({ headers: { "x-trace-id": "a".repeat(32), "x-tugantry-run-id": "invalid secret\n", authorization: "secret" } }, { info: value => lines.push(JSON.parse(value)) });
  log({ phase: "chunk", outcome: "success", elapsedMs: 1000000, body: "file-data", media_id: "private" });
  log({ phase: "chunk", outcome: "retry", elapsedMs: 500 });
  log({ phase: "unknown-private", outcome: "secret" });
  assert.equal(lines.length, 2); assert.equal(lines[0].elapsed_ms, 120000); assert.equal(lines[1].retries, 1);
  assert.ok(!JSON.stringify(lines).includes("secret")); assert.ok(!JSON.stringify(lines).includes("private"));
  assert.ok(!JSON.stringify(lines).includes("file-data"));
});

test("write and late ACK diagnostics bound timing, buffering, chunk index and error code", () => {
  const lines = [];
  const log = fileDiagnostics({}, { info: value => lines.push(JSON.parse(value)) });
  log({ phase: "chunk", outcome: "written", chunkIndex: 2, queueMs: 1e9, writeMs: 1e9, bufferedBytes: 1e9, body: "private-file" });
  log({ phase: "chunk", outcome: "late_ack", errcode: 40007, chunkIndex: 2, errmsg: "private-error" });
  log({ phase: "chunk", outcome: "late_ack", errcode: "private-code", chunkIndex: 100, queueMs: NaN, writeMs: Infinity, bufferedBytes: Infinity });
  assert.equal(lines[0].queue_ms, 120000);
  assert.equal(lines[0].write_ms, 120000);
  assert.equal(lines[0].buffered_bytes, 64 * 1024 * 1024);
  assert.equal(lines[0].chunk_index, 2);
  assert.equal(lines[1].error_code, 40007);
  for (const key of ["chunk_index", "queue_ms", "write_ms", "buffered_bytes", "error_code"]) assert.equal(lines[2][key], undefined);
  assert.ok(!JSON.stringify(lines).includes("private"));
});
