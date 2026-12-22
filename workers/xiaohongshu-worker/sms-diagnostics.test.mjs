import assert from "node:assert/strict";
import test from "node:test";
import { EventEmitter } from "node:events";

const { XiaohongshuQrAuth } = await import(process.env.XHS_AUTH_MODULE || new URL("../../runtime/xhs-auth.mjs", import.meta.url).href);
const validBundle = Buffer.from(JSON.stringify({ a1: "test-a1", web_session: "test-session" })).toString("base64");

test("SMS diagnostics stay private, passive and correlated across component generations", async () => {
  const child = new EventEmitter(), writes = [], terminals = [], delivered = [], requests = [], checks = [], checkpoints = [];
  const diagnostic = target => value => { target.push(value); throw new Error("fixture diagnostic sink failure"); };
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.stdin = new EventEmitter();
  child.stdin.writable = true; child.stdin.write = (line, done) => { writes.push(JSON.parse(line)); done?.(); }; child.kill = () => {};
  const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", observeVerification: true, allowSmsInput: true, spawn: () => child, onTerminal: value => terminals.push(value), onSMSDelivered: diagnostic(delivered), onSMSCheckStarted: diagnostic(requests), onSMSChecked: diagnostic(checks), onSMSLoginCheckpoint: diagnostic(checkpoints) });
  const send = value => child.stdout.emit("data", JSON.stringify(value) + "\n");
  const started = auth.start(); send({ type: "qr", image: "data:image/png;base64,YWJjZA==", expiresAt: new Date(Date.now() + 60000).toISOString() }); await started;
  send({ type: "verification", diagnostics: { endpoint: "qrcode_status", httpStatus: 471 } });
  const challengeId = "00000000-0000-4000-8000-000000000001", submissionId = "00000000-0000-4000-8000-000000000002";
  send({ type: "sms_dispatch_started", phase: "send", requestAttempt: 1 });
  send({ type: "sms_dispatch", phase: "send", requestAttempt: 1, state: "accepted", httpStatus: 200, upstreamCode: 0, responseIdPresent: true });
  send({ type: "sms_challenge", challenge: { challengeId, ready: true, submitted: false, retry: false } });
  send({ type: "verification_view", available: true, sequence: 1, region: "sms", challengeId, width: 400, height: 400, image: "data:image/jpeg;base64,LzlqLzJRPT0=", components: { visibleCaptchaRegions: 1, smsCodeCandidates: 1, visibleInputFields: 1, initCaptchaFrames: 0, inspectedFrames: 1 } });
  assert.equal(auth.verificationObservation().smsChallenge.ready, true);
  const input = { submissionId, challengeId, code: "000123" };
  assert.equal(auth.submitSMS(input).state, "pending");
  assert.equal(input.code, "");
  assert.equal(auth.submitSMS({ submissionId, challengeId, code: "000123" }).state, "pending");
  assert.equal(writes.length, 1);
  assert.equal(auth.verificationObservation().smsChallenge.ready, false);
  assert.throws(() => auth.submitSMS({ submissionId: "00000000-0000-4000-8000-000000000003", challengeId, code: "000123" }), error => error.status === 409);
  send({ type: "sms_result", submissionId, state: "delivered" });
  send({ type: "sms_result", submissionId, state: "delivered" });
  send({ type: "sms_check", challengeId, state: "passed", httpStatus: 200, upstreamCode: 0 });
  assert.deepEqual(checks, []);
  send({ type: "sms_check_started", challengeId });
  send({ type: "sms_check_started", challengeId });
  for (const invalid of [{ challengeId: submissionId }, { httpStatus: 500 }, { upstreamCode: true }, { upstreamCode: 1 }]) send({ type: "sms_check", challengeId, state: "passed", httpStatus: 200, upstreamCode: 0, ...invalid });
  assert.deepEqual(checks, []);
  send({ type: "sms_check", challengeId, state: "passed", httpStatus: 200, upstreamCode: 0, body: "fixture-private-body" });
  send({ type: "sms_check", challengeId, state: "passed", httpStatus: 200, upstreamCode: 0 });
  assert.deepEqual(delivered, [{ smsAttempt: 1, deliveryState: "delivered" }]);
  assert.deepEqual(requests, [{ smsAttempt: 1 }]);
  assert.deepEqual(checks, [{ smsAttempt: 1, smsCheckState: "passed", httpStatus: 200, upstreamCode: 0 }]);
  const checkpoint = { type: "sms_login_checkpoint", challengeId, completionRequestObserved: true, completionResponseObserved: true, freshSessionObserved: false, cookiesMatched: false };
  send({ ...checkpoint, cookiesMatched: true });
  send({ ...checkpoint, completionRequestObserved: false });
  send({ ...checkpoint, freshSessionObserved: "true" });
  assert.deepEqual(checkpoints, []);
  send({ ...checkpoint, body: "fixture-private-body" }); send(checkpoint);
  assert.deepEqual(checkpoints, [{ smsAttempt: 1, completionRequestObserved: true, completionResponseObserved: true, freshSessionObserved: false, cookiesMatched: false }]);
  assert.equal(auth.verificationObservation().submission.state, "delivered");
  assert.equal(auth.status().state, "confirming");
  assert.equal(auth.status(true).bundle, undefined);
  assert.doesNotMatch(JSON.stringify(auth.status(true)), /000123|challengeId|submissionId/);
  const nextChallenge = "00000000-0000-4000-8000-000000000004", nextSubmission = "00000000-0000-4000-8000-000000000003";
  send({ type: "sms_dispatch_started", phase: "send", requestAttempt: 1 });
  send({ type: "sms_dispatch", phase: "send", requestAttempt: 1, state: "accepted", httpStatus: 200, upstreamCode: 0, responseIdPresent: true });
  send({ type: "sms_challenge", challenge: { challengeId: nextChallenge, ready: true, submitted: false, retry: true } });
  send({ type: "verification_view", available: true, sequence: 2, region: "sms", challengeId: nextChallenge, width: 400, height: 400, image: "data:image/jpeg;base64,LzlqLzJRPT0=", components: { visibleCaptchaRegions: 1, smsCodeCandidates: 1, visibleInputFields: 1, initCaptchaFrames: 0, inspectedFrames: 1 } });
  auth.submitSMS({ submissionId: nextSubmission, challengeId: nextChallenge, code: "000123" });
  send({ type: "sms_result", submissionId: nextSubmission, state: "rejected" });
  send({ type: "sms_check", challengeId: nextChallenge, state: "no_request_observed" });
  send({ type: "sms_check_started", challengeId });
  send({ type: "sms_check", challengeId, state: "passed", httpStatus: 200, upstreamCode: 0 });
  assert.equal(requests.length, 1);
  assert.deepEqual(delivered.at(-1), { smsAttempt: 2, deliveryState: "rejected" });
  assert.deepEqual(checks.at(-1), { smsAttempt: 2, smsCheckState: "no_request_observed" });
  assert.equal(auth.status().state, "confirming");
  send({ type: "authorized", bundle: validBundle }); child.emit("close", 0);
  assert.equal(auth.smsSubmissions.size, 0);
  assert.equal(auth.smsChallenge, null);
  assert.equal(auth.smsChecksSeen.size, 0);
  assert.equal(auth.smsRequestsSeen.size, 0);
  assert.equal(auth.smsCheckpointsSeen.size, 0);
  assert.doesNotMatch(JSON.stringify(terminals), /000123|challengeId|submissionId/);
});

