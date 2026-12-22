import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import test from "node:test";
import { mergeAdjacent } from "./pipeline.mjs";
import { ARK_EMBEDDING_MODEL, ARK_VISION_MODEL, createVolcArkClient, embedding } from "./volc-ark.mjs";

const serverPath = process.env.VIDEO_INDEX_WORKER_SERVER || new URL("./server.mjs", import.meta.url).pathname;
const port = 18999;
const token = "video-index-test-token-012345678901";
let child;

test.before(async () => {
  child = spawn(process.execPath, [serverPath], { env: { ...process.env, PORT: String(port), VIDEO_INDEX_WORKER_TOKEN: token, VIDEO_ARK_API_KEY: "test-api-key", VIDEO_ASR_URL: "http://127.0.0.1:18080/internal/v1/video/asr" }, stdio: ["ignore", "ignore", "pipe"] });
  for (let attempt = 0; attempt < 50; attempt += 1) {
    try { const response = await fetch(`http://127.0.0.1:${port}/healthz`); if (response.ok) return; } catch {}
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
  throw new Error("video index worker did not become ready");
});
test.after(() => child?.kill("SIGTERM"));

test("worker rejects missing credentials and malformed embedding input", async () => {
  let response = await fetch(`http://127.0.0.1:${port}/v1/embed`, { method: "POST", body: "{}" });
  assert.equal(response.status, 401);
  response = await fetch(`http://127.0.0.1:${port}/v1/embed`, { method: "POST", headers: { authorization: `Bearer ${token}`, "content-type": "application/json" }, body: "{}" });
  assert.equal(response.status, 400);
});

test("worker rejects an unsupported media type before decoding", async () => {
  const response = await fetch(`http://127.0.0.1:${port}/v1/analyze`, { method: "POST", headers: { authorization: `Bearer ${token}`, "content-type": "text/plain" }, body: Buffer.alloc(16) });
  assert.equal(response.status, 415);
});

test("image endpoint rejects unsupported media before model calls", async () => {
  const response = await fetch(`http://127.0.0.1:${port}/v1/images/analyze`, { method: "POST", headers: { authorization: `Bearer ${token}`, "content-type": "image/gif" }, body: Buffer.alloc(16) });
  assert.equal(response.status, 415);
});

test("only adjacent semantically similar scenes are merged", () => {
  const scenes = [
    { start: 0, end: 10, textEmbedding: [1, 0] },
    { start: 10, end: 20, textEmbedding: [.99, .01] },
    { start: 20, end: 30, textEmbedding: [0, 1] },
    { start: 30, end: 40, textEmbedding: [1, 0] },
  ];
  const groups = mergeAdjacent(scenes);
  assert.deepEqual(groups.map((group) => group.length), [2, 1, 1]);
});

test("Ark client uses fixed visual and multimodal embedding models", async () => {
  const calls = [];
  const fetchImpl = async (url, init) => {
    calls.push({ url, body: JSON.parse(init.body), authorization: init.headers.authorization });
    if (url.endsWith("/chat/completions")) return new Response(JSON.stringify({ choices: [{ message: { content: JSON.stringify({ title: "登机", summary: "旅客登机", ocrText: "", labels: ["机场"], semanticGroup: "出行", confidence: .9 }) } }] }));
    return new Response(JSON.stringify({ data: [{ embedding: [[1, 0, 0, 0, 0, 0, 0, 0]] }] }));
  };
  const client = createVolcArkClient({ apiKey: "ark-test-key", fetchImpl });
  assert.equal((await client.describe([{ role: "user", content: "test" }])).title, "登机");
  assert.deepEqual(await client.embedText("旅客登机"), [1, 0, 0, 0, 0, 0, 0, 0]);
  assert.deepEqual(await client.embedImage("aGVsbG8="), [1, 0, 0, 0, 0, 0, 0, 0]);
  assert.equal(calls[0].body.model, ARK_VISION_MODEL);
  assert.equal(calls[1].body.model, ARK_EMBEDDING_MODEL);
  assert.deepEqual(calls[1].body.input, [{ type: "text", text: "旅客登机" }]);
  assert.equal(calls[2].body.input[0].type, "image_url");
  assert.match(calls[2].body.input[0].image_url.url, /^data:image\/jpeg;base64,/u);
  assert.ok(calls.every((call) => call.url.startsWith("https://ark.cn-beijing.volces.com/api/v3/")));
  assert.ok(calls.every((call) => call.authorization === "Bearer ark-test-key"));
});

test("embedding validation rejects malformed provider output", () => {
  assert.throws(() => embedding({ data: [{ embedding: [1, Number.NaN, 3] }] }), /invalid_embedding/);
});
