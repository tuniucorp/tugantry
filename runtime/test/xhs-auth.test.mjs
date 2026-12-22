import assert from "node:assert/strict";
import test from "node:test";
import { EventEmitter } from "node:events";

let XiaohongshuQrAuth;
const validBundle = Buffer.from(JSON.stringify({ a1: "test-a1", web_session: "test-session" })).toString("base64");
try { ({ XiaohongshuQrAuth } = await import("../xhs-auth.mjs")); } catch (error) {
  if (error?.code !== "ERR_MODULE_NOT_FOUND") throw error;
}

test("SMS input is single-use, private and idempotent and its receipt never authorizes a login", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  const child = new EventEmitter(), writes = [], terminals = [];
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.stdin = new EventEmitter();
  child.stdin.writable = true; child.stdin.write = (line, done) => { writes.push(JSON.parse(line)); done?.(); }; child.kill = () => {};
  const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", observeVerification: true, allowSmsInput: true, spawn: () => child, onTerminal: value => terminals.push(value) });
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
  assert.equal(auth.verificationObservation().submission.state, "delivered");
  assert.equal(auth.status().state, "confirming");
  assert.equal(auth.status(true).bundle, undefined);
  assert.doesNotMatch(JSON.stringify(auth.status(true)), /000123|challengeId|submissionId/);
  send({ type: "authorized", bundle: validBundle }); child.emit("close", 0);
  assert.equal(auth.smsSubmissions.size, 0);
  assert.equal(auth.smsChallenge, null);
  assert.doesNotMatch(JSON.stringify(terminals), /000123|challengeId|submissionId/);
});

test("SMS commands cannot reach a legacy adapter or stale picture and cannot revive a terminal attempt", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  const child = new EventEmitter(); child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", observeVerification: true, spawn: () => child });
  const started = auth.start(); child.stdout.emit("data", '{"type":"qr","image":"data:image/png;base64,YWJjZA=="}\n'); await started;
  const input = { challengeId: "00000000-0000-4000-8000-000000000001", submissionId: "00000000-0000-4000-8000-000000000002", code: "000123" };
  assert.throws(() => auth.submitSMS(input));
  auth.allowSmsInput = true;
  assert.throws(() => auth.submitSMS(input));
  auth.fail("authorization_interrupted"); child.emit("close", 1);
  auth.consumeLine(JSON.stringify({ type: "sms_challenge", challenge: { challengeId: input.challengeId, ready: true, submitted: false, retry: false } }));
  assert.equal(auth.smsChallenge, null);
  assert.throws(() => auth.submitSMS(input));
});

test("verification pictures stay outside status and logs and are invalidated on success", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const terminals = [];
  let args;
  const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", observeVerification: true, onTerminal: value => terminals.push(value), spawn(_command, value) { args = value; return child; } });
  const send = value => child.stdout.emit("data", JSON.stringify(value) + "\n");
  const started = auth.start();
  send({ type: "qr", image: "data:image/png;base64,YWJjZA==", expiresAt: new Date(Date.now() + 120000).toISOString() });
  await started;
  assert.equal(args.at(-1), "--observe-verification");
  send({ type: "verification", diagnostics: { endpoint: "qrcode_status", httpStatus: 471 } });
  const image = "data:image/jpeg;base64,LzlqLzJRPT0=";
  send({ type: "verification_view", available: true, sequence: 1, width: 1280, height: 960, image, components: { visibleCaptchaRegions: 1, smsCodeCandidates: 1, visibleInputFields: 1, initCaptchaFrames: 1, inspectedFrames: 1 } });
  assert.equal(auth.verificationObservation().image, image);
  assert.doesNotMatch(JSON.stringify(auth.status(true)), /data:image|verification_view/);
  auth.lastVerificationView.receivedAt -= 4000;
  assert.equal(auth.verificationObservation().available, false);
  send({ type: "authorized", bundle: validBundle });
  assert.equal(auth.lastVerificationView, null);
  assert.equal(auth.verificationObservation().available, false);
  assert.doesNotMatch(JSON.stringify(terminals), /data:image|components/);
  child.emit("close", 0);
});

test("unexpected picture events cannot enable a picture channel on a legacy authorization", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", spawn: () => child });
  const started = auth.start();
  child.stdout.emit("data", JSON.stringify({ type: "verification_view", available: false, reason: "view_unavailable" }) + "\n");
  assert.equal((await started).state, "failed");
  assert.equal(auth.verificationObservation().available, false);
  child.emit("close", 1);
});

