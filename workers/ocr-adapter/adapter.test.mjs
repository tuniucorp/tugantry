import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

test("OCR adapter invokes only reviewed tccli action and does not return credentials", async () => {
  const dir = await mkdtemp(join(tmpdir(), "ocr-adapter-test-"));
  const fake = join(dir, "tccli");
  await writeFile(fake, "#!/bin/sh\ntest -d \"$HOME\" && test -w \"$HOME\" || exit 9\ntouch \"$HOME/tccli-home-is-writable\"\nprintf '%s' '{\"TextDetections\":[{\"DetectedText\":\"hello\"}],\"RequestId\":\"r1\"}'\n", { mode: 0o755 });
  const port = 18000 + Math.floor(Math.random() * 1000);
  const token = "adapter-token-01234567890123456789";
  const server = process.env.OCR_ADAPTER_SERVER || new URL("./server.mjs", import.meta.url).pathname;
  const child = spawn(process.execPath, [server], {
    env: { ...process.env, PORT: String(port), OCR_ADAPTER_TOKEN: token, TCCLI_BIN: fake, TENCENTCLOUD_SECRET_KEY: "must-not-leak" },
    stdio: ["ignore", "ignore", "pipe"],
  });
  try {
    await waitReady(port);
    const response = await fetch(`http://127.0.0.1:${port}/v1/recognize`, {
      method: "POST",
      headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
      body: JSON.stringify({ mode: "accurate", imageBase64: "iVBORw0KGgo=" }),
    });
    const text = await response.text();
    assert.equal(response.status, 200);
    assert.equal(response.headers.get("cache-control"), "no-store");
    assert.match(text, /"DetectedText":"hello"/);
    assert.doesNotMatch(text, /must-not-leak/);

    for (const auth of [undefined, "Bearer wrong", `Bearer ${token.slice(0, -1)}0`]) {
      const rejected = await fetch(`http://127.0.0.1:${port}/v1/recognize`, {
        method: "POST",
        headers: { ...(auth ? { authorization: auth } : {}), "content-type": "application/json" },
        body: JSON.stringify({ mode: "accurate", imageBase64: "iVBORw0KGgo=" }),
      });
      assert.equal(rejected.status, 401);
      assert.equal(rejected.headers.get("cache-control"), "no-store");
    }

    const exitCode = new Promise((resolve) => child.once("exit", (code) => resolve(code)));
    child.kill("SIGTERM");
    assert.equal(await exitCode, 0);
  } finally {
    child.kill("SIGTERM");
    await rm(dir, { recursive: true, force: true });
  }
});

test("OCR adapter fails closed on startup when OCR_ADAPTER_TOKEN is missing or short", async () => {
  const server = process.env.OCR_ADAPTER_SERVER || new URL("./server.mjs", import.meta.url).pathname;
  for (const badToken of ["", "short-token"]) {
    const child = spawn(process.execPath, [server], {
      env: { ...process.env, PORT: "0", OCR_ADAPTER_TOKEN: badToken },
      stdio: ["ignore", "ignore", "pipe"],
    });
    const code = await new Promise((resolve) => child.once("exit", resolve));
    assert.notEqual(code, 0);
  }
});

async function waitReady(port) {
  for (let attempt = 0; attempt < 40; attempt++) {
    try {
      const response = await fetch(`http://127.0.0.1:${port}/healthz`);
      if (response.ok) return;
    } catch {}
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
  throw new Error("adapter did not start");
}
