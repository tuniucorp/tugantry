import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { createServer } from "node:http";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import { finalizeRuntimeEnvironment } from "../runtime-environment.mjs";
import { captureToolProxyTargets, forwardToolProxyRequest, postBridgeBroker, registerSyncedPluginTargets, resolveToolProxyTarget } from "../tool-proxy-client.mjs";

const execFileAsync = promisify(execFile);
const zhihuProxy = fileURLToPath(new URL("../zhihu-proxy.mjs", import.meta.url));

test("tool-proxy relay preserves credentials for proxies after finalizeRuntimeEnvironment strips *_TOKEN", async (t) => {
  let backendHeaders = null;
  let backendBody = null;
  const backend = createServer((req, res) => {
    backendHeaders = req.headers;
    const chunks = [];
    req.on("data", (chunk) => chunks.push(chunk));
    req.on("end", () => {
      backendBody = Buffer.concat(chunks);
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ exitCode: 0, stdout: "ok:hot\n", stderr: "" }));
    });
  });
  await new Promise((resolve) => backend.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise((resolve) => backend.close(resolve)));
  const backendPort = backend.address().port;

  const secretToken = "z".repeat(40);
  const pluginToken = "p".repeat(40);
  const env = {
    PATH: process.env.PATH || "",
    TUGANTRY_ZHIHU_URL: `http://127.0.0.1:${backendPort}/internal/v1/zhihu/execute`,
    TUGANTRY_ZHIHU_PRINCIPAL: "user-123",
    TUGANTRY_ZHIHU_TOKEN: secretToken,
    TUGANTRY_MEDIA_URL: `http://127.0.0.1:${backendPort}/internal/v1/media/process`,
    TUGANTRY_MEDIA_PRINCIPAL: "user-123",
    TUGANTRY_MEDIA_TOKEN: "m".repeat(40),
    TUGANTRY_PLUGINS: JSON.stringify([{ id: "erp-tool", cli: "erp", name: "ERP", version: "1.0.0", description: "ERP", allowedSubcommands: ["stock"] }]),
    TUGANTRY_PLUGIN_BACKEND_URL: `http://127.0.0.1:${backendPort}/internal/v1/plugins`,
    TUGANTRY_PLUGIN_PRINCIPAL: "user-123",
    TUGANTRY_PLUGIN_TOKEN: pluginToken,
  };

  // Bridge captures targets before finalizeRuntimeEnvironment clears tokens from process.env
  const targets = captureToolProxyTargets(env);
  finalizeRuntimeEnvironment("litellm", env);
  assert.equal(env.TUGANTRY_ZHIHU_TOKEN, undefined);
  assert.equal(env.TUGANTRY_PLUGIN_TOKEN, undefined);

  const bridge = createServer((req, res) => {
    const pathname = new URL(req.url, "http://127.0.0.1").pathname;
    if (pathname.startsWith("/internal/v1/tool-proxy/")) {
      return forwardToolProxyRequest(targets, pathname.slice("/internal/v1/tool-proxy/".length), req, res);
    }
    res.writeHead(404).end();
  });
  await new Promise((resolve) => bridge.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise((resolve) => bridge.close(resolve)));
  const bridgePort = bridge.address().port;

  // Relay target uses loopback bridge without token in child env
  const relayTarget = resolveToolProxyTarget({
    url: env.TUGANTRY_ZHIHU_URL,
    principal: env.TUGANTRY_ZHIHU_PRINCIPAL,
    token: env.TUGANTRY_ZHIHU_TOKEN,
    tool: "zhihu",
    minTokenLength: 32,
    env: { ...env, BRIDGE_PORT: String(bridgePort) },
  });
  assert.equal(relayTarget.direct, false);
  assert.equal(relayTarget.endpoint, `http://127.0.0.1:${bridgePort}/internal/v1/tool-proxy/zhihu`);

  const childRes = await execFileAsync(process.execPath, [zhihuProxy, "call", "hot", "{}"], {
    env: { ...env, BRIDGE_PORT: String(bridgePort) },
  });
  assert.equal(childRes.stdout.trim(), "ok:hot");
  assert.equal(backendHeaders.authorization, `Bearer ${secretToken}`);
  assert.equal(backendHeaders["x-tugantry-principal"], "user-123");
  assert.deepEqual(JSON.parse(backendBody.toString("utf8")), { argv: ["call", "hot", "{}"] });

  // Binary + media custom headers forwarding through relay
  const rawPayload = Buffer.from([0x00, 0x01, 0x02, 0xff]);
  const mediaRes = await fetch(`http://127.0.0.1:${bridgePort}/internal/v1/tool-proxy/media`, {
    method: "POST",
    headers: {
      "content-type": "application/octet-stream",
      "x-tugantry-media-operation": "probe",
      "x-tugantry-input-extension": ".mp4",
    },
    body: rawPayload,
  });
  assert.equal(mediaRes.status, 200);
  assert.equal(backendHeaders["x-tugantry-media-operation"], "probe");
  assert.equal(backendHeaders["x-tugantry-input-extension"], ".mp4");
  assert.deepEqual(backendBody, rawPayload);

  // Plugin target works too
  const pluginRes = await fetch(`http://127.0.0.1:${bridgePort}/internal/v1/tool-proxy/plugin/erp-tool`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ argv: ["stock"] }),
  });
  assert.equal(pluginRes.status, 200);
  assert.equal(backendHeaders.authorization, `Bearer ${pluginToken}`);

  // Unconfigured tool returns 503 JSON error
  const unconfigured = await fetch(`http://127.0.0.1:${bridgePort}/internal/v1/tool-proxy/unknown`, { method: "POST" });
  assert.equal(unconfigured.status, 503);
});

