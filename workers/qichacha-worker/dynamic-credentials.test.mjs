import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { chmodSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";

async function freePort() {
  const srv = createServer();
  await new Promise((resolve) => srv.listen(0, "127.0.0.1", resolve));
  const { port } = srv.address();
  await new Promise((resolve) => srv.close(resolve));
  return port;
}

async function waitHealth(url) {
  for (let i = 0; i < 40; i += 1) {
    try {
      const res = await fetch(`${url}/healthz`);
      if (res.ok) return;
    } catch {}
    await new Promise((r) => setTimeout(r, 50));
  }
  throw new Error(`worker failed to become healthy at ${url}`);
}

test("qichacha worker boots without static key, fails closed, isolates homes, and redacts per-request keys", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "qcc-dyn-test-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));

  const fakeCLI = join(dir, "qcc.mjs");
  writeFileSync(fakeCLI, `#!/usr/bin/env node
import { readFileSync } from "node:fs";
const cfg = JSON.parse(readFileSync(process.env.HOME + "/.qcc/config.json", "utf8"));
process.stdout.write(JSON.stringify({ home: process.env.HOME, auth: cfg.mcp.authorization }) + "\\n");
`, "utf8");
  chmodSync(fakeCLI, 0o755);

  const port = await freePort();
  const token = "q".repeat(32);
  const worker = spawn("node", ["workers/qichacha-worker/server.mjs"], {
    env: {
      PATH: process.env.PATH,
      PORT: String(port),
      QICHACHA_WORKER_TOKEN: token,
      QICHACHA_EXECUTABLE: fakeCLI,
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  t.after(() => worker.kill("SIGTERM"));

  const baseURL = `http://127.0.0.1:${port}`;
  await waitHealth(baseURL);

  const statusRes = await fetch(`${baseURL}/v1/status`, { headers: { authorization: `Bearer ${token}` } });
  assert.equal(statusRes.status, 200);
  assert.deepEqual(await statusRes.json(), { ok: true, envConfigured: false });

  const unauthExec = await fetch(`${baseURL}/v1/execute`, {
    method: "POST",
    headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
    body: JSON.stringify({ principal: "local:user1", argv: ["company", "get_company_registration_info", "测试", "--json"] }),
  });
  assert.equal(unauthExec.status, 403);
  assert.deepEqual(await unauthExec.json(), { error: "qichacha_not_authorized" });

  const keyA = "qcc-secret-alpha-0001";
  const keyB = "qcc-secret-bravo-0002";

  const resA = await fetch(`${baseURL}/v1/execute`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${token}`,
      "content-type": "application/json",
      "x-tugantry-upstream-credential": keyA,
    },
    body: JSON.stringify({ principal: "local:user1", argv: ["company", "get_company_registration_info", "测试", "--json"] }),
  });
  assert.equal(resA.status, 200);
  const bodyA = await resA.json();
  const parsedA = JSON.parse(bodyA.stdout);
  assert.equal(parsedA.auth, "Bearer [REDACTED]");
  assert.ok(!bodyA.stdout.includes(keyA));

  const resB = await fetch(`${baseURL}/v1/execute`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${token}`,
      "content-type": "application/json",
      "x-tugantry-upstream-credential": keyB,
    },
    body: JSON.stringify({ principal: "local:user2", argv: ["company", "get_company_registration_info", "测试", "--json"] }),
  });
  assert.equal(resB.status, 200);
  const bodyB = await resB.json();
  const parsedB = JSON.parse(bodyB.stdout);
  assert.equal(parsedB.auth, "Bearer [REDACTED]");
  assert.notEqual(parsedA.home, parsedB.home);
  assert.equal(JSON.parse(readFileSync(join(parsedA.home, ".qcc/config.json"), "utf8")).mcp.authorization, `Bearer ${keyA}`);
  assert.equal(JSON.parse(readFileSync(join(parsedB.home, ".qcc/config.json"), "utf8")).mcp.authorization, `Bearer ${keyB}`);
});
