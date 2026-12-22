import test from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

const BRIDGE_PATH = resolve(import.meta.dirname, "../bridge.mjs");

async function startBridgeProcess(extraEnv = {}) {
  const workspace = mkdtempSync(join(tmpdir(), "tugantry-bridge-llm-"));
  const child = spawn(process.execPath, [BRIDGE_PATH], {
    env: {
      PATH: process.env.PATH,
      HOME: workspace,
      PORT: "0",
      BRIDGE_TOKEN: "test-bridge-token-1234567890123456",
      RESOURCE_KEY: "*",
      TUGANTRY_RUNTIME_ENGINE: "pi",
      TUGANTRY_MODEL_PROVIDER: "deepseek",
      TUGANTRY_MODEL_ID: "deepseek-chat",
      TUGANTRY_LITELLM_MODELS: "deepseek-chat,deepseek-reasoner",
      PI_WORKSPACE: workspace,
      PI_SESSION_DIR: join(workspace, ".tugantry/pi/sessions"),
      ...extraEnv,
    },
    stdio: ["ignore", "pipe", "pipe"],
  });

  let stderr = "";
  const cleanup = async () => {
    if (!child.killed && child.exitCode === null) {
      child.kill("SIGTERM");
      await new Promise((r) => child.once("exit", r));
    }
    rmSync(workspace, { recursive: true, force: true });
  };

  let port;
  try {
    port = await new Promise((resolvePort, reject) => {
      let buffer = "";
      const timer = setTimeout(() => reject(new Error(`timed out waiting for bridge startup. stderr=${stderr}`)), 10000);
      child.once("exit", (code) => {
        clearTimeout(timer);
        reject(new Error(`bridge exited early (${code}): ${stderr}`));
      });
      child.stderr.on("data", (chunk) => {
        const text = chunk.toString();
        stderr += text;
        buffer += text;
        for (const line of buffer.split(/\r?\n/u)) {
          if (!line.trim()) continue;
          try {
            const parsed = JSON.parse(line);
            if (parsed.event === "supervisor_listening" && Number.isInteger(parsed.port)) {
              clearTimeout(timer);
              resolvePort(parsed.port);
              return;
            }
          } catch {
            // Wait for complete JSON line.
          }
        }
      });
    });
  } catch (error) {
    await cleanup();
    throw error;
  }

  return {
    baseURL: `http://127.0.0.1:${port}`,
    cleanup,
  };
}

test("bridge boots in compose mode without API key and accepts POST /v1/llm-config", async (t) => {
  const bridge = await startBridgeProcess();
  t.after(bridge.cleanup);

  const token = "test-bridge-token-1234567890123456";
  const headers = {
    Authorization: `Bearer ${token}`,
    "X-TuGantry-Principal": "employee-test-1",
    "Content-Type": "application/json",
  };

  const readyBefore = await fetch(`${bridge.baseURL}/readyz`, { headers: { Authorization: headers.Authorization } });
  assert.equal(readyBefore.status, 200);
  const readyBeforeBody = await readyBefore.json();
  assert.equal(readyBeforeBody.ok, true);
  assert.equal(readyBeforeBody.llmConfigured, false);

  const updateRes = await fetch(`${bridge.baseURL}/v1/llm-config`, {
    method: "POST",
    headers,
    body: JSON.stringify({
      provider: "deepseek",
      baseUrl: "https://api.deepseek.com/v1",
      modelId: "deepseek-reasoner",
      models: ["deepseek-reasoner", "deepseek-chat"],
      apiKey: "sk-compose-dynamic-1234567890",
    }),
  });
  assert.equal(updateRes.status, 200);
  const updateBody = await updateRes.json();
  assert.equal(updateBody.ok, true);
  assert.equal(updateBody.llmConfigured, true);
  assert.equal(updateBody.modelId, "deepseek-reasoner");

  const readyAfter = await fetch(`${bridge.baseURL}/readyz`, { headers: { Authorization: headers.Authorization } });
  assert.equal(readyAfter.status, 200);
  const readyAfterBody = await readyAfter.json();
  assert.equal(readyAfterBody.llmConfigured, true);

  // Verify skills endpoint reflects updated model catalog cleanly.
  const skillsRes = await fetch(`${bridge.baseURL}/v1/skills?modelId=deepseek-reasoner`, { headers });
  assert.equal(skillsRes.status, 200);
});

