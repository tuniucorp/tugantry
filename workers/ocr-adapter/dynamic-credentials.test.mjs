import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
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

test("OCR adapter boots without env credentials, fails closed, and forwards per-request secrets and region", async (t) => {
  const dir = mkdtempSync(join(tmpdir(), "ocr-dyn-test-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));

  const fakeTccli = join(dir, "tccli.mjs");
  writeFileSync(fakeTccli, `#!/usr/bin/env node
process.stdout.write(JSON.stringify({
  TextDetections: [{ DetectedText: "ok" }],
  env: {
    sid: process.env.TENCENTCLOUD_SECRET_ID,
    skey: process.env.TENCENTCLOUD_SECRET_KEY,
    region: process.env.TENCENTCLOUD_REGION
  },
  argv: process.argv.slice(2)
}));
`, "utf8");
  chmodSync(fakeTccli, 0o755);

  const port = await freePort();
  const token = "o".repeat(32);
  const adapter = spawn("node", ["workers/ocr-adapter/server.mjs"], {
    env: {
      PATH: process.env.PATH,
      PORT: String(port),
      OCR_ADAPTER_TOKEN: token,
      TCCLI_BIN: fakeTccli,
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  t.after(() => adapter.kill("SIGTERM"));

  const baseURL = `http://127.0.0.1:${port}`;
  await waitHealth(baseURL);

  const unauthStatus = await fetch(`${baseURL}/v1/status`);
  assert.equal(unauthStatus.status, 401);

  const statusRes = await fetch(`${baseURL}/v1/status`, { headers: { authorization: `Bearer ${token}` } });
  assert.equal(statusRes.status, 200);
  assert.deepEqual(await statusRes.json(), { ok: true, envConfigured: false });

  const noCred = await fetch(`${baseURL}/v1/recognize`, {
    method: "POST",
    headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
    body: JSON.stringify({ mode: "accurate", imageBase64: "AQID" }),
  });
  assert.equal(noCred.status, 403);
  assert.deepEqual(await noCred.json(), { error: "ocr_not_authorized" });

  const partial = await fetch(`${baseURL}/v1/recognize`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${token}`,
      "content-type": "application/json",
      "x-tugantry-ocr-secret-id": "AKIDdyn123456",
    },
    body: JSON.stringify({ mode: "accurate", imageBase64: "AQID" }),
  });
  assert.equal(partial.status, 400);
  assert.deepEqual(await partial.json(), { error: "invalid_credentials" });

  const withCred = await fetch(`${baseURL}/v1/recognize`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${token}`,
      "content-type": "application/json",
      "x-tugantry-ocr-secret-id": "AKIDdyn123456",
      "x-tugantry-ocr-secret-key": "SecretDyn789012",
      "x-tugantry-ocr-region": "ap-shanghai",
    },
    body: JSON.stringify({ mode: "accurate", imageBase64: "AQID" }),
  });
  assert.equal(withCred.status, 200);
  const body = await withCred.json();
  assert.deepEqual(body.env, { sid: "AKIDdyn123456", skey: "SecretDyn789012", region: "ap-shanghai" });
  assert.ok(body.argv.includes("--region") && body.argv.includes("ap-shanghai"));
});
