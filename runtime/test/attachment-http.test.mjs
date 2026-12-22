import assert from "node:assert/strict";
import test from "node:test";
import { createHash } from "node:crypto";
import { startSupervisor, principal } from "./helpers/supervisor-fixture.mjs";

const path = "/v1/projects/aaaa/tasks/bbbb";
const headers = { authorization: "Bearer diagnostics-test-bridge-key", "x-tugantry-principal": principal, "x-tugantry-domain-username": "runtime-test" };
for (const engine of ["pi", "codex"]) {
  test(`${engine}: default release enables expanded attachment HTTP discovery, both protocols and readback`, { timeout: 60000 }, async t => {
    const runtime = await startSupervisor(t, "success", { TUGANTRY_RUNTIME_ENGINE: engine, TUGANTRY_LITELLM_CODEX_API_KEY: "test-only-codex-key" });
    const base = `http://127.0.0.1:${runtime.port}`;
    const policy = await runtime.api(path + "/attachment-policy");
    assert.equal(policy.status, 200); assert.equal(policy.body.version, 4); assert.equal(policy.body.engine, engine);
    assert.equal((await runtime.api("/healthz")).body.workers, 0);
    const data = Buffer.from("姓名,编号,金额\n张三,0012,123.45\n");
    const metadata = { name: "客户.csv", mimeType: "text/csv", width: 0, height: 0, size: data.length, textEncoding: "utf-8", actualFormat: "csv", sha256: createHash("sha256").update(data).digest("hex") };
    const upload = instance => fetch(base + path + "/attachments", { method: "POST", body: data, headers: { ...headers, "content-type": "application/octet-stream", "x-tugantry-attachment-instance": instance, "x-tugantry-attachment-metadata": Buffer.from(JSON.stringify(metadata)).toString("base64url") } });
    const obsolete = await upload("0".repeat(48)); assert.equal(obsolete.status, 409); await obsolete.arrayBuffer();
    const response = await upload(policy.body.instance); assert.equal(response.status, 201); const saved = await response.json();
    const content = await fetch(base + path + "/attachments/" + saved.id, { headers });
    assert.equal(content.status, 200); assert.deepEqual(Buffer.from(await content.arrayBuffer()), data);
    const info = await runtime.api(path + "/attachments/" + saved.id + "?metadata=1");
    assert.equal(info.body.sha256, metadata.sha256); assert.equal(info.body.path, undefined);
    const legacy = await runtime.api(path + "/attachments", { method: "POST", body: { name: "旧文件.csv", mimeType: "text/csv", width: 0, height: 0, data: data.toString("base64") } });
    assert.equal(legacy.status, 201);
    const forbidden = await fetch(base + path + "/attachment-policy"); assert.equal(forbidden.status, 401); await forbidden.arrayBuffer();
    const other = await fetch(base + path + "/attachments/" + saved.id, { headers: { ...headers, "x-tugantry-principal": "different-owner" } });
    assert.equal(other.status, 403); await other.arrayBuffer();
    assert.equal((await runtime.api("/healthz")).body.workers, 0);
  });
  test(`${engine}: default release uploads and downloads a 50 MiB document over HTTP`, { timeout: 60000 }, async t => {
    const runtime = await startSupervisor(t, "success", { TUGANTRY_RUNTIME_ENGINE: engine, TUGANTRY_LITELLM_CODEX_API_KEY: "test-only-codex-key" });
    const base = `http://127.0.0.1:${runtime.port}`;
    const policy = await runtime.api(path + "/attachment-policy");
    assert.equal(policy.body.version, 4);
    const chunk = Buffer.alloc(64 * 1024, "a"), chunks = 800;
    const hash = createHash("sha256");
    for (let index = 0; index < chunks; index++) hash.update(chunk);
    const metadata = { name: "50-MiB.txt", mimeType: "text/plain", width: 0, height: 0, size: chunk.length * chunks, textEncoding: "utf-8", actualFormat: "text", sha256: hash.digest("hex") };
    const response = await fetch(base + path + "/attachments", {
      method: "POST", duplex: "half",
      body: (async function* () { for (let index = 0; index < chunks; index++) yield chunk; })(),
      headers: { ...headers, "content-type": "application/octet-stream", "content-length": String(metadata.size), "x-tugantry-attachment-instance": policy.body.instance, "x-tugantry-attachment-metadata": Buffer.from(JSON.stringify(metadata)).toString("base64url") },
    });
    assert.equal(response.status, 201);
    const saved = await response.json();
    assert.equal(saved.size, metadata.size);
    assert.equal(saved.sha256, metadata.sha256);
    const content = await fetch(base + path + "/attachments/" + saved.id, { headers });
    assert.equal(content.status, 200);
    const downloaded = createHash("sha256"); let size = 0;
    for await (const part of content.body) { downloaded.update(part); size += part.length; }
    assert.equal(size, metadata.size);
    assert.equal(downloaded.digest("hex"), metadata.sha256);
    assert.equal((await runtime.api("/healthz")).body.workers, 0);
  });
  test(`${engine}: ten mixed attachments submit, an eleventh is rejected, and the same task can continue`, { timeout: 60000 }, async t => {
    const runtime = await startSupervisor(t, engine === "codex" ? "codex_attachment_failure" : "success", {
      TUGANTRY_RUNTIME_ENGINE: engine, TUGANTRY_LITELLM_CODEX_API_KEY: "test-only-codex-key",
    });
    const project = await runtime.api("/v1/navigation/projects", { method: "POST", body: { name: "Attachment limits", engine, modelId: "deepseek-flash" } });
    assert.equal(project.status, 201);
    const task = await runtime.api(`/v1/navigation/projects/${project.body.id}/tasks`, { method: "POST", body: { name: "Ten files", engine, modelId: "deepseek-flash" } });
    assert.equal(task.status, 201);
    const taskPath = `/v1/projects/${project.body.key}/tasks/${task.body.key}`;
    const ids = [];
    for (let index = 0; index < 11; index++) {
      const image = index < 5;
      const uploaded = await runtime.api(taskPath + "/attachments", { method: "POST", body: {
        name: image ? `image-${index}.png` : `document-${index}.txt`, mimeType: image ? "image/png" : "text/plain",
        width: image ? 1 : 0, height: image ? 1 : 0,
        data: image ? "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=" : Buffer.from(`document ${index}`).toString("base64"),
      } });
      assert.equal(uploaded.status, 201); ids.push(uploaded.body.id);
    }
    const run = async (runId, attachmentIds, replaceLatest = false) => {
      const started = await runtime.api(taskPath + "/turns", { method: "POST", body: {
        principal, actor: principal, message: "success read attachments", runId, traceId: runId, attachmentIds, replaceLatest,
      } });
      assert.equal(started.status, 202);
      const events = await runtime.api(taskPath + `/turns/${runId}/events`);
      assert.equal(events.status, 200);
      await runtime.waitFor(() => runtime.records().some(record => record.run_id === runId && record.event === "turn_finished"));
      return events.body.at(-1);
    };
    assert.equal((await run("d".repeat(32), ids.slice(0, 10))).type, "done");
    const history = await runtime.api(taskPath + "/history");
    assert.deepEqual(history.body.turns[0].attachments.map(file => file.id), ids.slice(0, 10));
    const rejected = await run("e".repeat(32), ids, true);
    assert.equal(rejected.type, "error");
    assert.equal(rejected.data.code, "attachment_count_exceeded");
    assert.equal(rejected.data.inputRejected, true);
    assert.deepEqual((await runtime.api(taskPath + "/history")).body, history.body);
    for (const id of ids) assert.equal((await runtime.api(taskPath + `/attachments/${id}?metadata=1`)).status, 200);
    assert.equal((await run("f".repeat(32), ids.slice(5, 6))).type, "done");
    assert.equal((await runtime.api(taskPath + "/history")).body.turns.length, 2);
  });
}
test("compatibility foundation keeps original JSON uploads working and advertises version 1", { timeout: 60000 }, async t => {
  const runtime = await startSupervisor(t, "success", { TUGANTRY_ATTACHMENT_POLICY_VERSION: "1" });
  const policy = await runtime.api(path + "/attachment-policy");
  assert.equal(policy.body.version, 1);
  const payload = Buffer.alloc(8 * 1024 * 1024, "x");
  const result = await runtime.api(path + "/attachments", { method: "POST", body: { name: "old.txt", mimeType: "text/plain", width: 0, height: 0, data: payload.toString("base64") } });
  assert.equal(result.status, 201); assert.equal(result.body.size, payload.length);
});

