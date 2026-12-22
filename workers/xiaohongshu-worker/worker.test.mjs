import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import test from "node:test";
import { mkdtemp, writeFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

const token = "01234567890123456789012345678901";
const bundle = Buffer.from(JSON.stringify({ a1: "a", web_session: "s", saved_at: 1 })).toString("base64");

test("worker requires auth and executes a fixed command with a request-local cookie bundle", async () => {
  const port = 20000 + Math.floor(Math.random() * 1000);
  const child = spawn("node", [process.env.XIAOHONGSHU_WORKER_SERVER || new URL("./server.mjs", import.meta.url).pathname], {
    env: { ...process.env, PORT: String(port), XIAOHONGSHU_WORKER_TOKEN: token, XHS_EXECUTABLE: "/bin/echo", CAMOUFOX_EXECUTABLE: "/usr/bin/true", XHS_AUTH_MODULE: process.env.XHS_AUTH_MODULE || new URL("../../runtime/xhs-auth.mjs", import.meta.url).href },
    stdio: ["ignore", "ignore", "pipe"],
  });
  try {
    await ready(port);
    const readiness = await fetch(`http://127.0.0.1:${port}/healthz`);
    assert.equal(readiness.status, 200);
    const denied = await fetch(`http://127.0.0.1:${port}/v1/execute`, { method: "POST", body: "{}" });
    assert.equal(denied.status, 401);
    const missingAuthorization = await fetch(`http://127.0.0.1:${port}/v1/execute`, {
      method: "POST",
      headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
      body: JSON.stringify({ principal: "employee", argv: ["status"] }),
    });
    assert.equal(missingAuthorization.status, 401);
    assert.deepEqual(await missingAuthorization.json(), { error: "not_authorized" });
    const response = await fetch(`http://127.0.0.1:${port}/v1/execute`, {
      method: "POST",
      headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
      body: JSON.stringify({ principal: "employee", bundle, argv: ["search", "tugantry"] }),
    });
    assert.equal(response.status, 200);
    const result = await response.json();
    assert.equal(result.exitCode, 0);
    assert.equal(result.stdout.trim(), "search tugantry");
    const rejected = await fetch(`http://127.0.0.1:${port}/v1/execute`, {
      method: "POST",
      headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
      body: JSON.stringify({ principal: "employee", bundle, argv: ["login"] }),
    });
    assert.equal(rejected.status, 400);
    const localPath = await fetch(`http://127.0.0.1:${port}/v1/execute`, {
      method: "POST",
      headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
      body: JSON.stringify({ principal: "employee", bundle, argv: ["post", "--title", "t", "--body", "b", "--images", "/etc/passwd"] }),
    });
    assert.equal(localPath.status, 400);
  } finally {
    child.kill("SIGTERM");
  }
});

test("worker keeps its existing health probe and safely rejects authorization without a browser", async () => {
  const port = 21000 + Math.floor(Math.random() * 1000);
  const child = spawn("node", [process.env.XIAOHONGSHU_WORKER_SERVER || new URL("./server.mjs", import.meta.url).pathname], {
    env: { ...process.env, PORT: String(port), XIAOHONGSHU_WORKER_TOKEN: token, CAMOUFOX_EXECUTABLE: "/definitely-missing/camoufox-bin", XHS_AUTH_MODULE: process.env.XHS_AUTH_MODULE || new URL("../../runtime/xhs-auth.mjs", import.meta.url).href },
    stdio: ["ignore", "pipe", "pipe"],
  });
  let output = "";
  child.stdout.on("data", (chunk) => { output += chunk; });
  try {
    await ready(port);
    assert.equal((await fetch(`http://127.0.0.1:${port}/healthz`)).status, 200);
    const denied = await fetch(`http://127.0.0.1:${port}/v1/auth/start`, {
      method: "POST", headers: { "x-trace-id": "b".repeat(32), "x-tugantry-domain-username": "untrusted-user" }, body: JSON.stringify({ principal: "employee" }),
    });
    assert.equal(denied.status, 401);
    assert.equal(output, "");
    const response = await fetch(`http://127.0.0.1:${port}/v1/auth/start`, {
      method: "POST",
      headers: { authorization: `Bearer ${token}`, "content-type": "application/json", "x-trace-id": "a".repeat(32), "x-tugantry-domain-username": "offline-user" },
      body: JSON.stringify({ principal: "employee" }),
    });
    assert.equal(response.status, 200);
    assert.equal(response.headers.get("cache-control"), "no-store");
    const { attemptId, authorizationId, ...state } = await response.json();
    assert.match(attemptId, /^[a-f0-9-]{36}$/);
    assert.match(authorizationId, /^[a-f0-9-]{36}$/);
    assert.notEqual(authorizationId, attemptId);
    assert.deepEqual(state, { state: "failed", error: "browser_unavailable", stage: "checking_browser" });
    for (let i = 0; i < 50 && output.trim().split("\n").length < 3; i++) await new Promise((resolve) => setTimeout(resolve, 10));
    const logs = output.trim().split("\n").map((line) => JSON.parse(line));
    assert.deepEqual(logs.map((log) => log.event), ["xhs_auth_started", "xhs_auth_finished", "xhs_auth_cleaned"]);
    assert.ok(logs.every((log) => log.trace_id === "a".repeat(32) && log.username === "offline-user" && log.attemptId === attemptId));
    assert.doesNotMatch(output, /untrusted-user|definitely-missing/);
    const sms = { principal: "employee", authorizationId, challengeId: "00000000-0000-4000-8000-000000000001", submissionId: "00000000-0000-4000-8000-000000000002", code: "000123" };
    for (const [input, authenticated, status] of [[sms, false, 401], [{ ...sms, principal: "other" }, true, 404], [{ ...sms, url: "https://invalid.example" }, true, 400], [sms, true, 409]]) {
      const denied = await fetch(`http://127.0.0.1:${port}/v1/auth/sms`, { method: "POST", headers: authenticated ? { authorization: `Bearer ${token}` } : {}, body: JSON.stringify(input) });
      assert.equal(denied.status, status);
      assert.doesNotMatch(await denied.text(), /000123|"code"/);
    }
    for (const [body, authorized, expected] of [
      [{ principal: "employee", authorizationId }, false, 401],
      [{ principal: "other", authorizationId }, true, 404],
      [{ principal: "employee", authorizationId, url: "https://evil.invalid" }, true, 400],
      [{ principal: "employee", authorizationId: "invalid" }, true, 400],
    ]) {
      const observed = await fetch(`http://127.0.0.1:${port}/v1/auth/observation`, { method: "POST", headers: authorized ? { authorization: `Bearer ${token}` } : {}, body: JSON.stringify(body) });
      assert.equal(observed.status, expected);
    }
  } finally {
    child.kill("SIGTERM");
  }
});

async function ready(port) {
  for (let index = 0; index < 50; index += 1) {
    try { if ((await fetch(`http://127.0.0.1:${port}/healthz`)).ok) return; } catch {}
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  throw new Error("worker did not start");
}

test("two readonly CLI children expose lifecycle overlap and fixed error categories without logging output", async () => {
  const root = await mkdtemp(join(tmpdir(), "xhs-cli-diagnostic-test-"));
  const executable = join(root, "fixture-cli.mjs");
  await writeFile(executable, `#!${process.execPath}
import { writeFileSync, existsSync } from "node:fs";
const root=${JSON.stringify(root)};
writeFileSync(root+"/"+process.argv[2]+".started","");
const timer=setInterval(()=>{
  if(!existsSync(root+"/status.started")||!existsSync(root+"/whoami.started"))return;
  clearInterval(timer);
  process.stdout.write(JSON.stringify({ok:false,error:{code:process.argv[2]==="status"?"verification_required":"fixture-private-body",message:"fixture-private-body",details:{phone:"fixture-private-body"}}}));
  process.stderr.write("fixture-private-body");
  process.exit(1);
},20);
setTimeout(()=>process.exit(2),5000).unref();
`, { mode: 0o700 });
  const port = 22000 + Math.floor(Math.random() * 1000);
  const child = spawn("node", [process.env.XIAOHONGSHU_WORKER_SERVER || new URL("./server.mjs", import.meta.url).pathname], {
    env: { ...process.env, PORT: String(port), XIAOHONGSHU_WORKER_TOKEN: token, XHS_EXECUTABLE: executable, XHS_AUTH_MODULE: process.env.XHS_AUTH_MODULE || new URL("../../runtime/xhs-auth.mjs", import.meta.url).href },
    stdio: ["ignore", "pipe", "pipe"],
  });
  let output = "";
  child.stdout.on("data", chunk => { output += chunk; });
  try {
    await ready(port);
    const results = await Promise.all(["status", "whoami"].map(async command => {
      const response = await fetch(`http://127.0.0.1:${port}/v1/execute`, {
        method: "POST", headers: { authorization: `Bearer ${token}`, "content-type": "application/json", "x-trace-id": command === "status" ? "a".repeat(32) : "fixture-private-body" },
        body: JSON.stringify({ principal: "employee", bundle, argv: [command, "--json"] }),
      });
      assert.equal(response.status, 200);
      return response.json();
    }));
    assert.ok(results.every(v => v.exitCode === 1 && v.stderr === "fixture-private-body"));
    const logs = output.trim().split("\n").map(line => JSON.parse(line));
    const starts = logs.filter(v => v.event === "xhs_cli_started");
    const ends = logs.filter(v => v.event === "xhs_cli_finished");
    assert.equal(starts.length, 2);
    assert.equal(ends.length, 2);
    assert.equal(Math.max(...starts.map(v => v.activeCLIProcesses)), 2);
    assert.ok(Math.max(...starts.map(v => v.timestampMs)) <= Math.min(...ends.map(v => v.timestampMs)));
    for (const start of starts) {
      assert.match(start.executionId, /^[a-f0-9-]{36}$/);
      assert.equal(ends.filter(v => v.executionId === start.executionId).length, 1);
    }
    assert.ok(ends.every(v => v.exitCode === 1 && v.signal === null && !v.timedOut && !v.outputLimitExceeded && v.jsonParsed));
    assert.equal(ends.find(v => v.command === "status").cliError, "verification_required");
    assert.equal(ends.find(v => v.command === "whoami").cliError, "unavailable");
    assert.ok(logs.filter(v => v.command === "status").every(v => v.trace_id === "a".repeat(32)));
    assert.ok(logs.filter(v => v.command === "whoami").every(v => v.trace_id === undefined));
    assert.doesNotMatch(output, /fixture-private-body|message|details|stdout|stderr/);
    assert.ok(logs.every(v => v.resources && v.authAdmissionActive === false && v.authProcessRunning === false && v.samePrincipalAuth === false));
  } finally {
    child.kill("SIGTERM");
    await rm(root, { recursive: true, force: true });
  }
});