test("SMS diagnostics distinguish missing requests, unfinished responses and transport failure without changing public receipts", async () => {
  for (const state of ["no_request_observed", "response_not_observed", "network_error", "unavailable", "http_error", "rejected"]) {
    const child = new EventEmitter(), results = [], delivered = [];
    child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.stdin = new EventEmitter();
    child.stdin.writable = true; child.stdin.write = (_line, done) => done?.(); child.kill = () => {};
    const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", observeVerification: true, allowSmsInput: true, spawn: () => child, onSMSChecked: result => results.push(result), onSMSDelivered: result => delivered.push(result) });
    const send = event => auth.consumeLine(JSON.stringify(event));
    const started = auth.start(); send({ type: "qr", image: "data:image/png;base64,YWJjZA==", expiresAt: new Date(Date.now() + 60000).toISOString() }); await started;
    send({ type: "verification", diagnostics: { endpoint: "qrcode_status", httpStatus: 471 } });
    const challengeId = "00000000-0000-4000-8000-000000000001", submissionId = "00000000-0000-4000-8000-000000000002";
    send({ type: "sms_dispatch_started", phase: "send", requestAttempt: 1 });
  send({ type: "sms_dispatch", phase: "send", requestAttempt: 1, state: "accepted", httpStatus: 200, upstreamCode: 0, responseIdPresent: true });
  send({ type: "sms_challenge", challenge: { challengeId, ready: true, submitted: false, retry: false } });
    send({ type: "verification_view", available: true, sequence: 1, region: "sms", challengeId, width: 400, height: 400, image: "data:image/jpeg;base64,LzlqLzJRPT0=", components: { visibleCaptchaRegions: 1, smsCodeCandidates: 1, visibleInputFields: 1, initCaptchaFrames: 0, inspectedFrames: 1 } });
    const receipt = auth.submitSMS({ submissionId, challengeId, code: "000123" });
    assert.deepEqual(Object.keys(receipt).sort(), ["challengeId", "state", "submissionId"]);
    auth.smsOutcome(submissionId, "unknown"); auth.smsOutcome(submissionId, "unknown");
    send({ type: "sms_result", submissionId, state: "delivered" });
    assert.deepEqual(delivered, [{ smsAttempt: 1, deliveryState: "unknown" }, { smsAttempt: 1, deliveryState: "delivered" }]);
    if (state !== "no_request_observed") send({ type: "sms_check_started", challengeId });
    const fields = state === "rejected" ? { httpStatus: 200, upstreamCode: 12 } : state === "http_error" ? { httpStatus: 503 } : {};
    send({ type: "sms_check", challengeId, state, ...fields, httpStatus: state === "no_request_observed" ? 200 : fields.httpStatus });
    if (state === "no_request_observed") assert.equal(results.length, 0);
    send({ type: "sms_check", challengeId, state, ...fields });
    assert.deepEqual(results, [{ smsAttempt: 1, smsCheckState: state, ...fields }]);
    assert.equal(auth.status().state, "confirming");
    send({ type: "failed", error: "verification_required" });
    send({ type: "sms_check", challengeId, state: "passed", httpStatus: 200, upstreamCode: 0 });
    assert.equal(results.length, 1);
    child.emit("close", 1);
  }
});

