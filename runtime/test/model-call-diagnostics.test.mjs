import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { successfulResponse, toolResponse } from "./helpers/responses-fixture.mjs";
import { installModelCallDiagnostics } from "../model-call-diagnostics.mjs";
import { createSDKRuntime, piCompactionSettings } from "../sdk-runtime.mjs";
import { principal, startSupervisor } from "./helpers/supervisor-fixture.mjs";

const ids = n => ({ traceId: String(n).repeat(32), taskId: "task-" + n, runId: String(n).repeat(32), username: "fixture" });
const tick = () => new Promise(resolve => setImmediate(resolve));
function fixture(t, fetch, repeat = 1) {
  let context = ids(1);
  const records = [], progress = [], listeners = new Set(), pending = [];
  const session = {
    agent: { streamFunction: async (model, unused, options) => {
      assert.equal(options.timeoutMs, 300000);
      assert.equal(options.maxRetries, 2);
      let response;
      for (let i = 0; i < repeat; i++) response = await options.fetch("https://litellm.example/v1/responses", { method: "POST", headers: { authorization: "Bearer fixture-secret", "content-type": "application/json" }, body: "fixture-private-prompt", signal: options.signal });
      let finish;
      const done = new Promise(resolve => { finish = resolve; });
      pending.push(finish);
      return { response, result: () => done };
    } },
    subscribe(listener) { listeners.add(listener); return () => listeners.delete(listener); },
  };
  const original = session.agent.streamFunction;
  const diagnostics = installModelCallDiagnostics(session, () => context, { write: (event, fields, value) => records.push({ event, ...fields, ...value }) });
  diagnostics.subscribe(value => progress.push(value));
  t.after(() => diagnostics.dispose());
  return { records, progress, diagnostics, original, session, setContext(value) { context = value; }, emit(value) { for (const listener of listeners) listener(value); }, finish(message = { stopReason: "stop" }) { pending.shift()(message); }, call(options = {}) { return session.agent.streamFunction({ id: "deepseek-flash" }, {}, { timeoutMs: 300000, maxRetries: 2, fetch, ...options }); } };
}

test("logical calls and actual HTTP attempts are distinct; body, auth and Response stay untouched", async t => {
  const requests = [];
  const response = new Response("fixture-private-output", { headers: { "x-request-id": "gateway-1", "x-litellm-call-id": "litellm-1", "set-cookie": "fixture-secret-cookie" } });
  const f = fixture(t, async (url, options) => { requests.push(options); return response; }, 2);
  const stream = await f.call();
  assert.equal(stream.response, response);
  assert.equal(response.bodyUsed, false);
  assert.equal(requests[0].body, "fixture-private-prompt");
  assert.equal(requests[0].headers.get("authorization"), "Bearer fixture-secret");
  assert.match(requests[0].headers.get("traceparent"), /^00-1{32}-[a-f0-9]{16}-01$/);
  assert.equal(requests[0].headers.get("x-tugantry-model-call-id"), requests[1].headers.get("x-tugantry-model-call-id"));
  assert.notEqual(requests[0].headers.get("x-tugantry-http-attempt-id"), requests[1].headers.get("x-tugantry-http-attempt-id"));
  assert.equal(requests[0].headers.get("x-litellm-session-id"), "task-1");
  assert.equal(requests[0].headers.get("x-tugantry-call-source"), "agent");
  assert.equal(requests[1].headers.get("x-litellm-session-id"), "task-1");
  assert.equal(requests[1].headers.get("x-tugantry-call-source"), "agent");
  const attempts = f.records.filter(r => r.event === "model_http_started");
  assert.deepEqual(attempts.map(r => r.attempt_kind), ["normal", "retry"]);
  assert.ok(attempts.every(r => r.request_body_bytes === Buffer.byteLength(requests[0].body) && !("file_text_bytes" in r)));
  f.finish(); await tick();
  assert.equal(f.records.at(-1).http_attempts, 2);
  assert.equal(f.records.at(-1).state, "done");
  assert.equal(f.records.find(r => r.event === "model_http_headers").response_request_id, "gateway-1");
  assert.equal(f.records.find(r => r.event === "model_http_headers").litellm_call_id, "litellm-1");
  assert.doesNotMatch(JSON.stringify(f.records), /fixture-private|fixture-secret|set-cookie/);
});

