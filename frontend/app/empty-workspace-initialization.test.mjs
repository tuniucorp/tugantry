import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { createInitializationFlow } from "./workspace-initialize/flow.mjs";

const attemptId = "a".repeat(32);
const missing = { state: "failed", errorCode: "navigation_missing", attemptId };
const response = (body, status = 200) => ({ ok: status >= 200 && status < 300, status, json: async () => body });
function deferred() { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; }
function setup(status = missing, post = async () => response({ state: "ready", attemptId })) {
  const requests = [], states = [];
  const flow = createInitializationFlow(async (path, init) => {
    requests.push({ path, ...init });
    if (path === "/api/v1/me") return response({ username: "synthetic-user", displayName: "测试用户" });
    if (path === "/api/v1/runtime/status") return response(status);
    assert.equal(path, "/api/v1/runtime/initialize-empty");
    return post();
  }, state => states.push(state));
  return { flow, requests, states };
}

test("ordinary home keeps the original failure UI and has no initialization entry or request", async () => {
  const home = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(home, /启动没有完成/);
  assert.match(home, /重新启动/);
  assert.doesNotMatch(home, /initialize-empty|workspace-initialize|EmptyWorkspaceRecovery|检查并初始化/);
});

test("opening the independent page only reads the current employee and status", async () => {
  const { flow, requests, states } = setup();
  await flow.check();
  assert.deepEqual(requests.map(r => r.path), ["/api/v1/me", "/api/v1/runtime/status"]);
  assert.ok(requests.every(r => !r.method && r.credentials === "include" && r.cache === "no-store"));
  assert.equal(states.at(-1).phase, "eligible");
  assert.equal(states.at(-1).account, "测试用户（synthetic-user）");
  await flow.initialize(); await flow.initialize("b".repeat(32));
  assert.equal(requests.length, 2);
});

test("normal, unrelated failures and malformed attempts cannot initialize", async () => {
  for (const status of [{ state: "ready" }, { state: "creating" }, { ...missing, errorCode: "navigation_corrupt" }, { ...missing, attemptId: "" }, { ...missing, attemptId: "bad" }]) {
    const { flow, requests, states } = setup(status);
    await flow.check(); await flow.initialize(attemptId);
    assert.equal(states.at(-1).phase, status.state === "ready" ? "ready" : "blocked");
    assert.equal(requests.length, 2);
  }
});

test("unauthenticated and expired sessions require the existing login flow without any write", async () => {
  for (const [error, loginPath] of [["unauthenticated", "/api/v1/auth/login"], ["reauth_required", "/api/v1/auth/reauth"]]) {
    const requests = [], states = [];
    const flow = createInitializationFlow(async (path, init) => { requests.push({ path, init }); return response({ error }, 401); }, state => states.push(state));
    await flow.check(); await flow.initialize(attemptId);
    assert.equal(requests.length, 1);
    assert.equal(requests[0].path, "/api/v1/me");
    assert.deepEqual(states.at(-1), { phase: "login", loginPath });
  }
});

test("unavailable identity never proceeds to workspace initialization", async () => {
  const requests = [], states = [];
  const flow = createInitializationFlow(async path => { requests.push(path); return response({ displayName: "missing identity" }); }, state => states.push(state));
  await flow.check(); await flow.initialize(attemptId);
  assert.equal(requests.length, 1);
  assert.equal(states.at(-1).phase, "error");
});

test("confirmed attempt is sent once and concurrent clicks or checks cannot duplicate it", async () => {
  const pending = deferred();
  const { flow, requests, states } = setup(missing, () => pending.promise);
  await flow.check(); const first = flow.initialize(attemptId);
  await flow.initialize(attemptId); await flow.check();
  assert.equal(requests.length, 3);
  assert.equal(requests[2].method, "POST");
  assert.deepEqual(JSON.parse(requests[2].body), { attemptId, noticeVersion: 1, confirmed: true });
  pending.resolve(response({ state: "ready", attemptId })); await first;
  assert.equal(states.at(-1).phase, "ready");
  await flow.initialize(attemptId);
  assert.equal(requests.length, 3);
});

test("rejected checks retain the controlled reason without warmup or retry", async () => {
  const { flow, requests, states } = setup(missing, async () => response({ message: "检测到历史记录，不能初始化。" }, 409));
  await flow.check(); await flow.initialize(attemptId);
  assert.equal(states.at(-1).phase, "blocked");
  assert.equal(states.at(-1).message, "检测到历史记录，不能初始化。");
  await flow.initialize(attemptId);
  assert.equal(requests.length, 3);
});

test("lost responses, server errors and mismatched successes are unknown and never replayed", async () => {
  for (const post of [async () => { throw new Error("connection lost"); }, async () => response({}, 503), async () => response({ state: "ready", attemptId: "b".repeat(32) }), async () => response(null)]) {
    const { flow, requests, states } = setup(missing, post);
    await flow.check(); await flow.initialize(attemptId);
    assert.equal(states.at(-1).phase, "unknown");
    await flow.check(); await flow.initialize(attemptId);
    assert.equal(states.at(-1).phase, "unknown");
    assert.equal(requests.filter(r => r.method === "POST").length, 1);
  }
});

test("readonly recheck can observe completion after a lost response", async () => {
  const status = { ...missing };
  const { flow, requests, states } = setup(status, async () => { throw new Error("lost response"); });
  await flow.check(); await flow.initialize(attemptId);
  status.state = "ready";
  await flow.check();
  assert.equal(states.at(-1).phase, "ready");
  assert.equal(requests.filter(r => r.method === "POST").length, 1);
});

test("session expiry during confirmation never resubmits automatically", async () => {
  const { flow, requests, states } = setup(missing, async () => response({ error: "unauthenticated" }, 401));
  await flow.check(); await flow.initialize(attemptId);
  assert.equal(states.at(-1).phase, "login");
  await flow.initialize(attemptId);
  assert.equal(requests.filter(r => r.method === "POST").length, 1);
});

test("late checks and disposal cannot restore a stale eligible action", async () => {
  const firstStatus = deferred(), started = deferred(), states = [];
  let reads = 0;
  const flow = createInitializationFlow(async path => {
    if (path === "/api/v1/me") return response({ username: "synthetic-user" });
    if (++reads === 1) { started.resolve(); return firstStatus.promise; }
    return response({ state: "ready" });
  }, state => states.push(state));
  const older = flow.check(); await started.promise;
  await flow.check();
  firstStatus.resolve(response(missing)); await older;
  assert.equal(states.at(-1).phase, "ready");
  const count = states.length; flow.dispose();
  await flow.check(); await flow.initialize(attemptId);
  assert.equal(states.length, count);
});
