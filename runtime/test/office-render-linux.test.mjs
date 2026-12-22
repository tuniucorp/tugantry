import assert from "node:assert/strict";
import { execFile, spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdir, mkdtemp, readFile, readdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import test from "node:test";

// This is an explicit release/verification gate, not a source-only assertion.
// Run with TUGANTRY_TEST_OFFICE_RENDER=1 in each final Linux Runtime image.
const required = process.env.TUGANTRY_TEST_OFFICE_RENDER === "1";
const settings = { skip: !required && "requires explicit real Linux image verification", timeout: 125_000 };
const execute = promisify(execFile);
const cli = "/opt/tugantry/runtime/office-python.mjs";
const guard = "/usr/local/libexec/tugantry-landlock-exec";
const fixtureScript = fileURLToPath(new URL("fixtures/office-render-fixture.py", import.meta.url));
const withoutLandlock = fileURLToPath(new URL("fixtures/without-landlock.py", import.meta.url));
const hash = data => createHash("sha256").update(data).digest("hex");

async function fixture(t) {
  assert.equal(process.platform, "linux");
  const cwd = await mkdtemp(join(tmpdir(), "office-real-"));
  t.after(() => rm(cwd, { recursive: true, force: true }));
  await execute("python3", ["-I", fixtureScript, join(cwd, "中文 课件.pptx")], { timeout: 10_000 });
  return cwd;
}

async function render(cwd, output) {
  const start = performance.now();
  const response = await execute(process.execPath, [cli, "render", "--input", "中文 课件.pptx", "--output-dir", output, "--preview"], {
    cwd, timeout: 123_000, killSignal: "SIGKILL", maxBuffer: 128 * 1024,
    env: { ...process.env, TEST_OFFICE_SECRET: "synthetic-do-not-forward" },
  });
  const result = JSON.parse(response.stdout);
  assert.equal(result.pages, 5);
  assert.equal(result.previews.length, 5);
  assert.equal(result.pdf, `${output}/slides.pdf`);
  assert.match(response.stderr, /stage=ready/);
  assert.doesNotMatch(response.stdout + response.stderr, /synthetic-do-not-forward|NOTES_ONLY_MARKER|HIDDEN_SLIDE_MARKER/);
  return { elapsedMs: Math.round(performance.now() - start), result };
}

test("real Impress exports five visible pages and validated 1600px previews", settings, async t => {
  const cwd = await fixture(t);
  const before = hash(await readFile(join(cwd, "中文 课件.pptx")));
  const { result, elapsedMs } = await render(cwd, "课件预览");
  assert.ok(elapsedMs < 30_000, `five-page render took ${elapsedMs}ms`);
  const pdf = await execute("pdftotext", [join(cwd, result.pdf), "-"], { maxBuffer: 64 * 1024 });
  assert.match(pdf.stdout, /牛派课件渲染验收/);
  assert.match(pdf.stdout, /SUMMARY_MARKER/);
  assert.doesNotMatch(pdf.stdout, /NOTES_ONLY_MARKER|HIDDEN_SLIDE_MARKER/);
  assert.equal(hash(await readFile(join(cwd, "中文 课件.pptx"))), before);
  assert.deepEqual(JSON.parse(await readFile(join(cwd, "课件预览/render.json"), "utf8")), result);
  assert.equal((await readdir(cwd)).some(name => name.startsWith(".office-render-")), false);
  t.diagnostic(JSON.stringify({ case: "five-visible-pages", elapsedMs, architecture: process.arch }));
});

test("real CLI rejects malformed PPTX and keeps an existing output intact", settings, async t => {
  const cwd = await fixture(t);
  await writeFile(join(cwd, "中文 课件.pptx"), "corrupt fixture");
  await assert.rejects(execute(process.execPath, [cli, "render", "--input", "中文 课件.pptx", "--output-dir", "new"], { cwd }), error => {
    assert.equal(error.code, 2);
    assert.equal(error.stdout, "");
    assert.match(error.stderr, /office_render_invalid_input/);
    return true;
  });
  await mkdir(join(cwd, "existing"));
  await writeFile(join(cwd, "existing/keep"), "existing data");
  await assert.rejects(execute(process.execPath, [cli, "render", "--input", "中文 课件.pptx", "--output-dir", "existing"], { cwd }), error => /office_render_output_exists/.test(error.stderr));
  assert.equal(await readFile(join(cwd, "existing/keep"), "utf8"), "existing data");
  assert.equal((await readdir(cwd)).some(name => name.startsWith(".office-render-")), false);
});

test("Office process keeps owner file permissions and denies process syscalls and sockets", settings, async t => {
  const cwd = await fixture(t);
  const scratch = join(cwd, "private-scratch");
  await mkdir(scratch);
  const sibling = join(cwd, "synthetic-owner-file");
  await writeFile(sibling, "synthetic-owner-marker");
  const probe = `import ctypes, errno, os, platform, socket
from pathlib import Path
assert Path(${JSON.stringify(sibling)}).read_text() == 'synthetic-owner-marker'
Path(${JSON.stringify(sibling)}).write_text('owner-file-updated')
assert 'NoNewPrivs:\\t1' in Path('/proc/self/status').read_text()
for family in (socket.AF_INET, socket.AF_INET6, socket.AF_UNIX):
    try: socket.socket(family, socket.SOCK_STREAM)
    except PermissionError: pass
    else: raise AssertionError('socket allowed')
try: socket.socketpair()
except PermissionError: pass
else: raise AssertionError('socketpair allowed')
libc = ctypes.CDLL(None, use_errno=True)
for number in (425, 426, 427, 117 if platform.machine() == 'aarch64' else 101, 270 if platform.machine() == 'aarch64' else 310):
    ctypes.set_errno(0)
    assert libc.syscall(number, 0, 0, 0, 0, 0, 0) == -1 and ctypes.get_errno() == errno.EPERM, number
Path('allowed.txt').write_text('scratch only')
print('owner-boundary-process-checks=passed')
`;
  const result = await execute(guard, ["--office-render", "--cwd", scratch, "--", "/usr/local/bin/python3", "-I", "-c", probe], {
    cwd: scratch, timeout: 10_000, env: { PATH: "/usr/local/bin:/usr/bin:/bin", HOME: scratch, TMPDIR: scratch },
  });
  assert.match(result.stdout, /owner-boundary-process-checks=passed/);
  assert.equal(await readFile(sibling, "utf8"), "owner-file-updated");
  assert.equal(await readFile(join(scratch, "allowed.txt"), "utf8"), "scratch only");
  await assert.rejects(execute("python3", ["-I", withoutLandlock, guard, "--cwd", scratch, "--", "/usr/bin/true"], { cwd: scratch, timeout: 10_000 }), error => {
    assert.equal(error.code, 125);
    assert.match(error.stderr, /tugantry_landlock_error:unsupported:Function not implemented/);
    return true;
  });
  const legacyAvailable = await execute(guard, ["--check"]).then(() => true, error => {
    assert.equal(error.code, 125);
    return false;
  });
  if (legacyAvailable) {
    const legacy = await execute(guard, ["--cwd", scratch, "--", "/usr/local/bin/python3", "-I", "-c", "import socket;s=socket.socket();s.close();print('legacy-policy=unchanged')"], { cwd: scratch, timeout: 10_000 });
    assert.match(legacy.stdout, /legacy-policy=unchanged/);
  } else {
    t.diagnostic("legacy Landlock remains unavailable; Office does not change that policy");
  }
  await assert.rejects(execute(guard, ["--office-render", "--cwd", scratch, "--rw", cwd, "--", "/usr/bin/true"]), error => error.code === 125);
});

test("real PDF and previews succeed while Landlock syscalls return ENOSYS", settings, async t => {
  const cwd = await fixture(t);
  await assert.rejects(execute("python3", ["-I", withoutLandlock, guard, "--check"]), error => {
    assert.equal(error.code, 125);
    assert.match(error.stderr, /Function not implemented/);
    return true;
  });
  const response = await execute("python3", ["-I", withoutLandlock, process.execPath, cli, "render", "--input", "中文 课件.pptx", "--output-dir", "without-landlock", "--preview"], {
    cwd, timeout: 123_000, maxBuffer: 128 * 1024,
  });
  const result = JSON.parse(response.stdout);
  assert.equal(result.pages, 5);
  assert.equal(result.previews.length, 5);
  const pdf = await execute("pdftotext", [join(cwd, result.pdf), "-"], { maxBuffer: 64 * 1024 });
  assert.match(pdf.stdout, /SUMMARY_MARKER/);
  assert.doesNotMatch(pdf.stdout, /NOTES_ONLY_MARKER|HIDDEN_SLIDE_MARKER/);
  assert.equal((await readdir(cwd)).some(name => name.startsWith(".office-render-")), false);
  t.diagnostic("landlock=ENOSYS; public-office-python=passed");
});

test("three real renders use separate profiles and complete within the shared memory budget", settings, async t => {
  const cwd = await fixture(t);
  const results = await Promise.all(["parallel-1", "parallel-2", "parallel-3"].map(output => render(cwd, output)));
  assert.equal((await readdir(cwd)).some(name => name.startsWith(".office-render-")), false);
  const memory = {};
  for (const name of ["memory.peak", "memory.events"]) {
    memory[name] = await readFile(`/sys/fs/cgroup/${name}`, "utf8").then(value => value.trim(), () => "unavailable");
  }
  if (memory["memory.events"] !== "unavailable") assert.match(memory["memory.events"], /^oom_kill 0$/mu);
  t.diagnostic(JSON.stringify({ case: "three-concurrent", elapsedMs: results.map(result => result.elapsedMs), ...memory }));
});

test("Office child is killed when its parent disappears without cleanup", settings, async t => {
  const cwd = await fixture(t);
  const scratch = join(cwd, "parent-death");
  await mkdir(scratch);
  const script = "from pathlib import Path;import os,time;Path('child.pid').write_text(str(os.getpid()));time.sleep(60)";
  const parameters = ["--office-render", "--cwd", scratch, "--", "/usr/local/bin/python3", "-I", "-c", script];
  const driver = `const {spawn}=require('node:child_process');const child=spawn(${JSON.stringify(guard)},${JSON.stringify(parameters)},{detached:true,stdio:'ignore',env:{PATH:'/usr/local/bin:/usr/bin:/bin'}});child.on('error',()=>process.exit(2));setInterval(()=>{},1000);`;
  const parent = spawn(process.execPath, ["-e", driver], { cwd, stdio: "ignore" });
  let pid;
  t.after(() => {
    if (parent.exitCode === null) parent.kill("SIGKILL");
    if (pid) { try { process.kill(-pid, "SIGKILL"); } catch {} }
  });
  const ready = Date.now() + 5000;
  while (!pid && Date.now() < ready) {
    pid = await readFile(join(scratch, "child.pid"), "utf8").then(Number, () => null);
    if (!pid) await new Promise(resolve => setTimeout(resolve, 20));
  }
  assert.ok(pid, "guarded child did not start");
  const exited = new Promise(resolve => parent.once("exit", resolve));
  parent.kill("SIGKILL");
  await exited;
  const deadline = Date.now() + 3000;
  let alive = true;
  while (alive && Date.now() < deadline) {
    try { process.kill(pid, 0); } catch (error) { if (error.code === "ESRCH") alive = false; else throw error; }
    if (alive) await new Promise(resolve => setTimeout(resolve, 20));
  }
  assert.equal(alive, false, "parent death left the Office child running");
});
