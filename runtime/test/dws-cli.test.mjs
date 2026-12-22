import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, rmSync, writeFileSync, mkdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { once } from "node:events";
import test from "node:test";
import { legacyCommandIndices, prepareLegacyDownload, runDwsCLI } from "../dws-cli.mjs";

const legacy = ["chat", "message", "download-media"];
const fields = ["--type", "mediaId", "--resource-id", "@fake", "--message-id", "msg", "--open-conversation-id", "cid", "--output", "image.png"];
const secret = "https://object.invalid/image?Signature=synthetic-secret";
function task(t) {
  const cwd = mkdtempSync(join(tmpdir(), "dws-compat-"));
  t.after(() => rmSync(cwd, { force: true, recursive: true }));
  return cwd;
}

test("legacy paths are found around global arguments without mistaking argument values for commands", () => {
  assert.deepEqual(legacyCommandIndices(["--profile", "corp:user", "chat", "-fjson", "message", "--yes", "download-media", ...fields]), [2, 4, 6]);
  for (const args of [["--profile", "chat", "message", "download-media"], ["chat", "message", "list", "--output", "download-media"], ["auth", "status"], ["--version"]]) {
    assert.equal(legacyCommandIndices(args), null);
  }
});

test("legacy downloads use the safe command once and retain compatible file fields without a signed URL", async t => {
  const cwd = task(t);
  for (const alias of ["--message-id", "--msg-id", "--open-message-id"]) {
    let calls = 0;
    const args = ["--profile=corp:user", ...legacy, ...fields.map(v => v === "--message-id" ? alias : v), "-f", "json", "--timeout=60", "-y"];
    const result = await runDwsCLI(args, { cwd, run: (binary, argv) => {
      calls++;
      assert.match(binary, /vendor\/dws$/);
      assert.deepEqual(argv.slice(0, 6), ["chat", "+messages-resource-download", "--type", "mediaId", "--format", "json"]);
      assert.ok(argv.includes("--message-id=msg"));
      assert.ok(argv.includes("--profile=corp:user"));
      writeFileSync(join(cwd, "image.png"), "image");
      return { status: 0, stdout: JSON.stringify({ data: { localPath: "image.png", sizeBytes: 5, ignored: secret } }), stderr: secret };
    } });
    assert.equal(calls, 1);
    assert.equal(result.exitCode, 0);
    assert.equal(result.stderr, undefined);
    assert.deepEqual(JSON.parse(result.stdout), { ok: true, dwsExitCode: 0, localPath: "image.png", sizeBytes: 5, success: true, output: "image.png" });
  }
});

test("directories and contained absolute paths use the actual saved relative filename", async t => {
  const cwd = task(t);
  mkdirSync(join(cwd, "images"));
  for (const output of ["images/", join(cwd, "images") + "/", join(cwd, "image.png")]) {
    const expected = output.endsWith("/") ? "images/image.png" : "image.png";
    const result = await runDwsCLI([...legacy, ...fields.slice(0, -1), output], { cwd, run: (_, argv) => {
      assert.ok(argv.some(v => v === "--output=images/" || v === "--output=image.png"));
      writeFileSync(join(cwd, expected), "bytes");
      return { status: 0, stdout: JSON.stringify({ localPath: expected, sizeBytes: 5 }) };
    } });
    assert.equal(JSON.parse(result.stdout).output, expected);
  }
});

test("unsupported, conflicting and incomplete legacy calls never fall through or contact DWS", async t => {
  const cwd = task(t);
  const tails = [["--jq", ".output"], ["--format", "raw"], ["--debug"], ["--token", "synthetic"], ["--overwrite"],
    ["--part-size", "4096"], ["--profile", "one,two"], ["--msg-id", "other"], ["--timeout", "-1"], ["--", "x"], ["-o", "other.png"]];
  const forbidden = () => assert.fail("unexpected provider execution");
  for (const tail of tails) {
    const result = await runDwsCLI([...legacy, ...fields, ...tail], { cwd, run: forbidden, execve: forbidden });
    assert.equal(result.exitCode, 2, tail.join(" "));
    assert.equal(result.stdout, undefined);
    assert.equal(JSON.parse(result.stderr).dwsExitCode, null);
    assert.ok(!result.stderr.includes("synthetic"));
  }
  const incomplete = await runDwsCLI([...legacy], { cwd, run: forbidden, execve: forbidden });
  assert.equal(incomplete.exitCode, 2);
  const same = prepareLegacyDownload([...legacy, ...fields, "--msg-id=msg"], cwd);
  assert.equal(same.report, undefined);
});