test("late completion and abort retain the old Run while a new invocation has started", async t => {
  const f = fixture(t, async () => new Response(""));
  const controller = new AbortController();
  await f.call({ signal: controller.signal });
  f.diagnostics.cancel("backend_abort_request");
  f.setContext(ids(2));
  await f.call();
  controller.abort();
  f.finish({ stopReason: "aborted", errorMessage: "private request cancelled" }); await tick();
  const late = f.records.find(r => r.event === "model_call_finished");
  assert.equal(late.runId, ids(1).runId);
  assert.equal(late.cancellation_source, "backend_abort_request");
  assert.equal(f.records.find(r => r.event === "model_http_abort_observed").runId, ids(1).runId);
  f.emit({ type: "message_update", assistantMessageEvent: { type: "text_delta", delta: "secret answer" } });
  f.finish(); await tick();
  assert.equal(f.records.at(-1).runId, ids(2).runId);
  assert.equal(f.records.at(-1).stage, "after_sdk_event");
  assert.notEqual(f.records[0].model_call_id, f.records.find(r => r.event === "model_call_started" && r.runId === ids(2).runId).model_call_id);
});

test("failure before headers preserves the original exception and safe transport classification", async t => {
  const error = Object.assign(new Error("connection failed fixture-private-error"), { cause: { code: "ECONNRESET" } });
  const f = fixture(t, async () => { throw error; });
  await assert.rejects(f.call(), actual => actual === error);
  assert.equal(f.records.find(r => r.event === "model_http_failed").transport_code, "ECONNRESET");
  assert.equal(f.records.at(-1).stage, "before_headers");
  assert.equal(f.records.at(-1).pi_error_category, "upstream_or_transport");
  assert.doesNotMatch(JSON.stringify(f.records), /fixture-private-error/);
});

test("post-header failure, retry and compaction metadata never expose SDK error text", async t => {
  const requests = [];
  const f = fixture(t, async (_url, options) => { requests.push(options); return new Response(""); });
  await f.call();
  f.finish({ stopReason: "error", errorMessage: "connection reset fixture-private-error" }); await tick();
  f.emit({ type: "auto_retry_start", attempt: 1, maxAttempts: 2, delayMs: 2000, errorMessage: "fixture-private-error" });
  assert.equal(f.progress.at(-1).phase, "model_retrying");
  assert.equal(f.progress.at(-1).retryAttempt, 1);
  assert.equal(f.records.find(r => r.event === "model_call_finished").stage, "after_headers");
  f.emit({ type: "compaction_start" });
  await f.call();
  assert.equal(requests.at(-1).headers.get("x-tugantry-call-source"), "compaction");
  assert.equal(requests.at(-1).headers.get("x-litellm-session-id"), `compact-${requests.at(-1).headers.get("x-tugantry-model-call-id")}`);
  assert.notEqual(requests.at(-1).headers.get("x-litellm-session-id"), "task-1");
  assert.equal(f.progress.at(-1).phase, "model_compacting");
  f.finish(); await tick();
  assert.equal(f.records.at(-1).source, "compaction");
  f.emit({ type: "compaction_end", reason: "threshold", result: { tokensBefore: 225000, summary: "fixture-private-summary" }, aborted: false, willRetry: false });
  const compactionEvent = f.records.find(r => r.event === "model_compaction_finished");
  assert.equal(compactionEvent.compaction_reason, "threshold");
  assert.equal(compactionEvent.tokens_before, 225000);
  assert.equal(compactionEvent.aborted, false);
  assert.equal(compactionEvent.failed, false);
  assert.doesNotMatch(JSON.stringify(f.records), /fixture-private-summary/);
  f.setContext(ids(2));
  const count = f.progress.length;
  f.emit({ type: "auto_retry_start", attempt: 2, maxAttempts: 2, delayMs: 4000 });
  assert.equal(f.progress.length, count, "old Run cannot publish progress into a new Run");
  assert.doesNotMatch(JSON.stringify(f.records), /fixture-private-error/);
});

test("diagnostic and UI listener exceptions cannot affect the model result", async t => {
  const f = fixture(t, async () => new Response(""));
  f.diagnostics.dispose();
  const diagnostics = installModelCallDiagnostics(f.session, () => ids(1), { write() { throw new Error("observer failed"); } });
  diagnostics.subscribe(() => { throw new Error("UI observer failed"); });
  t.after(() => diagnostics.dispose());
  const stream = await f.call();
  f.finish();
  assert.equal((await stream.result()).stopReason, "stop");
  diagnostics.dispose();
  assert.equal(f.session.agent.streamFunction, f.original);
});

