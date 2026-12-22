import { isOpenAIModel } from "./openai-models.mjs";
import { companyModelIDs, companyModel } from "./company-model-catalog.mjs";
import { declaredPluginSkillPaths, parseDeclaredPlugins } from "./plugin-loader.mjs";
const tencentSearchSkillArgs = ["--skill", "/opt/tugantry/pi/skills/tencent-web-search"];
const qichachaSkillArgs = ["--skill", "/opt/tugantry/pi/skills/qichacha"];
const zhihuSkillArgs = ["--skill", "/opt/tugantry/pi/skills/zhihu"];
const grafanaGcxSkillArgs = ["--skill", "/opt/tugantry/pi/skills/grafana-gcx"];
const dingtalkSkillArgs = ["--skill", "/opt/tugantry/pi/skills/dws"];
const wecomSkillArgs = ["--skill", "/opt/tugantry/pi/skills/wecom-cli"];
const bindDingTalkGroupSkillArgs = ["--skill", "/opt/tugantry/pi/skills/bind-dingtalk-group"];
const scmGitSkillArgs = ["--skill", "/opt/tugantry/pi/skills/scm-git"];
const scheduledTaskSkillArgs = ["--skill", "/opt/tugantry/pi/skills/scheduled-task"];
const backgroundTaskSkillArgs = ["--skill", "/opt/tugantry/pi/skills/background-task"];
const readonlySubagentSkillArgs = ["--skill", "/opt/tugantry/pi/skills/readonly-subagent"];
const videoLibrarySkillArgs = ["--skill", "/opt/tugantry/pi/skills/video-library"];
const imageLibrarySkillArgs = ["--skill", "/opt/tugantry/pi/skills/image-library"];
const xiaohongshuSkillArgs = ["--skill", "/opt/tugantry/pi/skills/xiaohongshu-cli"];
const dreaminaSkillArgs = ["--skill", "/opt/tugantry/pi/skills/dreamina-cli"];
const markitdownSkillArgs = ["--skill", "/opt/tugantry/pi/skills/markitdown"];
const officeDocumentsSkillArgs = ["--skill", "/opt/tugantry/pi/skills/office-documents"];
const patentDisclosureSkillArgs = ["--skill", "/opt/tugantry/pi/skills/patent-disclosure"];
const flintChartSkillArgs = ["--skill", "/opt/tugantry/pi/skills/flint-chart"];
const mermaidDiagramSkillArgs = ["--skill", "/opt/tugantry/pi/skills/mermaid-diagrams"];
const playwrightSkillArgs = ["--skill", "/opt/tugantry/pi/skills/playwright-cli"];
const localComputerSkillArgs = ["--skill", "/opt/tugantry/pi/skills/local-computer"];
const tencentOCRSkillArgs = ["--skill", "/opt/tugantry/pi/skills/tencent-ocr"];
const fluxPath = "/opt/tugantry/pi/skills/niuflux";
const niuFluxSkillArgs = process.env.TUGANTRY_NIUFLUX_CHAT_ENABLED === "true" ? ["--skill", fluxPath] : [];
export function niuFluxChatInstruction(skillPaths) {
  if (!niuFluxSkillArgs.length) return "";
  if (!skillPaths.includes(fluxPath)) return "New chat image and video generation is unavailable for this task. Do not route these requests to another generator.";
  return "Use only the niuflux Skill for new chat image or video generation. Call prepare with the user's original specifications even for unsupported formats. Follow its exact alternatives, submission and delivery workflow. On failure report the NiuFlux status. Do not offer or invoke a different generator.";
}
const miniMaxSkillArgs = ["--skill", "/opt/tugantry/pi/skills/minimax-h3"];
const hunyuan3DSkillArgs = ["--skill", "/opt/tugantry/pi/skills/hunyuan-3d"];
const publicSkillArgs = [...tencentSearchSkillArgs, ...qichachaSkillArgs, ...zhihuSkillArgs, ...grafanaGcxSkillArgs, ...scmGitSkillArgs, ...scheduledTaskSkillArgs, ...backgroundTaskSkillArgs, ...readonlySubagentSkillArgs, ...videoLibrarySkillArgs, ...imageLibrarySkillArgs, ...xiaohongshuSkillArgs, ...dreaminaSkillArgs, ...niuFluxSkillArgs, ...miniMaxSkillArgs, ...hunyuan3DSkillArgs, ...markitdownSkillArgs, ...officeDocumentsSkillArgs, ...patentDisclosureSkillArgs, ...flintChartSkillArgs, ...mermaidDiagramSkillArgs, ...playwrightSkillArgs, ...localComputerSkillArgs, ...tencentOCRSkillArgs];
const domesticSkillArgs = [...publicSkillArgs, ...dingtalkSkillArgs, ...wecomSkillArgs, ...bindDingTalkGroupSkillArgs];
export const domesticLiteLLMModels = new Set(companyModelIDs.filter(id => companyModel(id).internalSkills));
const retiredPlatformModels = new Set(["deepseek-v4-pro", "deepseek-v4-flash", "deepseek-v4-flash-vision-exp", "kimi-k3", "claude-fable-5", "glm-5.2"]);

