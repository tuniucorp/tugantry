import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { createServer as createHttpServer } from "node:http";
import { createServer } from "node:net";
import { createVolcArkClient } from "./volc-ark.mjs";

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

test("VolcArkClient allows unset key when allowUnsetKey=true, fails closed with 403, and uses per-request override", async () => {
  const seenAuth = [];
  const client = createVolcArkClient({
    apiKey: "",
    allowUnsetKey: true,
    fetchImpl: async (_url, init) => {
      seenAuth.push(init.headers.authorization);
      return new Response(JSON.stringify({ data: [{ embedding: Array.from({ length: 16 }, () => 0.1) }] }), {
        status: 200,
        headers: { "content-type": "application/json" },
      });
    },
  });

  await assert.rejects(() => client.embedText("测试向量"), (err) => err?.status === 403 && err?.code === "ark_not_authorized");

  const vec = await client.embedText("测试向量", { apiKey: "ark-dynamic-key-9999" });
  assert.equal(vec.length, 16);
  assert.deepEqual(seenAuth, ["Bearer ark-dynamic-key-9999"]);
});

test("video-index-worker boots without VIDEO_ARK_API_KEY, exposes /v1/status, and fails closed without header", async (t) => {
  const port = await freePort();
  const token = "v".repeat(32);
  const worker = spawn("node", ["workers/video-index-worker/server.mjs"], {
    env: {
      PATH: process.env.PATH,
      PORT: String(port),
      VIDEO_INDEX_WORKER_TOKEN: token,
      VIDEO_ASR_URL: "http://127.0.0.1:8080/internal/v1/video/asr",
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  t.after(() => worker.kill("SIGTERM"));

  const baseURL = `http://127.0.0.1:${port}`;
  await waitHealth(baseURL);

  const statusRes = await fetch(`${baseURL}/v1/status`, { headers: { authorization: `Bearer ${token}` } });
  assert.equal(statusRes.status, 200);
  assert.deepEqual(await statusRes.json(), { ok: true, envConfigured: false });

  const noCred = await fetch(`${baseURL}/v1/embed`, {
    method: "POST",
    headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
    body: JSON.stringify({ text: "日出海滩" }),
  });
  assert.equal(noCred.status, 403);
  assert.deepEqual(await noCred.json(), { error: "ark_not_authorized" });

  const badCred = await fetch(`${baseURL}/v1/embed`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${token}`,
      "content-type": "application/json",
      "x-video-ark-api-key": "short",
    },
    body: JSON.stringify({ text: "日出海滩" }),
  });
  assert.equal(badCred.status, 400);
  assert.deepEqual(await badCred.json(), { error: "invalid_credential" });
});

test("createVolcArkClient validates baseURL, prevents egress key leak on default upstream, and attaches apikey on APISIX egress", async () => {
  assert.throws(() => createVolcArkClient({
    apiKey: "ark-key-123456",
    baseURL: "http://apisix-gateway.ingress-apisix.svc/egress/volc-ark/api/v3",
    egressKey: "egress-secret-123456",
    allowPrivateEndpoints: false,
  }), /invalid_ark_base_url/);

  // Never leak egress key when targeting default public Ark upstream.
  let seenHeaders;
  let seenUrl;
  const direct = createVolcArkClient({
    apiKey: "ark-key-123456",
    egressKey: "egress-secret-123456",
    fetchImpl: async (url, init) => {
      seenUrl = url;
      seenHeaders = init.headers;
      return new Response(JSON.stringify({ data: [{ embedding: Array(8).fill(0.25) }] }), { status: 200 });
    },
  });
  await direct.embedText("hello");
  assert.equal(seenUrl, "https://ark.cn-beijing.volces.com/api/v3/embeddings/multimodal");
  assert.equal(seenHeaders.authorization, "Bearer ark-key-123456");
  assert.equal(seenHeaders.apikey, undefined);

  // Send both authorization and apikey when routed to APISIX egress baseURL.
  const proxied = createVolcArkClient({
    allowUnsetKey: true,
    baseURL: "http://apisix-gateway.ingress-apisix.svc/egress/volc-ark/api/v3/",
    egressKey: "egress-secret-123456",
    allowPrivateEndpoints: true,
    fetchImpl: async (url, init) => {
      seenUrl = url;
      seenHeaders = init.headers;
      return new Response(JSON.stringify({ data: [{ embedding: Array(8).fill(0.5) }] }), { status: 200 });
    },
  });
  await proxied.embedText("hello", { apiKey: "user-ark-key-9876" });
  assert.equal(seenUrl, "http://apisix-gateway.ingress-apisix.svc/egress/volc-ark/api/v3/embeddings/multimodal");
  assert.equal(seenHeaders.authorization, "Bearer user-ark-key-9876");
  assert.equal(seenHeaders.apikey, "egress-secret-123456");
});

test("video-index-worker routes dynamic Ark requests through APISIX egress without marking envConfigured true", async (t) => {
  let seenPath = "";
  let seenAuth = "";
  let seenAPIKey = "";
  const mockAPISIX = createHttpServer((req, res) => {
    seenPath = req.url;
    seenAuth = req.headers.authorization || "";
    seenAPIKey = req.headers.apikey || "";
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ data: [{ embedding: Array(8).fill(0.125) }] }));
  });
  await new Promise((resolve) => mockAPISIX.listen(0, "127.0.0.1", resolve));
  t.after(() => mockAPISIX.close());
  const apisixPort = mockAPISIX.address().port;

  const port = await freePort();
  const token = "worker-egress-token-012345678901";
  const worker = spawn("node", ["workers/video-index-worker/server.mjs"], {
    env: {
      PATH: process.env.PATH,
      PORT: String(port),
      VIDEO_INDEX_WORKER_TOKEN: token,
      VIDEO_ASR_URL: "http://127.0.0.1:8080/internal/v1/video/asr",
      ALLOW_PRIVATE_INTEGRATION_ENDPOINTS: "true",
      VIDEO_ARK_BASE_URL: `http://127.0.0.1:${apisixPort}/egress/volc-ark/api/v3`,
      APISIX_EGRESS_KEY: "apisix-egress-secret-123456",
    },
    stdio: ["ignore", "pipe", "pipe"],
  });
  t.after(() => worker.kill("SIGTERM"));

  const baseURL = `http://127.0.0.1:${port}`;
  await waitHealth(baseURL);

  const statusRes = await fetch(`${baseURL}/v1/status`, { headers: { authorization: `Bearer ${token}` } });
  assert.equal(statusRes.status, 200);
  assert.deepEqual(await statusRes.json(), { ok: true, envConfigured: false });

  const embedRes = await fetch(`${baseURL}/v1/embed`, {
    method: "POST",
    headers: {
      authorization: `Bearer ${token}`,
      "content-type": "application/json",
      "x-video-ark-api-key": "user-ark-key-123456",
    },
    body: JSON.stringify({ text: "海底珊瑚" }),
  });
  assert.equal(embedRes.status, 200);
  const payload = await embedRes.json();
  assert.equal(payload.embedding.length, 8);
  assert.equal(seenPath, "/egress/volc-ark/api/v3/embeddings/multimodal");
  assert.equal(seenAuth, "Bearer user-ark-key-123456");
  assert.equal(seenAPIKey, "apisix-egress-secret-123456");
});