test("multi-principal Compose sync isolates plugin tokens per user and injects Codex task/run headers", async (t) => {
  let seenHeaders = null;
  const backend = createServer((req, res) => {
    seenHeaders = req.headers;
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ exitCode: 0, stdout: "ok\n", stderr: "" }));
  });
  await new Promise((resolve) => backend.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise((resolve) => backend.close(resolve)));
  const backendPort = backend.address().port;

  const targets = new Map();
  registerSyncedPluginTargets(targets, {
    plugins: [{ id: "jira-sync" }],
    pluginBackendUrl: `http://127.0.0.1:${backendPort}/internal/v1/plugins`,
    principal: "dev-alice",
    tokens: { "jira-sync": "a".repeat(64) },
    multiPrincipal: true,
  });
  registerSyncedPluginTargets(targets, {
    plugins: [{ id: "jira-sync" }],
    pluginBackendUrl: `http://127.0.0.1:${backendPort}/internal/v1/plugins`,
    principal: "dev-bob",
    tokens: { "jira-sync": "b".repeat(64) },
    multiPrincipal: true,
  });

  const bridge = createServer((req, res) => {
    const pathname = new URL(req.url, "http://127.0.0.1").pathname;
    if (pathname === "/internal/v1/tool-proxy/plugin/jira-sync") {
      return forwardToolProxyRequest(targets, "plugin/jira-sync", req, res, {
        principal: req.headers["x-test-principal"],
        taskId: "a".repeat(32),
        runId: "r".repeat(32),
      });
    }
    res.writeHead(404).end();
  });
  await new Promise((resolve) => bridge.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise((resolve) => bridge.close(resolve)));
  const bridgePort = bridge.address().port;

  const bobRes = await fetch(`http://127.0.0.1:${bridgePort}/internal/v1/tool-proxy/plugin/jira-sync`, {
    method: "POST",
    headers: { "content-type": "application/json", "x-test-principal": "dev-bob" },
    body: JSON.stringify({ argv: ["create"] }),
  });
  assert.equal(bobRes.status, 200);
  assert.equal(seenHeaders.authorization, `Bearer ${"b".repeat(64)}`);
  assert.equal(seenHeaders["x-tugantry-principal"], "dev-bob");
  assert.equal(seenHeaders["x-tugantry-task-id"], "a".repeat(32));
  assert.equal(seenHeaders["x-tugantry-run-id"], "r".repeat(32));
});