export function isConfiguredPlatformModel(modelId = "", liteLLMModels = []) {
  return Boolean(modelId) && !retiredPlatformModels.has(modelId) && !isOpenAIModel(modelId) && (domesticLiteLLMModels.has(modelId) || (Array.isArray(liteLLMModels) && liteLLMModels.includes(modelId)));
}

export function liteLLMReasoningEffort(modelId = "", liteLLMModels = []) {
  if (isOpenAIModel(modelId)) return "medium";
  if (companyModel(modelId)) return companyModel(modelId).defaultEffort;
  return isConfiguredPlatformModel(modelId, liteLLMModels) ? "high" : null;
}

export function piThinkingLevel(provider, modelId = "", reasoningEffort = "high", liteLLMModels = []) {
  if (provider !== "litellm" || !liteLLMReasoningEffort(modelId, liteLLMModels)) return null;
  return ["medium", "high", "xhigh"].includes(reasoningEffort) ? reasoningEffort : "high";
}

export function modelSupportsImageInput(provider, modelId = "", liteLLMModels = []) {
  // The supervisor may host LiteLLM and native OpenAI tasks in one Codex Pod;
  // the reviewed model ID remains sufficient at the attachment boundary.
  if (isOpenAIModel(modelId)) return modelId !== "gpt-5.3-codex-spark";
  if (companyModel(modelId)) return ["litellm", "deepseek"].includes(provider) && companyModel(modelId).images === true;
  return ["litellm", "deepseek", "anthropic", "openai-compatible"].includes(provider) && isConfiguredPlatformModel(modelId, liteLLMModels);
}

export function modelDataRegion(provider, modelId = "", liteLLMModels = []) {
  if (provider === "deepseek" || provider === "anthropic" || provider === "openai-compatible") return "domestic";
  if (provider === "litellm") return isConfiguredPlatformModel(modelId, liteLLMModels) ? "domestic" : "unsupported";
  return "unclassified";
}

export function modelAllowsInternalSkills(provider, modelId = "", liteLLMModels = []) {
  return modelDataRegion(provider, modelId, liteLLMModels) === "domestic";
}

export function canonicalSkillID(id) {
  return id;
}

export function platformSkillPaths(provider, modelId = "", disabledSkills = [], runtimeEngine = process.env.TUGANTRY_RUNTIME_ENGINE || "pi", liteLLMModels = []) {
  const allowInternal = modelAllowsInternalSkills(provider, modelId, liteLLMModels);
  const base = provider === "openai" && isOpenAIModel(modelId)
    ? publicSkillArgs
    : allowInternal
      ? domesticSkillArgs
      : [];
  const args = base.length ? [...base, "--skill", "/opt/tugantry/pi/skills/skill-creator"] : base;
  const disabled = new Set(disabledSkills.map(canonicalSkillID));
  const builtInPaths = args.flatMap((value, index) => value === "--skill" ? [args[index + 1]] : [])
    .filter((path) => path && !disabled.has(path.split("/").pop()));
  const pluginPaths = base.length
    ? declaredPluginSkillPaths(parseDeclaredPlugins(), allowInternal, [...disabled])
    : [];
  return [...builtInPaths, ...pluginPaths];
}

