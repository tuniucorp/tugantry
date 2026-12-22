import assert from "node:assert/strict";
import test from "node:test";
import { xiaohongshuFailureText, xiaohongshuStartFailure, xiaohongshuStatusUnavailable, xiaohongshuProgressTitle, xiaohongshuProgressText } from "./xiaohongshu-auth.mjs";
import { startXiaohongshuObservation, submitXiaohongshuSMS } from "./xiaohongshu-observation.mjs";

const observationID = "00000000-0000-4000-8000-000000000001";
const settleObservation = () => new Promise(resolve => setImmediate(resolve));

test("SMS sends only one owner-bound request and rejects success-like or foreign receipts", async () => {
  const challengeId = "00000000-0000-4000-8000-000000000002", submissionId = "00000000-0000-4000-8000-000000000003";
  for (const scenario of ["valid", "transport", "foreign", "authorized"]) {
    const calls = [];
    const fetcher = async (url, init) => {
      calls.push({ url, init });
      if (scenario === "transport") throw new Error("fixture_transport_error");
      return { ok: true, json: async () => ({ authorizationId: observationID, challengeId, submissionId: scenario === "foreign" ? challengeId : submissionId, state: scenario === "authorized" ? "authorized" : "pending" }) };
    };
    const options = { authorizationId: observationID, challengeId, submissionId, code: "000123", expiresAt: new Date(Date.now() + 60000).toISOString(), fetcher, signal: new AbortController().signal };
    if (scenario === "valid") assert.equal((await submitXiaohongshuSMS(options)).state, "pending");
    else await assert.rejects(submitXiaohongshuSMS(options));
    assert.equal(calls.length, 1);
    assert.equal(calls[0].url, "/api/v1/settings/xiaohongshu/sms");
    assert.deepEqual(JSON.parse(calls[0].init.body), { authorizationId: observationID, challengeId, submissionId, code: "000123" });
  }
});

test("invalid or expired SMS input never reaches the backend", async () => {
  let calls = 0;
  const options = { authorizationId: observationID, challengeId: observationID, submissionId: observationID, expiresAt: new Date(Date.now() + 60000).toISOString(), fetcher: async () => { calls++; }, signal: new AbortController().signal };
  for (const code of ["12345", "1234567", "abcdef", "12 456"]) await assert.rejects(submitXiaohongshuSMS({ ...options, code }));
  await assert.rejects(submitXiaohongshuSMS({ ...options, code: "000123", expiresAt: new Date(Date.now() - 1000).toISOString() }));
  assert.equal(calls, 0);
});

test("only a matching cropped SMS picture enables a fresh challenge and stopping clears it", async () => {
  const challengeId = "00000000-0000-4000-8000-000000000002", challenges = [], images = [];
  const stop = startXiaohongshuObservation({ authorizationId: observationID, expiresAt: new Date(Date.now() + 60000).toISOString(), fetcher: async () => ({ ok: true, json: async () => ({ authorizationId: observationID, available: true, readOnly: true, region: "sms", challengeId, width: 400, height: 400, sequence: 1, image: "data:image/jpeg;base64,YWJjZA==", smsDispatch: { state: "accepted", phase: "send" }, smsChallenge: { challengeId, ready: true, submitted: false, retry: false } }) }), onImage: value => images.push(value), onChallenge: value => challenges.push(value), onError: () => assert.fail("valid SMS frame rejected") });
  await settleObservation();
  assert.equal(challenges.at(-1).ready, true);
  stop();
  assert.equal(challenges.at(-1), null);
  assert.equal(images.at(-1), null);
});
function observationFixture(fetcher) {
  const timers = new Map(), images = [], errors = [];
  let timerID = 0;
  const stop = startXiaohongshuObservation({ authorizationId: observationID, expiresAt: new Date(Date.now() + 60000).toISOString(), fetcher, onImage: value => images.push(value), onError: () => errors.push(true), schedule(fn, ms) { timers.set(++timerID, { fn, ms }); return timerID; }, unschedule(id) { timers.delete(id); } });
  return { timers, images, errors, stop, poll() { const entry = [...timers].find(([, value]) => value.ms === 1000); assert.ok(entry); timers.delete(entry[0]); entry[1].fn(); } };
}

