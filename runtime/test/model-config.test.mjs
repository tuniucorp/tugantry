import test from "node:test";
import assert from "node:assert/strict";
import { buildModelConfig, buildPiArgs, liteLLMReasoningEffort, modelAllowsInternalSkills, modelDataRegion, modelSupportsImageInput, piThinkingLevel, platformSkillPaths } from "../model-config.mjs";

test("external DeepSeek loads the approved platform skills", () => {
  const config = buildModelConfig("deepseek", "deepseek-flash");
  assert.equal(config.providers.deepseek.baseUrl, "https://api.deepseek.com");
  assert.equal(config.providers.deepseek.apiKey, "$TUGANTRY_MODEL_API_KEY");
  const args = buildPiArgs("deepseek", "deepseek-flash", "/workspace/sessions");
  assert.equal(args.includes("--no-skills"), true);
  assert.equal(args.includes("/opt/tugantry/pi/skills/dws"), true);
  assert.equal(args.includes("/opt/tugantry/pi/skills/wecom-cli"), true);
  assert.equal(args.includes("/opt/tugantry/pi/skills/dreamina-cli"), true);
  assert.equal(args.includes("/opt/tugantry/pi/skills/minimax-h3"), true);
  assert.equal(args.includes("/opt/tugantry/pi/skills/hunyuan-3d"), true);
  assert.equal(args.includes("/opt/tugantry/pi/skills/markitdown"), true);
  assert.equal(args.includes("/opt/tugantry/pi/skills/office-documents"), true);
  assert.equal(args.includes("/opt/tugantry/pi/skills/patent-disclosure"), true);
  assert.equal(args.includes("/opt/tugantry/pi/skills/playwright-cli"), true);
  assert.deepEqual([...platformSkillPaths("deepseek")].sort(), [
    "/opt/tugantry/pi/skills/background-task",
    "/opt/tugantry/pi/skills/bind-dingtalk-group",
    "/opt/tugantry/pi/skills/dreamina-cli",
    "/opt/tugantry/pi/skills/dws",
    "/opt/tugantry/pi/skills/flint-chart",
    "/opt/tugantry/pi/skills/grafana-gcx",
    "/opt/tugantry/pi/skills/hunyuan-3d",
    "/opt/tugantry/pi/skills/image-library",
    "/opt/tugantry/pi/skills/local-computer",
    "/opt/tugantry/pi/skills/markitdown",
    "/opt/tugantry/pi/skills/mermaid-diagrams",
    "/opt/tugantry/pi/skills/minimax-h3",
    "/opt/tugantry/pi/skills/office-documents",
    "/opt/tugantry/pi/skills/patent-disclosure",
    "/opt/tugantry/pi/skills/playwright-cli",
    "/opt/tugantry/pi/skills/qichacha",
    "/opt/tugantry/pi/skills/readonly-subagent",
    "/opt/tugantry/pi/skills/scheduled-task",
    "/opt/tugantry/pi/skills/scm-git",
    "/opt/tugantry/pi/skills/skill-creator",
    "/opt/tugantry/pi/skills/tencent-ocr",
    "/opt/tugantry/pi/skills/tencent-web-search",
    "/opt/tugantry/pi/skills/video-library",
    "/opt/tugantry/pi/skills/wecom-cli",
    "/opt/tugantry/pi/skills/xiaohongshu-cli",
    "/opt/tugantry/pi/skills/zhihu",
  ]);
  assert.equal(args.includes("/opt/tugantry/pi/skills/github-clone"), false);
  assert.equal(args.includes("/opt/tugantry/pi/skills/internal-mcp"), false);
});

test("shared task policy can remove disabled skills together", () => {
  const paths = platformSkillPaths("litellm", "deepseek-flash", ["qichacha", "zhihu"]);
  assert.equal(paths.some((path) => path.endsWith("/qichacha")), false);
  assert.equal(paths.some((path) => path.endsWith("/zhihu")), false);
});

test("DeepSeek rejects deprecated and arbitrary model IDs", () => {
  assert.equal(modelSupportsImageInput("deepseek", "deepseek-flash"), true);
  assert.throws(() => buildModelConfig("deepseek", "deepseek-v4-pro"));
  assert.throws(() => buildModelConfig("deepseek", "deepseek-chat"));
  assert.throws(() => buildModelConfig("deepseek", "other"));
});