test("passive send diagnostics distinguish absence, rejection and unfinished sends without input", async () => {
  for (const phase of ["init", "send"]) for (const state of ["no_request_observed", "response_not_observed", "network_error", "unavailable", "http_error", "rejected"]) {
    const child = new EventEmitter(), results = [];
    child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
    const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", observeVerification: true, allowSmsInput: true, spawn: () => child, onSMSDispatched: value => { results.push(value); throw Error("fixture sink failure"); } });
    const send = event => auth.consumeLine(JSON.stringify({ phase, ...event }));
    const starting = auth.start(); send({ type: "qr", image: "data:image/png;base64,YWJjZA==", expiresAt: new Date(Date.now() + 60000).toISOString() }); await starting;
    send({ type: "verification", diagnostics: { endpoint: "qrcode_status", httpStatus: 471 } });
    const requestAttempt = state === "no_request_observed" ? 0 : 1;
    if (requestAttempt) send({ type: "sms_dispatch_started", requestAttempt });
    const fields = state === "rejected" ? { httpStatus: 200, upstreamCode: 12, responseIdPresent: false } : state === "http_error" ? { httpStatus: 503 } : {};
    send({ type: "sms_dispatch", requestAttempt, state, ...fields, body: "fixture-private-body" });
    send({ type: "sms_dispatch", requestAttempt, state, ...fields });
    assert.deepEqual(results, [{ phase, requestAttempt, smsDispatchState: state, ...fields }]);
    assert.equal(auth.status().state, "confirming");
    assert.doesNotMatch(JSON.stringify(auth.status(true)), /upstreamMessage|requestAttempt|fixture-private-body/);
    send({ type: "failed", error: "verification_required" });
    send({ type: "sms_dispatch", requestAttempt, state: "accepted", httpStatus: 200, upstreamCode: 0 });
    child.emit("close", 1);
    assert.equal(results.length, 1);
    assert.equal(auth.smsDispatchRequestsSeen[phase].size, 0);
    assert.equal(auth.smsDispatchResultsSeen[phase].size, 0);
  }
});