test("bridge boots per-user k8s runtime without initial API key for UI onboarding", async (t) => {
  const bridge = await startBridgeProcess({
    RESOURCE_KEY: "employee-k8s-owner-1234",
    TUGANTRY_MODEL_PROVIDER: "deepseek",
    TUGANTRY_MODEL_ID: "deepseek-flash",
    TUGANTRY_LITELLM_MODELS: "deepseek-flash",
    TUGANTRY_LITELLM_BASE_URL: "https://api.deepseek.com/v1",
  });
  t.after(bridge.cleanup);

  const token = "test-bridge-token-1234567890123456";
  const readyRes = await fetch(`${bridge.baseURL}/readyz`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  assert.equal(readyRes.status, 200);
  const readyBody = await readyRes.json();
  assert.equal(readyBody.ok, true);
  assert.equal(readyBody.llmConfigured, false);

  const turnRes = await fetch(`${bridge.baseURL}/v1/tasks/abcd/turns`, {
    method: "POST",
    headers: {
      Authorization: `Bearer ${token}`,
      "X-TuGantry-Principal": "employee-k8s-owner-1234",
      "X-TuGantry-Domain-Username": "alice",
      "Content-Type": "application/json",
    },
    body: JSON.stringify({ principal: "employee-k8s-owner-1234", actor: "employee-k8s-owner-1234", message: "hello", runId: "a".repeat(32), traceId: "a".repeat(32) }),
  });
  assert.ok([400, 500, 503].includes(turnRes.status), `unexpected status=${turnRes.status}`);
  const turnBody = await turnRes.json();
  assert.equal(turnBody.error, "model_api_key_required");
});

test("bridge boots in zero-key model proxy mode and allows key-free /v1/llm-config refresh", async (t) => {
  const bridge = await startBridgeProcess({
    RESOURCE_KEY: "oidc:proxy-user-1",
    TUGANTRY_MODEL_PROXY_MODE: "1",
    TUGANTRY_MODEL_PROVIDER: "deepseek",
    TUGANTRY_MODEL_ID: "deepseek-chat",
    TUGANTRY_LITELLM_MODELS: "deepseek-chat,deepseek-reasoner",
    TUGANTRY_LITELLM_BASE_URL: "http://127.0.0.1:8080/internal/v1/model-proxy",
  });
  t.after(bridge.cleanup);

  const token = "test-bridge-token-1234567890123456";
  const readyRes = await fetch(`${bridge.baseURL}/readyz`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  assert.equal(readyRes.status, 200);
  const readyBody = await readyRes.json();
  assert.equal(readyBody.ok, true);
  assert.equal(readyBody.llmConfigured, true);
});

test("bridge in compose model proxy mode accepts key-free POST /v1/llm-config metadata sync", async (t) => {
  const bridge = await startBridgeProcess({
    RESOURCE_KEY: "*",
    TUGANTRY_MODEL_PROXY_MODE: "1",
    TUGANTRY_MODEL_PROVIDER: "deepseek",
    TUGANTRY_MODEL_ID: "deepseek-chat",
    TUGANTRY_LITELLM_MODELS: "deepseek-chat",
    TUGANTRY_LITELLM_BASE_URL: "http://127.0.0.1:8080/internal/v1/model-proxy",
  });
  t.after(bridge.cleanup);

  const token = "test-bridge-token-1234567890123456";
  const res = await fetch(`${bridge.baseURL}/v1/llm-config`, {
    method: "POST",
    headers: {
      Authorization: `Bearer ${token}`,
      "X-TuGantry-Principal": "employee-proxy-1",
      "Content-Type": "application/json",
    },
    body: JSON.stringify({
      provider: "anthropic",
      modelId: "claude-sonnet-4",
      models: ["claude-sonnet-4", "deepseek-chat"],
    }),
  });
  assert.equal(res.status, 200);
  const body = await res.json();
  assert.equal(body.ok, true);
  assert.equal(body.provider, "anthropic");
  assert.equal(body.modelId, "claude-sonnet-4");
  assert.equal(body.baseUrl, "http://127.0.0.1:8080/internal/v1/model-proxy");
});
