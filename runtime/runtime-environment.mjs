export function finalizeRuntimeEnvironment(provider, env = process.env) {
  delete env.TUGANTRY_MODEL_API_KEY;
  delete env.TUGANTRY_DEEPSEEK_API_KEY;
  delete env.TUGANTRY_LITELLM_API_KEY;
  delete env.TUGANTRY_LITELLM_CODEX_API_KEY;
  delete env.TUGANTRY_LITELLM_BASE_URL;
  delete env.TUGANTRY_LITELLM_MODELS;
  delete env.TUGANTRY_MODEL_PROXY_MODE;
  delete env.BRIDGE_TOKEN;
  delete env.TUGANTRY_TASK_ADMIN_TOKEN;
  delete env.TUGANTRY_TASK_ADMIN_URL;
  delete env.TUGANTRY_SCM_TOKEN;
  delete env.TUGANTRY_GITEA_GIT_URL;
  for (const key of Object.keys(env)) {
    if (/_(?:TOKEN|SECRET|PASSWORD|API_KEY|PRIVATE_KEY|ACCESS_KEY)$/iu.test(key) && key !== "MCP_TOKEN") {
      delete env[key];
    }
  }
  if (!["deepseek", "litellm"].includes(provider)) {
    delete env.MCP_TOKEN;
  }
  return env;
}
