import assert from "node:assert/strict";
import { existsSync, mkdtempSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

const source = new URL("../skills/dws/scripts/download-chat-image.mjs", import.meta.url);
const { downloadChatImage, dwsBinary, prepareChatImage, runDws } = await import(existsSync(source) ? source : "/opt/tugantry/pi/skills/dws/scripts/download-chat-image.mjs");
const args = ["--resource-id", "$example", "--message-id", "child-message", "--open-conversation-id", "cid+child==", "--output", "receipt.png"];
const sensitive = "https://object.invalid/image?Signature=private-test-value";

test("the selected child resource is sent as argv and the verified file is the only success output", async t => {
  const cwd = mkdtempSync(join(tmpdir(), "dws-image-"));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  for (const envelope of [false, true]) {
    const result = await downloadChatImage(args, (binary, argv, options) => {
      assert.equal(binary, dwsBinary);
      assert.notEqual(binary, "/usr/local/bin/dws");
      assert.deepEqual(argv, ["chat", "+messages-resource-download", "--type", "mediaId", "--format", "json",
        "--resource-id=$example", "--message-id=child-message", "--open-conversation-id=cid+child==", "--output=receipt.png"]);
      assert.equal(options.cwd, cwd);
      writeFileSync(join(cwd, "receipt.png"), "bytes");
      const data = { localPath: "receipt.png", sizeBytes: 5, ignored: sensitive };
      return { status: 0, stdout: JSON.stringify(envelope ? { data } : data), stderr: sensitive };
    }, cwd);
    assert.deepEqual(result, { exitCode: 0, report: { ok: true, dwsExitCode: 0, localPath: "receipt.png", sizeBytes: 5 } });
  }
});

test("permission, storage HTTP and network errors preserve the real exit code and no signed output", async () => {
  const cases = [
    [{ operation: "tools/call", server_error_code: "NO_PERMISSION", message: "[AUTH_PERMISSION_DENIED] " + sensitive }, "resolve", "permission_denied", { serverCode: "NO_PERMISSION" }],
    [{ message: "下载消息资源失败: HTTP 403" }, "download", "dws_error", { httpStatus: 403 }],
    [{ message: "下载消息资源失败: HTTP 429" }, "download", "dws_error", { httpStatus: 429 }],
    [{ message: "下载消息资源失败: Get " + sensitive + ": timeout" }, "download", "timeout", {}],
    [{ message: "下载消息资源失败: Get " + sensitive + ": tls: failed to verify certificate: x509: unknown authority" }, "download", "tls_error", {}],
    [{ message: "目标文件已存在；如确认覆盖请显式传 --overwrite" }, "output", "file_exists", {}],
    [{ message: sensitive }, "command", "dws_error", {}],
  ];
  for (const [error, stage, reason, details] of cases) {
    const result = await downloadChatImage(args, () => ({
      status: 5, stdout: "", stderr: "[INFO] " + sensitive + "\n" + JSON.stringify({ error }),
    }));
    assert.deepEqual(result, { exitCode: 5, report: { ok: false, stage, reason, dwsExitCode: 5, ...details } });
  }
});

test("an absent, partial or external file cannot turn CLI success into a task success", async t => {
  const root = mkdtempSync(join(tmpdir(), "dws-output-"));
  const cwd = mkdtempSync(join(root, "task-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  writeFileSync(join(cwd, "partial.png"), "x");
  writeFileSync(join(root, "outside.png"), "bytes");
  symlinkSync(join(root, "outside.png"), join(cwd, "link.png"));
  for (const path of ["absent.png", "partial.png", "../outside.png", "link.png"]) {
    const result = await downloadChatImage(args, () => ({ status: 0, stdout: JSON.stringify({ localPath: path, sizeBytes: 5 }) }), cwd);
    assert.deepEqual(result, { exitCode: 1, report: { ok: false, stage: "output", reason: "file_verification_failed", dwsExitCode: 0 } });
  }
  const invalid = await downloadChatImage(args, () => ({ status: 0, stdout: sensitive }), cwd);
  assert.equal(invalid.report.reason, "invalid_receipt");
  assert.equal(invalid.report.dwsExitCode, 0);
  assert.notEqual(invalid.exitCode, 0);
});

test("invalid arguments and interrupted children have no invented DWS exit code", async () => {
  const invalid = await downloadChatImage(args.slice(0, -2), () => assert.fail("unexpected execution"));
  assert.equal(invalid.exitCode, 2);
  assert.equal(invalid.report.dwsExitCode, null);
  const stopped = await downloadChatImage(args, () => ({ status: null, signal: "SIGTERM" }));
  assert.equal(stopped.exitCode, 143);
  assert.equal(stopped.report.dwsExitCode, null);
});

test("unsafe destinations and conflicting arguments fail before contacting DWS", async t => {
  const root = mkdtempSync(join(tmpdir(), "dws-preflight-"));
  const cwd = mkdtempSync(join(root, "task-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  symlinkSync(root, join(cwd, "escape"));
  for (const output of ["../outside.png", join(cwd, "absolute.png"), "escape/new.png", "C:\\temp\\photo.png", "..\\outside.png"]) {
    const result = await downloadChatImage([...args.slice(0, -1), output], () => assert.fail("unexpected download"), cwd);
    assert.equal(result.exitCode, 2, output);
    assert.equal(result.report.dwsExitCode, null);
  }
  for (const extra of [["--profile", "one,two"], ["--timeout", "0"], ["--timeout", "1.5"], ["--resource-id", "different"]]) {
    const result = await downloadChatImage([...args, ...extra], () => assert.fail("unexpected download"), cwd);
    assert.equal(result.exitCode, 2);
  }
  const prepared = prepareChatImage([...args, "--profile", "corp:user", "--timeout", "60"], cwd);
  assert.deepEqual(prepared.argv.slice(-2), ["--profile=corp:user", "--timeout=60"]);
});

test("the real child runner bounds both output streams and reports a missing binary without raw errors", async () => {
  const options = { stdio: ["ignore", "pipe", "pipe"] };
  for (const stream of ["stdout", "stderr"]) {
    const result = await runDws(process.execPath, ["-e", `process.${stream}.write('x'.repeat(2*1024*1024)); setTimeout(()=>{},10000)`], options);
    assert.equal(result.stopped, "output_limit_exceeded");
    assert.equal(result.stdout, "");
    assert.equal(result.stderr, "");
  }
  const result = await downloadChatImage(args, (_, argv, options) => runDws("/missing-tugantry-dws-test-binary", argv, options));
  assert.deepEqual(result, { exitCode: 127, report: { ok: false, stage: "command", reason: "command_unavailable", dwsExitCode: null } });
});