test("cancelled backoff and a new Run never create a retry send", async t => {
  const f = fixture(t, async () => new Response(""));
  await f.call(); f.finish({ stopReason: "error" }); await tick();
  f.emit({ type: "auto_retry_start", attempt: 1 });
  f.emit({ type: "auto_retry_end", success: false });
  assert.equal(f.records.filter(r => r.event === "model_http_started").length, 1);
  await f.call(); f.finish({ stopReason: "error" }); await tick();
  f.emit({ type: "auto_retry_start", attempt: 1 });
  f.setContext(ids(2));
  await f.call(); f.finish(); await tick();
  assert.deepEqual(f.records.filter(r => r.event === "model_http_started").map(r => r.attempt_kind), ["normal", "normal", "normal"]);
});

test("fixed real SDK sends correlation IDs and keeps a 401 as one failed model call", async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-model-diagnostic-sdk-"));
  const records = [];
  t.mock.method(process.stderr, "write", value => { try { records.push(JSON.parse(String(value))); } catch {} return true; });
  let runtime, calls = 0;
  t.after(async () => { runtime?.dispose(); await rm(root, { recursive: true, force: true }); });
  t.mock.method(globalThis, "fetch", async (input, init) => {
    calls++;
    assert.equal(String(input), "https://litellm.example/v1/responses");
    assert.match(new Headers(init.headers).get("x-tugantry-http-attempt-id"), /^[a-f0-9]{32}$/);
    assert.equal(new Headers(init.headers).get("authorization"), "Bearer fixture-secret");
    return new Response(JSON.stringify({ error: { message: "Invalid API key fixture-private-error", type: "authentication_error" } }), { status: 401, headers: { "content-type": "application/json", "x-request-id": "gateway-sdk-401" } });
  });
  runtime = await createSDKRuntime({ cwd: join(root, "task"), sessionDir: join(root, "sessions"), agentDir: join(root, "agent"), personalWorkspace: root, provider: "litellm", modelId: "deepseek-flash", modelAPIKey: "fixture-secret", liteLLMBaseURL: "https://litellm.example/v1", liteLLMModels: ["deepseek-flash"] });
  runtime.setRequestContext(ids(1));
  await runtime.session.prompt("fixture-private-prompt");
  await tick();
  assert.equal(calls, 1);
  assert.equal(records.filter(r => r.event === "model_call_started").length, 1);
  assert.equal(records.find(r => r.event === "model_call_finished").state, "error");
  assert.equal(records.find(r => r.event === "model_http_headers").response_request_id, "gateway-sdk-401");
  runtime.setRequestContext({ ...ids(2), taskId: ids(1).taskId });
  await runtime.session.prompt("fixture-private-second-prompt");
  await tick();
  assert.equal(calls, 2);
  const starts = records.filter(r => r.event === "model_call_started");
  assert.equal(starts[1].run_id, ids(2).runId);
  assert.notEqual(starts[0].model_call_id, starts[1].model_call_id);
  assert.doesNotMatch(JSON.stringify(records), /fixture-private|fixture-secret/);
});

test("Supervisor journals waiting and retry progress and resumes without another submission", { timeout: 30000 }, async t => {
  const runtime = await startSupervisor(t, "retry_success");
  const runId = "f".repeat(32);
  assert.equal((await runtime.start(runId)).status, 202);
  const stream = await runtime.events(runId);
  assert.equal(stream.body.at(-1).type, "done");
  const progress = stream.body.filter(event => event.type === "status" && event.data.phase);
  assert.ok(progress.some(event => event.data.phase === "model_waiting"));
  assert.ok(progress.some(event => event.data.phase === "model_retrying"));
  const checkpoint = progress[0].seq;
  assert.deepEqual((await runtime.events(runId, "abcd", checkpoint)).body, stream.body.filter(event => event.seq > checkpoint));
  const started = runtime.records().filter(event => event.event === "model_call_started");
  assert.equal(started.length, 2);
  assert.deepEqual(runtime.records().filter(r => r.event === "model_http_started").map(r => r.attempt_kind), ["normal", "retry"]);
  assert.notEqual(started[0].model_call_id, started[1].model_call_id);
  assert.ok(started.every(event => event.run_id === runId));
  assert.equal((await runtime.start(runId)).status, 200);
  assert.equal(runtime.records().filter(event => event.event === "model_call_started").length, 2);
  const finished = runtime.records().filter(event => event.event === "model_call_finished");
  assert.equal(finished.at(-1).state, "done");
  assert.equal(finished.at(-1).stage, "after_sdk_event");
});