test("postBridgeBroker posts JSON, maps HTTP errors, and reports unavailable brokers", async (t) => {
  let mode = "ok";
  const server = createServer((req, res) => {
    req.resume();
    if (mode === "ok") {
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ ok: true }));
    } else if (mode === "err") {
      res.writeHead(400, { "content-type": "application/json" });
      res.end(JSON.stringify({ error: "bad_input", status: 400 }));
    } else {
      res.writeHead(502);
      res.end("bad gateway");
    }
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise((resolve) => server.close(resolve)));
  const url = `http://127.0.0.1:${server.address().port}/broker`;

  assert.deepEqual(await postBridgeBroker(url, { action: "list" }), { ok: true });

  mode = "err";
  await assert.rejects(
    () => postBridgeBroker(url, { action: "bad" }, { failedLabel: "test" }),
    /bad_input/,
  );

  mode = "bad";
  await assert.rejects(
    () => postBridgeBroker(url, { action: "bad" }, { failedLabel: "test" }),
    /test request failed \(502\)/,
  );
  await assert.rejects(
    () => postBridgeBroker(url, { action: "bad" }, { onErrorResponse: (b, st) => `custom:${st}:${b.error || "none"}` }),
    /custom:502:none/,
  );
  await assert.rejects(
    () => postBridgeBroker("http://127.0.0.1:1/unreachable", {}, { unavailableMessage: "down" }),
    /down/,
  );
});

test("tool-proxy relay overrides principal from workerContext for multi-principal wecom calls", async (t) => {
  let seenHeaders = null;
  const backend = createServer((req, res) => {
    seenHeaders = req.headers;
    req.resume();
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ exitCode: 0, stdout: "ok\n", stderr: "" }));
  });
  await new Promise((resolve) => backend.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise((resolve) => backend.close(resolve)));

  const wecomToken = "w".repeat(40);
  const targets = captureToolProxyTargets({
    TUGANTRY_WECOM_URL: `http://127.0.0.1:${backend.address().port}/internal/v1/wecom/execute`,
    TUGANTRY_WECOM_PRINCIPAL: "primary-user",
    TUGANTRY_WECOM_TOKEN: wecomToken,
  });

  const bridge = createServer((req, res) => {
    const pathname = new URL(req.url, "http://127.0.0.1").pathname;
    if (pathname === "/internal/v1/tool-proxy/wecom") {
      const cwd = String(req.headers["x-tugantry-cwd"] || "");
      const workerContext = cwd.includes("tenant-bob") ? { principal: "tenant-bob-principal" } : null;
      return forwardToolProxyRequest(targets, "wecom", req, res, workerContext);
    }
    res.writeHead(404).end();
  });
  await new Promise((resolve) => bridge.listen(0, "127.0.0.1", resolve));
  t.after(() => new Promise((resolve) => bridge.close(resolve)));

  const relayTarget = resolveToolProxyTarget({
    url: `http://127.0.0.1:${backend.address().port}/internal/v1/wecom/execute`,
    principal: "primary-user",
    token: "",
    tool: "wecom",
    minTokenLength: 32,
    env: { BRIDGE_PORT: String(bridge.address().port) },
  });
  assert.equal(relayTarget.direct, false);
  assert.ok(relayTarget.headers["x-tugantry-cwd"]);

  const res = await fetch(relayTarget.endpoint, {
    method: "POST",
    headers: { "content-type": "application/json", "x-tugantry-cwd": "/workspace/.tugantry/local-users/tenant-bob/workspace" },
    body: JSON.stringify({ argv: ["identity", "whoami"] }),
  });
  assert.equal(res.status, 200);
  assert.equal(seenHeaders.authorization, `Bearer ${wecomToken}`);
  assert.equal(seenHeaders["x-tugantry-principal"], "tenant-bob-principal");
});
