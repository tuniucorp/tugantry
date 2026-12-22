import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { isRetryableAssistantError } from "@earendil-works/pi-ai";
import { installModelRequestLimit, modelRequestLimit, modelRequestTooLargeMarker } from "../model-request-limit.mjs";
import { createSDKRuntime } from "../sdk-runtime.mjs";
import { mapPiEvent } from "../event-map.mjs";
import { readTaskHistory } from "../session-history.mjs";
import { readPiHistoryPage, closeHistoryIndexes } from "../history-index.mjs";

const model = { provider: "litellm", id: "deepseek-flash" };
const limit = modelRequestLimit(model);
const ids = { runId: "a".repeat(32) };
test("exact serialized UTF-8 boundary and independent route budgets without a diagnostic observer", async () => {
  let calls = 0;
  const session = { agent: { streamFunction: (route, body, options) => options.fetch("https://model.invalid", { method: "POST", body }) } };
  const details = installModelRequestLimit(session, () => ids);
  const fetch = async () => { calls++; return new Response(""); };
  for (const size of [limit - 1, limit, limit + 1, 50_649_117]) {
    const body = "图" + "x".repeat(size - 3);
    const before = calls;
    const response = await session.agent.streamFunction(model, body, { fetch });
    assert.equal(calls - before, size > limit ? 0 : 1);
    if (size > limit) {
      assert.equal(response.status, 413);
      assert.deepEqual(details((await response.json()).error.message), { reason: "model_request_too_large", source: "local", requestBytes: size, limitBytes: limit, retryable: false });
    }
  }
  assert.equal(modelRequestLimit({ ...model, id: "another" }), undefined);
  assert.equal(modelRequestLimit({ ...model, provider: "other" }), undefined);
  await session.agent.streamFunction({ ...model, id: "another" }, "x".repeat(limit + 1), { fetch });
  assert.equal(calls, 3);
});

test("pinned SDK makes one attempt on HTTP 413 and persists only bounded facts through both history readers", async t => {
  const root = await mkdtemp(join(tmpdir(), "pi-request-limit-"));
  const sessionDir = join(root, "pi");
  const runtime = await createSDKRuntime({ cwd: join(root, "task"), sessionDir, agentDir: join(root, "agent"), personalWorkspace: root,
    provider: model.provider, modelId: model.id, modelAPIKey: "test", liteLLMBaseURL: "https://litellm.example/v1", liteLLMModels: [model.id] });
  t.after(async () => { runtime.dispose(); await closeHistoryIndexes(); await rm(root, { recursive: true, force: true }); });
  let calls = 0, size, status = 413, failure;
  t.mock.method(globalThis, "fetch", async (_input, init) => {
    size = Buffer.byteLength(init.body); calls++;
    return Response.json({ error: { message: "private upstream text" } }, { status, headers: { "x-should-retry": status === 413 ? "true" : "false" } });
  });
  runtime.session.subscribe(event => {
    const mapped = mapPiEvent(event, runtime.requestFailure);
    if (mapped?.event?.type === "error") failure = mapped.event;
  });
  runtime.setRequestContext(ids);
  runtime.recordTurnStart(ids.runId);
  await runtime.session.prompt("fixture");
  assert.equal(calls, 1);
  const expected = { code: "pi_rejected", reason: "model_request_too_large", source: "upstream", retryable: false, requestBytes: size, limitBytes: limit };
  assert.deepEqual(failure.data, expected);
  assert.equal(runtime.recordTurnTerminal(ids.runId, { ...failure, terminal: true }), true);
  assert.deepEqual((await readTaskHistory(sessionDir))[0].events.at(-1).data, expected);
  for (const format of [2, 3]) {
    let page;
    do { page = await readPiHistoryPage(sessionDir, { format }); } while (page.state === "indexing");
    assert.deepEqual(page.turns.flatMap(turn => turn.events).at(-1).data, expected);
  }
  status = 400;
  runtime.setRequestContext({ runId: "b".repeat(32) });
  await runtime.session.prompt("second");
  assert.equal(calls, 2);
  assert.deepEqual(failure.data, { code: "pi_rejected" });
});

test("the incident-sized body includes exactly the recorded inline image bytes", async () => {
  const imageBytes = 48_784_523, requestBytes = 50_649_117;
  const prefixes = ["data:image/png;base64,", "data:image/png;base64,", "data:image/jpeg;base64,"];
  const chars = imageBytes - prefixes.join("").length;
  const chunk = Math.floor(chars / 3 / 4) * 4;
  const images = prefixes.map((prefix, i) => ({ type: "input_image", image_url: prefix + "A".repeat(i < 2 ? chunk : chars - 2 * chunk) }));
  const input = [{ role: "user", content: images }];
  assert.equal(images.reduce((sum, img) => sum + Buffer.byteLength(img.image_url), 0), imageBytes);
  const payload = { model: model.id, input, tools: [], instructions: "" };
  payload.instructions = "x".repeat(requestBytes - Buffer.byteLength(JSON.stringify(payload)));
  const session = { agent: { streamFunction: (route, context, options) => options.fetch("https://model.invalid", { method: "POST", body: JSON.stringify(context) }) } };
  const details = installModelRequestLimit(session, () => ids);
  const response = await session.agent.streamFunction(model, payload, { fetch: () => assert.fail("local rejection attempted a send") });
  assert.equal(details((await response.json()).error.message).requestBytes, requestBytes);
});

test("pinned adapter checks the final body after payload callbacks, before any HTTP attempt", async t => {
  const dir = await mkdtemp(join(tmpdir(), "pi-final-body-"));
  const runtime = await createSDKRuntime({ cwd: join(dir, "task"), sessionDir: join(dir, "pi"), agentDir: join(dir, "agent"), personalWorkspace: dir,
    provider: model.provider, modelId: model.id, modelAPIKey: "offline", liteLLMBaseURL: "https://litellm.example/v1", liteLLMModels: [model.id] });
  t.after(async () => { runtime.dispose(); await rm(dir, { recursive: true, force: true }); });
  const stream = runtime.session.agent.streamFunction;
  runtime.session.agent.streamFunction = (route, context, options) => stream(route, context, { ...options, onPayload: payload => {
    const replacement = { ...payload, fixtureField: "" };
    replacement.fixtureField = "x".repeat(limit + 1 - Buffer.byteLength(JSON.stringify(replacement)));
    return replacement;
  } });
  let sends = 0, failure;
  t.mock.method(globalThis, "fetch", async () => { sends++; return Response.json({}, { status: 400 }); });
  runtime.setRequestContext(ids);
  runtime.session.subscribe(event => {
    const mapped = mapPiEvent(event, runtime.requestFailure);
    if (mapped?.event?.type === "error") failure = mapped.event.data;
  });
  await runtime.session.prompt("包含中文与引号的夹具");
  assert.equal(sends, 0);
  assert.deepEqual(failure, { code: "pi_rejected", reason: "model_request_too_large", source: "local", limitBytes: limit, retryable: false, requestBytes: limit + 1 });
});

test("413 marker uses letters-only entropy so pi-ai never classifies it as a retryable HTTP status", () => {
  const seen = new Set();
  for (let i = 0; i < 5000; i++) {
    const marker = modelRequestTooLargeMarker();
    assert.match(marker, /^TUGANTRY_MODEL_REQUEST_TOO_LARGE_[A-P]{32}$/);
    assert.equal(isRetryableAssistantError({ stopReason: "error", errorMessage: marker }), false);
    seen.add(marker);
  }
  assert.equal(seen.size, 5000);
});