async function dispatchFixture(check) {
  const child = new EventEmitter(), results = [];
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", observeVerification: true, allowSmsInput: true, spawn: () => child,
    onSMSDispatched: value => { results.push(value); throw Error("fixture sink failure"); } });
  const send = event => auth.consumeLine(JSON.stringify(event));
  try {
    const starting = auth.start();
    send({ type: "qr", image: "data:image/png;base64,YWJjZA==", expiresAt: new Date(Date.now() + 60000).toISOString() }); await starting;
    send({ type: "verification", diagnostics: { endpoint: "qrcode_status", httpStatus: 471 } });
    await check({ auth, send, results });
    assert.equal(auth.status().state, "confirming");
    assert.doesNotMatch(JSON.stringify([auth.status(true), auth.verificationObservation()]), /upstreamMessage|fixture-private-body/);
  } finally {
    send({ type: "failed", error: "verification_required" }); child.emit("close", 1);
  }
}

const failedSend = { type: "sms_dispatch", phase: "send", requestAttempt: 1, state: "rejected", httpStatus: 200, upstreamCode: 40012, responseIdPresent: false };

test("controlled send explanation is private, correlated and freezes with its original request", async () => {
  await dispatchFixture(({ send, results }) => {
    const explanation = { upstreamMessageSource: "msg", upstreamMessageStatus: "recorded", upstreamMessage: "合成发送失败" };
    send({ ...failedSend, ...explanation }); // 没有匹配原请求，不能归属。
    assert.equal(results.length, 0);
    send({ type: "sms_dispatch_started", phase: "send", requestAttempt: 1 });
    send({ ...failedSend, ...explanation, body: "fixture-private-body", message: "fixture-private-body" });
    send({ ...failedSend, upstreamMessage: "不能覆盖首次响应", upstreamMessageStatus: "recorded", upstreamMessageSource: "msg" });
    assert.deepEqual(results, [{ phase: "send", requestAttempt: 1, smsDispatchState: "rejected", httpStatus: 200, upstreamCode: 40012, responseIdPresent: false, ...explanation }]);
  });
});

test("Node independently omits unsafe or malformed explanation without dropping the send outcome", async () => {
  const cases = ["000123", "合成验证码 000123", "token fixturesecret", "错误token fixturesecret", "to\u0000ken fixturesecret", "Ｃｏｏｋｉｅ fixturesecret", "API key fixturesecret", "凭证 fixturesecret", "fixture.invalid", "详情fixture.invalid请稍候", "详情例子.公司请稍候", "https://fixture.invalid/secret", "fixture@invalid.test", "x".repeat(241), "错".repeat(342), "错\n误", "错\u202e误", "【已隐藏】", "错误【fixturesecret】", "１２３４５６", { body: "fixture-private-body" }, null];
  cases.push("Cookie: alphaSecret; other=betaSecret. 请稍候", "错误, token【已隐藏】suffixSecret; 请稍候", "失败; trace=alphaSecret; 请稍候");
  await dispatchFixture(({ send, results }) => {
    for (const [index, upstreamMessage] of cases.entries()) {
      const requestAttempt = index + 1;
      send({ type: "sms_dispatch_started", phase: "send", requestAttempt });
      send({ ...failedSend, requestAttempt, upstreamMessageStatus: "recorded", upstreamMessageSource: "msg", upstreamMessage });
      const reason = typeof upstreamMessage !== "string" || !upstreamMessage || Buffer.byteLength(upstreamMessage) > 1024 ? "invalid_text" : "unsafe_text";
      assert.deepEqual(results.at(-1), { phase: "send", requestAttempt, smsDispatchState: "rejected", httpStatus: 200, upstreamCode: 40012, responseIdPresent: false, upstreamMessageSource: "msg", upstreamMessageStatus: "omitted", upstreamMessageStage: "node", upstreamMessageReason: reason, upstreamMessageOutputBytes: 0, upstreamMessageTruncated: false });
    }
    assert.equal(results.length, cases.length);
    assert.doesNotMatch(JSON.stringify(results), /000123|fixturesecret|fixture-private-body/);
  });
});

