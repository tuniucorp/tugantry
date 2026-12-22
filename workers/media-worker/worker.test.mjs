import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import test from "node:test";

const serverPath = process.env.MEDIA_WORKER_SERVER || new URL("./server.mjs", import.meta.url).pathname;
const port = 18993;
const token = "worker-test-token-012345678901234";
let child;

test.before(async () => {
  child = spawn(process.execPath, [serverPath], {
    env: { ...process.env, PORT: String(port), MEDIA_WORKER_TOKEN: token },
    stdio: ["ignore", "ignore", "pipe"],
  });
  for (let attempt = 0; attempt < 50; attempt += 1) {
    try {
      const response = await fetch(`http://127.0.0.1:${port}/healthz`);
      if (response.ok) return;
    } catch {}
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  throw new Error("media worker did not become ready");
});

test.after(() => child?.kill("SIGTERM"));

test("media worker rejects unauthenticated and non-allowlisted operations", async () => {
  let response = await fetch(`http://127.0.0.1:${port}/v1/process`, { method: "POST", body: Buffer.from("media") });
  assert.equal(response.status, 401);

  response = await fetch(`http://127.0.0.1:${port}/v1/process`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${token}`,
      "x-tugantry-media-operation": "shell",
      "x-tugantry-input-extension": ".wav",
      "x-tugantry-media-options": Buffer.from("{}").toString("base64url"),
    },
    body: Buffer.from("media"),
  });
  assert.equal(response.status, 400);
});

test("media worker rejects invalid option values before invoking FFmpeg", async () => {
  const response = await fetch(`http://127.0.0.1:${port}/v1/process`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${token}`,
      "x-tugantry-media-operation": "transcode",
      "x-tugantry-input-extension": ".wav",
      "x-tugantry-output-extension": ".mp3",
      "x-tugantry-media-options": Buffer.from(JSON.stringify({ duration: "forever" })).toString("base64url"),
    },
    body: Buffer.from("media"),
  });
  assert.equal(response.status, 400);
  assert.deepEqual(await response.json(), { error: "invalid_options" });
});