test("retired internal providers are rejected", () => {
  assert.throws(() => buildModelConfig("deepseek-internal", "deepseek-flash"));
  assert.throws(() => buildModelConfig("tugantry-internal", "internal-model"));
});

test("retired runtime does not load a design skill", () => {
  const regular = platformSkillPaths("litellm", "deepseek-flash", [], "codex");
  const design = platformSkillPaths("litellm", "deepseek-flash", [], "open-design");
  assert.equal(regular.includes("/opt/tugantry/pi/skills/open-design"), false);
  assert.equal(design.includes("/opt/tugantry/pi/skills/open-design"), false);
});

test("LiteLLM supports only reviewed domestic models and loads platform skills", () => {
  const reviewedModels = ["deepseek-flash"];
  const options = { liteLLMBaseURL: "https://litellm.example/v1", liteLLMModels: reviewedModels };
  const config = buildModelConfig("litellm", "deepseek-flash", options);
  assert.equal(config.providers.litellm.baseUrl, "https://litellm.example/v1");
  assert.equal(config.providers.litellm.api, "openai-responses");
  assert.equal(config.providers.litellm.apiKey, "$TUGANTRY_MODEL_API_KEY");
  assert.equal(config.providers.litellm.models[0].reasoning, true);
  assert.throws(() => buildModelConfig("litellm", "unreviewed-model", options));
  assert.deepEqual(config.providers.litellm.models.map(({ id }) => id), reviewedModels);
  for (const modelId of reviewedModels) assert.equal(buildModelConfig("litellm", modelId, options).providers.litellm.models[0].id, modelId);
  assert.equal(modelSupportsImageInput("litellm", "deepseek-flash"), true);
  assert.deepEqual(config.providers.litellm.models[0].input, ["text", "image"]);
  for (const modelId of ["kimi-k3", "claude-fable-5", "gpt-5.6-sol", "glm-5.2", "deepseek-v4-pro"]) {
    assert.throws(() => buildModelConfig("litellm", modelId, { ...options, liteLLMModels: [...reviewedModels, modelId] }));
    assert.equal(modelDataRegion("litellm", modelId), "unsupported");
    assert.equal(modelAllowsInternalSkills("litellm", modelId), false);
  }
  assert.throws(() => buildModelConfig("litellm", "unconfigured-custom-model", options));
  const customConfig = buildModelConfig("litellm", "deepseek-chat", { ...options, liteLLMModels: [...reviewedModels, "deepseek-chat"] });
  assert.equal(customConfig.providers.litellm.models[0].id, "deepseek-chat");
  assert.equal(customConfig.providers.litellm.api, "openai-completions");
  assert.equal(modelDataRegion("litellm", "deepseek-chat", ["deepseek-chat"]), "domestic");
  assert.equal(modelAllowsInternalSkills("litellm", "deepseek-chat", ["deepseek-chat"]), true);
  assert.equal(modelSupportsImageInput("litellm", "deepseek-chat", ["deepseek-chat"]), true);
  const directDeepSeek = buildModelConfig("deepseek", "deepseek-chat", { liteLLMModels: ["deepseek-chat"] });
  assert.equal(directDeepSeek.providers.deepseek.models[0].id, "deepseek-chat");
  assert.equal(directDeepSeek.providers.deepseek.api, "openai-completions");
  const anthropicConfig = buildModelConfig("anthropic", "claude-sonnet-4-20250514", { liteLLMModels: ["claude-sonnet-4-20250514"] });
  assert.equal(anthropicConfig.providers.anthropic.api, "anthropic-messages");
  assert.equal(anthropicConfig.providers.anthropic.models[0].id, "claude-sonnet-4-20250514");
  assert.equal(buildModelConfig("litellm", "deepseek-flash", { ...options, liteLLMBaseURL: "http://litellm.example/v1" }).providers.litellm.baseUrl, "http://litellm.example/v1");
  assert.throws(() => buildModelConfig("litellm", "deepseek-flash", { ...options, liteLLMBaseURL: "https://user:pass@litellm.example/v1" }));

  for (const modelId of reviewedModels) {
    const paths = platformSkillPaths("litellm", modelId);
    for (const skill of ["dws", "wecom-cli", "qichacha", "zhihu", "grafana-gcx", "scm-git", "markitdown"]) {
      assert.equal(paths.includes(`/opt/tugantry/pi/skills/${skill}`), true, `${modelId} should load ${skill}`);
    }
  }
  const deepSeekArgs = buildPiArgs("litellm", "deepseek-flash", "/workspace/sessions");
  assert.equal(deepSeekArgs.includes("/opt/tugantry/pi/skills/markitdown"), true);
  assert.equal(deepSeekArgs.includes("/opt/tugantry/pi/skills/scm-git"), true);

  assert.equal(modelDataRegion("litellm", "deepseek-flash"), "domestic");
  assert.equal(modelDataRegion("litellm", "glm-5.2"), "unsupported");
  assert.equal(modelDataRegion("litellm", "kimi-k3"), "unsupported");
});