test("Supervisor cancellation keeps correlation and does not replay the model request", { timeout: 30000 }, async t => {
  const runtime = await startSupervisor(t, "delayed");
  const project = await runtime.api("/v1/navigation/projects", { method: "POST", body: { name: "Fixture", engine: "pi", modelId: "deepseek-flash" } });
  assert.equal(project.status, 201);
  const task = await runtime.api(`/v1/navigation/projects/${project.body.id}/tasks`, { method: "POST", body: { name: "Fixture", engine: "pi", modelId: "deepseek-flash" } });
  assert.equal(task.status, 201);
  const route = `/v1/projects/${project.body.key}/tasks/${task.body.key}`;
  const runId = "e".repeat(32);
  const start = () => runtime.api(`${route}/turns`, { method: "POST", body: { principal, actor: principal, message: "fixture request", runId, traceId: runId } });
  assert.equal((await start()).status, 202);
  await runtime.waitFor(() => runtime.records().some(record => record.event === "model_http_started"));
  assert.equal((await runtime.api(`${route}/abort`, { method: "POST", headers: { "x-tugantry-run-id": runId } })).status, 202);
  const stream = await runtime.api(`${route}/turns/${runId}/events`);
  assert.equal(stream.body.at(-1).type, "error");
  assert.equal(stream.body.at(-1).data.code, "aborted");
  const finished = runtime.records().find(record => record.event === "model_call_finished");
  assert.equal(finished.run_id, runId);
  assert.equal(finished.cancellation_source, "backend_abort_request");
  assert.equal((await start()).status, 200);
  assert.equal(runtime.records().filter(record => record.event === "model_http_started").length, 1);
});

test("real SDK accounts for selected images and escaped file text on three steps and two automatic retries", { timeout: 30000 }, async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-input-bytes-"));
  const cwd = join(root, "task");
  const records = [], bodies = [];
  let runtime;
  t.after(async () => { runtime?.dispose(); await rm(root, { recursive: true, force: true }); });
  t.mock.method(process.stderr, "write", value => { try { records.push(JSON.parse(String(value))); } catch {} return true; });
  const image = { type: "image", mimeType: "image/png", data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a5WQAAAAASUVORK5CYII=" };
  const file = '资料"甲"\\路径\n第二行';
  const shellOutput = "unattributed-sample";
  t.mock.method(globalThis, "fetch", async (input, init) => {
    assert.equal(String(input), "https://litellm.example/v1/responses");
    bodies.push(init.body);
    if (bodies.length === 1) return toolResponse("read", { path: "material.txt" });
    if (bodies.length === 2) return toolResponse("bash", { command: "printf " + shellOutput });
    if (bodies.length === 3 || bodies.length === 4) return Response.json({ error: { message: "service unavailable" } }, { status: 503, headers: { "retry-after": "0" } });
    return successfulResponse("finished");
  });
  runtime = await createSDKRuntime({ cwd, sessionDir: join(root, "sessions"), agentDir: join(root, "agent"), personalWorkspace: root,
    provider: "litellm", modelId: "deepseek-flash", modelAPIKey: "fixture-secret", liteLLMBaseURL: "https://litellm.example/v1", liteLLMModels: ["deepseek-flash"] });
  await writeFile(join(cwd, "material.txt"), file);
  runtime.setRequestContext(ids(1));
  await runtime.session.prompt("check materials", { images: [image] });
  await tick();
  const attempts = records.filter(r => r.event === "model_http_started");
  assert.equal(attempts.length, 5);
  assert.equal(new Set(attempts.map(r => r.http_attempt_id)).size, 5);
  assert.deepEqual(attempts.map(r => r.attempt_kind), ["normal", "normal", "normal", "retry", "retry"]);
  const imageURL = "data:image/png;base64," + image.data;
  const I = Buffer.byteLength(imageURL), F = Buffer.byteLength(JSON.stringify(file)) - 2;
  for (const [i, body] of bodies.entries()) {
    assert.equal(body.includes(imageURL), i === 0);
    assert.equal(body.includes(JSON.stringify(file)), i > 0);
    assert.equal(attempts[i].request_body_bytes, Buffer.byteLength(body));
    assert.equal(attempts[i].history_image_bytes, 0);
    assert.equal(attempts[i].image_bytes, i === 0 ? I : 0);
    assert.equal(attempts[i].image_count, i === 0 ? 1 : 0);
    assert.equal(attempts[i].file_text_bytes, i === 0 ? 0 : F);
    assert.equal(attempts[i].history_file_text_bytes, i < 2 ? 0 : F);
    assert.equal(attempts[i].unknown_source_bytes, i < 2 ? 0 : Buffer.byteLength(shellOutput));
  }
  assert.equal(bodies[2], bodies[3]);
  assert.equal(bodies[3], bodies[4]);
  assert.doesNotMatch(JSON.stringify(records), /资料|material\.txt|unattributed-sample|iVBORw0|fixture-secret/);
});