test("explanation status, fallback source and numeric redaction are bounded without changing other phases", async () => {
  await dispatchFixture(({ send, results }) => {
    const explanations = [
      { upstreamMessageStatus: "recorded", upstreamMessageSource: "message", upstreamMessage: "Fallback explanation" },
      { upstreamMessageStatus: "redacted", upstreamMessageSource: "msg", upstreamMessage: "请在【已隐藏】秒后重试" },
      { upstreamMessageStatus: "recorded", upstreamMessageSource: "msg", upstreamMessage: "错".repeat(80) },
      { upstreamMessageStatus: "recorded", upstreamMessageSource: "msg", upstreamMessage: "Request failed - please try later. You've reached a fixture limit." },
      { upstreamMessageStatus: "recorded", upstreamMessageSource: "msg", upstreamMessage: "错".repeat(81) },
      ...[["missing", "missing"], ["invalid", "invalid_type"], ["omitted", "no_readable_text"], ["unavailable", "extraction_error"]].map(([upstreamMessageStatus, upstreamMessageReason]) => ({ upstreamMessageStatus, upstreamMessageStage: "python", upstreamMessageReason, upstreamMessageOutputBytes: 0, upstreamMessageTruncated: false })),
    ];
    for (const [index, explanation] of explanations.entries()) {
      const requestAttempt = index + 1;
      send({ type: "sms_dispatch_started", phase: "send", requestAttempt });
      send({ ...failedSend, requestAttempt, ...explanation, body: "fixture-private-body" });
      assert.deepEqual(results.at(-1), { phase: "send", requestAttempt, smsDispatchState: "rejected", httpStatus: 200, upstreamCode: 40012, responseIdPresent: false, ...explanation });
    }
    send({ type: "sms_dispatch_started", phase: "init", requestAttempt: 1 });
    send({ ...failedSend, phase: "init", ...explanations[0] });
    assert.deepEqual(results.at(-1), { phase: "init", requestAttempt: 1, smsDispatchState: "rejected", httpStatus: 200, upstreamCode: 40012, responseIdPresent: false, ...explanations[0] });
    const requestAttempt = explanations.length + 1;
    send({ type: "sms_dispatch_started", phase: "send", requestAttempt });
    send({ ...failedSend, requestAttempt, state: "accepted", upstreamCode: 0, ...explanations[0] });
    assert.deepEqual(results.at(-1), { phase: "send", requestAttempt, smsDispatchState: "accepted", httpStatus: 200, upstreamCode: 0, responseIdPresent: false });
  });
});

test("Node reports malformed diagnostic contracts without logging supplied reasons or losing 40012", async () => {
  const good = { upstreamMessageStatus: "recorded", upstreamMessageSource: "msg", upstreamMessage: "合成说明", upstreamMessageStage: "python", upstreamMessageReason: "complete", upstreamMessageOutputBytes: 12, upstreamMessageInputBytes: 12, upstreamMessageTruncated: false };
  const invalid = [{ upstreamMessageReason: "fixture-secret-reason" }, { upstreamMessageStage: "fixture-secret-stage" }, { upstreamMessageOutputBytes: 1 }, { upstreamMessageInputBytes: 65537 }, { upstreamMessageTruncated: true }, { upstreamMessageStatus: "constructor" }, { upstreamMessageStatus: "omitted", upstreamMessageReason: "no_readable_text" }];
  await dispatchFixture(({ send, results }) => {
    for (const [index, extra] of invalid.entries()) {
      send({ type: "sms_dispatch_started", phase: "send", requestAttempt: index + 1 });
      send({ ...failedSend, ...good, requestAttempt: index + 1, ...extra });
      assert.equal(results.at(-1).upstreamCode, 40012);
      assert.equal(results.at(-1).upstreamMessageStage, "node");
      assert.equal(results.at(-1).upstreamMessageReason, "invalid_contract");
      assert.equal(results.at(-1).upstreamMessage, undefined);
    }
    const requestAttempt = invalid.length + 1;
    send({ type: "sms_dispatch_started", phase: "send", requestAttempt });
    send({ ...failedSend, requestAttempt, upstreamMessageStatus: "omitted" });
    assert.equal(results.at(-1).upstreamMessageReason, "missing_metadata");
    assert.doesNotMatch(JSON.stringify(results), /fixture-secret/);
  });
});


