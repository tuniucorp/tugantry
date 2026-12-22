import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { access, rm } from "node:fs/promises";
import test from "node:test";
import { AuthSessions } from "./auth-sessions.mjs";

const { XiaohongshuQrAuth } = await import(process.env.XHS_AUTH_MODULE || new URL("../../runtime/xhs-auth.mjs", import.meta.url).href);

const bundle = Buffer.from(JSON.stringify({ a1: "test-a1", web_session: "test-session", saved_at: 1 })).toString("base64");
const qr = { type: "qr", image: "data:image/png;base64,YWJjZA==", expiresAt: new Date(Date.now() + 240_000).toISOString() };
const emit = (child, event) => child.stdout.emit("data", `${JSON.stringify(event)}\n`);
const busy = (error) => error.status === 429 && error.code === "worker_busy";

function fixture(options = {}) {
  const children = [];
  const configs = [];
  const store = new AuthSessions({
    log: () => {},
    ...options,
    createAuth(config) {
      configs.push(config);
      return new XiaohongshuQrAuth({ ...config, ...options.authOptions, spawn() {
        const child = new EventEmitter();
        child.stdout = new EventEmitter(); child.stderr = new EventEmitter();
        child.inputs = [];
        child.stdin = new EventEmitter(); child.stdin.writable = true;
        child.stdin.write = (line, callback) => { child.inputs.push(JSON.parse(line)); callback?.(); };
        child.signals = [];
        child.kill = (signal) => { child.signals.push(signal); if (!child.hold) queueMicrotask(() => child.emit("close", 1)); };
        children.push(child);
        return child;
      } });
    },
  });
  return { store, children, configs };
}

test("SMS admission is owner-bound and a second window cannot deliver the same challenge twice", async () => {
  const logs = [];
  const { store, children } = fixture({ log: event => logs.push(event), authOptions: { observeVerification: true, allowSmsInput: true } });
  try {
    const starting = store.start("alice");
    await until(() => children.length === 1);
    const child = children[0];
    emit(child, qr);
    const started = await starting;
    emit(child, { type: "verification", diagnostics: { endpoint: "qrcode_status", httpStatus: 471 } });
    const challengeId = "00000000-0000-4000-8000-000000000001";
    emit(child, { type: "sms_dispatch_started", phase: "send", requestAttempt: 1 });
    emit(child, { type: "sms_dispatch", phase: "send", requestAttempt: 1, state: "accepted", httpStatus: 200, upstreamCode: 0, responseIdPresent: true });
    emit(child, { type: "sms_challenge", challenge: { challengeId, ready: true, submitted: false, retry: false } });
    emit(child, { type: "verification_view", available: true, sequence: 1, region: "sms", challengeId, width: 400, height: 400, image: "data:image/jpeg;base64,LzlqLzJRPT0=", components: { visibleCaptchaRegions: 1, smsCodeCandidates: 1, visibleInputFields: 1, initCaptchaFrames: 0, inspectedFrames: 1 } });
    const input = { authorizationId: started.authorizationId, challengeId, submissionId: "00000000-0000-4000-8000-000000000002", code: "000123" };
    for (const [principal, authorizationId] of [["bob", input.authorizationId], ["alice", started.attemptId]]) {
      assert.throws(() => store.submitSMS(principal, { ...input, authorizationId }), error => error.status === 404);
    }
    assert.equal(child.inputs.length, 0);
    assert.equal(store.submitSMS("alice", { ...input }).state, "pending");
    assert.equal(store.submitSMS("alice", { ...input }).state, "pending");
    assert.throws(() => store.submitSMS("alice", { ...input, submissionId: "00000000-0000-4000-8000-000000000003" }), error => error.status === 409);
    assert.equal(child.inputs.length, 1);
    emit(child, { type: "sms_result", submissionId: input.submissionId, state: "delivered" });
    emit(child, { type: "sms_check_started", challengeId });
    emit(child, { type: "sms_check", challengeId, state: "passed", httpStatus: 200, upstreamCode: 0, body: "fixture-private-body" });
    emit(child, { type: "sms_login_checkpoint", challengeId, completionRequestObserved: true, completionResponseObserved: false, freshSessionObserved: false, cookiesMatched: false });
    const smsLogs = logs.filter(value => value.event.startsWith("xhs_sms_") && !value.event.startsWith("xhs_sms_dispatch"));
    assert.deepEqual(smsLogs.map(value => value.event), ["xhs_sms_delivered", "xhs_sms_check_started", "xhs_sms_checked", "xhs_sms_login_checkpoint"]);
    assert.ok(smsLogs.every(value => value.attemptId === started.attemptId && value.smsAttempt === 1));
    assert.equal(smsLogs[2].smsCheckState, "passed");
    assert.doesNotMatch(JSON.stringify(smsLogs), /fixture-private-body|submissionId|challengeId|000123/);
    assert.equal(store.status("alice").state, "confirming");
    emit(child, { type: "failed", error: "verification_required" });
    await until(() => store.active === null);
    assert.throws(() => store.submitSMS("alice", { ...input }), error => error.status === 409);
    assert.doesNotMatch(JSON.stringify(logs), /000123|submissionId|challengeId/);
  } finally { await store.close(); }
});