test("real SDK image input and compaction preserve auth, body and independent call sources", async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-model-compaction-"));
  const records = [], requests = [], progress = [];
  t.mock.method(process.stderr, "write", value => { try { records.push(JSON.parse(String(value))); } catch {} return true; });
  let runtime;
  t.after(async () => { runtime?.dispose(); await rm(root, { recursive: true, force: true }); });
  t.mock.method(globalThis, "fetch", async (input, init) => {
    assert.equal(String(input), "https://litellm.example/v1/responses");
    assert.equal(new Headers(init.headers).get("authorization"), "Bearer fixture-secret");
    assert.match(new Headers(init.headers).get("x-tugantry-model-call-id"), /^[a-f0-9]{32}$/);
    requests.push(JSON.parse(init.body));
    return successfulResponse("fixture answer");
  });
  runtime = await createSDKRuntime({ cwd: join(root, "task"), sessionDir: join(root, "sessions"), agentDir: join(root, "agent"), personalWorkspace: root, provider: "litellm", modelId: "deepseek-flash", modelAPIKey: "fixture-secret", liteLLMBaseURL: "https://litellm.example/v1", liteLLMModels: ["deepseek-flash"] });
  runtime.subscribeModelProgress(value => progress.push(value));
  runtime.setRequestContext(ids(1));
  const image = { type: "image", data: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a5WQAAAAASUVORK5CYII=", mimeType: "image/png" };
  await runtime.session.prompt("fixture-context ".repeat(7000), { images: [image] });
  await runtime.session.prompt("fixture-recent ".repeat(7000));
  assert.ok(JSON.stringify(requests[0]).includes(`data:image/png;base64,${image.data}`));
  const compacted = await runtime.session.compact("fixture summary");
  assert.equal(compacted.summary, "fixture answer");
  assert.ok(progress.some(value => value.phase === "model_compacting"));
  assert.ok(records.some(record => record.event === "model_call_finished" && record.source === "compaction" && record.state === "done"));
  assert.ok(records.some(record => record.event === "model_compaction_finished" && record.compaction_reason === "manual" && record.failed === false));
  const finishedAgent = records.find(record => record.event === "model_call_finished" && record.source === "agent" && record.state === "done");
  assert.equal(finishedAgent.context_window, 256000);
  assert.equal(typeof finishedAgent.total_tokens, "number");
  assert.deepEqual(piCompactionSettings("litellm", "deepseek-flash"), { enabled: true, reserveTokens: 36000, keepRecentTokens: 20000 });
  assert.deepEqual(piCompactionSettings("openai", "gpt-5.6-sol"), { enabled: true, reserveTokens: 16384, keepRecentTokens: 20000 });
  await runtime.session.prompt("fixture follow-up");
  const calls = records.filter(record => record.event === "model_call_started");
  assert.equal(calls.at(-1).source, "agent");
  assert.equal(new Set(calls.map(call => call.model_call_id)).size, calls.length);
  assert.ok(calls.every(call => call.run_id === ids(1).runId));
  assert.equal(requests.length, calls.length);
  assert.doesNotMatch(JSON.stringify(records), /fixture-context|fixture-recent|fixture-secret|iVBORw0KGgo/);
});
