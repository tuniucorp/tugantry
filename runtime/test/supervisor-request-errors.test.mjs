import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { request } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import test from "node:test";
import { readSupervisorPort } from "./helpers/supervisor-port.mjs";

const bridgeToken = "test-only-bridge-token-do-not-log";
const modelKey = "test-only-model-key-do-not-log";

function get(port, path, headers = {}) {
  return new Promise((resolve, reject) => {
    const req = request({ hostname: "127.0.0.1", port, path, headers, agent: false }, res => {
      let body = "";
      res.setEncoding("utf8");
      res.on("data", chunk => { body += chunk; });
      res.on("error", reject);
      res.on("end", () => {
        try { resolve({ status: res.statusCode, body: JSON.parse(body) }); }
        catch (error) { reject(error); }
      });
    });
    req.setTimeout(3000, () => req.destroy(new Error("test_request_timeout")));
    req.on("error", reject);
    req.end();
  });
}

async function startRuntime(t, engine) {
  const directory = await mkdtemp(join(tmpdir(), "tugantry-request-error-"));
  let stop = async () => {};
  t.after(async () => {
    await stop();
    await rm(directory, { recursive: true, force: true });
  });
  const child = spawn(process.execPath, [new URL("../bridge.mjs", import.meta.url).pathname], {
    cwd: directory,
    env: {
      HOME: directory,
      TMPDIR: directory,
      PORT: "0",
      BRIDGE_TOKEN: bridgeToken,
      RESOURCE_KEY: "*",
      TUGANTRY_RUNTIME_ENGINE: engine,
      TUGANTRY_MODEL_PROVIDER: "litellm",
      TUGANTRY_MODEL_ID: "deepseek-flash",
      TUGANTRY_LITELLM_BASE_URL: "https://litellm.example/v1",
      TUGANTRY_LITELLM_MODELS: "deepseek-flash",
      TUGANTRY_LITELLM_API_KEY: modelKey,
      TUGANTRY_LITELLM_CODEX_API_KEY: modelKey,
      TUGANTRY_STORAGE_RESTORE_REQUIRED: "0",
      PI_WORKSPACE: directory,
      PI_SESSION_DIR: join(directory, "sessions"),
      OTEL_SDK_DISABLED: "true",
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  let output = "";
  let announceListening;
  const listening = new Promise(resolve => { announceListening = resolve; });
  const capture = chunk => {
    output = (output + chunk.toString()).slice(-65536);
    const port = readSupervisorPort(output);
    if (port !== undefined) announceListening(port);
  };
  child.stdout.on("data", capture);
  child.stderr.on("data", capture);
  let spawnError;
  child.on("error", error => { spawnError = error; });
  const closed = new Promise(resolve => child.once("close", (code, signal) => resolve({ code, signal })));
  let stopping;
  stop = () => stopping ||= (async () => {
    if (child.exitCode === null && child.signalCode === null) child.kill("SIGTERM");
    const result = await Promise.race([closed, delay(5000, null, { ref: false })]);
    if (result) return result;
    child.kill("SIGKILL");
    return closed;
  })();
  const port = await Promise.race([
    listening,
    closed.then(() => { throw new Error(`Runtime exited before listening: ${spawnError || output}`); }),
    delay(10000, undefined, { ref: false }).then(() => { throw new Error(`Runtime startup timed out: ${output}`); }),
  ]);
  return { child, port, stop, output: () => output };
}

for (const engine of ["pi", "codex"]) {
  test(`${engine}: public request errors return safely without terminating the Runtime`, { timeout: 25000 }, async t => {
    const runtime = await startRuntime(t, engine);
    assert.equal((await get(runtime.port, "/readyz")).status, 200);
    assert.deepEqual(await get(runtime.port, "/v1/workspace/usage"), { status: 401, body: { error: "unauthorized" } });
    for (let index = 0; index < 3; index++) {
      const traceID = String(index + 1).padStart(32, "0");
      let response;
      try {
        response = await get(runtime.port, "/v1/workspace/usage?detail=private-test-query", {
          authorization: `Bearer ${bridgeToken}`,
          "x-tugantry-principal": "short",
          "x-tugantry-domain-username": "runtime-test",
          "x-trace-id": traceID,
        });
      } catch (error) {
        throw new Error(`Public request failed: ${error.message}\n${runtime.output()}`, { cause: error });
      }
      assert.deepEqual(response, { status: 400, body: { error: "invalid_request" } });
      assert.equal(runtime.child.exitCode, null);
      const health = await get(runtime.port, "/healthz");
      assert.equal(health.status, 200);
      assert.equal(health.body.engine, engine);
      const ready = await get(runtime.port, "/readyz");
      assert.equal(ready.status, 200);
      assert.equal(ready.body.engine, engine);
      assert.equal(ready.body.active, 0);
      assert.equal(ready.body.queued, 0);
      assert.equal(ready.body.restoreActivated, true);
    }
    assert.deepEqual(await runtime.stop(), { code: 0, signal: null });
    const records = runtime.output().split("\n").flatMap(line => {
      try { return [JSON.parse(line)]; } catch { return []; }
    }).filter(record => record.event === "supervisor_request_failed");
    assert.equal(records.length, 3);
    for (const [index, record] of records.entries()) {
      assert.equal(record.error_type, "Error");
      assert.equal(record.error_code, "invalid_request");
      assert.equal(record.method, "GET");
      assert.equal(record.path, "/v1/workspace/usage");
      assert.equal(record.trace_id, String(index + 1).padStart(32, "0"));
      assert.equal(record.username, "runtime-test");
    }
    for (const excluded of [bridgeToken, modelKey, "private-test-query", "invalid_principal", "ReferenceError"]) {
      assert.ok(!runtime.output().includes(excluded), `Runtime output must not include ${excluded}`);
    }
  });
}