test("SMS frames without fresh challenge metadata remain SMS, and missing frames never enable input", async () => {
  const challengeId = "00000000-0000-4000-8000-000000000002";
  const common = { authorizationId: observationID, available: true, readOnly: true, sequence: 1, region: "sms", challengeId, width: 400, height: 400, image: "data:image/jpeg;base64,YWJjZA==" };
  const frames = [
    { ...common, smsDispatch: { state: "accepted", phase: "send" }, smsChallenge: { challengeId, ready: true, submitted: false, retry: false } },
    { ...common, sequence: 2 },
    { authorizationId: observationID, available: false, readOnly: true },
    { ...common, sequence: 3, smsChallenge: { challengeId, ready: false, submitted: true, retry: false } },
    { ...common, sequence: 4, region: undefined, challengeId: undefined, width: 1280, height: 960 },
  ];
  const regions = [], challenges = [], polls = [];
  const stop = startXiaohongshuObservation({ authorizationId: observationID, expiresAt: new Date(Date.now() + 60000).toISOString(),
    fetcher: async () => ({ ok: true, json: async () => frames.shift() }), onImage: () => {}, onRegion: value => regions.push(value),
    onChallenge: value => challenges.push(value), onError: () => assert.fail("valid transition rejected"),
    schedule(fn, ms) { if (ms === 1000) polls.push(fn); return fn; }, unschedule() {} });
  for (let index = 0; index < 5; index++) { await settleObservation(); if (index < 4) polls.shift()(); }
  assert.deepEqual(regions, ["sms", "sms", null, "sms", "unknown"]);
  assert.deepEqual(challenges.map(value => value?.ready ?? false), [true, false, false, false, false]);
  stop();
  assert.equal(regions.at(-1), null);
});

test("observation requests bind the locator, keep one request active and clear on stopping", async () => {
  const calls = [];
  let resolve;
  const fixture = observationFixture((url, init) => { calls.push({ url, init }); return new Promise(done => { resolve = done; }); });
  assert.equal(calls.length, 1);
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(calls[0].init.body), { authorizationId: observationID });
  assert.equal(fixture.timers.size, 1);
  fixture.stop();
  resolve({ ok: true, json: async () => ({ authorizationId: observationID, available: true, readOnly: true, sequence: 1, width: 1280, height: 960, image: "data:image/jpeg;base64,LzlqLzJRPT0=" }) });
  await settleObservation();
  assert.deepEqual(fixture.images, [null]);
  assert.equal(fixture.timers.size, 0);
});

test("observation rejects foreign locators, arbitrary images, and transport failures without retry", async () => {
  for (const value of [
    { authorizationId: "other", available: false, readOnly: true },
    { authorizationId: observationID, available: true, readOnly: true, sequence: 1, width: 1280, height: 960, image: "https://evil.invalid/image" },
    { authorizationId: observationID, available: false, readOnly: false },
    null,
  ]) {
    let calls = 0;
    const fixture = observationFixture(async () => { calls++; return { ok: value !== null, json: async () => value }; });
    await settleObservation();
    assert.equal(calls, 1);
    assert.equal(fixture.errors.length, 1);
    assert.equal(fixture.images.at(-1), null);
    assert.equal(fixture.timers.size, 0);
  }
});

test("observation displays only a valid current frame and clears when it becomes inactive", async () => {
  let first = true;
  const image = "data:image/jpeg;base64,LzlqLzJRPT0=";
  const fixture = observationFixture(async () => ({ ok: true, json: async () => first ? { authorizationId: observationID, available: true, readOnly: true, sequence: 1, width: 1280, height: 960, image } : { authorizationId: observationID, available: false, readOnly: true } }));
  await settleObservation();
  assert.equal(fixture.images.at(-1), image);
  first = false;
  fixture.poll(); await settleObservation();
  assert.equal(fixture.images.at(-1), null);
  fixture.stop();
});

test("captcha and signature failures give distinct, actionable notices", () => {
  const verification = xiaohongshuFailureText("verification_required");
  const signature = xiaohongshuFailureText("signature_verification_failed");
  assert.notEqual(signature, verification);
  assert.match(verification, /旧二维码无法继续/);
  assert.match(signature, /管理员/);
  assert.doesNotMatch(signature, /手机|额外验证/);
});

test("an active verification does not invite a duplicate scan or claim a saved login", () => {
  const waiting = { state: "confirming", stage: "awaiting_verification" };
  assert.match(xiaohongshuProgressTitle(waiting), /等待结果/);
  assert.match(xiaohongshuProgressText(waiting), /不要重复扫码/);
  assert.doesNotMatch(xiaohongshuProgressTitle(waiting), /已完成|正在安全保存/);
  assert.match(xiaohongshuProgressTitle({ state: "persisting" }), /安全保存/);
  assert.match(xiaohongshuProgressTitle({ state: "confirming" }), /建立登录会话/);
});

test("only the reviewed busy response becomes the busy notice", () => {
  const busy = xiaohongshuStartFailure(429, "xiaohongshu_busy");
  assert.equal(busy.error, "xiaohongshu_busy");
  assert.match(xiaohongshuFailureText(busy.error), /繁忙/);
  assert.equal(xiaohongshuStartFailure(503, "private-upstream-detail").error, "authorization_start_failed");
  assert.equal(xiaohongshuStartFailure(429, "unreviewed-error").error, "authorization_start_failed");
  assert.doesNotMatch(xiaohongshuFailureText("private-upstream-detail"), /private/);
  assert.equal(typeof xiaohongshuFailureText("__proto__"), "string");
  assert.equal(typeof xiaohongshuFailureText("constructor"), "string");
});

