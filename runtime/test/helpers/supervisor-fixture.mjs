import { spawn } from "node:child_process";
import { mkdtemp, realpath, rm } from "node:fs/promises";
import { request } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { readSupervisorPort } from "./supervisor-port.mjs";

export const privateMarker = "diagnostics-private-fixture-do-not-log";
export const principal = "diagnostics-test-owner";
const bridgeToken = "diagnostics-test-bridge-key";

export async function startSupervisor(t, scenario, extraEnvironment = {}) {
  const root = await realpath(await mkdtemp(join(tmpdir(), "tugantry-supervisor-turn-")));
  const child = spawn(process.execPath, [
    "--import", new URL("./supervisor-preload.mjs", import.meta.url).pathname,
    new URL("../../bridge.mjs", import.meta.url).pathname,
  ], {
    cwd: root,
    env: {
      HOME: root, TMPDIR: root, PORT: "0", BRIDGE_TOKEN: bridgeToken,
      RESOURCE_KEY: principal, PI_WORKSPACE: root, PI_SESSION_DIR: join(root, "sessions"),
      TUGANTRY_RUNTIME_ENGINE: "pi", TUGANTRY_MODEL_PROVIDER: "litellm",
      TUGANTRY_MODEL_ID: "deepseek-flash", TUGANTRY_LITELLM_MODELS: "deepseek-flash",
      TUGANTRY_LITELLM_BASE_URL: "https://litellm.example/v1",
      TUGANTRY_LITELLM_API_KEY: "diagnostics-test-model-key",
      TUGANTRY_STORAGE_RESTORE_REQUIRED: "0", OTEL_SDK_DISABLED: "true",
      TUGANTRY_TEST_SCENARIO: scenario, ...extraEnvironment,
    }, stdio: ["ignore", "pipe", "pipe"],
  });
  let output = "";
  const capture = chunk => { output = (output + chunk.toString()).slice(-1048576); };
  child.stdout.on("data", capture);
  child.stderr.on("data", capture);
  const closed = new Promise(resolve => child.once("close", (code, signal) => resolve({ code, signal })));
  let stopping;
  const stop = () => stopping ||= (async () => {
    if (child.exitCode === null && child.signalCode === null) child.kill("SIGTERM");
    const result = await Promise.race([closed, delay(5000, null, { ref: false })]);
    if (result) return result;
    child.kill("SIGKILL");
    return closed;
  })();
  t.after(async () => { await stop(); await rm(root, { recursive: true, force: true }); });
  const records = () => output.split("\n").flatMap(line => {
    try { return [JSON.parse(line)]; } catch { return []; }
  });
  async function waitFor(predicate, timeout = 30000) {
    const until = Date.now() + timeout;
    while (!(await predicate())) {
      if (child.exitCode !== null || Date.now() >= until) throw new Error(`Supervisor fixture did not reach expected state: ${output}`);
      await delay(20);
    }
  }
  await waitFor(() => readSupervisorPort(output) !== undefined);
  const port = readSupervisorPort(output);
  const api = (path, { method = "GET", body, headers = {} } = {}) => new Promise((resolve, reject) => {
    const req = request({ hostname: "127.0.0.1", port, path, method, agent: false, headers: {
      authorization: `Bearer ${bridgeToken}`, "content-type": "application/json",
      "x-tugantry-principal": principal, "x-tugantry-domain-username": "runtime-test", ...headers,
    } }, res => {
      let text = "";
      res.setEncoding("utf8");
      res.on("data", chunk => { text += chunk; });
      res.on("error", error => reject(new Error(`${error.message}\n${output}`, { cause: error })));
      res.on("end", () => {
        try {
          const body = res.headers["content-type"]?.includes("ndjson")
            ? text.trim().split("\n").filter(Boolean).map(line => JSON.parse(line)) : JSON.parse(text);
          resolve({ status: res.statusCode, body });
        } catch (error) { reject(error); }
      });
    });
    req.setTimeout(15000, () => req.destroy(new Error(`fixture request timeout: ${output}`)));
    req.on("error", error => reject(new Error(`${error.message}\n${output}`, { cause: error })));
    req.end(body === undefined ? undefined : JSON.stringify(body));
  });
  const start = (runId, taskKey = "abcd", message = privateMarker) => api(`/v1/tasks/${taskKey}/turns`, {
    method: "POST", body: { principal, actor: principal, message, runId, traceId: runId },
  });
  const events = (runId, taskKey = "abcd", after = 0) => api(`/v1/tasks/${taskKey}/turns/${runId}/events?after=${after}`);
  const abort = (runId, taskKey = "abcd") => api(`/v1/tasks/${taskKey}/abort`, { method: "POST", headers: { "x-tugantry-run-id": runId } });
  return { root, port, child, api, start, events, abort, records, waitFor, stop, output: () => output };
}
