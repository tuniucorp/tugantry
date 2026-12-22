import assert from "node:assert/strict";
import test from "node:test";
import { ManualQueueSubmissions } from "./manual-queue-submissions.ts";

const alice = { username: "alice", taskId: "task-1" };
const draft = { text: "  原文  ", attachments: [{ id: "file-b" }, { id: "file-a" }] };
const receipt = { id: "a".repeat(32), status: "waiting" };
const json = (status, body) => Response.json(body, { status });

function fixture() {
  const storage = new Map();
  Object.defineProperty(globalThis, "sessionStorage", { configurable: true, value: {
    getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value), removeItem: key => storage.delete(key),
  } });
  const requests = [], detached = [], accepted = [], rejected = [];
  const createClient = () => new ManualQueueSubmissions((url, options) => new Promise((resolve, reject) => {
    requests.push({ url, ...options, resolve, reject });
    options.signal.addEventListener("abort", () => reject(options.signal.reason), { once: true });
  }), () => {});
  const callbacks = { detach: value => detached.push(value), accepted: (...args) => accepted.push(args), rejected: (...args) => rejected.push(args) };
  return { client: createClient(), createClient, callbacks, requests, storage, detached, accepted, rejected };
}

test("a task locks synchronously, detaches once and gives a deliberate repeat a fresh ID", async () => {
  const { client, callbacks, requests, storage, detached, accepted } = fixture();
  const first = client.start(alice, draft, callbacks);
  for (let click = 0; click < 4; click++) client.start(alice, draft, callbacks);
  assert.equal(detached.length, 1);
  assert.equal(requests.length, 1);
  assert.deepEqual(JSON.parse(requests[0].body), { message: "原文", attachmentIds: ["file-b", "file-a"] });
  assert.match([...storage.values()][0], /^[a-f0-9]{32}$/);
  const secondTask = client.start({ ...alice, taskId: "task-2" }, draft, callbacks);
  assert.equal(requests.length, 2);
  requests[1].resolve(json(202, receipt)); await secondTask;
  assert.equal(client.blocked(alice), true);
  requests[0].resolve(json(202, receipt)); await first;
  assert.equal(client.blocked(alice), false);
  assert.equal(accepted.length, 2);
  const again = client.start(alice, draft, callbacks);
  assert.notEqual(requests[2].url, requests[0].url);
  requests[2].resolve(json(202, receipt)); await again;
  assert.equal(storage.size, 0);
});

test("an account without a browser identity keeps its pending intent in memory", async () => {
  const { client, createClient, callbacks, requests, storage } = fixture();
  const unnamed = { ...alice, username: "" };
  const send = client.start(unnamed, draft, callbacks);
  assert.equal(storage.size, 0);
  assert.equal(client.blocked(unnamed), true);
  assert.equal(createClient().blocked(unnamed), false);
  requests[0].resolve(json(202, receipt));
  await send;
});

for (const failure of ["disconnect", "timeout", "5xx", "malformed", "invalid status"]) {
  test(failure + " checks the receipt once without a second write", async t => {
    const { client, callbacks, requests, accepted } = fixture();
    if (failure === "timeout") t.mock.timers.enable({ apis: ["setTimeout"] });
    const sent = client.start(alice, draft, callbacks);
    switch (failure) {
      case "disconnect": requests[0].reject(new TypeError("offline")); break;
      case "timeout": t.mock.timers.tick(30_000); break;
      case "5xx": requests[0].resolve(json(502, {})); break;
      case "malformed": requests[0].resolve(new Response("truncated", { status: 202 })); break;
      default: requests[0].resolve(json(202, { ...receipt, status: "other" }));
    }
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(requests.map(r => r.method), ["PUT", "GET"]);
    assert.equal(requests[1].url, requests[0].url);
    requests[1].resolve(json(200, { ...receipt, status: "completed" }));
    await sent;
    assert.equal(accepted[0][0].status, "completed");
    assert.equal(client.blocked(alice), false);
  });
}

test("a missing receipt preserves the original input and retries only on explicit action", async () => {
  const { client, callbacks, requests, detached, storage } = fixture();
  const send = client.start(alice, draft, callbacks);
  requests[0].reject(new Error("network"));
  await new Promise(resolve => setImmediate(resolve));
  requests[1].resolve(json(404, { error: "queue_submission_not_found" })); await send;
  assert.equal(client.current(alice).phase, "unknown");
  assert.equal(storage.size, 1);
  assert.match(client.current(alice).notice, /尚未查到/);
  assert.equal(client.recover(alice, callbacks), undefined);
  const retry = client.retry(alice, { text: "下一条", attachments: [] }, callbacks);
  client.retry(alice, undefined, callbacks);
  assert.equal(requests.length, 3);
  assert.equal(requests[2].url, requests[0].url);
  assert.equal(requests[2].body, requests[0].body);
  assert.equal(detached.length, 1);
  requests[2].resolve(json(200, receipt)); await retry;
  assert.equal(storage.size, 0);
});

test("reload restores only the scoped ID and a read cannot certify re-entered content", async () => {
  const { client, createClient, callbacks, requests, storage, rejected, accepted } = fixture();
  const send = client.start(alice, draft, callbacks);
  requests[0].reject(new Error("offline"));
  await new Promise(resolve => setImmediate(resolve)); requests[1].reject(new Error("offline")); await send;
  const reloaded = createClient();
  assert.equal(reloaded.recover({ ...alice, username: "bob" }, callbacks), undefined);
  assert.equal(reloaded.recover({ ...alice, taskId: "task-2" }, callbacks), undefined);
  assert.equal(reloaded.blocked(alice), true);
  const check = reloaded.recover(alice, callbacks);
  reloaded.recover(alice, callbacks);
  assert.equal(requests.length, 3);
  requests[2].resolve(json(404, { error: "queue_submission_not_found" })); await check;
  assert.equal(reloaded.current(alice).draft, undefined);
  assert.equal(reloaded.retry(alice, undefined, callbacks), undefined);
  const edited = { text: "重新输入的内容", attachments: [] };
  const retry = reloaded.retry(alice, edited, callbacks);
  requests[3].reject(new Error("reply lost"));
  await new Promise(resolve => setImmediate(resolve)); requests[4].resolve(json(200, receipt)); await retry;
  assert.equal(accepted.length, 0);
  assert.equal(reloaded.current(alice).phase, "unknown");
  const verify = reloaded.retry(alice, undefined, callbacks);
  requests[5].resolve(json(409, { error: "idempotency_key_conflict" })); await verify;
  assert.deepEqual(requests.map(r => r.method), ["PUT","GET","GET","PUT","GET","PUT"]);
  assert.equal(new Set(requests.map(r => r.url)).size, 1);
  assert.equal(rejected[0][0], "idempotency_key_conflict");
  assert.deepEqual(rejected[0][1], edited);
  assert.equal(storage.size, 0);
});

for (const [status, error] of [[409, "task_queue_full"], [409, "task_not_busy"], [405, "queue_submission_unsupported"], [404, "queue_submission_unsupported"]]) {
  test("definitive refusal " + status + " " + error + " returns the intact draft", async () => {
    const { client, callbacks, requests, rejected, storage } = fixture();
    const send = client.start(alice, draft, callbacks);
    requests[0].resolve(status === 409 ? json(status, { error }) : new Response("unsupported", { status }));
    await send;
    assert.equal(requests.length, 1);
    assert.deepEqual(rejected[0].slice(0, 2), [error, draft]);
    assert.equal(storage.size, 0);
  });
}
