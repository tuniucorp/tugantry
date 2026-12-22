import assert from "node:assert/strict";
import test from "node:test";
import { setTimeout as delay } from "node:timers/promises";
import { LiteLLMResponsesNormalizer } from "../litellm-responses-normalizer.mjs";

const options = { apiKey: "test-upstream-key", clientAPIKey: "test-client-key-long-enough", models: ["test-model"], upstreamBaseURL: "https://litellm.example/v1" };
async function request(router, signal) {
  return fetch(`${await router.start()}/responses`, { method: "POST", headers: { Authorization: `Bearer ${options.clientAPIKey}`, "Content-Type": "application/json" }, body: JSON.stringify({ model: "test-model", stream: true }), signal });
}

test("model stream survives multiple idle windows while data continues", async () => {
  let upstreamSignal;
  const router = new LiteLLMResponsesNormalizer({ ...options, idleTimeoutMs: 200, fetchFn: async (_, { signal }) => {
    upstreamSignal = signal;
    return new Response(new ReadableStream({ async start(controller) {
      for (let i = 0; i < 10; i++) {
        await delay(50);
        if (signal.aborted) { controller.error(new Error("aborted")); return; }
        controller.enqueue(new TextEncoder().encode(`data: ${i}\n\n`));
      }
      controller.close();
    } }), { headers: { "content-type": "text/event-stream" } });
  } });
  try {
    const res = await request(router);
    assert.equal(res.status, 200);
    assert.match(await res.text(), /data: 9/);
    assert.equal(router.activeRequests.size, 0);
    assert.equal(upstreamSignal.aborted, true, "completed request releases resources");
  } finally { await router.stop(); }
});

test("stalled response headers are aborted once without retry", async () => {
  let calls = 0;
  const router = new LiteLLMResponsesNormalizer({ ...options, idleTimeoutMs: 50, fetchFn: (_, { signal }) => {
    calls++;
    return new Promise((_, reject) => signal.addEventListener("abort", () => reject(new Error("aborted")), { once: true }));
  } });
  try { assert.equal((await request(router)).status, 502); assert.equal(calls, 1); }
  finally { await router.stop(); }
});

for (const mode of ["disconnect", "shutdown", "idle"]) {
  test(`model stream aborts upstream on ${mode}`, async () => {
    let aborted;
    const stopped = new Promise(resolve => { aborted = resolve; });
    const router = new LiteLLMResponsesNormalizer({ ...options, idleTimeoutMs: mode === "idle" ? 50 : 5000, fetchFn: async (_, { signal }) => new Response(new ReadableStream({ start(controller) {
      controller.enqueue(new TextEncoder().encode("data: start\n\n"));
      signal.addEventListener("abort", () => { controller.error(new Error("aborted")); aborted(); }, { once: true });
    } }), { headers: { "content-type": "text/event-stream" } }) });
    const client = new AbortController();
    try {
      const res = await request(router, client.signal);
      const body = res.text().catch(() => "closed");
      if (mode === "disconnect") client.abort();
      if (mode === "shutdown") await router.stop();
      await Promise.race([stopped, delay(2000).then(() => { throw new Error("upstream not canceled"); })]);
      await body;
    } finally { await router.stop(); }
  });
}
