import assert from "node:assert/strict";
import test from "node:test";

import { finalizeRuntimeEnvironment } from "../runtime-environment.mjs";

test("external DeepSeek retains the MCP credential while stripping model and secret tokens", () => {
  const env = finalizeRuntimeEnvironment("deepseek", { TUGANTRY_MODEL_API_KEY:"model", TUGANTRY_DEEPSEEK_API_KEY:"platform-model", CUSTOM_API_KEY:"custom", MCP_TOKEN:"mcp" });
  assert.equal(env.TUGANTRY_MODEL_API_KEY, undefined); assert.equal(env.TUGANTRY_DEEPSEEK_API_KEY, undefined); assert.equal(env.MCP_TOKEN, "mcp"); assert.equal(env.CUSTOM_API_KEY, undefined);
});

test("arbitrary token environment variables never enter Agent tool subprocesses", () => {
  const env = finalizeRuntimeEnvironment("deepseek", { SERVICE_TOKEN:"token", CUSTOM_SECRET:"secret", OTHER_PASSWORD:"pw" });
  assert.equal(env.SERVICE_TOKEN, undefined); assert.equal(env.CUSTOM_SECRET, undefined); assert.equal(env.OTHER_PASSWORD, undefined);
});

test("LiteLLM and SCM gateway credentials are removed while approved tool credentials remain", () => {
  const env = finalizeRuntimeEnvironment("litellm", { TUGANTRY_MODEL_API_KEY: "runtime-key", TUGANTRY_LITELLM_API_KEY: "virtual-key", TUGANTRY_LITELLM_CODEX_API_KEY: "codex-key", TUGANTRY_LITELLM_BASE_URL: "https://litellm.example/v1", TUGANTRY_LITELLM_MODELS: "approved-model", BRIDGE_TOKEN: "bridge", TUGANTRY_TASK_ADMIN_TOKEN: "admin", TUGANTRY_TASK_ADMIN_URL: "http://backend/internal", TUGANTRY_SCM_TOKEN: "scm-runtime", TUGANTRY_GITEA_GIT_URL: "http://backend/internal/v1/gitea/git", MCP_TOKEN: "mcp" });
  assert.equal(env.TUGANTRY_MODEL_API_KEY, undefined);
  assert.equal(env.TUGANTRY_LITELLM_API_KEY, undefined);
  assert.equal(env.TUGANTRY_LITELLM_CODEX_API_KEY, undefined);
  assert.equal(env.TUGANTRY_LITELLM_BASE_URL, undefined);
  assert.equal(env.TUGANTRY_LITELLM_MODELS, undefined);
  assert.equal(env.BRIDGE_TOKEN, undefined);
  assert.equal(env.TUGANTRY_TASK_ADMIN_TOKEN, undefined);
  assert.equal(env.TUGANTRY_TASK_ADMIN_URL, undefined);
  assert.equal(env.TUGANTRY_SCM_TOKEN, undefined);
  assert.equal(env.TUGANTRY_GITEA_GIT_URL, undefined);
  assert.equal(env.MCP_TOKEN, "mcp");
});
