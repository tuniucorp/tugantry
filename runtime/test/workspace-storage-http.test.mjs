import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { chmod, mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath, pathToFileURL } from "node:url";

const bridgePath = fileURLToPath(new URL("../bridge.mjs", import.meta.url));

const bridgeToken = "test-workspace-storage-http-token-123456";
const principal = "1234567890abcdef";

async function request(port, method, path, { headers = {}, body } = {}) {
  const response = await fetch(`http://127.0.0.1:${port}${path}`, {
    method,
    headers: {
      authorization: `Bearer ${bridgeToken}`,
      "x-tugantry-principal": principal,
      "x-tugantry-domain-username": "zhouqinqin",
      ...(body !== undefined ? { "content-type": "application/json" } : {}),
      ...headers,
    },
    ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
  });
  return { status: response.status, body: await response.json().catch(() => null) };
}

test("real Runtime bridge HTTP flow enforces 507 workspace_disk_full on writes while keeping files/prepare and cleanup unlocked at 0 bytes free", { timeout: 25000 }, async (t) => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-disk-full-e2e-"));
  const workspace = join(root, "workspace");
  const flagFile = join(root, "simulate-full.flag");
  const preloadFile = join(root, "statfs-preload.mjs");
  const home = join(root, "home");
  await mkdir(home, { recursive: true });
  await mkdir(workspace, { recursive: true });
  await mkdir(join(workspace, ".tugantry", "dev", "go-build"), { recursive: true });
  await writeFile(join(workspace, ".tugantry", "dev", "go-build", "cache.bin"), Buffer.alloc(64 * 1024));
  await mkdir(join(workspace, ".agents", "skills", "demo-skill"), { recursive: true });
  await writeFile(join(workspace, ".agents", "skills", "demo-skill", "SKILL.md"), "---\nname: demo-skill\ndescription: demo\n---\n");

  // Preload toggles fs/promises.statfs to report 0 free blocks when flagFile exists.
  await writeFile(preloadFile, `
import { existsSync } from "node:fs";
import fsPromises from "node:fs/promises";
const originalStatfs = fsPromises.statfs;
fsPromises.statfs = async (path, ...rest) => {
  if (existsSync(${JSON.stringify(flagFile)})) {
    return { bsize: 4096, blocks: 2554693, bfree: 0, bavail: 0, files: 655360, ffree: 600000 };
  }
  return originalStatfs(path, ...rest);
};
`);

  let output = "";
  const child = spawn(process.execPath, ["--import", pathToFileURL(preloadFile).href, bridgePath], {
    cwd: root,
    env: {
      ...process.env,
      HOME: home,
      PORT: "0",
      BRIDGE_TOKEN: bridgeToken,
      RESOURCE_KEY: principal,
      PI_WORKSPACE: workspace,
      TUGANTRY_RUNTIME_ENGINE: "pi",
      TUGANTRY_MODEL_PROVIDER: "litellm",
      TUGANTRY_MODEL_ID: "deepseek-flash",
      TUGANTRY_LITELLM_MODELS: "deepseek-flash",
      TUGANTRY_LITELLM_BASE_URL: "https://litellm.example/v1",
      TUGANTRY_LITELLM_API_KEY: "test-model-key",
      TUGANTRY_WORKSPACE_FS_AUTHORITATIVE: "1",
    },
    stdio: ["ignore", "pipe", "pipe"],
  });

  let port = 0;
  let readyResolve;
  const ready = new Promise((resolve) => { readyResolve = resolve; });
  const onData = (chunk) => {
    const text = chunk.toString("utf8");
    output += text;
    for (const line of text.split("\n")) {
      try {
        const parsed = JSON.parse(line);
        if (parsed.event === "supervisor_listening" && Number.isInteger(parsed.port)) {
          port = parsed.port;
          readyResolve(port);
        }
      } catch {}
    }
  };
  child.stdout.on("data", onData);
  child.stderr.on("data", onData);

  t.after(async () => {
    if (child.exitCode === null) {
      child.kill("SIGTERM");
      await Promise.race([new Promise((r) => child.once("close", r)), delay(3000)]);
      if (child.exitCode === null) child.kill("SIGKILL");
    }
    await chmod(join(workspace, ".tugantry", "projects"), 0o755).catch(() => {});
    await rm(root, { recursive: true, force: true });
  });

  await Promise.race([
    ready,
    new Promise((_, reject) => child.once("close", () => reject(new Error(`Runtime exited early:\n${output}`)))),
    delay(10000).then(() => { throw new Error(`Runtime timed out:\n${output}`); }),
  ]);

  // 1. Create a project and prepare its file browser alias while disk has free space.
  const created = await request(port, "POST", "/v1/navigation/projects", { body: { name: "满盘自救测试" } });
  assert.equal(created.status, 201, JSON.stringify(created));
  const project = created.body;
  const task = project.tasks[0];

  const prepBefore = await request(port, "POST", `/v1/projects/${project.key}/files/prepare`, { body: { projectId: project.id } });
  assert.equal(prepBefore.status, 200, JSON.stringify(prepBefore));

  // 2. Flip disk to 0 bytes free and lock bare git repo read-only.
  const repoGit = join(workspace, ".tugantry", "projects", project.key, "repo.git");
  await chmod(repoGit, 0o555);
  await writeFile(flagFile, "full");
  try {
    // 2a. Fast O(1) storage summary reports full / 0 available.
    const summary = await request(port, "GET", "/v1/workspace/storage-summary");
    assert.equal(summary.status, 200);
    assert.equal(summary.body.available, true);
    assert.equal(summary.body.availableBytes, 0);
    assert.equal(summary.body.level, "full");

    // 2b. files/prepare stays UNLOCKED (returns 200) with zero disk writes.
    const prepFull = await request(port, "POST", `/v1/projects/${project.key}/files/prepare`, { body: { projectId: project.id } });
    assert.equal(prepFull.status, 200, JSON.stringify(prepFull));

    // 2c. Starting a Turn fails fast with HTTP 507 workspace_disk_full.
    const turnFull = await request(port, "POST", `/v1/projects/${project.key}/tasks/${task.key}/turns`, {
      headers: {
        "x-tugantry-legacy-task-id": task.id,
        "x-trace-id": "a".repeat(32),
      },
      body: {
        principal,
        actor: principal,
        actorUsername: "zhouqinqin",
        message: "测试满盘",
        runId: "b".repeat(32),
        traceId: "a".repeat(32),
      },
    });
    assert.equal(turnFull.status, 507, JSON.stringify(turnFull));
    assert.equal(turnFull.body?.error, "workspace_disk_full");

    // 2d. Attachment upload fails fast with HTTP 507 workspace_disk_full.
    const attachFull = await request(port, "POST", `/v1/projects/${project.key}/tasks/${task.key}/attachments`, {
      headers: { "x-tugantry-legacy-task-id": task.id },
      body: { name: "a.txt", mimeType: "text/plain", data: Buffer.from("hello").toString("base64") },
    });
    assert.equal(attachFull.status, 507, JSON.stringify(attachFull));
    assert.equal(attachFull.body?.error, "workspace_disk_full");

    // 2e. Workspace usage and development cache cleanup stay UNLOCKED.
    const usage = await request(port, "GET", "/v1/workspace/usage");
    assert.equal(usage.status, 200);
    assert.equal(usage.body.level, "full");
    assert.ok(usage.body.skillsBytes > 0);
    assert.ok(usage.body.developmentCacheBytes > 0);
    assert.ok(Array.isArray(usage.body.projects) && usage.body.projects.some((p) => p.key === project.key && p.name === "满盘自救测试"));

    const cleared = await request(port, "POST", "/v1/workspace/development-cache/clear");
    assert.equal(cleared.status, 200, JSON.stringify(cleared));
    assert.equal(cleared.body.developmentCacheBytes, 0);
  } finally {
    await chmod(repoGit, 0o755).catch(() => {});
    await rm(flagFile, { force: true }).catch(() => {});
  }

  // 3. Verify structured failure log recorded controlled system_error_code and did not leak secrets.
  const failureLogs = output.split("\n").flatMap((line) => {
    try { return [JSON.parse(line)]; } catch { return []; }
  }).filter((record) => record.event === "supervisor_request_failed");
  assert.ok(failureLogs.length >= 2, `expected failure logs, got ${failureLogs.length}`);
  for (const record of failureLogs) {
    assert.equal(record.error_code, "workspace_disk_full");
    assert.equal(record.system_error_code, "ENOSPC");
  }
  assert.ok(!output.includes(bridgeToken));
  assert.ok(!output.includes("test-model-key"));
});