test("QR authorization exposes only the image and exports the cookie bundle internally", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const auth = new XiaohongshuQrAuth({ cookiePath: "/does-not-exist", spawn: () => child });
  const started = auth.start();
  child.stdout.emit("data", `${JSON.stringify({ type: "qr", image: "data:image/png;base64,YWJjZA==", expiresAt: new Date(Date.now() + 120000).toISOString() })}\n`);
  const pending = await started;
  assert.equal(pending.state, "pending");
  assert.match(pending.qrImage, /^data:image\/png;base64,/);
  child.stdout.emit("data", `${JSON.stringify({ type: "authorized", bundle: validBundle })}\n`);
  child.emit("close", 0);
  assert.equal(auth.status().state, "persisting");
  assert.equal(auth.status().bundle, undefined);
  assert.equal(auth.status(true).bundle, validBundle);
  assert.equal(auth.acknowledge().state, "authorized");
});

test("starts the adapter with the xhs locked virtual environment", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  let executable = "";
  let spawnOptions;
  const auth = new XiaohongshuQrAuth({
    cookiePath: "/missing/cookies.json",
    python: "/opt/tugantry/xiaohongshu/.venv/bin/python",
    home: "/tmp/auth-home",
    tempDir: "/tmp/auth-home/tmp",
    camoufoxExecutable: "/opt/browser/camoufox-bin",
    spawn(command, _args, options) {
      executable = command;
      spawnOptions = options;
      const child = new EventEmitter();
      child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
      queueMicrotask(() => child.stdout.emit("data", `${JSON.stringify({ type: "failed" })}\n`));
      return child;
    },
  });
  await auth.start();
  assert.equal(executable, "/opt/tugantry/xiaohongshu/.venv/bin/python");
  assert.equal(spawnOptions.env.HOME, "/tmp/auth-home");
  assert.equal(spawnOptions.env.TMPDIR, "/tmp/auth-home/tmp");
  assert.equal(spawnOptions.env.XDG_CACHE_HOME, "/tmp/auth-home/.cache");
  assert.equal(spawnOptions.env.XDG_RUNTIME_DIR, "/tmp/auth-home/runtime");
  assert.equal(spawnOptions.env.CAMOUFOX_EXECUTABLE, "/opt/browser/camoufox-bin");
  assert.equal(spawnOptions.env.XIAOHONGSHU_WORKER_TOKEN, undefined);
});

test("rejects arbitrary QR image URLs and malformed bundles", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const auth = new XiaohongshuQrAuth({ cookiePath: "/does-not-exist", spawn: () => child });
  const started = auth.start();
  child.stdout.emit("data", `${JSON.stringify({ type: "qr", image: "https://evil.example/qr" })}\n`);
  child.stdout.emit("data", `${JSON.stringify({ type: "authorized", bundle: "not base64" })}\n`);
  child.emit("close", 1);
  assert.equal((await started).state, "failed");
});

test("reports confirmed and allowlisted failure states without upstream details", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const auth = new XiaohongshuQrAuth({ cookiePath: "/does-not-exist", spawn: () => child });
  const started = auth.start();
  child.stdout.emit("data", `${JSON.stringify({ type: "qr", image: "data:image/png;base64,YWJjZA==", expiresAt: new Date(Date.now() + 120000).toISOString() })}\n`);
  await started;
  child.stdout.emit("data", `${JSON.stringify({ type: "confirmed" })}\n`);
  assert.equal(auth.status().state, "confirming");
  child.stdout.emit("data", `${JSON.stringify({ type: "failed", error: "session_completion_failed", stage: "confirming_session", detail: "must not escape" })}\n`);
  child.emit("close", 1);
  assert.deepEqual(auth.status(), { state: "failed", qrImage: "", expiresAt: "", error: "session_completion_failed", stage: "confirming_session" });
});

test("reports a missing controlled browser without exposing paths", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const auth = new XiaohongshuQrAuth({ cookiePath: "/does-not-exist", spawn: () => child });
  const started = auth.start();
  child.stdout.emit("data", `${JSON.stringify({ type: "failed", error: "browser_unavailable", stage: "checking_browser", detail: "/secret/path" })}\n`);
  child.emit("close", 1);
  assert.deepEqual(await started, { state: "failed", qrImage: "", expiresAt: "", error: "browser_unavailable", stage: "checking_browser" });
});

