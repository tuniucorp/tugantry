import assert from "node:assert/strict";
import test from "node:test";
import { attachmentPolicyNotice, attachmentPolicyResponse, startAttachmentPolicyQuery } from "./attachment-policy-query.mjs";
import { legacyAttachmentPolicy } from "./composer-attachments.mjs";

test("query shows loading and then the actual legacy policy", async () => {
  const values = [];
  let resolve;
  const query = startAttachmentPolicyQuery("task", { fetch: () => new Promise(done => { resolve = done; }), onChange: value => values.push(value) });
  assert.equal(values[0].state, "loading");
  assert.equal(attachmentPolicyNotice(values[0]).retry, false);
  resolve({ ok: true, status: 200, json: async () => ({ state: "legacy", policy: legacyAttachmentPolicy }) });
  await query.finished;
  assert.equal(values.at(-1).state, "legacy");
  query.cancel();
});

test("deadline exits loading even if fetch ignores abort and its late response is ignored", async () => {
  const values = [];
  let resolve, signal;
  const query = startAttachmentPolicyQuery("slow", { timeoutMs: 10, fetch: (_url, init) => { signal = init.signal; return new Promise(done => { resolve = done; }); }, onChange: value => values.push(value) });
  await new Promise(done => setTimeout(done, 30));
  assert.equal(signal.aborted, true);
  assert.equal(values.at(-1).reason, "attachment_policy_timeout");
  resolve({ ok: true, status: 200, json: async () => ({ state: "legacy" }) });
  await query.finished;
  assert.deepEqual(values.map(value => value.state), ["loading", "failed"]);
});

test("task switch cancels only the old query and suppresses its response", async () => {
  const values = [];
  let oldResolve;
  const old = startAttachmentPolicyQuery("old", { fetch: () => new Promise(done => { oldResolve = done; }), onChange: value => values.push(["old", value.state]) });
  old.cancel();
  const next = startAttachmentPolicyQuery("new", { fetch: async () => ({ ok: true, status: 200, json: async () => ({ state: "legacy" }) }), onChange: value => values.push(["new", value.state]) });
  await next.finished;
  oldResolve({ ok: true, status: 200, json: async () => ({ state: "legacy" }) });
  await old.finished;
  assert.deepEqual(values, [["old", "loading"], ["new", "loading"], ["new", "legacy"]]);
  next.cancel();
});

test("failure, invalid JSON and unknown 404 preserve a retryable compatibility policy", async () => {
  for (const fetcher of [() => Promise.reject(new Error("offline")), async () => ({ ok: true, status: 200, json: async () => { throw new Error("json"); } }), async () => ({ ok: false, status: 404, json: async () => ({}) })]) {
    let value;
    const query = startAttachmentPolicyQuery("task", { fetch: fetcher, onChange: next => { value = next; } });
    await query.finished;
    assert.equal(value.state, "failed");
    assert.equal(value.policy, legacyAttachmentPolicy);
    assert.equal(attachmentPolicyNotice(value).retry, true);
    query.cancel();
  }
});

test("not ready, permissions and engine mismatch remain distinct from probe failure", () => {
  for (const [status, body, expected] of [[503, { reason: "navigation_not_ready" }, "waiting-runtime"], [200, { state: "unconfirmed", reason: "runtime_not_ready" }, "waiting-runtime"], [404, { error: "task_not_found" }, "forbidden"], [403, {}, "forbidden"], [409, { error: "runtime_engine_mismatch" }, "engine-mismatch"]]) {
    const value = attachmentPolicyResponse({ status, ok: status === 200 }, body);
    assert.equal(value.state, expected);
    assert.equal(attachmentPolicyNotice(value).blocked, ["forbidden", "engine-mismatch"].includes(expected));
  }
  assert.equal(attachmentPolicyResponse({ status: 200, ok: true }, { state: "enhanced", policy: { version: 3 } }).state, "failed");
});

test("401 requests login and does not turn into an upload error", async () => {
  let logins = 0;
  const values = [];
  const query = startAttachmentPolicyQuery("task", { fetch: async () => ({ status: 401, json: async () => ({}) }), onChange: value => values.push(value), onUnauthorized: () => logins++ });
  await query.finished;
  assert.equal(logins, 1);
  assert.deepEqual(values.map(value => value.state), ["loading"]);
  query.cancel();
});
