import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import test from "node:test";

const token = "01234567890123456789012345678901";

test("worker authenticates and converts one uploaded document", async () => {
  const root = await mkdtemp(join(tmpdir(), "markitdown-worker-test-"));
  const wrapper = join(root, "convert.sh");
  await writeFile(wrapper, "#!/bin/sh\nprintf 'converted:%s' \"$(cat \"$1\")\"\n", { mode: 0o755 });
  const port = 19000 + Math.floor(Math.random() * 1000);
  const child = spawn("node", [process.env.MARKITDOWN_WORKER_SERVER || new URL("./server.mjs", import.meta.url).pathname], {
    env: { ...process.env, PORT: String(port), MARKITDOWN_WORKER_TOKEN: token, MARKITDOWN_PYTHON: "/bin/sh", MARKITDOWN_WRAPPER: wrapper },
    stdio: ["ignore", "ignore", "pipe"],
  });
  try {
    await ready(port);
    const denied = await fetch(`http://127.0.0.1:${port}/v1/convert`, { method: "POST", body: "hello" });
    assert.equal(denied.status, 401);
    const response = await fetch(`http://127.0.0.1:${port}/v1/convert`, {
      method: "POST",
      headers: { authorization: `Bearer ${token}`, "x-tugantry-input-extension": ".txt" },
      body: "hello",
    });
    assert.equal(response.status, 200);
    assert.equal(await response.text(), "converted:hello");
  } finally {
    child.kill("SIGTERM");
    await rm(root, { recursive: true, force: true });
  }
});

async function ready(port) {
  for (let index = 0; index < 50; index += 1) {
    try { if ((await fetch(`http://127.0.0.1:${port}/healthz`)).ok) return; } catch {}
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  throw new Error("worker did not start");
}