async function until(check) {
  for (let i = 0; i < 100; i += 1) {
    if (check()) return;
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
  throw new Error("condition was not met");
}

test("SMS sends are observed before input, stay private and cannot authorize the session", async () => {
  const logs = [];
  const { store, children } = fixture({ log: value => logs.push(value), observeResources: () => ({ available: false }), authOptions: { observeVerification: true, allowSmsInput: true } });
  try {
    const starting = store.start("alice", { traceID: "a".repeat(32) });
    await until(() => children.length === 1);
    const child = children[0];
    emit(child, qr);
    const current = await starting;
    emit(child, { type: "sms_dispatch_started", phase: "init", requestAttempt: 1 });
    emit(child, { type: "sms_dispatch", phase: "init", requestAttempt: 1, state: "accepted", httpStatus: 200, upstreamCode: 0, responseIdPresent: false });
    emit(child, { type: "sms_dispatch_started", phase: "send", requestAttempt: 65 });
    emit(child, { type: "sms_dispatch_started", phase: "send", requestAttempt: 2 });
    emit(child, { type: "sms_dispatch", phase: "send", requestAttempt: 1, state: "accepted", httpStatus: 200, upstreamCode: 0, responseIdPresent: true });
    assert.equal(logs.filter(v => v.event.startsWith("xhs_sms_")).length, 2);
    emit(child, { type: "sms_dispatch_started", phase: "send", requestAttempt: 1, body: "fixture-private-body" });
    emit(child, { type: "sms_dispatch_started", phase: "send", requestAttempt: 1 });
    for (const invalid of [{ httpStatus: 503 }, { upstreamCode: true }, { upstreamCode: 12 }]) {
      emit(child, { type: "sms_dispatch", phase: "send", requestAttempt: 1, state: "accepted", httpStatus: 200, upstreamCode: 0, responseIdPresent: true, ...invalid });
    }
    emit(child, { type: "sms_dispatch", phase: "send", requestAttempt: 1, state: "accepted", httpStatus: 200, upstreamCode: 0, responseIdPresent: true, body: "fixture-private-body" });
    emit(child, { type: "sms_dispatch", phase: "send", requestAttempt: 1, state: "accepted", httpStatus: 200, upstreamCode: 0, responseIdPresent: true });
    emit(child, { type: "sms_dispatch", phase: "send", requestAttempt: 0, state: "no_request_observed" });
    const smsLogs = logs.filter(v => v.event.startsWith("xhs_sms_"));
    assert.deepEqual(smsLogs.map(v => v.event), ["xhs_sms_dispatch_started", "xhs_sms_dispatched", "xhs_sms_dispatch_started", "xhs_sms_dispatched"]);
    assert.deepEqual(smsLogs.map(v => v.phase), ["init", "init", "send", "send"]);
    assert.ok(smsLogs.every(v => v.attemptId === current.attemptId && v.trace_id === "a".repeat(32) && v.requestAttempt === 1));
    assert.deepEqual(smsLogs[1].resources, { available: false });
    assert.equal(smsLogs[1].smsDispatchState, "accepted");
    assert.equal(store.status("alice").state, "pending");
    assert.equal(children[0].inputs.length, 0);
    assert.doesNotMatch(JSON.stringify(store.status("alice")), /upstreamMessage|requestAttempt/);
    emit(child, { type: "failed", error: "verification_required" });
    emit(child, { type: "sms_dispatch_started", phase: "send", requestAttempt: 2 });
    await until(() => store.active === null);
    assert.equal(logs.filter(v => v.event.startsWith("xhs_sms_")).length, 4);
    assert.doesNotMatch(JSON.stringify(logs), /fixture-private-body|challengeId|submissionId/);
  } finally { await store.close(); }
});

test("send error explanation reaches only the owned Worker log with the original attempt and trace", async () => {
  const logs = [];
  const { store, children } = fixture({ log: value => logs.push(value), observeResources: () => ({ available: false }), authOptions: { observeVerification: true, allowSmsInput: true } });
  try {
    const starting = store.start("alice", { traceID: "a".repeat(32) });
    await until(() => children.length === 1);
    const child = children[0]; emit(child, qr);
    const current = await starting;
    emit(child, { type: "verification", diagnostics: { endpoint: "qrcode_status", httpStatus: 471 } });
    const result = { type: "sms_dispatch", phase: "send", requestAttempt: 1, state: "rejected", httpStatus: 200, upstreamCode: 40012, responseIdPresent: false,
      upstreamMessageSource: "msg", upstreamMessageStatus: "recorded", upstreamMessage: "合成发送失败", body: "fixture-private-body", attemptId: "other-attempt", trace_id: "b".repeat(32) };
    emit(child, { type: "sms_dispatch_started", phase: "send", requestAttempt: 1 });
    emit(child, result); emit(child, result);
    const smsLogs = logs.filter(value => value.event === "xhs_sms_dispatched");
    assert.equal(smsLogs.length, 1);
    assert.equal(smsLogs[0].attemptId, current.attemptId);
    assert.equal(smsLogs[0].trace_id, "a".repeat(32));
    assert.equal(smsLogs[0].upstreamMessage, "合成发送失败");
    assert.equal(smsLogs[0].upstreamMessageStatus, "recorded");
    assert.equal(smsLogs[0].upstreamMessageSource, "msg");
    assert.equal(smsLogs[0].upstreamCode, 40012);
    assert.equal(store.status("alice").state, "confirming");
    assert.equal(store.status("bob"), null);
    assert.doesNotMatch(JSON.stringify([current, store.status("alice"), store.status("bob")]), /upstreamMessage|upstreamMessageStage/);
    assert.equal(child.inputs.length, 0);
    emit(child, { type: "failed", error: "verification_required" });
    emit(child, { ...result, requestAttempt: 2, upstreamMessage: "迟到说明" });
    await until(() => store.active === null);
    assert.equal(logs.filter(value => value.event === "xhs_sms_dispatched").length, 1);
    assert.doesNotMatch(JSON.stringify(logs), /fixture-private-body|other-attempt|迟到说明/);
  } finally { await store.close(); }
});

test("only the current employee and public locator can read an active verification picture", async () => {
  const { store, children } = fixture({ authOptions: { observeVerification: true } });
  try {
    const started = store.start("alice");
    await until(() => children.length === 1);
    emit(children[0], qr);
    const status = await started;
    assert.match(status.authorizationId, /^[a-f0-9-]{36}$/);
    assert.notEqual(status.authorizationId, status.attemptId);
    assert.throws(() => store.observation("bob", status.authorizationId), error => error.status === 404);
    assert.throws(() => store.observation("alice", status.attemptId), error => error.status === 404);
    emit(children[0], { type: "verification", diagnostics: { endpoint: "qrcode_status", httpStatus: 471 } });
    emit(children[0], { type: "verification_view", available: true, sequence: 1, width: 1280, height: 960, image: "data:image/jpeg;base64,LzlqLzJRPT0=", components: { visibleCaptchaRegions: 1, smsCodeCandidates: 1, visibleInputFields: 1, initCaptchaFrames: 1, inspectedFrames: 1 } });
    assert.equal(store.observation("alice", status.authorizationId).available, true);
    assert.throws(() => store.observation("alice", status.authorizationId), busy);
    assert.equal(store.status("alice").image, undefined);
    emit(children[0], { type: "failed", error: "verification_required" });
    children[0].emit("close", 1);
    await until(() => store.active === null);
    assert.equal(store.observation("alice", status.authorizationId).available, false);
  } finally { await store.close(); }
});

test("same employee starts atomically share one browser; another employee is rejected", async () => {
  const { store, children, configs } = fixture();
  try {
    const requests = Array.from({ length: 8 }, () => store.start("alice"));
    await assert.rejects(store.start("bob"), busy);
    await until(() => children.length === 1);
    emit(children[0], qr);
    const statuses = await Promise.all(requests);
    assert.equal(new Set(statuses.map((status) => status.attemptId)).size, 1);
    assert.ok(statuses.every((status) => status.state === "pending" && status.bundle === undefined));
    children[0].hold = true;
    emit(children[0], { type: "failed", error: "qr_expired" });
    await assert.rejects(store.start("bob"), busy);
    children[0].emit("close", 1);
    await until(() => store.active === null);
    await assert.rejects(access(configs[0].home));
    const next = store.start("bob");
    await until(() => children.length === 2);
    emit(children[1], qr);
    assert.notEqual((await next).attemptId, statuses[0].attemptId);
    assert.notEqual(configs[1].home, configs[0].home);
  } finally { await store.close(); }
});

test("one terminal log retains the initial verified correlation and safe diagnostic fields", async () => {
  const logs = [];
  const { store, children } = fixture({ log: (event) => logs.push(event) });
  try {
    const first = store.start("private-principal", { traceID: "a".repeat(32), username: "offline-user" });
    await until(() => children.length === 1);
    emit(children[0], qr);
    const pending = await first;
    await store.start("private-principal", { traceID: "b".repeat(32), username: "other-user" });
    emit(children[0], { type: "confirmed" });
    emit(children[0], { type: "failed", error: "signature_verification_failed", stage: "confirming_session", diagnostics: {
      endpoint: "qrcode_status", httpStatus: 400, upstreamCode: 300015, exceptionType: "XhsApiError",
      url: "https://secret.invalid/?token=private", body: "private", verifyuuid: "private",
    } });
    emit(children[0], { type: "authorized", bundle });
    emit(children[0], { type: "failed", error: "qr_expired" });
    for (let i = 0; i < 3; i++) store.status("private-principal");
    await store.close();
    assert.deepEqual(logs.map((event) => event.event), ["xhs_auth_started", "xhs_auth_finished", "xhs_auth_cleaned"]);
    assert.ok(logs.every((event) => event.trace_id === "a".repeat(32) && event.username === "offline-user" && event.attemptId === pending.attemptId));
    assert.equal(logs[1].error, "signature_verification_failed");
    assert.deepEqual(logs[1].diagnostics, { endpoint: "qrcode_status", httpStatus: 400, upstreamCode: 300015, exceptionType: "XhsApiError" });
    assert.doesNotMatch(JSON.stringify(logs), /private|verifyuuid|data:image|test-session/);
  } finally { await store.close(); }
});

test("missing browsers and spawn failures also produce one start and one terminal event", async () => {
  for (const browserReady of [() => false, () => true]) {
    const logs = [];
    const store = new AuthSessions({ browserReady, log: (event) => logs.push(event), createAuth: () => { throw new Error("private-path"); } });
    try {
      const result = await store.start("employee", { traceID: "private-token", username: "private@invalid" });
      assert.equal(result.state, "failed");
      assert.equal(logs.length, 3);
      assert.equal(logs[2].event, "xhs_auth_cleaned");
      assert.equal(logs[1].state, "failed");
      assert.equal(logs[0].trace_id, undefined);
      assert.equal(logs[0].username, undefined);
      assert.doesNotMatch(JSON.stringify(logs), /private/);
    } finally { await store.close(); }
  }
});

test("a challenged attempt keeps admission, cannot ACK, and records capacity after cleanup", async () => {
  const logs = [];
  let samples = 0;
  const { store, children, configs } = fixture({ log: event => logs.push(event), observeResources: () => ({ available: false, sample: ++samples }) });
  try {
    const starting = store.start("alice");
    await until(() => children.length === 1);
    emit(children[0], qr);
    const pending = await starting;
    emit(children[0], { type: "verification", diagnostics: { endpoint: "qrcode_status", httpStatus: 471 } });
    assert.equal(store.status("alice").stage, "awaiting_verification");
    await assert.rejects(store.start("bob"), busy);
    assert.throws(() => store.acknowledge("alice", pending.attemptId), error => error.code === "authorization_not_ready");
    assert.equal(logs.length, 1);
    emit(children[0], { type: "failed", error: "verification_required" });
    emit(children[0], { type: "authorized", bundle });
    await until(() => store.active === null);
    await assert.rejects(access(configs[0].home));
    assert.equal(store.status("alice").bundle, undefined);
    assert.deepEqual(logs.map(event => event.event), ["xhs_auth_started", "xhs_auth_finished", "xhs_auth_cleaned"]);
    assert.equal(logs[0].resources.sample, 1);
    assert.equal(logs[2].resources.sample, 2);
    assert.ok(logs.every(event => event.attemptId === pending.attemptId));
  } finally { await store.close(); }
});

test("closed browsers release admission while bundles wait for exact, idempotent ACK", async () => {
  const { store, children, configs } = fixture();
  try {
    const first = store.start("alice");
    await until(() => children.length === 1);
    emit(children[0], qr);
    const pending = await first;
    emit(children[0], { type: "authorized", bundle });
    children[0].emit("close", 0);
    await until(() => store.active === null);
    await assert.rejects(access(configs[0].home));
    assert.equal((await store.start("alice")).state, "persisting");
    assert.equal(children.length, 1);
    assert.equal(store.status("alice").bundle, bundle);
    let retained = "";
    const accepted = store.acknowledge("alice", pending.attemptId, (value) => { retained = value; });
    assert.equal(retained, bundle);
    assert.equal(accepted.state, "authorized");
    assert.equal(accepted.bundle, undefined);
    assert.equal(store.acknowledge("alice", pending.attemptId).state, "authorized");
    assert.equal(store.status("alice"), null, "saved-state lookups must use the Backend-owned bundle");
    const newer = store.start("alice");
    await until(() => children.length === 2);
    emit(children[1], qr);
    const current = await newer;
    assert.notEqual(current.attemptId, pending.attemptId);
    assert.throws(() => store.acknowledge("alice", pending.attemptId), (error) => error.status === 409);
    assert.equal(store.status("alice").attemptId, current.attemptId);
    assert.equal(store.status("alice").state, "pending");
  } finally { await store.close(); }
});

test("terminal storage is bounded, expires, and does not evict an unacknowledged bundle", async () => {
  const { store, children } = fixture({ ttlMs: 80, maxEntries: 1 });
  try {
    const request = store.start("alice");
    await until(() => children.length === 1);
    emit(children[0], qr);
    await request;
    emit(children[0], { type: "authorized", bundle });
    children[0].emit("close", 0);
    await until(() => store.active === null);
    await assert.rejects(store.start("bob"), busy);
    assert.equal(store.status("alice").bundle, bundle);
    await until(() => store.entries.size === 0);
    assert.equal(store.status("alice"), null);
  } finally { await store.close(); }
});

test("hard timeout waits for child exit before releasing the next employee", async () => {
  const { store, children } = fixture({ authOptions: { timeoutMs: 40, killGraceMs: 20 } });
  try {
    const request = store.start("alice");
    await until(() => children.length === 1);
    children[0].hold = true;
    emit(children[0], qr);
    await request;
    await until(() => children[0].signals.includes("SIGKILL"));
    assert.equal(store.status("alice").error, "qr_expired");
    await assert.rejects(store.start("bob"), busy);
    children[0].emit("close", null);
    await until(() => store.active === null);
  } finally { await store.close(); }
});

test("cleanup failures do not free admission and silently accumulate credential directories", async () => {
  const { store, children, configs } = fixture({ removeDirectory: async () => { throw new Error("test-cleanup-failure"); } });
  try {
    const request = store.start("alice");
    await until(() => children.length === 1);
    emit(children[0], qr);
    await request;
    emit(children[0], { type: "failed", error: "qr_expired" });
    await until(() => Boolean(store.active?.cleanup));
    await assert.rejects(store.start("bob"), busy);
  } finally {
    await store.close();
    for (const config of configs) await rm(config.home, { recursive: true, force: true });
  }
});


test("quota failure remains visible after cleanup, cannot receive input, and never crosses attempts", async () => {
  const { store, children } = fixture({ authOptions: { observeVerification: true, allowSmsInput: true } });
  try {
    const starting = store.start("alice"); await until(() => children.length === 1);
    const child = children[0]; emit(child, qr); const current = await starting;
    emit(child, { type: "verification", diagnostics: { endpoint: "qrcode_status", httpStatus: 471 } });
    emit(child, { type: "sms_dispatch_started", phase: "send", requestAttempt: 1 });
    emit(child, { type: "sms_dispatch", phase: "send", requestAttempt: 1, state: "rejected", httpStatus: 200, upstreamCode: 40012, responseIdPresent: false, upstreamMessageSource: "msg", upstreamMessageStatus: "recorded", upstreamMessage: "Exceeded today's SMS limit." });
    assert.equal(store.status("alice").smsDispatch.reason, "daily_limit");
    emit(child, { type: "failed", error: "verification_required", stage: "awaiting_verification" });
    await until(() => store.active === null);
    assert.equal(store.status("alice").smsDispatch.reason, "daily_limit");
    assert.equal(store.observation("alice", current.authorizationId).smsDispatch.reason, "daily_limit");
    assert.throws(() => store.submitSMS("alice", { authorizationId: current.authorizationId, challengeId: current.authorizationId, submissionId: current.authorizationId, code: "000123" }), e => e.status === 409);
    assert.equal(child.inputs.length, 0);
    assert.throws(() => store.observation("bob", current.authorizationId), e => e.status === 404);
    const restarting = store.start("alice"); await until(() => children.length === 2);
    emit(children[1], qr); const next = await restarting;
    assert.notEqual(next.authorizationId, current.authorizationId);
    assert.equal(next.smsDispatch, undefined);
  } finally { await store.close(); }
});
