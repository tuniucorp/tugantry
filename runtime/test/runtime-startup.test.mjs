import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { access, mkdtemp, rm, writeFile } from "node:fs/promises";
import { request } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import test from "node:test";
import { readSupervisorPort } from "./helpers/supervisor-port.mjs";

async function fixture(t, mode, engine = "pi") {
  const root = await mkdtemp(join(tmpdir(), "tugantry-startup-"));
  let output = "";
  const child = spawn(process.execPath, ["--import", new URL("./helpers/runtime-startup-preload.mjs", import.meta.url).pathname, new URL("../bridge.mjs", import.meta.url).pathname], {
    cwd: root, env: { HOME: root, TMPDIR: root, PORT: "0", BRIDGE_TOKEN: "startup-test-bridge-token-long-enough", RESOURCE_KEY: "startup-test-owner",
      PI_WORKSPACE: join(root, "workspace"), PI_SESSION_DIR: join(root, "sessions"), TUGANTRY_RUNTIME_ENGINE: engine,
      TUGANTRY_MODEL_PROVIDER: "litellm", TUGANTRY_MODEL_ID: "deepseek-flash", TUGANTRY_LITELLM_MODELS: "deepseek-flash",
      TUGANTRY_LITELLM_BASE_URL: "https://litellm.example/v1", TUGANTRY_LITELLM_API_KEY: "startup-test-key",
      TUGANTRY_LITELLM_CODEX_API_KEY: "startup-codex-test-key", OTEL_SDK_DISABLED: "true",
      RUNTIME_STARTUP_MODE: mode, RUNTIME_STARTUP_MARKER: join(root, "loaded"), RUNTIME_STARTUP_RELEASE: join(root, "release"),
    }, stdio: ["ignore", "pipe", "pipe"],
  });
  for (const stream of [child.stdout, child.stderr]) stream.on("data", data => { output += data; });
  const closed = new Promise(resolve => child.once("close", (code, signal) => resolve({ code, signal })));
  t.after(async () => {
    if (child.exitCode === null && child.signalCode === null) child.kill("SIGTERM");
    if (!await Promise.race([closed, delay(2000, null, { ref: false })])) { child.kill("SIGKILL"); await closed; }
    await rm(root, { recursive: true, force: true });
  });
  async function waitFor(check) {
    const deadline = Date.now() + 15000;
    while (!await check()) {
      assert.equal(child.exitCode, null, output);
      assert.ok(Date.now() < deadline, output);
      await delay(20);
    }
  }
  return { root, child, closed, waitFor, output: () => output, records: () => output.split("\n").flatMap(line => { try { return [JSON.parse(line)]; } catch { return []; } }) };
}

function ready(port) {
  return new Promise((resolve, reject) => {
    const req = request({ hostname: "127.0.0.1", port, path: "/readyz" }, res => {
      let data = ""; res.on("data", chunk => { data += chunk; }); res.on("end", () => resolve({ status: res.statusCode, body: JSON.parse(data) }));
    });
    req.on("error", reject); req.end();
  });
}

test("Pi cannot advertise readiness until its SDK import has completed; startup creates no Session", { timeout: 20000 }, async t => {
  const f = await fixture(t, "held");
  await f.waitFor(async () => { try { await access(join(f.root, "loaded")); return true; } catch { return false; } });
  await delay(150);
  assert.equal(readSupervisorPort(f.output()), undefined);
  await writeFile(join(f.root, "release"), "ready");
  await f.waitFor(() => readSupervisorPort(f.output()) !== undefined);
  const r = await ready(readSupervisorPort(f.output()));
  assert.equal(r.status, 200);
  assert.equal(r.body.restoreProtocolVersion, 1);
  assert.equal(r.body.emptyInitializationVersion, 1);
  assert.equal(r.body.active, 0);
  assert.equal(r.body.queued, 0);
  assert.ok(f.records().findIndex(r => r.event === "runtime_operation_finished" && r.phase === "engine_load") < f.records().findIndex(r => r.event === "supervisor_listening"));
  await assert.rejects(access(join(f.root, "sessions")), e => e.code === "ENOENT");
  await assert.rejects(access(join(f.root, "workspace")), e => e.code === "ENOENT");
});

test("Pi import failure exits before readiness and does not export the original exception", { timeout: 20000 }, async t => {
  const f = await fixture(t, "failure");
  const result = await Promise.race([f.closed, delay(15000, null, { ref: false })]);
  assert.deepEqual(result, { code: 1, signal: null });
  assert.equal(readSupervisorPort(f.output()), undefined);
  assert.ok(f.records().some(r => r.event === "runtime_engine_load_failed"));
  assert.doesNotMatch(f.output(), /startup-private-error-do-not-log|startup-test-key/);
});

test("Codex startup does not import the Pi SDK", { timeout: 20000 }, async t => {
  const f = await fixture(t, "must-not-load", "codex");
  await f.waitFor(() => readSupervisorPort(f.output()) !== undefined);
  const r = await ready(readSupervisorPort(f.output()));
  assert.equal(r.status, 200);
  assert.equal(r.body.engine, "codex");
  await assert.rejects(access(join(f.root, "loaded")), e => e.code === "ENOENT");
});