export function buildModelConfig(provider, modelId, { liteLLMBaseURL = "", liteLLMModels = [], modelAPIType = "" } = {}) {
  if (provider === "deepseek" && (domesticLiteLLMModels.has(modelId) || (liteLLMModels.includes(modelId) && !retiredPlatformModels.has(modelId)))) {
    const entry = companyModel(modelId) || { name: modelId, contextWindow: 128000, maxTokens: 16384 };
    return {
      providers: {
        deepseek: {
          baseUrl: liteLLMBaseURL ? validatedLiteLLMBaseURL(liteLLMBaseURL) : "https://api.deepseek.com",
          api: "openai-completions",
          apiKey: "$TUGANTRY_MODEL_API_KEY",
          authHeader: true,
          compat: { supportsDeveloperRole: false, supportsReasoningEffort: true, maxTokensField: "max_tokens" },
          models: [{ id: modelId, name: entry.name, reasoning: true, input: modelSupportsImageInput(provider, modelId, liteLLMModels) ? ["text", "image"] : ["text"], contextWindow: entry.contextWindow, maxTokens: entry.maxTokens, cost: zeroCost() }],
        },
      },
    };
  }
  if (provider === "anthropic" && modelId && !retiredPlatformModels.has(modelId)) {
    const baseUrl = liteLLMBaseURL ? validatedLiteLLMBaseURL(liteLLMBaseURL) : "https://api.anthropic.com";
    const limits = liteLLMModelLimits(modelId);
    return {
      providers: {
        anthropic: {
          baseUrl,
          api: "anthropic-messages",
          apiKey: "$TUGANTRY_MODEL_API_KEY",
          models: [{ id: modelId, name: modelId, reasoning: true, input: ["text", "image"], ...limits, cost: zeroCost() }],
        },
      },
    };
  }
  if ((provider === "litellm" || provider === "openai-compatible") && isConfiguredPlatformModel(modelId, liteLLMModels) && liteLLMModels.includes(modelId)) {
    const baseUrl = validatedLiteLLMBaseURL(liteLLMBaseURL);
    const limits = liteLLMModelLimits(modelId);
    const reasoning = liteLLMReasoningEffort(modelId, liteLLMModels) !== null;
    const isCatalogModel = domesticLiteLLMModels.has(modelId);
    const api = modelAPIType || (isCatalogModel ? "openai-responses" : "openai-completions");
    const useResponses = api === "openai-responses";
    return {
      providers: {
        [provider]: {
          baseUrl,
          api,
          apiKey: "$TUGANTRY_MODEL_API_KEY",
          authHeader: api !== "anthropic-messages",
          compat: useResponses
            ? { sendSessionIdHeader: false, supportsLongCacheRetention: false }
            : api === "openai-completions"
              ? { supportsDeveloperRole: false, supportsReasoningEffort: false, maxTokensField: "max_tokens" }
              : undefined,
          models: [{ id: modelId, name: modelId, reasoning, input: modelSupportsImageInput(provider, modelId, liteLLMModels) ? ["text", "image"] : ["text"], ...limits, cost: zeroCost() }],
        },
      },
    };
  }
  throw new Error("unsupported model provider or model");
}

function liteLLMModelLimits(modelId) {
  if (companyModel(modelId)) return { contextWindow: companyModel(modelId).contextWindow, maxTokens: companyModel(modelId).maxTokens };
  return { contextWindow: 128000, maxTokens: 16384 };
}

export function buildPiArgs(provider, modelId, sessionDir, liteLLMModels = []) {
  const args = ["--mode", "rpc", "--provider", provider, "--model", modelId, "--session-dir", sessionDir, "--no-extensions", "--no-skills"];
  if (modelAllowsInternalSkills(provider, modelId, liteLLMModels)) args.push(...domesticSkillArgs);
  return args;
}

function validatedLiteLLMBaseURL(value) {
  let parsed;
  try { parsed = new URL(value); } catch { throw new Error("invalid LiteLLM base URL"); }
  if (!["https:", "http:"].includes(parsed.protocol) || parsed.username || parsed.password || parsed.search || parsed.hash) throw new Error("invalid LiteLLM base URL");
  return parsed.toString().replace(/\/$/, "");
}

function zeroCost() {
  return { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 };
}