test("Runtime rejection keeps previous edited history and returns a recoverable input error", { timeout: 60000 }, async t => {
  const runtime = await startSupervisor(t, "success", { TUGANTRY_ATTACHMENT_POLICY_VERSION: "1" });
  const ids = [];
  for (let index = 0; index < 5; index++) {
    const result = await runtime.api(path + "/attachments", { method: "POST", body: { name: `file${index}.txt`, mimeType: "text/plain", width: 0, height: 0, data: Buffer.from("original file").toString("base64") } });
    assert.equal(result.status, 201); ids.push(result.body.id);
  }
  const run = async (runId, attachmentIds, replaceLatest) => {
    const result = await runtime.api(path + "/turns", { method: "POST", body: { principal, actor: principal, message: "请读取附件", runId, traceId: runId, attachmentIds, replaceLatest } });
    assert.equal(result.status, 202);
    return runtime.api(path + `/turns/${runId}/events`);
  };
  const first = await run("b".repeat(32), ids.slice(0, 1), false);
  assert.equal(first.body.at(-1).type, "done");
  const history = await runtime.api(path + "/history");
  const rejected = await run("c".repeat(32), ids, true);
  assert.equal(rejected.body.at(-1).type, "error");
  assert.equal(rejected.body.at(-1).data.code, "attachment_count_exceeded");
  assert.equal(rejected.body.at(-1).data.inputRejected, true);
  assert.deepEqual((await runtime.api(path + "/history")).body, history.body);
  for (const id of ids) assert.equal((await runtime.api(path + `/attachments/${id}?metadata=1`)).status, 200);
});
