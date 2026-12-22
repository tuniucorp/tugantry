import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { loadPiSDK, resolveLiveConfig } from "../prototypes/sdk-three-session.mjs";

test("live config selects the external model key without exposing it", () => {
  assert.deepEqual(resolveLiveConfig({ LOCAL_MODEL_PROVIDER: "deepseek", DEEPSEEK_API_KEY: "secret-value" }), {
    provider: "deepseek", modelId: "deepseek-flash", apiKey: "secret-value",
  });
});

test("live config selects the reviewed LiteLLM alias", () => {
  assert.deepEqual(resolveLiveConfig({
    LOCAL_MODEL_PROVIDER: "litellm",
    LOCAL_MODEL_ID: "deepseek-flash",
    LOCAL_LITELLM_BASE_URL: "https://litellm.example/v1",
    LOCAL_LITELLM_MODELS: "deepseek-flash",
    LITELLM_API_KEY: "litellm-secret",
  }), {
    provider: "litellm",
    modelId: "deepseek-flash",
    apiKey: "litellm-secret",
    liteLLMBaseURL: "https://litellm.example/v1",
    liteLLMModels: ["deepseek-flash"],
  });
});

test("Pi 0.84.0 image exports the AgentSession concurrency surface", async () => {
  const sdk = await loadPiSDK(process.env.PI_SDK_MODULE);
  assert.equal(typeof sdk.createAgentSession, "function");
  assert.equal(typeof sdk.SessionManager.create, "function");
  const packageJSON = JSON.parse(await readFile(new URL("../node_modules/@earendil-works/pi-coding-agent/package.json", import.meta.url), "utf8"));
  assert.equal(packageJSON.version, "0.84.0");
});