test("dry-run and help do not download, create directories or claim download success", async t => {
  const cwd = task(t);
  const forbidden = () => assert.fail("unexpected provider execution");
  const preview = await runDwsCLI([...legacy, ...fields, "--dry-run"], { cwd, run: forbidden });
  assert.deepEqual(JSON.parse(preview.stdout), { dryRun: true, operation: "download_chat_image", output: "image.png" });
  const help = await runDwsCLI([...legacy, "-h"], { cwd, run: forbidden });
  assert.equal(help.exitCode, 0);
  assert.match(help.stdout, /--profile/);
});

test("legacy failure stays on stderr with a real exit code and controlled diagnostics", async t => {
  const cwd = task(t);
  const result = await runDwsCLI([...legacy, ...fields], { cwd, run: () => ({ status: 5, stdout: "", stderr: JSON.stringify({ error: { message: "下载消息资源失败: Get " + secret + ": timeout" } }) }) });
  assert.equal(result.exitCode, 5);
  assert.equal(result.stdout, undefined);
  const receipt = JSON.parse(result.stderr);
  assert.equal(receipt.success, false);
  assert.equal(receipt.stage, "download");
  assert.equal(receipt.reason, "timeout");
  assert.equal(receipt.error.code, 5);
  assert.ok(!result.stderr.includes("Signature"));
});

test("non-download commands retain argv and the existing owner environment", async () => {
  const env = { TEST_DWS_OWNER: "synthetic-owner" };
  for (const args of [["--format", "json", "--yes", "auth", "login", "--device", "--no-browser"], ["auth", "export", "--base64"], ["auth", "status", "--format", "json"], ["--version"], ["chat", "+messages-resource-download", ...fields]]) {
    let called = false;
    await runDwsCLI(args, { env, execve: (binary, actual, environment) => {
      called = true;
      assert.deepEqual(actual, [binary, ...args]);
      assert.equal(environment, env);
    } });
    assert.equal(called, true);
  }
});

test("process replacement keeps PID, streams and exit status for the authorization controller", async () => {
  const url = new URL("../dws-cli.mjs", import.meta.url).href;
  const childCode = "process.stdout.write(JSON.stringify({pid:process.pid,input:require('fs').readFileSync(0,'utf8')})); process.stderr.write('stderr'); process.exitCode=23";
  const code = `import {runDwsCLI} from ${JSON.stringify(url)}; await runDwsCLI(['auth','status'], {execve:()=>process.execve(process.execPath,[process.execPath,'-e',${JSON.stringify(childCode)}],process.env)});`;
  const child = spawn(process.execPath, ["--input-type=module", "-e", code], { stdio: ["pipe", "pipe", "pipe"] });
  let out = "", err = "";
  child.stdout.on("data", d => { out += d; }); child.stderr.on("data", d => { err += d; });
  const closed = once(child, "close"); child.stdin.end("input");
  const [status] = await closed;
  assert.equal(status, 23);
  assert.deepEqual(JSON.parse(out), { pid: child.pid, input: "input" });
  assert.equal(err, "stderr");
});

test("cancelling a download reaps its child, including a child that ignores SIGTERM", { timeout: 15000 }, async t => {
  const source = new URL("../skills/dws/scripts/download-chat-image.mjs", import.meta.url);
  const module = existsSync(source) ? source.href : "file:///opt/tugantry/pi/skills/dws/scripts/download-chat-image.mjs";
  for (const ignore of [false, true]) {
    const ready = join(task(t), "ready");
    const childCode = `${ignore ? "process.on('SIGTERM',()=>{});" : ""}console.log(process.pid);require('fs').writeFileSync(${JSON.stringify(ready)},'ready');setInterval(()=>{},1000);`;
    const code = `import {runDws} from ${JSON.stringify(module)};
      const result=await runDws(process.execPath,['-e',${JSON.stringify(childCode)}],{stdio:['ignore','pipe','pipe']}); console.log(JSON.stringify(result));`;
    const child = spawn(process.execPath, ["--input-type=module", "-e", code], { stdio: ["ignore", "pipe", "pipe"], detached: true });
    t.after(() => { try { process.kill(-child.pid, "SIGKILL"); } catch (error) { if (error.code !== "ESRCH") throw error; } });
    let out = ""; child.stdout.on("data", d => { out += d; });
    const closed = once(child, "close");
    const deadline = Date.now() + 5000;
    while (!existsSync(ready) && Date.now() < deadline) await new Promise(resolve => setTimeout(resolve, 20));
    assert.ok(existsSync(ready), "downloader did not become ready");
    child.kill("SIGTERM");
    await closed;
    const result = JSON.parse(out);
    assert.equal(result.stopped, "interrupted");
    assert.equal(result.signal, ignore ? "SIGKILL" : "SIGTERM");
    const pid = Number(result.stdout.trim());
    assert.ok(pid > 0);
    assert.throws(() => process.kill(pid, 0), { code: "ESRCH" });
  }
});
