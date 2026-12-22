import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { chmodSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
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
  throw new Error(`adapter failed to become healthy at ${url}`);
}

test("dreamina adapter reports /v1/status, fails closed without auth, injects and redacts session header", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "dreamina-dyn-test-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));

  const fakeBin = join(dir, "dreamina-real.mjs");
  writeFileSync(fakeBin, `#!/usr/bin/env node
process.stdout.write(JSON.stringify({
  argv: process.argv.slice(2),
  envSession: process.env.DREAMINA_SESSION_ID || ""
}));
`, "utf8");
  chmodSync(fakeBin, 0o755);

  const port = await freePort();
  const token = "d".repeat(32);
  const adapter = spawn("node", ["workers/dreamina-adapter/server.mjs"], {
    env: {
      PATH: process.env.PATH,
      HOME: dir,
      PORT: String(port),
      DREAMINA_ADAPTER_TOKEN: token,
      DREAMINA_REAL_BINARY: fakeBin,
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  t.after(() => adapter.kill("SIGTERM"));

  const baseURL = `http://127.0.0.1:${port}`;
  await waitHealth(baseURL);

  const statusRes = await fetch(`${baseURL}/v1/status`, { headers: { authorization: `Bearer ${token}` } });
  assert.equal(statusRes.status, 200);
  assert.deepEqual(await statusRes.json(), { ok: true, envConfigured: false });

  const noCred = await fetch(`${baseURL}/v1/execute`, {
    method: "POST",
    headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
    body: JSON.stringify({ requestId: "a".repeat(32), argv: ["user_credit"] }),
  });
  assert.equal(noCred.status, 403);
  assert.deepEqual(await noCred.json(), { error: "dreamina_not_authorized" });

  const session = "dreamina-sess-abc12345";
  const creditRes = await fetch(`${baseURL}/v1/execute`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${token}`,
      "content-type": "application/json",
      "x-tugantry-dreamina-session": session,
    },
    body: JSON.stringify({ requestId: "b".repeat(32), argv: ["user_credit"] }),
  });
  assert.equal(creditRes.status, 200);
  const creditBody = await creditRes.json();
  assert.deepEqual(creditBody.result.argv, ["user_credit"]);
  assert.equal(creditBody.result.envSession, "[REDACTED]");
  assert.ok(!JSON.stringify(creditBody).includes(session));

  const imgRes = await fetch(`${baseURL}/v1/execute`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${token}`,
      "content-type": "application/json",
      "x-tugantry-dreamina-session": session,
    },
    body: JSON.stringify({ requestId: "c".repeat(32), argv: ["text2image", "--prompt=海边日落"] }),
  });
  assert.equal(imgRes.status, 200);
  const imgBody = await imgRes.json();
  assert.deepEqual(imgBody.result.argv, ["text2image", "--prompt=海边日落", "--session=[REDACTED]"]);
  assert.ok(!JSON.stringify(imgBody).includes(session));

  mkdirSync(join(dir, ".local/share/dreamina"), { recursive: true });
  writeFileSync(join(dir, ".local/share/dreamina/session.json"), "{}", "utf8");
  const statusAfterDir = await fetch(`${baseURL}/v1/status`, { headers: { authorization: `Bearer ${token}` } });
  assert.deepEqual(await statusAfterDir.json(), { ok: true, envConfigured: true });
});