test("status transport failure preserves the last known state without declaring login failure", () => {
  for (const state of ["pending", "scanned", "confirming", "persisting", "authorized"]) {
    const previous = { state, expiresAt: "test-expiry", qrImage: "test-image" };
    const next = xiaohongshuStatusUnavailable(previous);
    assert.equal(next.state, state);
    assert.equal(next.statusUnavailable, true);
    assert.equal(next.error, undefined);
    assert.equal(previous.statusUnavailable, undefined);
  }
  assert.deepEqual(xiaohongshuStatusUnavailable(null), { state: "unavailable", statusUnavailable: true });
});


test("all SMS failure categories have safe notices, and quota needs the verified code and message pair", async () => {
  const { normalizeSMSDispatch, smsDispatchNotice } = await import("./xiaohongshu-sms-dispatch.mjs");
  const quota = { state: "rejected", phase: "send", reason: "daily_limit", upstreamCode: 40012, message: "Exceeded today's SMS limit." };
  assert.match(smsDispatchNotice(quota).title, /额度/);
  for (const value of [{ ...quota, message: "Other rejection" }, { ...quota, upstreamCode: 12345 }, { ...quota, message: undefined }]) {
    assert.equal(normalizeSMSDispatch(value).reason, "upstream_rejected");
    assert.doesNotMatch(smsDispatchNotice(value).title, /额度/);
    assert.match(smsDispatchNotice(value).text, /错误码/);
  }
  for (const reason of ["http_error", "network_error", "response_unavailable"]) assert.match(smsDispatchNotice({ state: "unknown", phase: "send", reason }).title, /未确认/);
  for (const message of ["123456", "token fixturesecret", "Cookie: fixturesecret", "https://fixture.invalid/", "<img onerror=evil>", "错\n误", "错".repeat(81)]) {
    const safe = normalizeSMSDispatch({ ...quota, message });
    assert.equal(safe.message, undefined);
    assert.doesNotMatch(smsDispatchNotice(safe).text, /fixturesecret|onerror|123456/);
  }
  for (const value of [{ state: "accepted", phase: "init" }, { state: "accepted", phase: "send", message: "unsafe" }, { ...quota, upstreamCode: true }, { ...quota, upstreamCode: 2 ** 31 }]) assert.equal(normalizeSMSDispatch(value), null);
});

test("an accepted send and a matching picture are both required; failure metadata survives absent pictures", async () => {
  const challengeId = observationID, notices = [], challenges = [], polls = [];
  const common = { authorizationId: observationID, available: true, readOnly: true, sequence: 1, region: "sms", challengeId, width: 400, height: 400, image: "data:image/jpeg;base64,YWJjZA==", smsChallenge: { challengeId, ready: true, submitted: false, retry: false } };
  const rejected = { state: "rejected", phase: "init", reason: "upstream_rejected", upstreamCode: 12345, message: "Fixture rejected" };
  const frames = [{ ...common }, { ...common, sequence: 2, smsDispatch: { state: "accepted", phase: "send" } }, { authorizationId: observationID, available: false, readOnly: true, smsDispatch: rejected }];
  const stop = startXiaohongshuObservation({ authorizationId: observationID, expiresAt: new Date(Date.now() + 60000).toISOString(), fetcher: async () => ({ ok: true, json: async () => frames.shift() }), onImage() {}, onDispatch: d => notices.push(d), onChallenge: c => challenges.push(c), onError: () => assert.fail("valid failure metadata rejected"), schedule(fn, ms) { if (ms === 1000) polls.push(fn); return fn; }, unschedule() {} });
  for (let i = 0; i < 3; i++) { await settleObservation(); if (i < 2) polls.shift()(); }
  assert.deepEqual(challenges.map(c => c?.ready || false), [false, true, false]);
  assert.deepEqual(notices.at(-1), rejected); stop();
});


test("verification expiry preserves rejected or unknown send reasons without replacing cancellation semantics", () => {
  assert.match(xiaohongshuFailureText("verification_required", { state: "rejected", phase: "send", reason: "daily_limit", upstreamCode: 40012, message: "Exceeded today's SMS limit." }), /授权已结束.*额度/);
  assert.match(xiaohongshuFailureText("verification_required", { state: "unknown", phase: "send", reason: "network_error" }), /网络异常/);
  assert.match(xiaohongshuFailureText("authorization_interrupted", { state: "unknown", phase: "send", reason: "network_error" }), /已中断/);
});
