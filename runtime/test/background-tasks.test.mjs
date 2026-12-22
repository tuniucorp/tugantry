import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { BackgroundTaskManager, sanitizeBackgroundEnv } from "../background-tasks.mjs";

const execFileAsync = promisify(execFile);
const cliPath = fileURLToPath(new URL("../background-task-cli.mjs", import.meta.url));

function makeTempDir(t) {
  const dir = mkdtempSync(join(tmpdir(), "tugantry-bg-test-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return dir;
}

function waitFor(predicate, timeoutMs = 5000, intervalMs = 25) {
  return new Promise((resolve, reject) => {
    const start = Date.now();
    const check = () => {
      if (predicate()) return resolve();
      if (Date.now() - start > timeoutMs) return reject(new Error("waitFor timed out"));
      setTimeout(check, intervalMs);
    };
    check();
  });
}

test("sanitizeBackgroundEnv strips platform tokens and secrets while keeping standard vars", () => {
  const clean = sanitizeBackgroundEnv({
    PATH: "/usr/bin:/bin",
    HOME: "/home/node",
    BRIDGE_TOKEN: "secret-bridge",
    TUGANTRY_TASK_ADMIN_TOKEN: "secret-admin",
    TUGANTRY_MODEL_API_KEY: "secret-model",
    OPENAI_API_KEY: "sk-secret",
    MCP_TOKEN: "secret-mcp",
    SERVICE_TOKEN: "secret-service",
    CUSTOM_API_KEY: "secret-custom",
    CUSTOM_SECRET: "secret-2",
    LANG: "en_US.UTF-8",
  });
  assert.equal(clean.PATH, "/usr/bin:/bin");
  assert.equal(clean.HOME, "/home/node");
  assert.equal(clean.LANG, "en_US.UTF-8");
  for (const forbidden of [
    "BRIDGE_TOKEN",
    "TUGANTRY_TASK_ADMIN_TOKEN",
    "TUGANTRY_MODEL_API_KEY",
    "OPENAI_API_KEY",
    "MCP_TOKEN",
    "SERVICE_TOKEN",
    "CUSTOM_API_KEY",
    "CUSTOM_SECRET",
  ]) {
    assert.equal(clean[forbidden], undefined, `expected ${forbidden} to be stripped`);
  }
});

test("BackgroundTaskManager runs command, captures output tail, emits exit event, and isolates scopes", async (t) => {
  const cwd = makeTempDir(t);
  const events = [];
  const manager = new BackgroundTaskManager({
    minTimeoutMs: 500,
    minNotifyMs: 100,
    maxOutputBytes: 1024,
    onEvent: (event) => events.push(event),
  });
  t.after(() => manager.killAll());

  const started = manager.start({
    principal: "owner-a",
    taskId: "task-1",
    cwd,
    label: "echo-job",
    command: "printf 'line1\\nline2\\n'",
  });
  assert.equal(started.status, "running");
  assert.match(started.id, /^bg_[a-f0-9]{12}$/);

  await waitFor(() => events.length === 1);
  assert.equal(events[0].backgroundTaskId, started.id);
  assert.equal(events[0].backgroundEventKind, "exited");
  assert.equal(events[0].backgroundEventSeq, 1);
  assert.equal(events[0].backgroundStatus, "completed");
  assert.equal(events[0].backgroundExitCode, 0);
  assert.match(events[0].backgroundOutputTail, /line2/);

  const detail = manager.status("owner-a", "task-1", started.id, { cwd });
  assert.equal(detail.status, "completed");
  assert.match(detail.outputTail, /line1/);

  // Scope isolation: another task cannot read this background task.
  assert.throws(() => manager.status("owner-a", "task-2", started.id), /background_task_not_found/);

  // Output ring buffer keeps tail under maxOutputBytes.
  const noisy = manager.start({
    principal: "owner-a",
    taskId: "task-1",
    cwd,
    command: "python3 -c \"print('A' * 3000 + 'TAIL_MARKER')\" 2>/dev/null || node -e \"console.log('A'.repeat(3000) + 'TAIL_MARKER')\"",
  });
  await waitFor(() => events.length === 2);
  const noisyStatus = manager.status("owner-a", "task-1", noisy.id, { cwd });
  assert.equal(noisyStatus.outputTruncated, true);
  assert.match(noisyStatus.outputTail, /TAIL_MARKER/);
  assert.ok(Buffer.byteLength(noisyStatus.outputTail, "utf8") <= 1024);
});

test("BackgroundTaskManager supports sendInput, owner policy rejection, concurrency caps, and silent kill", async (t) => {
  const cwd = makeTempDir(t);
  const events = [];
  const idleCalls = [];
  const manager = new BackgroundTaskManager({
    maxRunningPerTask: 1,
    maxRunningPerPod: 2,
    minTimeoutMs: 500,
    killGraceMs: 200,
    onEvent: (event) => events.push(event),
    onIdle: (payload) => idleCalls.push(payload),
  });
  t.after(() => manager.killAll());

  assert.throws(
    () => manager.start({ principal: "owner-a", taskId: "task-1", cwd, command: "dws auth login" }),
    /dingtalk_auth_managed_by_tugantry/,
  );

  // Interactive stdin echo task.
  const interactive = manager.start({
    principal: "owner-a",
    taskId: "task-1",
    cwd,
    command: "read -r line && printf 'GOT:%s\\n' \"$line\"",
  });
  assert.equal(manager.runningCount(), 1);

  // Exceeding per-task limit rejects cleanly.
  assert.throws(
    () => manager.start({ principal: "owner-a", taskId: "task-1", cwd, command: "sleep 5" }),
    /background_task_limit_reached/,
  );

  manager.sendInput("owner-a", "task-1", interactive.id, "hello-world\n");
  await waitFor(() => events.length === 1);
  assert.match(events[0].backgroundOutputTail, /GOT:hello-world/);

  // Killing a running process suppresses wakeup events.
  const sleeper = manager.start({
    principal: "owner-a",
    taskId: "task-1",
    cwd,
    command: "sleep 30",
  });
  const killRes = manager.kill("owner-a", "task-1", sleeper.id);
  assert.equal(killRes.ok, true);
  await waitFor(() => manager.status("owner-a", "task-1", sleeper.id).status === "killed");
  await new Promise((r) => setTimeout(r, 150));
  assert.equal(events.length, 1, "explicit kill must not emit a reactive wakeup event");
  assert.equal(idleCalls.length, 1);
  assert.deepEqual(idleCalls[0], { principal: "owner-a", taskId: "task-1" });
});

test("BackgroundTaskManager emits still_running and timed_out events and detects Pod restart", async (t) => {
  const cwd = makeTempDir(t);
  const events = [];
  const manager = new BackgroundTaskManager({
    bootId: "boot-old",
    minTimeoutMs: 200,
    minNotifyMs: 80,
    killGraceMs: 150,
    onEvent: (event) => events.push(event),
  });
  t.after(() => manager.killAll());

  const slow = manager.start({
    principal: "owner-a",
    taskId: "task-1",
    cwd,
    label: "slow-job",
    command: "sleep 10",
    timeoutSeconds: 0.4,
    notifyAfterSeconds: 0.1,
  });

  await waitFor(() => events.length >= 2);
  assert.equal(events[0].backgroundTaskId, slow.id);
  assert.equal(events[0].backgroundEventKind, "still_running");
  assert.equal(events[0].backgroundEventSeq, 1);
  assert.equal(events[1].backgroundEventKind, "timed_out");
  assert.equal(events[1].backgroundEventSeq, 2);
  assert.equal(events[1].backgroundStatus, "timed_out");

  // Simulate Pod restart while a task was marked running on disk.
  writeFileSync(
    join(cwd, ".tugantry-bg-tasks.json"),
    JSON.stringify({
      bootId: "boot-old",
      tasks: [
        {
          id: "bg_stale000001",
          label: "interrupted-build",
          commandPreview: "npm run build",
          status: "running",
          startedAt: new Date().toISOString(),
        },
      ],
    }),
  );
  const restarted = new BackgroundTaskManager({ bootId: "boot-new" });
  const listed = restarted.list("owner-a", "task-1", cwd);
  assert.equal(listed.length, 1);
  assert.equal(listed[0].id, "bg_stale000001");
  assert.equal(listed[0].status, "interrupted_by_pod_restart");
});

test("background-task CLI handles --version, rejects prototype flags cleanly, and calls broker", async (t) => {
  const { stdout: versionOut } = await execFileAsync(process.execPath, [cliPath, "--version"]);
  assert.match(versionOut, /background-task version 1\.0\.0/);

  for (const badArgs of [["run", "--constructor", "1"], ["list", "--__proto__", "1"], ["schedule", "--toString", "1"]]) {
    let code = 0;
    let stderr = "";
    try {
      await execFileAsync(process.execPath, [cliPath, ...badArgs], { timeout: 5000 });
    } catch (err) {
      code = typeof err.code === "number" ? err.code : 1;
      stderr = err.stderr || "";
    }
    assert.notEqual(code, 0);
    assert.doesNotMatch(stderr, /TypeError:|at Object\.|at async /i);
  }

  let received = null;
  const server = createServer((req, res) => {
    let data = "";
    req.on("data", (chunk) => { data += chunk; });
    req.on("end", () => {
      received = JSON.parse(data);
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ ok: true, timer: { id: "timer123" } }));
    });
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  t.after(() => server.close());
  const { port } = server.address();

  const { stdout } = await execFileAsync(
    process.execPath,
    [cliPath, "schedule", "--delay", "60", "--prompt", "check build", "--cancel-on", "user_message"],
    {
      env: {
        ...process.env,
        TUGANTRY_BACKGROUND_TASK_BROKER_URL: `http://127.0.0.1:${port}/internal/v1/integrations/background-task/agent`,
      },
      timeout: 5000,
    },
  );
  assert.equal(received.action, "schedule");
  assert.equal(received.delaySeconds, 60);
  assert.equal(received.prompt, "check build");
  assert.equal(received.cancelOnEvent, "user_message");
  assert.match(stdout, /timer123/);
});