test("only bounded private diagnostics reach the terminal callback and internal status", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const events = [];
  const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", spawn: () => child, onTerminal: (event) => events.push(event) });
  const started = auth.start();
  child.stdout.emit("data", `${JSON.stringify({ type: "failed", error: "signature_verification_failed", stage: "confirming_session", diagnostics: {
    endpoint: "qrcode_status", httpStatus: 200, upstreamCode: 300015, exceptionType: "AuthFailure", body: "private-cookie", verifyuuid: "private-uuid",
  } })}\n`);
  child.emit("close", 1);
  assert.equal((await started).diagnostics, undefined);
  assert.deepEqual(auth.status(true).diagnostics, { endpoint: "qrcode_status", httpStatus: 200, upstreamCode: 300015, exceptionType: "AuthFailure" });
  auth.shutdown();
  assert.equal(events.length, 1);
  assert.equal(auth.status().error, "signature_verification_failed");
  assert.doesNotMatch(JSON.stringify(events), /private|verifyuuid|bundle|qrImage/);
});

test("invalid private metadata cannot become a log string or change the stable error", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  for (const diagnostics of [null, "private", [], { endpoint: "private-url", httpStatus: "461", upstreamCode: "300015", exceptionType: "private" }, { httpStatus: 999, upstreamCode: 1e10 }, { upstreamCode: true }]) {
    const child = new EventEmitter();
    child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
    const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", spawn: () => child });
    const started = auth.start();
    child.stdout.emit("data", `${JSON.stringify({ type: "failed", error: "private-verification", diagnostics })}\n`);
    child.emit("close", 1);
    assert.equal((await started).error, "upstream_api_error");
    assert.equal(auth.status(true).diagnostics, undefined);
  }
});

test("verification keeps the same process active until a fresh bundle or terminal failure", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter();
  let kills = 0;
  child.kill = () => { kills++; };
  const terminals = [];
  const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", spawn: () => child, onTerminal: value => terminals.push(value) });
  const started = auth.start();
  child.stdout.emit("data", JSON.stringify({ type: "qr", image: "data:image/png;base64,YWJjZA==" }) + "\n");
  await started;
  const diagnostics = { endpoint: "qrcode_status", httpStatus: 471, verificationSeen: true, recoveredAfterVerification: false, verifyuuid: "private-value" };
  child.stdout.emit("data", JSON.stringify({ type: "verification", diagnostics }) + "\n");
  child.stdout.emit("data", '{"type":"confirmed"}\n');
  assert.equal(auth.status().state, "confirming");
  assert.equal(auth.status().stage, "awaiting_verification");
  assert.equal(auth.status().qrImage, "");
  assert.equal(auth.status().diagnostics, undefined);
  assert.equal(auth.status(true).bundle, undefined);
  assert.equal(auth.running, true);
  assert.equal(kills, 0); assert.equal(terminals.length, 0);
  child.stdout.emit("data", JSON.stringify({ type: "authorized", bundle: validBundle, stage: "validating_cookies", diagnostics: { ...diagnostics, recoveredAfterVerification: true, pageKind: "login", visibleFrames: 1, captchaCandidates: 1, captchaSdkReady: true } }) + "\n");
  child.emit("close", 0);
  assert.equal(auth.status().state, "persisting");
  assert.equal(terminals.length, 1);
  assert.equal(terminals[0].diagnostics.recoveredAfterVerification, true);
  assert.doesNotMatch(JSON.stringify(terminals), /private|verifyuuid|bundle|qrImage/);
  auth.acknowledge();
  assert.equal(auth.status(true).bundle, undefined);
  assert.equal(auth.status().state, "authorized");
});

test("unresolved verification times out once and cannot be revived by late authorization", async (t) => {
  if (!XiaohongshuQrAuth) return t.skip("QR adapter belongs to the dedicated Xiaohongshu Worker");
  const child = new EventEmitter();
  child.stdout = new EventEmitter(); child.stderr = new EventEmitter(); child.kill = () => {};
  const terminals = [];
  const auth = new XiaohongshuQrAuth({ cookiePath: "/missing", spawn: () => child, timeoutMs: 30, onTerminal: value => terminals.push(value) });
  const started = auth.start();
  child.stdout.emit("data", '{"type":"qr","image":"data:image/png;base64,YWJjZA=="}\n');
  await started;
  child.stdout.emit("data", '{"type":"verification","diagnostics":{"endpoint":"qrcode_status","httpStatus":471,"recoveredAfterVerification":false}}\n');
  await new Promise(resolve => setTimeout(resolve, 50));
  child.stdout.emit("data", JSON.stringify({ type: "authorized", bundle: validBundle }) + "\n");
  child.emit("close", 1);
  assert.equal(auth.status().error, "verification_required");
  assert.equal(auth.status(true).bundle, undefined);
  assert.equal(terminals.length, 1);
  assert.equal(terminals[0].diagnostics.recoveredAfterVerification, false);
});
