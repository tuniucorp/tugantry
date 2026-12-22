import test from "node:test";
import assert from "node:assert/strict";
import { createServer } from "node:http";
import { ModelProxyRelay } from "../model-proxy-relay.mjs";

test("ModelProxyRelay keeps runtime token in Node memory, supports /p/:principal SSE streaming, and accepts x-api-key", async (t) => {
  const seen = [];
  const backendMock = createServer((req, res) => {
    let raw = "";
    req.setEncoding("utf8");
    req.on("data", (chunk) => { raw += chunk; });
    req.on("end", () => {
      seen.push({
        method: req.method,
        url: req.url,
        runtimeToken: req.headers["x-tugantry-runtime-token"],
        principal: req.headers["x-tugantry-principal"],
        authorization: req.headers.authorization || "",
        xApiKey: req.headers["x-api-key"] || "",
        anthropicVersion: req.headers["anthropic-version"] || "",
        raw,
      });
      res.writeHead(200, { "Content-Type": "text/event-stream" });
      res.write('data: {"ok":true}\n\n');
      res.end("data: [DONE]\n\n");
    });
  });

  await new Promise((resolve) => backendMock.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise((resolve) => backendMock.close(resolve)));

  const runtimeToken = "runtime-bridge-secret-token-1234567890";
  const relay = new ModelProxyRelay({
    upstreamBaseURL: `http://127.0.0.1:${backendMock.address().port}/internal/v1/model-proxy`,
    runtimeToken,
  });
  const baseURL = await relay.start();
  t.after(() => relay.stop());

  assert.notEqual(relay.clientKey, runtimeToken);
  assert.ok(relay.clientKey.length >= 32);

  // 1. Unauthorized loopback caller fails 401.
  const unauth = await fetch(`${baseURL}/p/oidc%3Aalice/chat/completions`, {
    method: "POST",
    headers: { Authorization: "Bearer wrong-client-key", "Content-Type": "application/json" },
    body: JSON.stringify({ model: "deepseek-chat" }),
  });
  assert.equal(unauth.status, 401);

  // 2. Disallowed subpath fails 403 locally before reaching backend.
  const forbiddenPath = await fetch(`${baseURL}/p/oidc%3Aalice/key/generate`, {
    method: "POST",
    headers: { Authorization: `Bearer ${relay.clientKey}`, "Content-Type": "application/json" },
    body: JSON.stringify({ model: "deepseek-chat" }),
  });
  assert.equal(forbiddenPath.status, 403);
  assert.equal(seen.length, 0);

  // 3. Per-principal loopback URL for OpenAI/DeepSeek strips loopback client key and injects runtime token + principal.
  const okResp = await fetch(`${relay.baseURLFor("oidc:alice")}/chat/completions`, {
    method: "POST",
    headers: { Authorization: `Bearer ${relay.clientKey}`, "Content-Type": "application/json" },
    body: JSON.stringify({ model: "deepseek-chat" }),
  });
  assert.equal(okResp.status, 200);
  const sseBody = await okResp.text();
  assert.match(sseBody, /\[DONE\]/);
  assert.equal(seen[0].url, "/internal/v1/model-proxy/chat/completions");
  assert.equal(seen[0].runtimeToken, runtimeToken);
  assert.equal(seen[0].principal, "oidc:alice");
  assert.equal(seen[0].authorization, "");
  assert.equal(seen[0].xApiKey, "");

  // 4. Anthropic x-api-key caller works cleanly and passes anthropic-version without leaking x-api-key.
  const antResp = await fetch(`${baseURL}/v1/messages`, {
    method: "POST",
    headers: {
      "x-api-key": relay.clientKey,
      "x-tugantry-principal": "oidc:bob",
      "anthropic-version": "2023-06-01",
      "Content-Type": "application/json",
    },
    body: JSON.stringify({ model: "claude-sonnet-4" }),
  });
  assert.equal(antResp.status, 200);
  assert.equal(seen[1].url, "/internal/v1/model-proxy/v1/messages");
  assert.equal(seen[1].runtimeToken, runtimeToken);
  assert.equal(seen[1].principal, "oidc:bob");
  assert.equal(seen[1].xApiKey, "");
  assert.equal(seen[1].anthropicVersion, "2023-06-01");
});