test("supported domestic models do not inherit retired model reasoning settings", () => {
  assert.equal(liteLLMReasoningEffort("glm-5.2"), null);
  assert.equal(piThinkingLevel("litellm", "glm-5.2"), null);
  assert.equal(liteLLMReasoningEffort("kimi-k3"), null);
  assert.equal(liteLLMReasoningEffort("deepseek-flash"), "high");
  assert.equal(piThinkingLevel("litellm", "deepseek-flash"), "high");
  assert.equal(piThinkingLevel("litellm", "deepseek-flash", "medium"), "medium");
  assert.equal(piThinkingLevel("litellm", "deepseek-flash", "xhigh"), "xhigh");
  assert.equal(piThinkingLevel("litellm", "deepseek-flash", "low"), "high");
  assert.equal(piThinkingLevel("deepseek", "deepseek-flash"), null);
});

test("LiteLLM DeepSeek Flash uses the deployed input and output limits", () => {
  const config = buildModelConfig("litellm", "deepseek-flash", {
    liteLLMBaseURL: "https://litellm.example/v1",
    liteLLMModels: ["deepseek-flash"],
  });
  assert.equal(config.providers.litellm.api, "openai-responses");
  assert.deepEqual(config.providers.litellm.compat, { sendSessionIdHeader: false, supportsLongCacheRetention: false });
  const model = config.providers.litellm.models[0];
  assert.equal(model.reasoning, true);
  assert.equal(model.contextWindow, 256000);
  assert.equal(model.maxTokens, 128000);
});

test("employee-disabled skills are removed after model availability filtering", () => {
  const domestic = platformSkillPaths("litellm", "deepseek-flash", ["dws", "zhihu", "markitdown"]);
  assert.equal(domestic.includes("/opt/tugantry/pi/skills/dws"), false);
  assert.equal(domestic.includes("/opt/tugantry/pi/skills/zhihu"), false);
  assert.equal(domestic.includes("/opt/tugantry/pi/skills/markitdown"), false);
  assert.equal(domestic.includes("/opt/tugantry/pi/skills/qichacha"), true);

  const openAI = platformSkillPaths("openai", "gpt-5.6-sol", ["qichacha"]);
  assert.equal(openAI.includes("/opt/tugantry/pi/skills/qichacha"), false);
  assert.equal(openAI.includes("/opt/tugantry/pi/skills/markitdown"), true);
  assert.equal(openAI.includes("/opt/tugantry/pi/skills/dws"), false);
  assert.equal(modelAllowsInternalSkills("openai", "gpt-5.6-sol"), false);
});

test("deepseek-flash keeps native Responses, vision and company skills", () => {
  const config = buildModelConfig("litellm", "deepseek-flash", {liteLLMBaseURL:"https://litellm.example/v1",liteLLMModels:["deepseek-flash"]});
  assert.equal(config.providers.litellm.api,"openai-responses");
  assert.deepEqual(config.providers.litellm.models[0].input,["text","image"]);
  assert.equal(config.providers.litellm.models[0].contextWindow,256000);
  assert.equal(config.providers.litellm.models[0].reasoning,true);
});

test("disabled SCM skill opt-out removes scm-git path", () => {
  assert.ok(!platformSkillPaths("litellm", "deepseek-flash", ["scm-git"]).some(path => path.endsWith("/scm-git")));
});