test("every init and send failure has a bounded public category and never grants input", async () => {
  for (const phase of ["init", "send"]) for (const state of ["rejected", "http_error", "network_error", "unavailable", "response_not_observed"]) {
    await dispatchFixture(({ auth, send }) => {
      send({ type: "sms_dispatch_started", phase, requestAttempt: 1 });
      const fields = state === "rejected" ? { httpStatus: 200, upstreamCode: 40012, responseIdPresent: false,
        upstreamMessageStatus: "recorded", upstreamMessageSource: "msg", upstreamMessage: "Exceeded today's SMS limit." } : state === "http_error" ? { httpStatus: 503 } : {};
      send({ type: "sms_dispatch", phase, requestAttempt: 1, state, ...fields });
      const d = auth.status().smsDispatch;
      assert.equal(d.phase, phase);
      assert.equal(d.state, state === "rejected" ? "rejected" : "unknown");
      assert.equal(d.reason, state === "rejected" ? "daily_limit" : state === "http_error" ? "http_error" : state === "network_error" ? "network_error" : "response_unavailable");
      assert.deepEqual(auth.verificationObservation().smsDispatch, d, "no picture must not hide the send result");
      assert.throws(() => auth.submitSMS({ challengeId: "00000000-0000-4000-8000-000000000001", submissionId: "00000000-0000-4000-8000-000000000002", code: "000123" }), error => error.status === 409);
      assert.doesNotMatch(JSON.stringify(d), /upstreamMessage|httpStatus|requestAttempt/);
    });
  }
});

test("unknown business errors keep their own safe summary and code, never acquire quota meaning", async () => {
  for (const [code, text] of [[40012, "Another upstream rejection."], [12345, "Exceeded today's SMS limit."], [40012, ""], [12345, "错".repeat(200)]]) {
    await dispatchFixture(({ auth, send }) => {
      send({ type: "sms_dispatch_started", phase: "send", requestAttempt: 1 });
      send({ ...failedSend, upstreamCode: code, ...(text ? { upstreamMessageSource: "msg", upstreamMessageStatus: "recorded", upstreamMessage: text } : {}) });
      const d = auth.status().smsDispatch;
      assert.equal(d.reason, "upstream_rejected"); assert.equal(d.upstreamCode, code);
      assert.ok(Buffer.byteLength(d.message || "") <= 240);
      if (text && Buffer.byteLength(text) <= 240) assert.equal(d.message, text);
    });
  }
});

test("new init or send revokes accepted input, and late older responses cannot reopen it", async () => {
  await dispatchFixture(({ auth, send }) => {
    send({ type: "sms_dispatch_started", phase: "send", requestAttempt: 1 });
    send({ type: "sms_dispatch_started", phase: "send", requestAttempt: 2 });
    send({ ...failedSend, state: "accepted", upstreamCode: 0 });
    assert.equal(auth.status().smsDispatch.state, "pending");
    send({ ...failedSend, requestAttempt: 2, state: "accepted", upstreamCode: 0 });
    assert.equal(auth.status().smsDispatch.state, "accepted");
    send({ type: "sms_dispatch_started", phase: "init", requestAttempt: 1 });
    assert.deepEqual(auth.status().smsDispatch, { phase: "init", state: "pending" });
    send({ ...failedSend, requestAttempt: 2, state: "accepted", upstreamCode: 0 });
    assert.equal(auth.status().smsDispatch.state, "pending");
    send({ ...failedSend, phase: "init", state: "accepted", upstreamCode: 0 });
    assert.equal(auth.status().smsDispatch.state, "pending", "init success alone must not grant input");
  });
});
