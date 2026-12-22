import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import ts from "typescript";

// Exercise the actual component callback with controllable transport, rather
// than copying the epoch logic into a test-only implementation.
const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
const begin = page.indexOf("  async function initializeRuntime(");
const end = page.indexOf("\n  async function reportRuntimeInitialization", begin);
assert.ok(begin >= 0 && end > begin);
const source = ts.transpileModule(page.slice(begin, end), { compilerOptions: { target: ts.ScriptTarget.ES2022 } }).outputText;

function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}

function setup() {
  const requests = [], statuses = [];
  const initialize = new Function("runtimeInitializationVersionRef", "runtimePollFailuresRef", "workspaceBootstrapStartedRef", "fetchInitialControlData", "initialControlDataRef", "setRuntimeStatus", "authenticatedFetch", source + "\nreturn initializeRuntime;")(
    { current: 0 }, { current: 0 }, { current: false }, () => Promise.resolve({}), { current: null },
    status => statuses.push(status), () => { const request = deferred(); requests.push(request); return request.promise; },
  );
  return { requests, statuses, initialize: () => initialize(false) };
}

test("a previous failed response cannot overwrite a newer successful initialization", async () => {
  const flow = setup();
  const previous = flow.initialize(), current = flow.initialize();
  flow.requests[1].resolve({ ok: true, json: async () => ({ state: "ready", progress: 100, attemptId: "new" }) });
  await current;
  flow.requests[0].resolve({ ok: false, json: async () => ({ message: "old failure" }) });
  await previous;
  assert.equal(flow.statuses.at(-1).state, "ready");
  assert.equal(flow.statuses.at(-1).attemptId, "new");
});

test("a previous transport rejection does not escape into the new initialization", async () => {
  const flow = setup();
  const previous = flow.initialize(), current = flow.initialize();
  flow.requests[1].resolve({ ok: true, json: async () => ({ state: "storage_restoring", progress: 20 }) });
  await current;
  flow.requests[0].reject(new Error("old connection closed"));
  await assert.doesNotReject(previous);
  assert.equal(flow.statuses.at(-1).state, "storage_restoring");
});

test("a delayed previous JSON body cannot replace the new recovery attempt", async () => {
  const flow = setup(), body = deferred();
  const previous = flow.initialize();
  flow.requests[0].resolve({ ok: true, json: () => body.promise });
  await Promise.resolve();
  const current = flow.initialize();
  flow.requests[1].resolve({ ok: true, json: async () => ({ state: "storage_verifying", progress: 88, attemptId: "new" }) });
  await current;
  body.resolve({ state: "failed", progress: 0, attemptId: "old" });
  await previous;
  assert.equal(flow.statuses.at(-1).attemptId, "new");
});

test("the current failed initialization still displays its controlled message", async () => {
  const flow = setup(), current = flow.initialize();
  flow.requests[0].resolve({ ok: false, json: async () => ({ message: "恢复数据需要核验" }) });
  await assert.rejects(current, /恢复数据需要核验/);
  assert.deepEqual(flow.statuses.at(-1), { state: "failed", progress: 0, message: "恢复数据需要核验" });
});
