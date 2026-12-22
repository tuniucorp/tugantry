import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { AuthSessions } from "./auth-sessions.mjs";

const { XiaohongshuQrAuth } = await import(process.env.XHS_AUTH_MODULE || new URL("../../runtime/xhs-auth.mjs", import.meta.url).href);
const smsModule = process.env.XHS_SMS_MODULE || fileURLToPath(new URL("../../runtime/xiaohongshu/sms_verification.py", import.meta.url));

async function messageChain(browser = false) {
  // 合成文本只验证采集契约，不代表 VAT 40012 的真实业务含义。
  const cases = [
    { payload: { msg: "You've made several attempts - please try later." }, text: "You've made several attempts - please try later.", status: "recorded", reason: "complete" },
    { payload: { message: "合成发送失败（请稍后再试）。" }, text: "合成发送失败(请稍后再试)。", status: "redacted", reason: "normalized" },
    { payload: { msg: "合成错误，号码 19900000000，验证码 000123，token=fixtureSecretValue；请稍后再试。" }, text: "合成错误,号码 【已隐藏】,验证码 【已隐藏】,token【已隐藏】;请稍后再试。", status: "redacted", reason: "sensitive_redacted" },
    { payload: { msg: "合成说明 ".repeat(180) }, status: "redacted", reason: "truncated", truncated: true },
    { payload: { data: { msg: "nested_private_marker" } }, status: "missing", reason: "missing" },
    { payload: { msg: { value: "object_private_marker" } }, status: "invalid", reason: "invalid_type" },
    { payload: { msg: "000123" }, status: "omitted", reason: "no_readable_text" },
    { payload: { msg: "详情 https://fixture.invalid/private, 请稍候" }, text: "详情 【已隐藏】, 请稍候", status: "redacted", reason: "sensitive_redacted" },
    { payload: { msg: "  合成\n错误\u202e\u200b说明  " }, text: "合成 错误说明", status: "redacted", reason: "normalized" },
    { payload: { msg: "错".repeat(339) + " 000123 后文" }, status: "redacted", reason: "truncated", truncated: true },
    { payload: { msg: "Cookie: alphaSecret; other=betaSecret. 请稍候" }, text: "Cookie【已隐藏】. 请稍候", status: "redacted", reason: "sensitive_redacted" },
    { payload: { msg: "错误, token【已隐藏】suffixSecret; 请稍候" }, text: "错误, token【已隐藏】; 请稍候", status: "redacted", reason: "sensitive_redacted" },
    { payload: { msg: "失败; trace=alphaSecret; 请稍候" }, text: "失败; 【已隐藏】; 请稍候", status: "redacted", reason: "sensitive_redacted" },
  ];
  const selected = browser ? cases.slice(0, 1) : cases;
  const root = await mkdtemp(join(tmpdir(), "xhs-message-chain-")), lines = [], children = [];
  const input = join(root, "cases.json");
  await writeFile(input, JSON.stringify(selected.map(({ payload }) => ({ code: 40012, ...payload }))), { mode: 0o600 });
  const store = new AuthSessions({
    log: value => lines.push(JSON.stringify(value)),
    createAuth: config => new XiaohongshuQrAuth({ ...config, python: process.env.XHS_PYTHON || "python3", adapter: fileURLToPath(new URL("./test/sms-dispatch-fixture.py", import.meta.url)), observeVerification: true, allowSmsInput: true,
      spawn(command, args, options) {
        const child = spawn(command, [...args, "--fixture-sms-module", smsModule, "--fixture-cases", input, ...(browser ? ["--fixture-browser"] : [])], {
          ...options, env: { ...options.env, XHS_SMS_MODULE: smsModule, XHS_AUTH_ADAPTER: process.env.XHS_AUTH_ADAPTER || fileURLToPath(new URL("../../runtime/xhs-auth.py", import.meta.url)), ...(browser ? { XHS_SMS_SDK_FIXTURE: process.env.XHS_SMS_SDK_FIXTURE } : {}) },
        });
        children.push(child);
        return child;
      },
    }),
  });
  try {
    const current = await store.start("fixture-owner", { traceID: "a".repeat(32) });
    await Promise.all(children.map(child => new Promise(resolve => child.exitCode !== null || child.signalCode !== null ? resolve() : child.once("close", resolve))));
    assert.ok(children.every(child => child.exitCode === 0), "Python fixture must exit successfully, including its browser assertions");
    await store.active?.qr.closed();
    await store.active?.cleanup;
    const dispatches = lines.map(line => JSON.parse(line)).filter(event => event.event === "xhs_sms_dispatched");
    const events = dispatches.filter(event => event.phase === "send");
    assert.equal(events.length, selected.length);
    if (browser) {
      assert.equal(dispatches.filter(event => event.phase === "init").length, 1);
      assert.equal(dispatches.find(event => event.phase === "init").smsDispatchState, "accepted");
    }
    for (const [index, expected] of selected.entries()) {
      const event = events[index];
      assert.equal(event.attemptId, current.attemptId);
      assert.equal(event.trace_id, "a".repeat(32));
      assert.equal(event.requestAttempt, index + 1);
      assert.equal(event.upstreamCode, 40012);
      assert.equal(event.smsDispatchState, "rejected");
      assert.equal(event.upstreamMessageStatus, expected.status);
      assert.equal(event.upstreamMessageStage, "python");
      assert.equal(event.upstreamMessageReason, expected.reason);
      assert.equal(event.upstreamMessageTruncated, expected.truncated === true);
      assert.equal(event.upstreamMessageOutputBytes, Buffer.byteLength(event.upstreamMessage || "", "utf8"));
      if (expected.text) assert.equal(event.upstreamMessage, expected.text);
      if (expected.truncated) { assert.match(event.upstreamMessage, /^(合成说明|错)/u); assert.ok(event.upstreamMessageOutputBytes <= 1024); }
    }
    assert.equal(store.status("fixture-other-owner"), null);
    assert.doesNotMatch(JSON.stringify([current, store.status("fixture-owner")]), /upstreamMessage|fixture-private-body/);
    assert.doesNotMatch(lines.join("\n"), /19900000000|000123|fixtureSecretValue|nested_private_marker|object_private_marker|alphaSecret|betaSecret|suffixSecret/);
    assert.equal(lines.map(JSON.parse).filter(event => event.event === "xhs_auth_cleaned").length, 1);
  } finally {
    await store.close();
    await rm(root, { recursive: true, force: true });
  }
}

test("40012 explanation crosses a real Python process, Node parser and serialized owned Worker log", () => messageChain());

if (process.env.XHS_SMS_BROWSER_TEST === "1") {
  test("original SMS SDK and fixed browser deliver their completed 40012 response through the same Worker log chain", { timeout: 120_000 }, () => messageChain(true));
}
