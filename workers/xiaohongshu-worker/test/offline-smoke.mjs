// 本地 Docker 验证，不访问小红书、不使用真实身份、不修改部署配置。
// node xiaohongshu-worker/test/offline-smoke.mjs <本地镜像> <vat|standard|legacy-vat> [轮数]
import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { randomBytes } from "node:crypto";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

const execute = promisify(execFile);
const [image, profile = "vat", countText = "10", scenario = "success"] = process.argv.slice(2);
if (!image?.startsWith("tugantry/xiaohongshu-worker:") || !["vat", "standard", "legacy-vat"].includes(profile)) throw new Error("only a local Xiaohongshu test image and fixed profile are allowed");
const memoryLimit = profile === "legacy-vat" ? "512m" : "1g";
const cpuLimit = profile === "standard" ? "2" : "0.4";
const count = Number(countText);
if (!Number.isInteger(count) || count < 1 || count > 10) throw new Error("rounds must be between 1 and 10");
if (!["success", "failure", "mixed"].includes(scenario)) throw new Error("unsupported offline scenario");
const mixedScenarios = ["success", "failure", "verification461", "verification471", "signature400", "signature200", "businessfailure", "invalidresponse", "cookieincomplete", "success"];
const failureCodes = { failure: "upstream_api_error", verification461: "verification_required", verification471: "verification_required", signature400: "signature_verification_failed", signature200: "signature_verification_failed", businessfailure: "upstream_api_error", invalidresponse: "upstream_response_invalid", cookieincomplete: "cookie_incomplete" };
const token = randomBytes(32).toString("hex");
const fakeBundle = Buffer.from(JSON.stringify({ a1: "offline-a1", web_session: "offline-session", saved_at: 1 })).toString("base64");
const docker = async (args) => (await execute("docker", args, { maxBuffer: 2 * 1024 * 1024, timeout: 60_000 })).stdout;
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const name = `tugantry-xhs-offline-${profile}-${Date.now()}`;
let id;
let latestMemory;
let containerState;
const memory = async () => {
  const output = await docker(["exec", id, "cat", "/sys/fs/cgroup/memory.current", "/sys/fs/cgroup/memory.peak", "/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory.events"]);
  const lines = output.trim().split("\n");
  return { current: Number(lines[0]), peak: Number(lines[1]), limit: Number(lines[2]), ...Object.fromEntries(lines.slice(3).map((line) => { const [key, value] = line.split(" "); return [key, Number(value)]; })) };
};
const request = async (path, body) => {
  const output = await docker(["exec", id, "curl", "-sS", "--max-time", "40", "-w", "\n%{http_code}", "-H", `Authorization: Bearer ${token}`, "-H", "Content-Type: application/json", "--data", JSON.stringify(body), `http://127.0.0.1:8795${path}`]);
  const index = output.lastIndexOf("\n");
  return { status: Number(output.slice(index + 1)), body: JSON.parse(output.slice(0, index)) };
};
try {
  id = (await docker([
    "run", "-d", "--name", name, "--network", "none", "--memory", memoryLimit, "--memory-swap", memoryLimit,
    "--cpus", cpuLimit, "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
    // Kubernetes emptyDir has no medium: Memory. Use a fresh anonymous disk
    // volume, and check its size, rather than charging a tmpfs to container RAM.
    "--mount", "type=volume,destination=/tmp", "--user", "10001:10001",
    "--mount", `type=bind,source=${fileURLToPath(new URL("./offline-auth.py", import.meta.url))},target=/offline-auth-${scenario}.py,readonly`,
    "-e", `XIAOHONGSHU_WORKER_TOKEN=${token}`, "-e", `XHS_AUTH_ADAPTER=/offline-auth-${scenario}.py`, image,
  ])).trim();
  if (!/^[a-f0-9]{64}$/.test(id)) throw new Error("invalid test container id");
  await sleep(800);
  const initialMemory = await memory();
  const observations = [];
  for (let round = 1; round <= count; round += 1) {
    const roundScenario = scenario === "mixed" ? mixedScenarios[round - 1] : scenario;
    const principal = `offline-employee-${round}`;
    const started = Date.now();
    const start = await request("/v1/auth/start", { principal });
    assert.equal(start.status, 200);
    assert.ok(["starting", "pending", "scanned", "confirming", "persisting"].includes(start.body.state), `start state ${start.body.state}`);
    const other = await request("/v1/auth/start", { principal: "offline-other-employee" });
    assert.equal(other.status, 429);
    const repeat = await request("/v1/auth/start", { principal });
    assert.equal(repeat.body.attemptId, start.body.attemptId);
    const tempKiB = Number((await docker(["exec", id, "du", "-sk", "/tmp"])).split(/\s+/)[0]);
    assert.ok(tempKiB <= 512 * 1024, "temporary storage exceeded 512 MiB");
    // Execute the real CLI help path through two authenticated Worker requests;
    // it loads the CLI but performs no business or external network operation.
    const ordinary = Promise.all([1, 2].map(() => request("/v1/execute", { principal, bundle: fakeBundle, argv: ["status", "--help"] })));
    let result;
    for (let attempt = 0; attempt < 100; attempt += 1) {
      const status = await request("/v1/auth/status", { principal });
      if (status.body.state === "persisting") { result = status.body; break; }
      if (status.body.state === "failed") {
        if (roundScenario !== "success") { result = status.body; break; }
        throw new Error(`authorization fixture failed: ${status.body.error}`);
      }
      await sleep(200);
    }
    assert.ok(roundScenario !== "success" ? result?.state === "failed" : result?.bundle, "fixture never reached its terminal state");
    assert.equal(result.attemptId, start.body.attemptId);
    const cliResults = await ordinary;
    assert.ok(cliResults.every((value) => value.status === 200 && value.body.exitCode === 0), "ordinary CLI request failed");
    if (roundScenario === "success") {
      assert.equal((await request("/v1/auth/ack", { principal, attemptId: "00000000-0000-0000-0000-000000000000" })).status, 409);
      assert.equal((await request("/v1/auth/ack", { principal, attemptId: result.attemptId })).body.state, "authorized");
      assert.equal((await request("/v1/auth/ack", { principal, attemptId: result.attemptId })).body.state, "authorized");
    } else {
      assert.equal(result.error, failureCodes[roundScenario]);
      assert.equal(result.bundle, undefined);
      assert.equal(result.qrImage, "");
      assert.equal((await request("/v1/auth/ack", { principal, attemptId: result.attemptId })).status, 409);
    }
    await sleep(roundScenario !== "success" ? 5500 : 250);
    latestMemory = await memory();
    const processNames = await docker(["exec", id, "sh", "-c", "cat /proc/[0-9]*/comm"]);
    const leftovers = processNames.trim().split("\n").filter((value) => /camoufox|firefox|Web Content|WebExtensions|forkserver|Socket Process|RDD Process|Utility Process|^python$/i.test(value));
    assert.deepEqual(leftovers, [], "authorization process survived cleanup");
    const remainingHomes = await docker(["exec", id, "node", "--input-type=module", "-e", "import {readdirSync} from 'node:fs'; process.stdout.write(String(readdirSync('/tmp').filter(name => name.startsWith('tugantry-xhs-auth-') || name.startsWith('tugantry-xhs-run-')).length))"]);
    assert.equal(Number(remainingHomes), 0, "request-local credential directory survived cleanup");
    const observation = { round, elapsedMs: Date.now() - started, currentBytes: latestMemory.current, peakBytes: latestMemory.peak, temporaryKiB: tempKiB, oomDelta: latestMemory.oom - initialMemory.oom, oomKillDelta: latestMemory.oom_kill - initialMemory.oom_kill };
    observations.push(observation);
    console.log(JSON.stringify({ test: "offline-worker-fixture", profile, scenario: roundScenario, ...observation }));
    if (observation.oomDelta || observation.oomKillDelta) throw new Error("OOM occurred; capacity acceptance failed");
  }
  const headroomAccepted = latestMemory.peak <= latestMemory.limit * 0.75;
  console.log(JSON.stringify({ test: "offline-worker-fixture-summary", profile, scenario, temporaryStorage: "disk-volume", rounds: count, limitBytes: latestMemory.limit, peakBytes: latestMemory.peak, headroomAccepted, postRoundBytes: observations.map((value) => value.currentBytes), realLoginVerified: false }));
  if (!headroomAccepted) process.exitCode = 2;
} catch (error) {
  if (id) {
    try { latestMemory = await memory(); } catch {}
    try {
      const state = JSON.parse(await docker(["inspect", id, "--format", "{{json .State}}"]));
      containerState = { running: state.Running, exitCode: state.ExitCode, oomKilled: state.OOMKilled };
    } catch {}
  }
  // Do not print curl arguments, response bodies, fake QR payloads or bundles.
  console.log(JSON.stringify({ test: "offline-worker-fixture-failed", profile, reason: error?.code === "ERR_ASSERTION" ? error.message.split("\n")[0] : "fixture_or_capacity_failure", memory: latestMemory, containerState }));
  process.exitCode = 1;
} finally {
  if (id && /^[a-f0-9]{64}$/.test(id)) await docker(["rm", "-fv", id]);
}
