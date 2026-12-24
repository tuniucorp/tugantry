import { requestWeComFileResult, withWeComFileRequest } from "./wecom-file-request.mjs";
import { companyModel, defaultCompanyModel } from "./company-model-catalog.mjs";
import { localBrowserErrorHints, localBrowserResponseError, localBrowserTransportError, safeLocalBrowserError } from "./local-browser-errors.mjs";
import { pipeline } from "node:stream/promises";
import { attachmentCapabilities, attachmentInstance, attachmentPolicy, attachmentInputFailure } from "./attachment-policy.mjs";
import { storeTaskAttachmentStream, openTaskAttachment, publicAttachment, recordGuidanceAttachments, readGuidanceAttachments, mergeGuidanceAttachments } from "./task-attachments.mjs";
import { importPersonalSkill, exportPersonalSkill, deletePersonalSkill, readSkillTransferBody, skillTransferBodyBytes } from "./personal-skill-transfer.mjs";
import { SkillFailure, supportedVersions, skillPolicy } from "./personal-skill-policy.mjs";
import { isOpenAIModel } from "./openai-models.mjs";
import { createHash, randomBytes, timingSafeEqual } from "node:crypto";
import { execFile } from "node:child_process";
import { createServer } from "node:http";
import { WorkspaceRestoreGate, RestoreCheckError } from "./restore-check.mjs";
import { initializeEmptyWorkspace } from "./empty-workspace-initialization.mjs";
import { homedir } from "node:os";
import { basename, join, resolve as resolvePath, sep } from "node:path";
import { lstat, mkdir, readFile, realpath, rename, stat, unlink, writeFile } from "node:fs/promises";
import { promisify } from "node:util";

import { EventEmitter } from "node:events";
import { ownsPublicationRequest, publishForWorker } from "./file-publication-broker.mjs";
import { PublishFileError } from "./project-file-publisher.mjs";
import { mergePublishedTurns } from "./file-publications.mjs";
import { createPiEventMapper, forwardMappedEvent } from "./event-map.mjs";
import { usageFromPiSession } from "./context-usage.mjs";
import { TurnDiagnostics } from "./turn-diagnostics.mjs";
import { RuntimeHealthDiagnostics } from "./runtime-health-diagnostics.mjs";
import { BoundedScheduler, ExclusiveMaintenanceGate, QueueFullError } from "./scheduler.mjs";
import { piTurnPersistence, readPiHistoryPage } from "./history-index.mjs";
import { readTaskContextUsage, readTaskHistory } from "./session-history.mjs";
import { appendMemberChat, readMemberChat } from "./member-chat.mjs";
import { legacyTaskSpec, migrateLegacyTaskDirectory, resolveTaskHistorySpec, taskSpec } from "./task-directory.mjs";
import { replaceLatestTurn } from "./latest-turn.mjs";
import { finalizeRuntimeEnvironment } from "./runtime-environment.mjs";
import { DingTalkAuthSnapshotError, DingTalkDeviceAuth } from "./dws-auth.mjs";
import { resolveDingTalkStaffEmail } from "./dingtalk-identity.mjs";
import { archiveProjectTaskWorkspace, reconcileProjectRepositories, scmProjectStatus, configureSCMGitCredential, deleteArchivedProjectTaskWorkspace, deleteArchivedProjectWorkspace, ensureProjectFileAlias, ensureProjectTaskWorkspace, importSCMProject, prepareSCMPullRequest, readSCMPullRequestDiff, pullSCMProject, resolveProjectTaskHistorySpec, restoreProjectTaskWorkspace, SCMReviewChanged, submitSCMProject } from "./project-workspace.mjs";
import { installedSkillCatalog, normalizeDisabledSkills } from "./skill-catalog.mjs";
import { SCMPRContinuation, scmPreparationIncomplete } from "./scm-pr-continuation.mjs";
import { NavigationStore, liteLLMModelIds } from "./navigation-store.mjs";
import { CodexAppServer, createCodexRuntime, readCodexTaskContextUsage, readCodexTaskHistory } from "./codex-runtime.mjs";
import { scanPersonalSkills, personalSkillFingerprint } from "./personal-skills.mjs";
import { LiteLLMResponsesNormalizer } from "./litellm-responses-normalizer.mjs";
import { buildLiteLLMRoutingHeaders } from "./litellm-routing-headers.mjs";
import { buildModelConfig, domesticLiteLLMModels, isConfiguredPlatformModel, liteLLMReasoningEffort, modelSupportsImageInput } from "./model-config.mjs";
import { maxTaskAttachmentRequestBytes, bindTurnAttachmentRecords, deleteTaskAttachment, mergeTurnAttachments, piImageContents, readTurnAttachmentRecords, recordTurnAttachments, resolveTaskAttachments, storeTaskAttachment, taskAttachment } from "./task-attachments.mjs";
import { attachmentPrompt, isImageAttachment } from "./task-attachments.mjs";
import { runtimeTenantWorkspace } from "./local-tenant.mjs";
import { defaultWorkspaceQuotaBytes, workspaceUsage } from "./workspace-usage.mjs";
import { assertWorkspaceWriteHeadroom, diskFullSystemCode, isDiskFullError, WorkspaceDiskFullError, workspaceStorageSummary } from "./workspace-storage.mjs";
import { completedPiTurnDespitePostTurnError, isPiPostTurnContinuationError } from "./pi-post-turn.mjs";
import { createPullRequestContentGenerator } from "./scm-pull-request.mjs";
import { BackgroundTaskManager } from "./background-tasks.mjs";
import { ReadonlySubagentManager } from "./readonly-subagent.mjs";
import { mintSCMReadTicket } from "./scm-gateway-ticket.mjs";
import { paginateHistoryTurns } from "./history-page.mjs";
import { abortTurnRun, terminalAfterCancellation, TurnRunRegistry, validTurnRunID } from "./turn-runs.mjs";
import { TurnEventBatcher } from "./turn-event-batcher.mjs";
import { log, newTraceId, validDomainUsername, validTraceId } from "./structured-log.mjs";
import { shutdownTracing, startAgentTurn } from "./telemetry.mjs";
import { openProjectVideo, uploadProjectVideo } from "./video-library-import.mjs";
import { openProjectImage, uploadProjectImage } from "./image-library-import.mjs";
import { ToolExecutionBarrier } from "./tool-execution-barrier.mjs";
import { clearDevelopmentCaches } from "./development-cache.mjs";
import { ensurePluginShims, materializePluginSkillDirs, parseDeclaredPlugins, setDeclaredPlugins } from "./plugin-loader.mjs";
import { captureToolProxyTargets, forwardToolProxyRequest, registerSyncedPluginTargets } from "./tool-proxy-client.mjs";
import { ModelProxyRelay } from "./model-proxy-relay.mjs";

let activeAttachmentUploads = 0;
const port = Number(process.env.PORT || 8787);
const token = process.env.BRIDGE_TOKEN || "";
const runtimeEngine = process.env.TUGANTRY_RUNTIME_ENGINE || "pi";
const taskAdminURL = process.env.TUGANTRY_TASK_ADMIN_URL || "";
const taskAdminToken = process.env.TUGANTRY_TASK_ADMIN_TOKEN || token;
const giteaGatewayURL = process.env.TUGANTRY_GITEA_GIT_URL || "";
const scmRuntimeToken = process.env.TUGANTRY_SCM_TOKEN || "";
const toolProxyTargets = captureToolProxyTargets(process.env);
let syncedPluginBackendURL = String(process.env.TUGANTRY_PLUGIN_BACKEND_URL || "").trim().replace(/\/+$/u, "");
const resourceKey = process.env.RESOURCE_KEY || "*";
const modelProxyMode = process.env.TUGANTRY_MODEL_PROXY_MODE === "1";
const localPrimaryPrincipal = process.env.TUGANTRY_LOCAL_PRIMARY_PRINCIPAL || "";
const collaboratorChatOnlyFallback = process.env.TUGANTRY_COLLABORATOR_CHAT_ONLY_FALLBACK === "1";
const configuredWorkspaceQuotaBytes = Number(process.env.TUGANTRY_WORKSPACE_QUOTA_BYTES || defaultWorkspaceQuotaBytes);
const workspaceQuotaBytes = Number.isSafeInteger(configuredWorkspaceQuotaBytes) && configuredWorkspaceQuotaBytes > 0
  ? configuredWorkspaceQuotaBytes
  : defaultWorkspaceQuotaBytes;
const workspaceUsageCacheTTLMs = 30_000;
const workspaceUsageCache = new Map();
function invalidateWorkspaceUsageCache(root) {
  if (root) workspaceUsageCache.delete(root);
  else workspaceUsageCache.clear();
}
async function cachedWorkspaceUsage(root, navigation) {
  const now = Date.now();
  const cached = workspaceUsageCache.get(root);
  if (cached?.value && now - cached.updatedAt < workspaceUsageCacheTTLMs) {
    return cached.value;
  }
  if (cached?.pending) return cached.pending;
  const pending = workspaceUsage(root, workspaceQuotaBytes, { navigation })
    .then((value) => {
      workspaceUsageCache.set(root, { value, updatedAt: Date.now() });
      return value;
    })
    .catch((error) => {
      if (workspaceUsageCache.get(root)?.pending === pending) workspaceUsageCache.delete(root);
      throw error;
    });
  workspaceUsageCache.set(root, { pending, updatedAt: now });
  return pending;
}
let modelProvider = process.env.TUGANTRY_MODEL_PROVIDER || "deepseek";
let modelId = process.env.TUGANTRY_MODEL_ID || defaultCompanyModel;
const modelAPIType = process.env.TUGANTRY_MODEL_API_TYPE || "";
let liteLLMBaseURL = process.env.TUGANTRY_LITELLM_BASE_URL || "";
let liteLLMModels = (process.env.TUGANTRY_LITELLM_MODELS || "").split(",").map((value) => value.trim()).filter(Boolean);
let liteLLMAPIKey = process.env.TUGANTRY_LITELLM_API_KEY || process.env.TUGANTRY_PLATFORM_LITELLM_API_KEY || "";
const platformModelAPIKey = process.env.TUGANTRY_PLATFORM_MODEL_API_KEY || "";
let modelAPIKey = modelProvider === "deepseek"
  ? process.env.TUGANTRY_DEEPSEEK_API_KEY || process.env.TUGANTRY_MODEL_API_KEY || platformModelAPIKey || liteLLMAPIKey
  : modelProvider === "anthropic"
    ? process.env.TUGANTRY_ANTHROPIC_API_KEY || process.env.TUGANTRY_MODEL_API_KEY || platformModelAPIKey || liteLLMAPIKey
    : modelProvider === "litellm"
      ? liteLLMAPIKey || process.env.TUGANTRY_MODEL_API_KEY || platformModelAPIKey || ""
      : process.env.TUGANTRY_MODEL_API_KEY || platformModelAPIKey || liteLLMAPIKey;
let effectiveLiteLLMAPIKey = liteLLMAPIKey || modelAPIKey;
let effectivePlatformModels = liteLLMModels.length > 0 ? liteLLMModels : [modelId].filter(Boolean);
const isEnabledPlatformModel = (candidate) => Boolean(candidate) && effectivePlatformModels.includes(candidate) && isConfiguredPlatformModel(candidate, effectivePlatformModels);
function hasConfiguredModelKey(provider = modelProvider, apiKey = modelAPIKey, liteKey = effectiveLiteLLMAPIKey) {
  if (modelProxyMode) return Boolean(liteLLMBaseURL);
  const primary = String(apiKey || "").trim();
  const lite = String(liteKey || "").trim();
  if (provider === "litellm") return Boolean(lite && lite !== "unused-local-model-key");
  return Boolean(primary && primary !== "unused-local-model-key");
}
let codexModelId = modelId || "deepseek-flash";
const openAICodexModelId = "gpt-6.2-astra";
const codexModelAPIKey = process.env.TUGANTRY_LITELLM_CODEX_API_KEY || "";
const codexRuntimeEngines = new Set(["codex"]);
const openAIProxyURL = process.env.TUGANTRY_OPENAI_PROXY_URL || "";
const openAIProxyUsername = process.env.TUGANTRY_OPENAI_PROXY_USERNAME || "";
const openAIProxyPassword = process.env.TUGANTRY_OPENAI_PROXY_PASSWORD || "";
delete process.env.TUGANTRY_OPENAI_PROXY_URL;
delete process.env.TUGANTRY_OPENAI_PROXY_USERNAME;
delete process.env.TUGANTRY_OPENAI_PROXY_PASSWORD;
const isCodexEngine = (engine) => codexRuntimeEngines.has(engine);
const codexEnabled = isCodexEngine(runtimeEngine) && (Boolean(codexModelAPIKey) || (modelProxyMode && Boolean(liteLLMBaseURL)));
const workspace = process.env.PI_WORKSPACE || "/workspace";
const restoreGate = new WorkspaceRestoreGate(workspace, process.env.TUGANTRY_STORAGE_RESTORE_REQUIRED === "1");
if (restoreGate.required && (resourceKey === "*" || resourceKey.length < 8)) throw new Error("restoration requires a fixed employee owner");
const defaultSessionDir = process.env.PI_SESSION_DIR || "/workspace/.tugantry/pi/sessions";
const maxConcurrent = Number(process.env.MAX_CONCURRENT_TURNS || 3);
const maxQueue = Number(process.env.MAX_QUEUED_TURNS || 10);
if (!token || token.length < 24) throw new Error("BRIDGE_TOKEN must contain at least 24 characters");
if (!["pi", "codex"].includes(runtimeEngine)) throw new Error("TUGANTRY_RUNTIME_ENGINE must be pi or codex");
if (modelProxyMode && !liteLLMBaseURL) throw new Error("TUGANTRY_LITELLM_BASE_URL is required when TUGANTRY_MODEL_PROXY_MODE=1");

if (!modelId) throw new Error("TUGANTRY_MODEL_ID is required");
const modelProxyRelay = modelProxyMode ? new ModelProxyRelay({
  upstreamBaseURL: liteLLMBaseURL,
  runtimeToken: token,
  defaultPrincipal: resourceKey !== "*" ? resourceKey : "",
}) : null;
if (modelProxyRelay) {
  await modelProxyRelay.start();
}
if (["litellm", "openai-compatible"].includes(modelProvider) && hasConfiguredModelKey(modelProvider, modelAPIKey, effectiveLiteLLMAPIKey) && liteLLMBaseURL) {
  buildModelConfig(modelProvider, modelId, { liteLLMBaseURL: modelProxyRelay ? modelProxyRelay.baseURL : liteLLMBaseURL, liteLLMModels: effectivePlatformModels, modelAPIType });
}

const codexRouterClientKey = codexEnabled ? randomBytes(32).toString("base64url") : "";
const codexResponsesNormalizer = (codexEnabled && (!modelProxyRelay || resourceKey !== "*")) ? new LiteLLMResponsesNormalizer({
  apiKey: modelProxyRelay ? modelProxyRelay.clientKey : codexModelAPIKey,
  clientAPIKey: codexRouterClientKey,
  models: liteLLMModels,
  upstreamBaseURL: modelProxyRelay ? modelProxyRelay.baseURLFor(resourceKey) : liteLLMBaseURL,
}) : null;

finalizeRuntimeEnvironment("litellm");
const runtimeHealth = new RuntimeHealthDiagnostics({
  engine: runtimeEngine,
  write: (event, fields, ids) => log(fields.delayed ? "warn" : "info", event, fields, ids),
});
// Load code for the selected engine before advertising readiness. This does
// not create employee Sessions or make any model/tool requests.
let createPiRuntime;
if (runtimeEngine === "pi") {
  try {
    ({ createSDKRuntime: createPiRuntime } = await runtimeHealth.measure("engine_load", () => import("./sdk-runtime.mjs")));
    if (typeof createPiRuntime !== "function") throw new Error("runtime_engine_load_failed");
  } catch {
    runtimeHealth.stop();
    log("error", "runtime_engine_load_failed", { engine: runtimeEngine });
    await shutdownTracing().catch(() => {});
    throw new Error("runtime_engine_load_failed");
  }
}
const dingtalkAuth = new DingTalkDeviceAuth("litellm");
let activePullRequestContentGenerator = hasConfiguredModelKey() && liteLLMBaseURL
  ? createPullRequestContentGenerator({
    baseURL: modelProxyRelay ? modelProxyRelay.baseURL : liteLLMBaseURL,
    apiKey: modelProxyRelay ? modelProxyRelay.clientKey : effectiveLiteLLMAPIKey,
    models: effectivePlatformModels,
    includePrincipalHeader: Boolean(modelProxyRelay),
  })
  : async () => { throw new Error("model_api_key_required"); };
const generatePullRequestContent = (...args) => activePullRequestContentGenerator(...args);

async function applyRuntimeLLMConfig(body = {}) {
  if (!body || typeof body !== "object" || Array.isArray(body)) {
    throw new Error("invalid_llm_config");
  }
  const nextProvider = String(body.provider || "deepseek").trim().toLowerCase();
  const allowedProviders = modelProxyRelay ? ["deepseek", "anthropic", "openai-compatible", "litellm"] : ["deepseek", "openai-compatible", "litellm"];
  if (!allowedProviders.includes(nextProvider)) {
    throw new Error("unsupported_llm_provider");
  }
  const rawBaseURL = String(body.baseUrl || body.baseURL || "").trim().replace(/\/+$/u, "");
  const nextBaseURL = modelProxyRelay
    ? (rawBaseURL || liteLLMBaseURL)
    : (rawBaseURL || (nextProvider === "deepseek" ? "https://api.deepseek.com/v1" : ""));
  if (!nextBaseURL) throw new Error("invalid_base_url");
  let parsedURL;
  try { parsedURL = new URL(nextBaseURL); } catch { throw new Error("invalid_base_url"); }
  if (!["http:", "https:"].includes(parsedURL.protocol) || !parsedURL.host) throw new Error("invalid_base_url");
  const nextModelID = String(body.modelId || "").trim() || defaultCompanyModel;
  if (!nextModelID) throw new Error("invalid_model_id");
  const rawModels = Array.isArray(body.models) ? body.models.map((item) => String(item || "").trim()).filter(Boolean) : [];
  const nextModels = [...new Set([nextModelID, ...rawModels])];
  const nextKey = String(body.apiKey || "").trim();
  if (!modelProxyRelay && (!nextKey || nextKey.length < 8 || nextKey.length > 4096 || nextKey === "unused-local-model-key")) {
    throw new Error("invalid_api_key");
  }
  if (runtimeEngine === "pi") {
    buildModelConfig(nextProvider, nextModelID, { liteLLMBaseURL: modelProxyRelay ? modelProxyRelay.baseURL : nextBaseURL, liteLLMModels: nextModels, modelAPIType });
  }
  modelProvider = nextProvider;
  modelId = nextModelID;
  codexModelId = nextModelID;
  liteLLMBaseURL = nextBaseURL;
  liteLLMModels = nextModels;
  if (!modelProxyRelay) {
    liteLLMAPIKey = nextProvider === "litellm" ? nextKey : "";
    modelAPIKey = nextKey;
    effectiveLiteLLMAPIKey = nextKey;
  }
  effectivePlatformModels = nextModels;
  readonlySubagents.configureModel({
    baseURL: modelProxyRelay ? modelProxyRelay.baseURL : liteLLMBaseURL,
    apiKey: modelProxyRelay ? modelProxyRelay.clientKey : effectiveLiteLLMAPIKey,
    models: effectivePlatformModels,
    defaultModel: modelId,
    sendPrincipalHeader: Boolean(modelProxyRelay),
  });
  activePullRequestContentGenerator = createPullRequestContentGenerator({
    baseURL: modelProxyRelay ? modelProxyRelay.baseURL : liteLLMBaseURL,
    apiKey: modelProxyRelay ? modelProxyRelay.clientKey : effectiveLiteLLMAPIKey,
    models: effectivePlatformModels,
    includePrincipalHeader: Boolean(modelProxyRelay),
  });
  for (const pendingTenant of tenants.values()) {
    const resolvedTenant = await Promise.resolve(pendingTenant).catch(() => null);
    resolvedTenant?.navigation?.setAllowedModels?.(effectivePlatformModels, modelId);
  }
  for (const id of [...workers.keys()]) {
    await unloadWorker(id).catch(() => {});
  }
  return {
    provider: modelProvider,
    baseUrl: liteLLMBaseURL,
    modelId,
    models: [...effectivePlatformModels],
    llmConfigured: hasConfiguredModelKey(modelProvider, modelAPIKey, effectiveLiteLLMAPIKey),
  };
}

const scheduler = new BoundedScheduler(maxConcurrent, maxQueue);
const dingtalkMaintenanceGate = new ExclusiveMaintenanceGate();
const turnRuns = new TurnRunRegistry();
const backgroundTasks = new BackgroundTaskManager({
  onEvent: async (payload) => {
    const workerRef = { principal: payload.principal, legacyTaskID: payload.taskId, active: null };
    try {
      await taskAdminCall(workerRef, "background_task_event", {
        backgroundTaskId: payload.backgroundTaskId,
        backgroundEventKind: payload.backgroundEventKind,
        backgroundEventSeq: payload.backgroundEventSeq,
        backgroundLabel: payload.backgroundLabel,
        backgroundCommand: payload.backgroundCommand,
        backgroundStatus: payload.backgroundStatus,
        backgroundExitCode: payload.backgroundExitCode,
        backgroundSignal: payload.backgroundSignal,
        backgroundDurationMs: payload.backgroundDurationMs,
        backgroundOutputTail: payload.backgroundOutputTail,
        backgroundRemaining: (payload.backgroundRemaining || 0) + readonlySubagents.backgroundRunningCountForTask(payload.principal, payload.taskId),
      });
    } catch (error) {
      log("warn", "background_task_event_dispatch_failed", {
        task_id: payload.taskId,
        background_task_id: payload.backgroundTaskId,
        event_kind: payload.backgroundEventKind,
        error: safeRequestError(error),
      });
    }
  },
  onHeartbeat: async (payload) => {
    const workerRef = { principal: payload.principal, legacyTaskID: payload.taskId, active: null };
    await taskAdminCall(workerRef, "background_task_lease", { timeoutSeconds: payload.timeoutSeconds }).catch(() => {});
  },
  onIdle: async (payload) => {
    if (readonlySubagents.backgroundRunningCountForTask(payload.principal, payload.taskId) > 0) return;
    const workerRef = { principal: payload.principal, legacyTaskID: payload.taskId, active: null };
    await taskAdminCall(workerRef, "background_task_lease", { mode: "clear" }).catch(() => {});
  },
});
const readonlySubagents = new ReadonlySubagentManager({
  baseURL: modelProxyRelay ? modelProxyRelay.baseURL : liteLLMBaseURL,
  apiKey: modelProxyRelay ? modelProxyRelay.clientKey : (effectiveLiteLLMAPIKey || codexModelAPIKey),
  sendPrincipalHeader: Boolean(modelProxyRelay),
  getHeaders: ({ taskId }) => buildLiteLLMRoutingHeaders({ taskId, source: "agent" }),
  models: effectivePlatformModels,
  defaultModel: effectivePlatformModels.includes("deepseek-flash") ? "deepseek-flash" : (effectivePlatformModels[0] || modelId),
  onEvent: async (payload) => {
    const workerRef = { principal: payload.principal, legacyTaskID: payload.taskId, active: null };
    const combinedRemaining = (payload.backgroundRemaining || 0) + backgroundTasks.runningCountForTask(payload.principal, payload.taskId);
    try {
      await taskAdminCall(workerRef, "background_task_event", {
        backgroundTaskId: payload.backgroundTaskId,
        backgroundEventKind: payload.backgroundEventKind,
        backgroundEventSeq: payload.backgroundEventSeq,
        backgroundLabel: payload.backgroundLabel,
        backgroundCommand: payload.backgroundCommand,
        backgroundStatus: payload.backgroundStatus,
        backgroundExitCode: payload.backgroundExitCode,
        backgroundSignal: payload.backgroundSignal,
        backgroundDurationMs: payload.backgroundDurationMs,
        backgroundOutputTail: payload.backgroundOutputTail,
        backgroundRemaining: combinedRemaining,
      });
    } catch (error) {
      log("warn", "readonly_subagent_event_dispatch_failed", {
        task_id: payload.taskId,
        background_task_id: payload.backgroundTaskId,
        event_kind: payload.backgroundEventKind,
        error: safeRequestError(error),
      });
    }
  },
  onIdle: async (payload) => {
    if (backgroundTasks.runningCountForTask(payload.principal, payload.taskId) > 0) return;
    const workerRef = { principal: payload.principal, legacyTaskID: payload.taskId, active: null };
    await taskAdminCall(workerRef, "background_task_lease", { mode: "clear" }).catch(() => {});
  },
});
const execFileAsync = promisify(execFile);
const workers = new Map();
const publishingWorkers = new Set();
const tenants = new Map();
const workerIdleTTLMs = Math.max(60_000, Number(process.env.WORKER_IDLE_TTL_MS || 20 * 60 * 1000));
const maxCachedWorkers = Math.max(4, Number(process.env.MAX_CACHED_WORKERS || 16));
let workerInitialization = Promise.resolve();
let ready = true;

async function hasBusyWorker() {
  const loaded = await Promise.allSettled([...workers.values()]);
  return loaded.some((result) => result.status === "fulfilled" && result.value.busy);
}

async function withDingTalkRuntimeUse(operation) {
  const release = await dingtalkMaintenanceGate.enterShared();
  try { return await operation(); } finally { release(); }
}

async function snapshotDingTalkAuthorization(res) {
  const release = dingtalkMaintenanceGate.tryEnterExclusive();
  if (!release) return json(res, 409, { error: "runtime_busy" });
  try {
    if (scheduler.active > 0 || scheduler.queued > 0) {
      return json(res, 409, { error: "runtime_busy" });
    }
    try {
      return json(res, 200, await dingtalkAuth.snapshot());
    } catch (error) {
      if (error instanceof DingTalkAuthSnapshotError && error.code === "runtime_busy") {
        return json(res, 409, { error: "runtime_busy" });
      }
      return json(res, 503, { error: "dingtalk_auth_snapshot_failed" });
    }
  } finally {
    release();
  }
}

async function createTenantCodexHost(tenantWorkspace, codexResponsesNormalizer) {
  const codexBaseURL = codexResponsesNormalizer ? await codexResponsesNormalizer.start() : liteLLMBaseURL;
  return new CodexAppServer({
    stateRoot: join(tenantWorkspace, ".tugantry", "codex"),
    homeRoot: homedir(),
    modelId: codexModelId,
    // Codex only receives a process-lifetime loopback credential. The router
    // keeps the employee-scoped LiteLLM key away from generated subprocesses.
    modelAPIKey: codexResponsesNormalizer ? codexRouterClientKey : codexModelAPIKey,
    baseURL: codexBaseURL,
  });
}

async function tenantFor(principal, domainUsername = "") {
  restoreGate.assertAccessible();
  if (typeof principal !== "string" || principal.length < 8 || principal.length > 256) throw new Error("invalid_principal");
  let pending = tenants.get(principal);
  if (pending) return pending;
  pending = (async () => {
    const tenantWorkspace = runtimeTenantWorkspace(workspace, resourceKey, principal, localPrimaryPrincipal);
    const navigation = await NavigationStore.open(tenantWorkspace, { allowedModels: effectivePlatformModels, defaultModelId: modelId });
    runtimeHealth.observeSync(navigation, { list: "navigation_list", taskRow: "navigation_task", taskByKey: "navigation_task" });
    await reconcileProjectRepositories(tenantWorkspace, navigation);
    const tenantNormalizer = (codexEnabled && modelProxyRelay && resourceKey === "*")
      ? new LiteLLMResponsesNormalizer({
        apiKey: modelProxyRelay.clientKey,
        clientAPIKey: codexRouterClientKey,
        models: liteLLMModels,
        upstreamBaseURL: modelProxyRelay.baseURLFor(principal),
      })
      : null;
    const codexHost = await createTenantCodexHost(tenantWorkspace, tenantNormalizer || codexResponsesNormalizer);
    const openAICodexHost = new CodexAppServer({
      stateRoot: join(tenantWorkspace, ".tugantry", "codex-openai"),
      homeRoot: homedir(),
      homeName: ".codex-openai-tugantry",
      modelId: openAICodexModelId,
      provider: "openai",
      proxyURL: openAIProxyURL,
      proxyUsername: openAIProxyUsername,
      proxyPassword: openAIProxyPassword,
    });
    return { principal, workspace: tenantWorkspace, navigation, codexHost, openAICodexHost, codexNormalizer: tenantNormalizer };
  })().catch((error) => { tenants.delete(principal); throw error; });
  tenants.set(principal, pending);
  return pending;
}

function workerSpec(tenant, taskKey) {
  if (taskKey === "default") {
    const sessionDir = tenant.workspace === workspace ? defaultSessionDir : join(tenant.workspace, ".tugantry", "pi", "sessions");
    return { cwd: tenant.workspace, sessionDir };
  }
  if (taskKey.length === 32) return legacyTaskSpec(tenant.workspace, taskKey);
  return taskSpec(tenant.workspace, taskKey);
}

function workerID(tenant, projectKey, taskKey) { return `${tenant.principal}/${projectKey || "legacy"}/${taskKey}`; }

async function projectHasBusyWorker(tenant, projectKey) {
  const prefix = `${tenant.principal}/${projectKey}/`;
  const pending = [...workers.entries()].filter(([id]) => id.startsWith(prefix)).map(([, worker]) => worker);
  const loaded = await Promise.all(pending);
  return loaded.some((worker) => worker.busy);
}

function requestDisabledSkills(req) {
  const raw = String(req.headers["x-tugantry-disabled-skills"] || "");
  return normalizeDisabledSkills(raw ? raw.split(",").map((value) => value.trim()).filter(Boolean) : []);
}

function compareHistoryTurns(left, right) {
  const leftTime = Date.parse(left.createdAt || "") || 0;
  const rightTime = Date.parse(right.createdAt || "") || 0;
  return leftTime - rightTime || String(left.id || "").localeCompare(String(right.id || ""));
}

async function ensureCodexHost(tenant, taskModelId) {
  if (isOpenAIModel(taskModelId)) {
    await tenant.openAICodexHost.start();
    const account = await tenant.openAICodexHost.account();
    if (account.state !== "authorized") throw new Error("openai_codex_not_authorized");
    return tenant.openAICodexHost;
  }
  if (!codexModelAPIKey && !modelProxyRelay) throw new Error("codex_litellm_key_missing");
  if (!isEnabledPlatformModel(taskModelId)) throw new Error("codex_litellm_model_not_enabled");
  await tenant.codexHost.start();
  return tenant.codexHost;
}

async function unloadWorker(id) {
  if (!workers.has(id)) return;
  const worker = await workers.get(id);
  if (worker.busy) throw new Error("task_busy");
  worker.unsubscribe();
  worker.runtime.dispose();
  workers.delete(id);
}

async function evictIdleWorkers(keepID = "") {
  const now = Date.now();
  const idleCandidates = [];
  for (const [id, pending] of [...workers.entries()]) {
    if (id === keepID || publishingWorkers.has(id)) continue;
    let worker;
    try { worker = await Promise.race([pending, Promise.resolve(null)]); } catch { continue; }
    if (!worker || worker.busy) continue;
    if (now - (worker.lastActiveAt || 0) >= workerIdleTTLMs) {
      await unloadWorker(id).catch(() => {});
    } else {
      idleCandidates.push({ id, lastActiveAt: worker.lastActiveAt || 0 });
    }
  }
  if (workers.size <= maxCachedWorkers) return;
  idleCandidates.sort((left, right) => left.lastActiveAt - right.lastActiveAt);
  for (const candidate of idleCandidates) {
    if (workers.size <= maxCachedWorkers) break;
    if (publishingWorkers.has(candidate.id)) continue;
    await unloadWorker(candidate.id).catch(() => {});
  }
}

const workerEvictionTimer = setInterval(() => { void evictIdleWorkers(); }, 60_000);
workerEvictionTimer.unref();

async function getWorker(tenant, projectKey, taskKey, legacyTaskID, disabledSkills = [], executionProfile = "owner_normal", domainUsername = "", diagnosticIDs = {}) {
  const id = workerID(tenant, projectKey, taskKey);
  let pending = workers.get(id);
  let preScannedPersonalSnapshot = null;
  if (pending) {
    const existing = await pending;
    const personalSnapshot = await scanPersonalSkills(tenant.workspace);
    const skillPolicyKey = normalizeDisabledSkills(disabledSkills).join(",") + ":" + personalSkillFingerprint(tenant.workspace, [], personalSnapshot);
    const task = projectKey ? tenant.navigation.taskByKey(projectKey, taskKey) : null;
    const sameModel = !task || (existing.modelId === task.modelId && existing.reasoningEffort === task.reasoningEffort);
    if (existing.skillPolicyKey === skillPolicyKey && existing.executionProfile === executionProfile && sameModel) {
      existing.lastActiveAt = Date.now();
      return existing;
    }
    if (existing.busy) throw new Error("task_busy");
    preScannedPersonalSnapshot = personalSnapshot;
    await unloadWorker(id);
  }
  pending = workerInitialization.then(() => runtimeHealth.measure("worker_initialize", () => createWorker(tenant, projectKey, taskKey, legacyTaskID, disabledSkills, executionProfile, domainUsername, preScannedPersonalSnapshot), { ...diagnosticIDs, taskId: legacyTaskID || taskKey })).catch((error) => { workers.delete(id); throw error; });
  workerInitialization = pending.catch(() => {});
  workers.set(id, pending);
  const created = await pending;
  void evictIdleWorkers(id);
  return created;
}

async function createWorker(tenant, projectKey, taskKey, legacyTaskID, disabledSkills = [], executionProfile = "owner_normal", domainUsername = "", preScannedPersonalSnapshot = null) {
  disabledSkills = normalizeDisabledSkills(disabledSkills);
  const personalSnapshot = preScannedPersonalSnapshot || await scanPersonalSkills(tenant.workspace);
  const skillPolicyKey = disabledSkills.join(",") + ":" + personalSkillFingerprint(tenant.workspace, [], personalSnapshot);
  const spec = projectKey ? await ensureProjectTaskWorkspace(tenant.workspace, projectKey, taskKey, legacyTaskID, domainUsername)
    : taskKey === "default" || taskKey.length === 32 ? workerSpec(tenant, taskKey) : await migrateLegacyTaskDirectory(tenant.workspace, taskKey, legacyTaskID);
  const task = projectKey ? tenant.navigation.taskByKey(projectKey, taskKey) : null;
  const project = projectKey ? tenant.navigation.list().find((item) => item.key === projectKey) : null;
  const publicProjectID = /^[a-f0-9]{32}$/u.test(String(project?.id || "")) ? project.id : "";
  const publicTaskID = /^[a-f0-9]{32}$/u.test(String(legacyTaskID || "")) ? legacyTaskID : (/^[a-f0-9]{32}$/u.test(String(task?.id || "")) ? task.id : "");
  const engine = task?.engine || "pi";
  if (engine !== runtimeEngine) throw new Error(`runtime_engine_mismatch:${engine}`);
  const taskModelId = task?.modelId || modelId;
  const openAIModel = isOpenAIModel(taskModelId);
  if (executionProfile === "collaborator_safe" && isCodexEngine(engine) && !openAIModel) throw new Error("collaborator_safe_codex_unavailable");
  const taskReasoningEffort = openAIModel ? (task?.reasoningEffort || "medium") : "high";
  if (!openAIModel && !isEnabledPlatformModel(taskModelId)) throw new Error("task_model_not_enabled");
  if (openAIModel && engine !== "codex") throw new Error("task_model_not_enabled");
  if (engine === "pi" && !hasConfiguredModelKey(modelProvider, modelAPIKey, effectiveLiteLLMAPIKey)) throw new Error("model_api_key_required");
  if (isCodexEngine(engine) && !openAIModel && !codexEnabled) throw new Error("model_api_key_required");
  const codexHost = isCodexEngine(engine) ? await ensureCodexHost(tenant, taskModelId) : null;
  const scmContinuation = engine === "pi" && executionProfile === "owner_normal" && projectKey && !disabledSkills.includes("scm-git")
    ? new SCMPRContinuation(async (body, signal, capability) => {
      try { return await scmAgentRequest({ ...body, cwd: spec.cwd }, signal, capability); }
      catch (error) { throw new Error(safeRequestError(error)); }
    }, () => scmAgentPreviews.delete(legacyTaskID || task?.id)) : null;
  let runtime;
  if (isCodexEngine(engine)) {
    runtime = await createCodexRuntime({ host: codexHost, personalWorkspace: tenant.workspace, personalSnapshot, executionProfile, ...spec, taskRoot: spec.codexDir, publicationPort: server.address().port, taskID: publicTaskID, projectID: publicProjectID, modelId: taskModelId, reasoningEffort: taskReasoningEffort, projectRoot: spec.projectRoot, disabledSkills, provider: openAIModel ? "openai" : "litellm", liteLLMModels: effectivePlatformModels, registerThreadTask: (threadId, taskId) => (tenant.codexNormalizer || codexResponsesNormalizer)?.registerThreadTask(threadId, taskId) });
  } else {
    runtime = await createPiRuntime({
      healthDiagnostics: runtimeHealth,
      ...spec,
      taskID: legacyTaskID || task?.id || taskKey,
      ownerUsername: domainUsername,
      personalWorkspace: tenant.workspace,
      personalSnapshot,
      projectID: publicProjectID,
      publicationPort: server.address().port,
      agentDir: join(homedir(), ".pi", "agent"),
      provider: ["litellm", "deepseek", "anthropic", "openai-compatible"].includes(modelProvider) ? modelProvider : "litellm",
      modelId: taskModelId,
      reasoningEffort: taskReasoningEffort,
      modelAPIKey: modelProxyRelay ? modelProxyRelay.clientKey : modelAPIKey,
      liteLLMBaseURL: modelProxyRelay ? modelProxyRelay.baseURLFor(tenant.principal) : liteLLMBaseURL,
      liteLLMModels: effectivePlatformModels,
      modelAPIType,
      disabledSkills,
      executionProfile,
      collaboratorChatOnlyFallback,
      scmContinuation,
      taskAdmin: { url: taskAdminURL, token: taskAdminToken, principal: tenant.principal, taskID: legacyTaskID },
    });
  }
  if (projectKey) await configureSCMGitCredential(tenant.workspace, projectKey).catch(() => false);
  const worker = { principal: tenant.principal, projectID: publicProjectID, projectKey, taskKey, legacyTaskID: legacyTaskID || task?.id || "", cwd: spec.cwd, projectRoot: spec.projectRoot, taskRoot: spec.taskRoot, sessionDir: spec.sessionDir, uploadsDir: spec.uploadsDir, engine, modelId: taskModelId, reasoningEffort: taskReasoningEffort, skillPolicyKey, disabledSkills, executionProfile, runtime, scmContinuation, busy: false, state: "idle", active: null, guidance: new Map(), toolBarrier: new ToolExecutionBarrier(), cancel: null, lastActiveAt: Date.now(), unsubscribe: null };
  const forward = (mapped) => {
    const active = worker.active;
    const event = mapped?.event;
    if (active && event) {
      if (event.type === "tool_start" && event.data.name === "bash") {
        active.publicationCalls.add(event.data.id);
        active.publicationStarts.emit("call:" + event.data.id);
      }
      if (event.type === "tool_end") active.publicationCalls.delete(event.data.id);
      if (event.type === "artifact" && active.published.has(event.data.id)) return;
    }
    worker.toolBarrier.observe(event);
    if (worker.active && event) {
      worker.healthActivity?.progress();
      if (event.type === "tool_start") worker.healthActivity?.phase("tool_running");
      if (event.type === "tool_end" && worker.toolBarrier.active.size === 0) worker.healthActivity?.phase("agent_prompt");
      if (event.type === "thinking_delta" || event.type === "text_delta") worker.healthActivity?.phase("model_streaming");
    }
    logToolEvent(worker.active, mapped);
    forwardMappedEvent(worker.active, mapped);
  };
  const piEventMapper = engine === "pi" ? createPiEventMapper(runtime.requestFailure, {
    getContextUsage: (options) => usageFromPiSession(runtime.session, taskModelId, options),
  }) : null;
  const unsubscribeModelProgress = runtime.subscribeModelProgress?.(data => {
    worker.healthActivity?.phase(data.phase);
    forward({ action: "send", event: { type: "status", data } });
  });
  const unsubscribeEvents = isCodexEngine(engine)
    ? runtime.subscribe((event) => forward(["done", "error"].includes(event.type) ? { action: "end", event } : { action: "send", event }))
    : runtime.session.subscribe((value) => {
      worker.active?.diagnostics?.observePiEvent(value);
      for (const mapped of piEventMapper(value)) forward(mapped);
    });
  worker.unsubscribe = () => { unsubscribeModelProgress?.(); unsubscribeEvents(); };
  return worker;
}

function applyPersonalModelHeaders(req, navigation) {
  const model = req.headers["x-tugantry-openai-model"];
  const effort = req.headers["x-tugantry-openai-effort"];
  if (model == null && effort == null) return;
  navigation.applyPersonalModel(model, effort);
}

const personalSkillMaintenanceGate = new ExclusiveMaintenanceGate();
async function startTurn(req, res, tenant, projectKey, taskKey, legacyTaskID, body) {
  const release = await personalSkillMaintenanceGate.enterShared();
  let retained = false;
  try { return await startTurnWithSkillLease(req, res, tenant, projectKey, taskKey, legacyTaskID, body, release, () => { retained = true; }); }
  finally { if (!retained) release(); }
}
async function startTurnWithSkillLease(req, res, tenant, projectKey, taskKey, legacyTaskID, body, releasePersonalSkillUse, retainPersonalSkillUse) {
  const executionProfile = body.executionProfile || "owner_normal";
  if (!["owner_normal", "collaborator_safe"].includes(executionProfile)) return json(res, 400, { error: "invalid_execution_profile" });
  if (typeof body.actor !== "string" || body.actor.length < 8 || body.actor.length > 256) return json(res, 400, { error: "invalid_actor" });
  if (body.actorUsername != null && body.actorUsername !== "" && (typeof body.actorUsername !== "string" || !/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(body.actorUsername))) return json(res, 400, { error: "invalid_actor_username" });
  if (!validTurnRunID(body.runId)) return json(res, 400, { error: "invalid_run_id" });
  const traceId = validTraceId(body.traceId) ? body.traceId : newTraceId();
  if (body.traceId != null && body.traceId !== "" && !validTraceId(body.traceId)) return json(res, 400, { error: "invalid_trace_id" });
  const headerTraceId = String(req.headers["x-trace-id"] || "");
  if (headerTraceId && (!validTraceId(headerTraceId) || headerTraceId !== traceId)) return json(res, 400, { error: "trace_id_mismatch" });
  const username = String(req.headers["x-tugantry-domain-username"] || "");
  if (username && !validDomainUsername(username)) return json(res, 400, { error: "invalid_domain_username" });
  const ownerUsername = String(req.headers["x-tugantry-owner-username"] || username);
  if (!validDomainUsername(ownerUsername)) return json(res, 400, { error: "domain_username_required" });
  applyPersonalModelHeaders(req, tenant.navigation);
  await assertWorkspaceWriteHeadroom(tenant.workspace, 0, { totalBytes: workspaceQuotaBytes });
  const worker = await getWorker(tenant, projectKey, taskKey, legacyTaskID, requestDisabledSkills(req), executionProfile, ownerUsername, { traceId, runId: body.runId });
  const fingerprint = createHash("sha256").update(JSON.stringify({
    principal: body.principal, actor: body.actor, actorUsername: body.actorUsername || "",
    executionProfile, message: body.message, replaceLatest: Boolean(body.replaceLatest),
    attachmentIds: body.attachmentIds || [], disabledSkills: requestDisabledSkills(req),
  })).digest("hex");
  const runRoot = worker.taskRoot || join(worker.cwd, ".tugantry", "default");
  const { run, created } = await turnRuns.open(join(runRoot, "turn-runs"), body.runId, fingerprint);
  if (!created) return json(res, 200, { traceId, runId: run.id, state: run.terminal ? "finished" : "running" });
  const diagnosticIDs = { traceId, taskId: legacyTaskID || taskKey, runId: body.runId, username };
  const diagnosticModel = isEnabledPlatformModel(worker.modelId) || liteLLMModelIds.includes(worker.modelId) || isOpenAIModel(worker.modelId) ? worker.modelId : "unknown";
  const diagnostics = new TurnDiagnostics((event, fields) => log("info", event, { engine: worker.engine, model_id: diagnosticModel, ...fields }, diagnosticIDs));
  const batcher = new TurnEventBatcher((event) => run.append(event));
  diagnostics.attachBatcher(batcher);
  run.onDiagnostic = (source, error) => diagnostics.runFailure(source, error);
  run.append({
    type: "turn_started",
    data: {
      message: typeof body.message === "string" ? body.message : "",
      actorUsername: body.actorUsername || "",
    },
  });
  if (worker.busy) {
    run.finish({ type: "error", data: { code: "task_busy" } });
    diagnostics.finish(run, run.terminal, null, true);
    return json(res, 202, { traceId, runId: run.id, state: "finished" });
  }
  const releaseDingTalkRuntimeUse = await dingtalkMaintenanceGate.enterShared();
  if (worker.busy) {
    releaseDingTalkRuntimeUse();
    run.finish({ type: "error", data: { code: "task_busy" } });
    diagnostics.finish(run, run.terminal, null, true);
    return json(res, 202, { traceId, runId: run.id, state: "finished" });
  }
  worker.busy = true;
  const healthActivity = runtimeHealth.begin("turn", diagnosticIDs);
  healthActivity.phase("admission");
  worker.healthActivity = healthActivity;
  worker.guidance.clear();
  worker.guidanceOrdinal = 0;
  worker.toolBarrier.reset();
  const controller = new AbortController();
  let release = null;
  let finalized = false;
  const requestId = body.runId;
  const resolveTerminal = (candidate, cancelled) => {
    if (run.terminal?.type === "error" && ["workspace_disk_full", "journal_persist_failed", "event_buffer_limit"].includes(run.terminal.data?.code)) {
      return { type: "error", data: { code: run.terminal.data.code } };
    }
    if (run.persistenceError) {
      return { type: "error", data: { code: isDiskFullError(run.persistenceError) ? "workspace_disk_full" : "journal_persist_failed" } };
    }
    if (candidate?.type === "error" && candidate.data?.code === "workspace_disk_full") {
      return candidate;
    }
    const terminal = terminalAfterCancellation(candidate, cancelled);
    const preparation = worker.scmContinuation;
    if (!preparation) return terminal;
    const result = preparation.terminalEvent(terminal), current = preparation.current;
    if (result.data?.code === scmPreparationIncomplete && current) {
      log("warn", "scm_pr_preparation_failed", { reason: current.failureReason || "incomplete",
        stage: current.stage || "requested", attempt: current.attempts, read_bytes: current.review?.through ?? 0,
        served_bytes: current.snapshot?.readThrough ?? 0, total_bytes: current.snapshot?.totalBytes ?? 0 }, worker.active);
    }
    if (current?.replacement) {
      log("info", "scm_pr_review_restart_finished", {
        phase: current.replacement.phase, old_bytes: current.replacement.previousBytes, new_bytes: current.replacement.bytes,
        continuations: current.attempts, restart_wakeup: current.replacementWakeUsed,
        outcome: current.revoked ? "revoked" : result.type === "error" ? current.failureReason || result.data?.code : current.stage,
      }, worker.active);
    }
    return result;
  };
  worker.diagnostics = diagnostics;
  const cancel = (source) => {
    diagnostics.cancelRequested(source);
    worker.runtime.noteCancellation?.(source);
    batcher.close();
    controller.abort();
    if (worker.active?.id === requestId) void (isCodexEngine(worker.engine) ? worker.runtime.abort() : worker.runtime.session.abort());
  };
  const finalize = () => {
    if (finalized) return;
    finalized = true;
    batcher.close();
    healthActivity.end();
    worker.healthActivity = null;
    publishingWorkers.delete(worker);
    worker.scmContinuation?.finish();
    worker.runtime.clearRequestContext?.(requestId);
    worker.busy = false;
    worker.state = "idle";
    worker.cancel = null;
    worker.diagnostics = null;
    worker.toolBarrier.reset();
    worker.lastActiveAt = Date.now();
    release?.();
    release = null;
    releaseDingTalkRuntimeUse();
    releasePersonalSkillUse();
  };
  worker.cancel = cancel;
  run.cancel = cancel;
  let admission;
  try {
    admission = scheduler.acquire(controller.signal);
  } catch (error) {
    worker.busy = false;
    healthActivity.end("error");
    worker.healthActivity = null;
    worker.cancel = null;
    run.cancel = null;
    worker.diagnostics = null;
    releaseDingTalkRuntimeUse();
    run.finish({ type: "error", data: { code: error instanceof QueueFullError ? "runtime_queue_full" : "runtime_error" } });
    diagnostics.finish(run, run.terminal, null, true);
    throw error;
  }
  retainPersonalSkillUse();
  void (async () => {
    let turnTelemetry = null;
    let piPromptStartedAt = 0;
    let sessionPromptMessage = body.message;
    try {
      worker.state = admission.queued ? "queued" : "starting";
      if (admission.queued) run.append({ type: "status", data: { state: "queued", position: scheduler.queued } });
      release = await admission.promise;
      if (controller.signal.aborted) throw abortError();
      worker.state = "running";
      turnTelemetry = startAgentTurn(req.headers, {
        traceId,
        taskId: legacyTaskID || taskKey,
        runId: requestId,
      }, {
        engine: worker.engine,
        modelId: worker.modelId,
      });
      worker.runtime.setRequestContext?.({ traceId, taskId: worker.legacyTaskID || taskKey, runId: requestId, username });
      worker.active = {
        id: requestId,
        signal: controller.signal,
        published: new Set(),
        publicationCalls: new Set(),
        publicationStarts: new EventEmitter(),
        publicationOpen: () => !run.terminal && !controller.signal.aborted,
        traceId,
        taskId: legacyTaskID || taskKey,
        runId: requestId,
        username,
        telemetry: turnTelemetry,
        diagnostics,
        terminal: null,
        send(event) { return batcher.append(event); },
        end(event) {
          batcher.close();
          run.finish(event);
          if (run.terminal?.type === "error" && scmAgentPreviews.get(worker.legacyTaskID)?.runId === requestId) scmAgentPreviews.delete(worker.legacyTaskID);
          worker.runtime.recordTurnTerminal?.(requestId, run.terminal);
        },
      };
      if (worker.projectID && worker.executionProfile === "owner_normal") publishingWorkers.add(worker);
      log("info", "turn_started", { engine: worker.engine }, worker.active);
      diagnostics.enterStage("input_prepare");
      healthActivity.phase("input_prepare");
      let collaboratorHead = "";
      if (executionProfile === "collaborator_safe") {
        try { collaboratorHead = (await execFileAsync("git", ["rev-parse", "--verify", "HEAD"], { cwd: worker.cwd, encoding: "utf8" })).stdout.trim(); } catch {}
      }
      let collaboratorCommitReverted = false;
      try {
        let attachments;
        try {
          attachments = await resolveTaskAttachments(worker.uploadsDir, body.attachmentIds || []);
          if (attachments.some(isImageAttachment) && !modelSupportsImageInput(modelProvider, worker.modelId, effectivePlatformModels)) throw new Error("model_image_input_unsupported");
        } catch (error) {
          if (error?.name === "AbortError") throw error;
          throw attachmentInputFailure(error);
        }
        const nativeAttachments = modelSupportsImageInput(modelProvider, worker.modelId, effectivePlatformModels) ? attachments.filter(isImageAttachment) : [];
        let replacedNativeTurn = false;
        // Validate every file and model capability before destructive replacement.
        if (body.replaceLatest) {
          if (isCodexEngine(worker.engine)) {
            await bindTurnAttachmentRecords(worker.taskRoot, () => worker.runtime.history({ processEvents: false }), worker.engine);
            replacedNativeTurn = await worker.runtime.replaceLatest();
          }
          else replacedNativeTurn = await replaceLatestTurn(worker.runtime.session);
        }
        const promptMessage = attachmentPrompt(body.message, attachments);
        sessionPromptMessage = promptMessage;
        if (body.actorUsername) worker.runtime.recordActor?.(body.actorUsername);
        if (isCodexEngine(worker.engine)) {
          diagnostics.enterStage("agent_prompt");
          healthActivity.phase("agent_prompt");
          let acceptedTurnID = "";
          try {
            await worker.runtime.prompt(promptMessage, nativeAttachments, id => { acceptedTurnID = id; });
            diagnostics.enterStage("post_turn");
            healthActivity.phase("post_turn");
          } finally {
            if (acceptedTurnID) {
              await recordTurnAttachments(worker.taskRoot, worker.engine, body.message, attachments, replacedNativeTurn, promptMessage, acceptedTurnID);
            }
          }
        } else {
          const promptStartedAt = Date.now();
          piPromptStartedAt = promptStartedAt;
          let completed = false;
          try {
            const images = await piImageContents(worker.uploadsDir, nativeAttachments);
            diagnostics.enterStage("agent_prompt");
            healthActivity.phase("agent_prompt");
            worker.runtime.recordTurnStart(requestId, body.message);
            worker.scmContinuation?.start(requestId, controller.signal, body.message);
            try {
              await worker.runtime.session.prompt(promptMessage, { images });
            } catch (error) {
              // The pinned SDK can reject continue() after agent_end when a
              // real steer arrives in that gap. Consume only that queued input.
              if (!worker.scmContinuation?.queuedGuidance || !isPiPostTurnContinuationError(worker.engine, error)) throw error;
            }
            await worker.scmContinuation?.complete({
              terminal: () => worker.active?.terminal,
              clearDone: () => { if (worker.active?.id === requestId && worker.active.terminal?.type === "done") worker.active.terminal = null; },
              status: data => {
                worker.active?.send({ type: "status", data: { state: "running" } });
                log("info", "scm_pr_continuation", { attempt: data.attempt, purpose: data.purpose, restart_wakeup: data.restartWake,
                  read_bytes: data.readBytes, served_bytes: data.servedBytes, total_bytes: data.totalBytes }, worker.active);
              },
            });
            completed = true;
            diagnostics.enterStage("post_turn");
            healthActivity.phase("post_turn");
          } finally {
            const persisted = completed || (!body.replaceLatest && await piTurnPersistence(worker.sessionDir, promptMessage, promptStartedAt, { taskRoot: worker.taskRoot, workspace: tenant.workspace }).catch(() => false));
            if (persisted) {
              await recordTurnAttachments(worker.taskRoot, worker.engine, body.message, attachments, replacedNativeTurn, promptMessage, worker.runtime.publicationTurnId?.());
            }
          }
        }
      } finally {
        if (executionProfile === "collaborator_safe" && collaboratorHead) {
          const currentHead = (await execFileAsync("git", ["rev-parse", "--verify", "HEAD"], { cwd: worker.cwd, encoding: "utf8" })).stdout.trim();
          if (currentHead !== collaboratorHead) {
            await execFileAsync("git", ["reset", "--mixed", collaboratorHead], { cwd: worker.cwd });
            collaboratorCommitReverted = true;
          }
        }
      }
      if (collaboratorCommitReverted) throw new Error("collaborator_git_commit_reverted");
      if (worker.active?.id === requestId) {
        const active = worker.active;
        const terminal = resolveTerminal(
          active.terminal || { type: "done", data: { reason: "complete" } },
          controller.signal.aborted,
        );
        active.telemetry?.end(terminal.type);
        finalize();
        worker.active = null;
        active.end(terminal);
        diagnostics.finish(run, terminal);
      }
    } catch (error) {
      let ignoredPostTurnError = false;
      if (worker.active?.id === requestId) {
        const active = worker.active;
        const persistedPiCompletion = isPiPostTurnContinuationError(worker.engine, error) && piPromptStartedAt > 0
          ? await piTurnPersistence(worker.sessionDir, sessionPromptMessage, piPromptStartedAt, { completed: true, taskRoot: worker.taskRoot, workspace: tenant.workspace }).catch(() => false)
          : false;
        const incompletePostTurn = isPiPostTurnContinuationError(worker.engine, error) && worker.scmContinuation?.pending;
        ignoredPostTurnError = !incompletePostTurn && completedPiTurnDespitePostTurnError(worker.engine, active.terminal, error, persistedPiCompletion);
        const terminal = resolveTerminal(
          ignoredPostTurnError
            ? active.terminal || { type: "done", data: { reason: "complete" } }
            : isDiskFullError(error)
              ? { type: "error", data: { code: "workspace_disk_full" } }
            : error?.message === scmPreparationIncomplete || incompletePostTurn
                ? { type: "error", data: { code: scmPreparationIncomplete } }
            : active.terminal?.type === "error"
              ? active.terminal
              : error?.attachmentInputRejected === true
                ? { type: "error", data: { code: error.message, inputRejected: true } }
                : { type: "error", data: { code: error?.name === "AbortError" ? "aborted" : isCodexEngine(worker.engine) ? (error?.code === "codex_retry_failed" ? "codex_retry_failed" : "codex_rejected") : "pi_rejected", ...worker.runtime.requestFailure?.(error?.message) } },
          controller.signal.aborted || error?.name === "AbortError",
        );
        active.telemetry?.end(terminal.type, error);
        finalize();
        worker.active = null;
        active.end(terminal);
        diagnostics.finish(run, terminal, isCodexEngine(worker.engine) ? null : error);
      } else {
        turnTelemetry?.end("error", error);
        finalize();
        run.finish({ type: "error", data: { code: error?.name === "AbortError" ? "aborted" : "runtime_error" } });
        diagnostics.finish(run, run.terminal, isCodexEngine(worker.engine) ? null : error);
      }
      if (error?.name !== "AbortError") {
        const disposition = ignoredPostTurnError ? "completed with ignored post-turn error" : "failed";
        log("error", "turn_failed", {
          engine: worker.engine,
          disposition,
          error_type: error instanceof Error ? error.name : "UnknownError",
          ...(isCodexEngine(worker.engine) ? error?.diagnostic || {} : {}),
        }, { traceId, taskId: legacyTaskID || taskKey, runId: requestId, username });
      }
    } finally {
      turnTelemetry?.end(worker.active?.terminal?.type || "error");
      finalize();
      run.cancel = null;
    }
  })();
  return json(res, 202, { traceId, runId: run.id, state: admission.queued ? "queued" : "running" });
}

function logToolEvent(active, mapped) {
  const event = mapped?.event;
  if (!active || !event || !["tool_start", "tool_end"].includes(event.type)) return;
  active.telemetry?.toolEvent(event);
  log("info", event.type === "tool_start" ? "tool_started" : "tool_finished", {
    tool_call_id: event.data?.id || "",
    tool_name: event.data?.name || "",
    tool_state: event.data?.state || (event.type === "tool_start" ? "running" : ""),
    output_truncated: Boolean(event.data?.truncated),
  }, active);
}

async function streamTurn(req, res, run, after) {
  const controller = new AbortController();
  const stop = () => controller.abort();
  req.once("aborted", stop);
  res.once("close", stop);
  res.writeHead(200, { "content-type": "application/x-ndjson", "cache-control": "no-store", "x-content-type-options": "nosniff" });
  let sequence = after;
  const writeLine = async (entry) => {
    if (!res.write(JSON.stringify(entry) + "\n")) {
      await new Promise((resolve) => {
        const done = () => {
          res.off("drain", done);
          res.off("close", done);
          resolve();
        };
        res.once("drain", done);
        res.once("close", done);
      });
      if (controller.signal.aborted) return false;
    }
    return true;
  };
  try {
    while (!controller.signal.aborted) {
      const entries = typeof run.readAfter === "function" ? await run.readAfter(sequence) : run.after(sequence);
      for (const entry of entries) {
        if (entry.seq > sequence + 1) {
          const markerSeq = entry.seq - 1;
          if (!(await writeLine({ seq: markerSeq, type: "process_folded", data: { reason: "process_window" } }))) return;
          sequence = markerSeq;
        }
        sequence = entry.seq;
        if (!(await writeLine(entry))) return;
        if (entry.terminal) return res.end();
      }
      if (run.terminal && sequence >= run.terminal.seq) return res.end();
      await run.wait(sequence, controller.signal);
    }
  } catch (error) {
    if (error?.name !== "AbortError") throw error;
  } finally {
    if (!res.writableEnded) res.end();
  }
}

function authorized(req) {
  const given = req.headers.authorization?.replace(/^Bearer /, "") || "";
  const actual = createHash("sha256").update(given).digest();
  const expected = createHash("sha256").update(token).digest();
  return timingSafeEqual(actual, expected);
}
function json(res, status, body) { res.writeHead(status, { "content-type": "application/json" }); res.end(JSON.stringify(body)); }
function readBody(req, max = 65536) {
  return new Promise((resolve, reject) => { let size = 0; const chunks = []; req.on("data", (chunk) => { size += chunk.length; if (size > max) { reject(new Error("body too large")); req.destroy(); } else chunks.push(chunk); }); req.on("end", () => { try { resolve(JSON.parse(Buffer.concat(chunks).toString("utf8"))); } catch (error) { reject(error); } }); req.on("error", reject); });
}
function taskRoute(pathname) {
  const defaultTurnEvents = pathname.match(/^\/v1\/prompt\/([a-f0-9]{32})\/events$/);
  if (defaultTurnEvents) return { taskKey: "default", runId: defaultTurnEvents[1], action: "turnEvents" };
	const projectFiles = pathname.match(/^\/v1\/projects\/([a-f0-9]{4})\/files\/prepare$/);
	if (projectFiles) return { projectKey: projectFiles[1], action: "prepareFiles" };
  const policyRoute = pathname.match(/^\/v1\/projects\/([a-f0-9]{4})\/tasks\/([a-f0-9]{4})\/attachment-policy$/);
  if (policyRoute) return { projectKey: policyRoute[1], taskKey: policyRoute[2], action: "attachmentPolicy" };
  const projectAttachment = pathname.match(/^\/v1\/projects\/([a-f0-9]{4})\/tasks\/([a-f0-9]{4})\/attachments(?:\/([a-f0-9]{32}))?$/);
  if (projectAttachment) return { projectKey: projectAttachment[1], taskKey: projectAttachment[2], attachmentID: projectAttachment[3] || "", action: "attachment" };
  const projectSCM = pathname.match(/^\/v1\/projects\/([a-f0-9]{4})\/scm\/(import|status|pull|prepare|submit)$/);
  if (projectSCM) return { projectKey: projectSCM[1], action: `scm${projectSCM[2][0].toUpperCase()}${projectSCM[2].slice(1)}` };
  const projectTurnEvents = pathname.match(/^\/v1\/projects\/([a-f0-9]{4})\/tasks\/([a-f0-9]{4})\/turns\/([a-f0-9]{32})\/events$/);
  if (projectTurnEvents) return { projectKey: projectTurnEvents[1], taskKey: projectTurnEvents[2], runId: projectTurnEvents[3], action: "turnEvents" };
  const projectTask = pathname.match(/^\/v1\/projects\/([a-f0-9]{4})\/tasks\/([a-f0-9]{4})\/(turns|steer|abort|state|history|member-messages|archive|restore)$/);
  if (projectTask) return { projectKey: projectTask[1], taskKey: projectTask[2], action: ({ turns: "turn", steer: "steer", abort: "abort", state: "state", history: "history", "member-messages": "memberMessage", archive: "archive", restore: "restore" })[projectTask[3]] };
  const turnEvents = pathname.match(/^\/v1\/tasks\/([a-f0-9]{4}|[a-f0-9]{32})\/turns\/([a-f0-9]{32})\/events$/);
  if (turnEvents) return { taskKey: turnEvents[1], runId: turnEvents[2], action: "turnEvents" };
  const turn = pathname.match(/^\/v1\/tasks\/([a-f0-9]{4}|[a-f0-9]{32})\/turns$/);
  if (turn) return { taskKey: turn[1], action: "turn" };
  const abort = pathname.match(/^\/v1\/tasks\/([a-f0-9]{4}|[a-f0-9]{32})\/abort$/);
  if (abort) return { taskKey: abort[1], action: "abort" };
  const state = pathname.match(/^\/v1\/tasks\/([a-f0-9]{4}|[a-f0-9]{32})\/state$/);
  if (state) return { taskKey: state[1], action: "state" };
  const history = pathname.match(/^\/v1\/tasks\/([a-f0-9]{4}|[a-f0-9]{32})\/history$/);
  if (history) return { taskKey: history[1], action: "history" };
  return null;
}
function navigationRoute(pathname) {
  if (pathname === "/v1/navigation") return { action: "list" };
  if (pathname === "/v1/navigation/migrate") return { action: "migrate" };
  if (pathname === "/v1/navigation/projects") return { action: "projects" };
  if (pathname === "/v1/navigation/archived-tasks") return { action: "archived" };
  if (pathname === "/v1/navigation/archived-projects") return { action: "archivedProjects" };
  const project = pathname.match(/^\/v1\/navigation\/projects\/([a-f0-9]{32})$/);
  if (project) return { action: "project", id: project[1] };
  const projectTasks = pathname.match(/^\/v1\/navigation\/projects\/([a-f0-9]{32})\/tasks$/);
  if (projectTasks) return { action: "projectTasks", id: projectTasks[1] };
  const projectArchive = pathname.match(/^\/v1\/navigation\/projects\/([a-f0-9]{32})\/(archive|restore)$/);
  if (projectArchive) return { action: projectArchive[2] === "archive" ? "archiveProject" : "restoreProject", id: projectArchive[1] };
  const archivedProject = pathname.match(/^\/v1\/navigation\/archived-projects\/([a-f0-9]{32})$/);
  if (archivedProject) return { action: "archivedProject", id: archivedProject[1] };
  const task = pathname.match(/^\/v1\/navigation\/tasks\/([a-f0-9]{32})$/);
  if (task) return { action: "task", id: task[1] };
  const taskModel = pathname.match(/^\/v1\/navigation\/tasks\/([a-f0-9]{32})\/model$/);
  if (taskModel) return { action: "taskModel", id: taskModel[1] };
  const taskReasoning = pathname.match(/^\/v1\/navigation\/tasks\/([a-f0-9]{32})\/reasoning$/);
  if (taskReasoning) return { action: "taskReasoning", id: taskReasoning[1] };
  const taskArchive = pathname.match(/^\/v1\/navigation\/tasks\/([a-f0-9]{32})\/(archive|restore)$/);
  if (taskArchive) return { action: taskArchive[2], id: taskArchive[1] };
  const archivedTask = pathname.match(/^\/v1\/navigation\/archived-tasks\/([a-f0-9]{32})$/);
  if (archivedTask) return { action: "archivedTask", id: archivedTask[1] };
  return null;
}
function abortError() { const error = new Error("request aborted"); error.name = "AbortError"; return error; }
function safeRequestError(error) {
  const code = error instanceof Error ? error.message : "";
  return new Set([
    "attachment_count_exceeded", "attachment_empty", "attachment_too_large", "attachment_total_exceeded", "attachment_images_total_exceeded", "attachment_policy_unconfirmed", "attachment_busy", "attachment_integrity_failed", "attachment_encoding_invalid", "attachment_content_mismatch", "attachment_in_use",
    "web_search_unavailable", "web_search_busy", "web_search_not_authorized", "web_search_upstream_failed", "web_search_timeout", "invalid_web_search_arguments",
    "capability_daily_limit_exceeded", "capability_daily_limit_unavailable",
    "invalid_task_key", "invalid_domain_username", "domain_username_required", "project_already_initialized", "project_default_branch_unavailable", "project_default_branch_conflict", "scm_project_not_connected", "scm_project_unavailable",
    "scm_pull_conflict", "scm_push_failed", "scm_no_changes", "scm_personal_branch_conflict",
    "scm_pr_diff_unavailable", "scm_pr_generator_unavailable", "scm_sensitive_files_detected", "scm_pr_preview_stale",
    "scm_pr_file_limit", "scm_pr_paths_unsupported", "scm_pr_diff_requires_reading", "scm_pr_diff_incomplete",
    "scm_pr_diff_expired", "scm_pr_diff_read_failed", "scm_pr_diff_timeout", "scm_pr_diff_cancelled", "invalid_scm_diff_offset",
    "scm_remote_update_required", "scm_history_required",
    "scm_pr_preparation_incomplete",
    "invalid_scm_pr_description", "scm_pr_title_invalid", "scm_pr_description_invalid", "invalid_scm_pr_confirmation", "invalid_scm_change_key", "invalid_scm_change_input",
    "invalid_code_repository", "invalid_scm_branch", "scm_default_branch_unavailable", "scm_gateway_unavailable", "scm_task_context_unavailable", "scm_operation_failed",
    "gitea_not_authorized", "gitea_project_not_connected", "scm_pr_unavailable", "scm_pr_out_of_scope", "scm_merge_not_authorized", "scm_pr_head_changed", "scm_pr_not_mergeable", "scm_pr_changes_requested", "scm_merge_checks_failed", "scm_merge_result_unknown", "invalid_scm_merge_request", "gitea_authorization_unavailable", "gitea_pr_result_unknown", "gitea_pr_create_failed", "gitea_pr_unavailable", "gitea_pr_invalid_response", "invalid_gitea_repository", "invalid_gitea_pr_confirmation",
    "gitea_issue_create_failed", "gitea_issue_result_unknown", "gitea_issue_unavailable", "gitea_issue_invalid_request", "gitea_review_create_failed", "gitea_review_result_unknown", "gitea_review_unavailable", "gitea_review_invalid_request", "gitea_pr_edit_failed", "gitea_pr_edit_result_unknown", "gitea_pr_edit_unavailable", "gitea_pr_edit_invalid_request",
    "integration_operation_not_found", "integration_operation_unavailable", "integration_operation_disabled", "integration_policy_rejected", "invalid_integration_confirmation", "invalid_integration_run", "confirmation_not_found", "confirmation_not_pending", "confirmation_unavailable", "confirmation_requires_later_turn", "integration_operation_invalid",
    "video_library_unavailable", "video_library_failed", "video_search_unavailable", "video_not_found", "invalid_video_id", "invalid_video_query", "invalid_video_library_operation", "video_import_unavailable", "video_upload_failed", "invalid_video_import", "invalid_video_path", "invalid_video_size", "unsupported_video",
    "image_library_unavailable", "image_library_failed", "image_search_unavailable", "image_not_found", "invalid_image_id", "invalid_image_query", "invalid_image_library_operation", "image_import_unavailable", "image_upload_failed", "invalid_image_import", "invalid_image_path", "invalid_image_size", "unsupported_image",
    "ark_not_authorized", "qichacha_not_authorized", "zhihu_not_authorized", "tencent_ocr_not_authorized", "dreamina_not_authorized",
    "niuflux_owner_turn_required", "niuflux_chat_disabled", "niuflux_authorization_required", "niuflux_daily_limit", "niuflux_capabilities_unavailable", "niuflux_revision_conflict", "niuflux_storage_unavailable", "niuflux_preview_changed", "invalid_niuflux_request", "invalid_niuflux_spec",
    "minimax_unavailable", "minimax_busy", "minimax_result_unknown", "minimax_generation_failed", "minimax_video_not_ready", "minimax_not_authorized", "invalid_minimax_image_request", "invalid_minimax_video_request", "invalid_minimax_response",
    "hunyuan_3d_unavailable", "hunyuan_3d_busy", "hunyuan_3d_result_unknown", "hunyuan_3d_generation_failed", "hunyuan_3d_not_ready", "hunyuan_3d_input_changed", "hunyuan_3d_not_authorized", "invalid_hunyuan_3d_request", "invalid_hunyuan_3d_image", "invalid_hunyuan_3d_response",
    "wecom_unavailable", "wecom_not_authorized", "wecom_authorization_unavailable", "wecom_binding_not_found", "wecom_chat_binding_missing", "invalid_wecom_message", "invalid_wecom_response", "invalid_wecom_message_operation", "wecom_message_target_not_found", "wecom_message_target_ambiguous", "wecom_message_target_expired", "wecom_message_result_unknown", "wecom_worker_busy", "wecom_file_stage_not_found", "wecom_media_upload_failed", "invalid_wecom_media_response", "wecom_file_send_failed", "wecom_file_result_unknown", "invalid_wecom_file_path",
    "dingtalk_not_authorized", "dingtalk_authorization_unavailable", "dingtalk_personal_binding_not_found", "invalid_dingtalk_task_operation",
    "task_binding_owner_not_found", "task_binding_task_not_found", "task_binding_registration_failed", "task_binding_failed",
    "attachment_not_found",
    "local_browser_unavailable", "local_browser_connector_ambiguous", "invalid_local_browser_request", "local_browser_download_invalid", "local_browser_workspace_unavailable", "local_browser_workspace_file_exists",
    ...Object.keys(localBrowserErrorHints), "local_browser_screenshot_invalid", "local_browser_screenshot_unavailable",
    "local_computer_files_unavailable", "invalid_local_computer_files_request", "invalid_local_computer_file_path", "invalid_local_computer_file_transfer", "local_computer_workspace_file_exists",
    "openai_auth_unavailable", "openai_proxy_configuration_incomplete", "openai_proxy_url_invalid", "openai_device_login_invalid_response", "openai_auth_bundle_too_large",
    "invalid_background_task_operation", "invalid_background_task_command", "invalid_background_task_timeout", "invalid_background_task_notify", "invalid_background_task_input", "background_task_limit_reached", "background_task_not_found", "background_task_not_running", "dingtalk_auth_managed_by_tugantry",
    "invalid_wakeup_delay", "invalid_wakeup_prompt", "invalid_cancel_on_event", "invalid_timer_id", "wakeup_timer_not_found", "wakeup_timer_quota_exceeded", "wakeup_budget_exceeded", "wakeup_timers_unavailable", "invalid_background_task_event", "task_queue_full", "task_queue_unavailable",
    "invalid_readonly_subagent_operation", "invalid_readonly_subagent_request", "invalid_readonly_subagent_role", "invalid_readonly_subagent_scope", "readonly_subagent_model_unavailable", "readonly_subagent_limit_reached", "readonly_subagent_not_found", "readonly_subagent_failed", "readonly_subagent_timed_out", "readonly_subagent_cancelled", "readonly_not_a_directory", "readonly_path_outside_workspace", "readonly_sensitive_path_blocked",
    "invalid_scheduled_task", "invalid_scheduled_task_operation", "invalid_cron_expression", "invalid_run_at", "scheduled_run_at_in_past", "scheduled_run_at_too_far", "scheduled_task_already_completed", "invalid_schedule_id", "scheduled_task_not_found", "scheduled_tasks_unavailable", "scheduled_task_identity_unavailable", "scheduled_task_change_failed",
    "model_api_key_required",
    "workspace_disk_full",
  ]).has(code) ? code : "invalid_request";
}

function loopbackRequest(req) {
  const address = String(req.socket?.remoteAddress || "");
  return address === "127.0.0.1" || address === "::1" || address === "::ffff:127.0.0.1";
}

async function ownerWorkerForCWD(cwd, continuation, onRestricted) {
  const requested = resolvePath(String(cwd || ""));
  for (const pending of workers.values()) {
    const worker = await pending;
    const root = resolvePath(worker.cwd);
    if (worker.busy && worker.executionProfile === "owner_normal" && worker.projectKey && (root === requested || requested.startsWith(root + sep))) {
      if (worker.scmContinuation?.restricted && continuation !== worker.scmContinuation.current) {
        onRestricted?.(worker);
        throw new Error(scmPreparationIncomplete);
      }
      return worker;
    }
  }
  throw new Error("scm_task_context_unavailable");
}

async function taskAdminCall(worker, action, input = {}, signal) {
  if (!taskAdminURL || !taskAdminToken || !worker.principal || !/^[a-f0-9]{32}$/u.test(worker.legacyTaskID)) throw new Error("scm_gateway_unavailable");
  const requestOptions = {
    method: "POST",
    headers: { authorization: `Bearer ${taskAdminToken}`, "content-type": "application/json", ...((action === "local_browser" || action === "tencent_web_search" || action.startsWith("gitea_") || action.startsWith("scheduled_task_") || action === "integration_confirmation_decide") && validTraceId(worker.active?.traceId) ? { "x-trace-id": worker.active.traceId } : {}) },
    body: JSON.stringify({ principal: worker.principal, taskId: worker.legacyTaskID, runId: worker.active?.runId || "", action, ...input }),
		signal: signal || AbortSignal.timeout(60000),
  };
  if (action === "wecom_file_send_self_direct") return requestWeComFileResult(taskAdminURL, requestOptions);
  const response = await fetch(taskAdminURL, requestOptions).catch(error => {
    if (action === "local_browser") throw new Error(localBrowserTransportError(error));
    throw error;
  });
  const body = await response.json().catch(error => {
    if (action === "local_browser") throw new Error(localBrowserResponseError(error));
    return {};
  });
  if (action === "local_browser" && (!body || typeof body !== "object" || Array.isArray(body))) throw new Error("local_browser_invalid_response");
  if (!response.ok) {
    const error = new Error(typeof body.error === "string" ? body.error : "scm_operation_failed");
    error.status = response.status;
    if (body && typeof body === "object" && !Array.isArray(body)) {
      for (const key of ["payload", "traceId", "operation", "reasonCode", "field", "msg", "failurePhase", "errors", "errorCode", "errorCount", "unavailableCount", "hasMoreErrors", "productId", "journeyId", "assigneeUsername", "materials", "entry", "result", "operationId", "clientRequestId", "nextStep", "businessStatus"]) {
        if (Object.prototype.hasOwnProperty.call(body, key)) error[key] = body[key];
      }
      if (typeof body.message === "string") error.userMessage = body.message;
    }
    throw error;
  }
  return body;
}

async function confirmationAgentRequest(body) {
	const worker = await ownerWorkerForCWD(body.cwd);
	if (!["confirm", "reject"].includes(body.decision) || !/^[a-f0-9]{32}$/u.test(String(body.confirmationKey || ""))) throw new Error("invalid_integration_confirmation");
	return taskAdminCall(worker, "integration_confirmation_decide", { decision: body.decision, confirmationKey: body.confirmationKey });
}

// Only the latest preview per task can be consumed, and never by its preparing turn.
const scmAgentPreviews = new Map();
function noteSCMScriptRejection(worker, body) {
  const preparation = worker.scmContinuation, run = preparation?.current;
  if (body.action !== "pr-diff" || !preparation?.scriptReadRejected(run, body)) return;
  log("info", "scm_pr_script_stopped", { reason: run.failed ? "read_failed" : "repeated_read_rejection",
    read_bytes: run.review?.through ?? 0, served_bytes: run.snapshot?.readThrough ?? 0,
    total_bytes: run.snapshot?.totalBytes ?? 0 }, worker.active);
}
async function scmAgentRequest(body, requestSignal, continuation) {
  const worker = await ownerWorkerForCWD(body.cwd, continuation, worker => noteSCMScriptRejection(worker, body));
  const active = worker.active;
  const preparation = worker.scmContinuation;
  const preparingRun = preparation?.current;
  const guidanceVersion = preparingRun?.guidanceVersion;
  const replacement = preparingRun?.replacement;
  const check = () => {
    if (!active || worker.active !== active || active.signal.aborted || requestSignal?.aborted) throw new Error("scm_pr_diff_cancelled");
    if (preparingRun && (preparation.current !== preparingRun || preparingRun.guidanceVersion !== guidanceVersion)) throw new Error("scm_pr_diff_cancelled");
    if (preparingRun?.replacement !== replacement) throw new Error("scm_pr_preview_stale");
    if (continuation) {
      if (!preparation || continuation !== preparingRun) throw new Error(scmPreparationIncomplete);
      preparation.authorize(continuation, body.action);
    } else if (preparation?.restricted) throw new Error(scmPreparationIncomplete);
  };
  check();
  if (body.purpose !== undefined && (body.action !== "pr-diff" || !["prepare-pr", "inspect"].includes(body.purpose))) throw new Error("invalid_request");
  if (body.action === "prepare-pr" || body.action === "pr-diff" && body.purpose === "prepare-pr") preparation?.beginPreparation(preparingRun);
  try { return await scmWorkerRequest(worker, body, requestSignal, continuation, preparingRun, check); }
  catch (error) {
    if (preparingRun?.replacement !== replacement) throw error;
    if (preparingRun && error instanceof SCMReviewChanged) {
      check();
      const result = preparation.replaceReview(preparingRun, error);
      log("info", "scm_pr_review_changed", {
        phase: error.phase, restarts: 1, old_bytes: error.previousBytes,
        new_bytes: error.hasChanges ? null : 0, outcome: result.state,
      }, active);
      return result;
    }
    const snapshot = preparingRun?.snapshot;
    if (!continuation && body.action === "pr-diff" && error.scmCursor && preparation?.live(preparingRun) &&
        snapshot && error.scmCursor.diffKey === snapshot.diffKey && error.scmCursor.generation === snapshot.generation) {
      noteSCMScriptRejection(worker, body);
      throw error;
    }
    if (body.action === "prepare-pr" && body.diffKey && preparation && ["title", "description"].includes(error.scmDraftField)) {
      const reason = `scm_pr_${error.scmDraftField}_invalid`;
      if (!preparation.correctDraft(preparingRun, error.scmDraftField)) preparation.failed(preparingRun, reason);
      throw new Error(reason);
    }
    if (["pr-diff", "prepare-pr"].includes(body.action) && !["scm_pr_diff_requires_reading", "scm_pr_diff_incomplete"].includes(error.message)) {
      preparation?.failed(preparingRun, error.message);
    }
    noteSCMScriptRejection(worker, body);
    throw error;
  }
}

async function scmWorkerRequest(worker, body, requestSignal, continuation, preparingRun, check) {
  const tenant = await tenantFor(worker.principal);
  const project = tenant.navigation.list().find((item) => item.key === worker.projectKey);
  if (!project || project.repositoryProvider !== "gitea") throw new Error("gitea_project_not_connected");
  if (body.action === "status") return scmProjectStatus(tenant.workspace, worker.projectKey);
  if (body.action === "pr" || body.action === "merge-pr") {
    return taskAdminCall(worker, body.action === "pr" ? "scm_pr_status" : "scm_merge_pr", {
      prNumber: body.prNumber, headSHA: body.headSHA, confirmed: body.confirm === true,
    });
  }
  if (body.action === "prepare-edit-pr") return taskAdminCall(worker, "gitea_pr_edit_prepare", { count: Number(body.prNumber), name: body.title, content: body.description });
  if (body.action === "edit-pr-status") return taskAdminCall(worker, "gitea_pr_edit_status", { operationId: body.operationId });
  if (body.action === "prepare-issue") return taskAdminCall(worker, "gitea_issue_prepare", { name: body.title, content: body.description });
  if (body.action === "issue-status") return taskAdminCall(worker, "gitea_issue_status", { operationId: body.operationId });
  if (body.action === "inspect-pr") return taskAdminCall(worker, "gitea_pr_inspect", { count: Number(body.prNumber) });
  if (body.action === "prepare-approval") return taskAdminCall(worker, "gitea_review_prepare", { count: Number(body.prNumber), revision: body.commit, target: body.baseCommit, content: body.description });
  if (body.action === "approval-status") return taskAdminCall(worker, "gitea_review_status", { operationId: body.operationId });
  const identitySignal = AbortSignal.any([AbortSignal.timeout(60000), worker.active.signal, ...(requestSignal ? [requestSignal] : [])]);
  const identity = await taskAdminCall(worker, "gitea_context", {}, identitySignal);
  check();
  const preparation = worker.scmContinuation;
  if (body.action === "prepare-pr" || body.action === "pr-diff" && body.purpose === "prepare-pr") preparation?.beginPreparation(preparingRun);
  const review = preparingRun?.purpose === "prepare-pr"
    ? preparingRun.snapshot || preparingRun.previewBinding || preparingRun.replacement?.version : undefined;
  const auth = {
    giteaGatewayURL, token: scmRuntimeToken, principal: worker.principal,
    username: identity.username, displayName: identity.displayName, email: identity.email,
    taskKey: worker.taskKey, correlation: worker.active,
    signal: requestSignal && worker.active?.signal ? AbortSignal.any([requestSignal, worker.active.signal]) : requestSignal || worker.active?.signal,
  };
  if (body.action === "pull") return pullSCMProject(tenant.workspace, worker.projectKey, auth);
  if (body.action === "pr-diff") {
    const restart = Boolean(continuation && preparation.needsReread(continuation));
    return readSCMPullRequestDiff(tenant.workspace, worker.projectKey, auth, {
      diffKey: body.diffKey, offset: body.offset, expectedGeneration: continuation?.snapshot?.generation, review, restart,
      onProgress: (progress, page, restarted) => {
        check();
        preparation?.progress(preparingRun, progress, body.purpose, page, restarted);
      },
    });
  }
  if (body.action === "prepare-pr") {
    const hasDraft = ["diffKey", "title", "description"].some(key => Object.hasOwn(body, key));
    const draft = context => {
      if (body.diffKey !== context.diffKey) throw new Error("scm_pr_preview_stale");
      if (typeof body.title !== "string" || typeof body.description !== "string") throw new Error("invalid_scm_pr_description");
      return { title: body.title, description: body.description };
    };
    const runId = worker.active?.runId;
    if (!runId) throw new Error("scm_task_context_unavailable");
    const checkCurrentReview = !hasDraft && Boolean(preparingRun?.review);
    const registered = preparingRun?.previewBinding && preparingRun.preview;
    return prepareSCMPullRequest(tenant.workspace, worker.projectKey, auth, hasDraft ? draft : generatePullRequestContent, {
      draft: hasDraft, diffKey: body.diffKey, expectedGeneration: continuation?.snapshot?.generation, review,
      registered: registered && { binding: preparingRun.previewBinding, title: registered.pullRequestTitle, description: registered.pullRequestDescription },
      checkCurrentReview, recoverPreparation: Boolean(preparingRun),
      onProgress: progress => {
        check();
        preparation?.progress(preparingRun, progress, "prepare-pr");
        if ((hasDraft || checkCurrentReview) && preparingRun?.review && preparingRun.review.through !== progress.totalBytes) throw new Error("scm_pr_diff_incomplete");
      },
      register: (preview, binding) => {
        check();
        if (preparingRun?.preview && scmAgentPreviews.get(worker.legacyTaskID)?.key !== preparingRun.preview.changeKey) throw new Error("scm_pr_preview_stale");
        const existing = preparation?.previewReady(preparingRun, preview, binding);
        if (existing) return existing;
        scmAgentPreviews.delete(worker.legacyTaskID);
        if (scmAgentPreviews.size >= 512) scmAgentPreviews.delete(scmAgentPreviews.keys().next().value);
        scmAgentPreviews.set(worker.legacyTaskID, { runId, key: preview.changeKey, review: preparation ? binding : undefined });
        return preview;
      },
    });
  }
  if (body.action === "create-pr") {
    if (body.confirm !== true) throw new Error("invalid_scm_pr_confirmation");
    if (preparation?.pending) throw new Error("confirmation_requires_later_turn");
    const prepared = scmAgentPreviews.get(worker.legacyTaskID);
    if (!prepared || prepared.key !== body.changeKey) throw new Error("scm_pr_preview_stale");
    if (!worker.active?.runId || prepared.runId === worker.active.runId) throw new Error("confirmation_requires_later_turn");
    scmAgentPreviews.delete(worker.legacyTaskID);
    const confirmation = { changeKey: body.changeKey, title: body.title, description: body.description };
    const result = await submitSCMProject(tenant.workspace, worker.projectKey, confirmation, auth, {
      review: prepared.review, beforeWrite: preparation ? check : undefined,
    });
    const created = await taskAdminCall(worker, "gitea_create_pull_request", { confirmed: true, project: result });
    return { ...result, pullRequest: created.pullRequest };
  }
  throw new Error("invalid_request");
}

async function weComAgentRequest(body, signal) {
	const worker = await ownerWorkerForCWD(body.cwd);
	if (body.action === "prepare") return taskAdminCall(worker, "wecom_message_prepare", { chatName: body.chatName, content: body.content });
	if (["send-self-file", "prepare-self-file"].includes(body.action)) {
		const requested = String(body.file || "");
		const unresolved = resolveTaskFilePath(worker.cwd, requested);
		const sourceMetadata = await lstat(unresolved).catch(() => null);
		const source = await realpath(unresolved).catch(() => "");
		const root = await realpath(worker.cwd).catch(() => "");
		if (!sourceMetadata || sourceMetadata.isSymbolicLink() || !source || !root || source !== root && !source.startsWith(root + sep)) throw new Error("invalid_wecom_file_path");
		const metadata = await stat(source).catch(() => null);
		if (!metadata?.isFile() || metadata.size < 1 || metadata.size > 20 * 1024 * 1024) throw new Error("invalid_wecom_file_path");
		const data = await readFile(source, { signal });
		signal?.throwIfAborted();
		return taskAdminCall(worker, "wecom_file_send_self_direct", { fileName: body.fileName || basename(source), fileData: data.toString("base64") }, signal);
	}
	if (body.action === "bind") return taskAdminCall(worker, "bind_wecom_task");
	if (body.action === "unbind") return taskAdminCall(worker, "unbind_wecom_task");
	throw new Error("invalid_wecom_message_operation");
}

async function dingTalkAgentRequest(body) {
	const worker = await ownerWorkerForCWD(body.cwd);
	if (body.action === "bind") return taskAdminCall(worker, "bind_dingtalk_personal_task");
	if (body.action === "unbind") return taskAdminCall(worker, "unbind_dingtalk_personal_task");
	throw new Error("invalid_dingtalk_task_operation");
}

async function scheduledTaskAgentRequest(body) {
	const worker = await ownerWorkerForCWD(body.cwd);
	const actions = { list:"scheduled_tasks_list", runs:"scheduled_task_runs_list", create:"scheduled_task_create_prepare", pause:"scheduled_task_pause_prepare", resume:"scheduled_task_resume_prepare", delete:"scheduled_task_delete_prepare" };
	const action = actions[body.action];
	if (!action) throw new Error("invalid_scheduled_task_operation");
	return taskAdminCall(worker, action, { scheduleId:body.scheduleId, name:body.name, cron:body.cron, runAt:body.runAt, prompt:body.prompt, limit:body.limit });
}

async function backgroundTaskAgentRequest(body) {
  const worker = await ownerWorkerForCWD(body.cwd);
  const taskId = worker.legacyTaskID;
  if (!/^[a-f0-9]{32}$/u.test(taskId)) throw new Error("scm_task_context_unavailable");
  const requestedCwd = resolvePath(String(body.cwd || worker.cwd));
  switch (body.action) {
    case "run": {
      const started = backgroundTasks.start({
        principal: worker.principal,
        taskId,
        cwd: requestedCwd,
        stateDir: worker.cwd,
        command: body.command,
        label: body.label,
        timeoutSeconds: body.timeoutSeconds,
        notifyAfterSeconds: body.notifyAfterSeconds,
      });
      await taskAdminCall(worker, "background_task_lease", { timeoutSeconds: started.timeoutSeconds || body.timeoutSeconds || 1800 }).catch(() => {});
      return { task: started };
    }
    case "list": {
      const processes = backgroundTasks.list(worker.principal, taskId, worker.cwd);
      const timerData = await taskAdminCall(worker, "wakeup_timer_list", { mode: body.all ? "all" : "pending" }).catch(() => ({ timers: [], budgetUsed: 0, budgetLimit: 10 }));
      return {
        processes,
        timers: timerData.timers || [],
        budgetUsed: timerData.budgetUsed ?? 0,
        budgetLimit: timerData.budgetLimit ?? 10,
      };
    }
    case "status":
      return { task: backgroundTasks.status(worker.principal, taskId, body.id, { cwd: worker.cwd, tailBytes: body.tailBytes }) };
    case "send-input":
      return backgroundTasks.sendInput(worker.principal, taskId, body.id, body.input, { cwd: worker.cwd });
    case "kill":
      return backgroundTasks.kill(worker.principal, taskId, body.id, { cwd: worker.cwd });
    case "schedule":
      return taskAdminCall(worker, "wakeup_timer_create", {
        delaySeconds: body.delaySeconds,
        prompt: body.prompt,
        cancelOnEvent: body.cancelOnEvent || "never",
      });
    case "cancel-timer":
      return taskAdminCall(worker, "wakeup_timer_cancel", { timerId: body.timerId });
    default:
      throw new Error("invalid_background_task_operation");
  }
}

async function readonlySubagentAgentRequest(body, signal) {
  const worker = await ownerWorkerForCWD(body.cwd);
  const taskId = worker.legacyTaskID;
  if (!/^[a-f0-9]{32}$/u.test(taskId)) throw new Error("scm_task_context_unavailable");
  const requestedCwd = resolvePath(String(body.cwd || worker.cwd));
  const preferredModel = domesticLiteLLMModels.has(modelId) && effectivePlatformModels.includes("deepseek-flash")
    ? "deepseek-flash"
    : modelId;
  switch (body.action) {
    case "run": {
      const started = await readonlySubagents.run({
        principal: worker.principal,
        taskId,
        cwd: requestedCwd,
        prompt: body.prompt,
        role: body.role,
        scope: body.scope,
        maxSteps: body.maxSteps,
        timeoutSeconds: body.timeoutSeconds,
        background: body.background === true,
        preferredModel,
        signal,
      });
      if (body.background === true) {
        await taskAdminCall(worker, "background_task_lease", {
          timeoutSeconds: started.timeoutSeconds || body.timeoutSeconds || 180,
        }).catch(() => {});
      }
      return { task: started.task };
    }
    case "list":
      return { subagents: readonlySubagents.list(worker.principal, taskId) };
    case "status":
      return { task: readonlySubagents.status(worker.principal, taskId, body.id) };
    case "cancel":
      return readonlySubagents.cancel(worker.principal, taskId, body.id);
    default:
      throw new Error("invalid_readonly_subagent_operation");
  }
}

async function tencentWebSearchAgentRequest(body) {
 const worker = await ownerWorkerForCWD(body.cwd);
 return taskAdminCall(worker, "tencent_web_search", { webSearch: body.webSearch });
}

async function videoLibraryAgentRequest(body) {
	const worker = await ownerWorkerForCWD(body.cwd);
	if (!taskAdminURL || !taskAdminToken) throw new Error("video_library_unavailable");
	if (body.action === "import") {
		const source = await openProjectVideo({ projectRoot: worker.projectRoot, taskCwd: worker.cwd, requestedPath: body.file });
		return uploadProjectVideo({ taskAdminURL, taskAdminToken, worker, source });
	}
	const actions = { list: "video_library_list", get: "video_library_get", search: "video_library_search" };
	if (!actions[body.action]) throw new Error("invalid_video_library_operation");
	return taskAdminCall(worker, actions[body.action], { videoId: body.videoId, query: body.query });
}

async function imageLibraryAgentRequest(body) {
	const worker = await ownerWorkerForCWD(body.cwd);
	if (!taskAdminURL || !taskAdminToken) throw new Error("image_library_unavailable");
	if (body.action === "import") { const source = await openProjectImage({ projectRoot: worker.projectRoot, taskCwd: worker.cwd, requestedPath: body.file }); return uploadProjectImage({ taskAdminURL, taskAdminToken, worker, source }); }
	const actions = { list: "image_library_list", get: "image_library_get", search: "image_library_search" };
	if (!actions[body.action]) throw new Error("invalid_image_library_operation");
	return taskAdminCall(worker, actions[body.action], { imageId: body.imageId, query: body.query });
}

async function niuFluxAgentRequest(body) {
	const worker = await ownerWorkerForCWD(body.cwd);
	if (body.action === "status") return taskAdminCall(worker, "niuflux_status", {operationId: body.operationId});
	if (body.action !== "prepare") throw new Error("invalid_niuflux_request");
	if (process.env.TUGANTRY_NIUFLUX_CHAT_ENABLED !== "true" || worker.disabledSkills.includes("niuflux")) throw new Error("niuflux_chat_disabled");
	return taskAdminCall(worker, "niuflux_prepare", {
		fluxKind: body.kind, prompt: body.prompt, fluxSpec: body.spec,
		fluxRevision: body.revision, fluxRequestId: body.requestId, fluxItem: body.item,
	});
}

async function miniMaxAgentRequest(body) {
	const worker = await ownerWorkerForCWD(body.cwd);
	const action = `${body.kind}_${body.action}`;
	const actions = {
		image_prepare: "minimax_image_prepare", image_generate: "minimax_image_generate", image_retrieve: "minimax_image_retrieve",
		video_prepare: "minimax_video_prepare", video_generate: "minimax_video_generate",
		video_status: "minimax_video_status", video_retrieve: "minimax_video_retrieve",
	};
	if (!actions[action]) throw new Error("invalid_request");
	if (body.action === "generate" && body.confirm !== true) throw new Error("invalid_integration_confirmation");
	return taskAdminCall(worker, actions[action], {
		prompt: body.prompt, aspectRatio: body.aspectRatio, count: body.count,
		promptOptimizer: body.promptOptimizer, duration: body.duration, resolution: body.resolution, ratio: body.ratio,
		confirmed: body.confirm === true, confirmationKey: body.confirmationKey, operationId: body.operationId,
	});
}

async function hunyuan3DAgentRequest(body) {
	const worker = await ownerWorkerForCWD(body.cwd);
	const actions = { prepare:"hunyuan_3d_prepare", generate:"hunyuan_3d_generate", status:"hunyuan_3d_status", retrieve:"hunyuan_3d_retrieve" };
	if (!actions[body.action]) throw new Error("invalid_hunyuan_3d_operation");
	if (body.action === "generate" && body.confirm !== true) throw new Error("invalid_integration_confirmation");
	const payload = {
		prompt:body.prompt, mode:body.mode, model:body.model, generateType:body.generateType, resultFormat:body.resultFormat,
		enablePbr:body.enablePbr, faceCount:body.faceCount, confirmed:body.confirm===true,
		confirmationKey:body.confirmationKey, operationId:body.operationId,
	};
	if (body.action === "prepare" && body.image) {
		const source = localComputerTaskPath(worker.cwd, body.image);
		const metadata = await stat(source).catch(() => null);
		if (!metadata?.isFile() || metadata.size < 1 || metadata.size > 7*1024*1024) throw new Error("invalid_hunyuan_3d_image");
		payload.fileName = basename(source);
		payload.fileData = (await readFile(source)).toString("base64");
	}
	return taskAdminCall(worker, actions[body.action], payload);
}

function resolveTaskFilePath(taskCwd, requested) {
	const target = resolvePath(taskCwd, String(requested || ""));
	const root = resolvePath(taskCwd);
	if (!requested || (target !== root && !target.startsWith(root + sep))) throw new Error("invalid_wecom_file_path");
	return target;
}

async function localBrowserAgentRequest(body) {
	const worker = await ownerWorkerForCWD(body.cwd);
	const operations = { open: "open", snapshot: "snapshot", read: "read", url: "get_url", title: "get_title", tabs: "tabs", tab: "select_tab", click: "click", click_option: "click_option", set_option_state: "set_option_state", dblclick: "dblclick", hover: "hover", focus: "focus", fill: "fill", type: "type", press: "press", check: "check", uncheck: "uncheck", select: "select", scroll: "scroll", upload: "upload", download: "download", screenshot: "screenshot", cookies_metadata: "cookies_metadata", cookies_clear: "cookies_clear", devtools: "devtools", dom_get: "dom_get" };
	const browserOperation = operations[body.action];
	if (!browserOperation) throw new Error("invalid_local_browser_request");
	try {
		const response = await taskAdminCall(worker, "local_browser", {
			browserOperation, browserUrl: body.url, browserTab: body.tab, browserSelector: body.selector,
			browserRowSelector: body.rowSelector, browserTargetSelector: body.targetSelector,
			browserDesiredState: body.desiredState, browserCheckedSelector: body.checkedSelector,
			browserUncheckedSelector: body.uncheckedSelector, browserIndeterminateSelector: body.indeterminateSelector,
			browserAncestors: body.ancestors, browserFrameRef: body.frameRef, browserFrameDocument: body.frameDocument,
			browserText: body.text, browserKey: body.key, browserValues: body.values, browserDirection: body.direction,
			browserPixels: body.pixels, browserFiles: body.files, browserFilename: body.filename,
			browserFull: body.full, browserAnnotate: body.annotate, browserProperty: body.property,
		});
		if (browserOperation === "screenshot") {
			// Resolve only the image already stored for this owner/task. Never
			// trust a path supplied by Backend, Connector or page content.
			let image;
			try { image = await taskAttachment(worker.uploadsDir, response?.result?.attachment?.id, true); }
			catch { throw new Error("local_browser_screenshot_invalid"); }
			if (image.mimeType !== "image/png" || !image.data.subarray(0, 8).equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]))) throw new Error("local_browser_screenshot_invalid");
			return { ...response, result: { ...response.result, imagePath: image.path } };
		}
		return response;
	} catch (error) {
		throw new Error(safeLocalBrowserError(error?.message));
	}
}

function localComputerTaskPath(taskCwd, requested) {
	const target = resolvePath(taskCwd, String(requested || ""));
	const root = resolvePath(taskCwd);
	if (!requested || (target !== root && !target.startsWith(root + sep))) throw new Error("invalid_local_computer_file_path");
	return target;
}

function localComputerArtifactName(value) {
	const source = basename(String(value || "download"));
	const suffix = /\.[A-Za-z0-9]{1,10}$/u.exec(source)?.[0] || "";
	const stem = source.slice(0, suffix ? -suffix.length : undefined).replace(/[^A-Za-z0-9_-]+/gu, "_").replace(/^[_-]+|[_-]+$/gu, "").slice(0, 100);
	return `${stem || "download"}${suffix.toLowerCase()}`;
}

function projectFileArtifactURL(projectID, relativePath) {
	if (!/^[a-f0-9]{32}$/u.test(String(projectID || "")) || !/^generated\/(?:[A-Za-z0-9_-][A-Za-z0-9._-]*\/)*[A-Za-z0-9_-][A-Za-z0-9._-]*$/u.test(relativePath)) throw new Error("invalid_local_computer_file_path");
	return `/api/v1/files/files/${projectID}/${relativePath}`;
}

async function localComputerFilesAgentRequest(body) {
	const worker = await ownerWorkerForCWD(body.cwd);
	if (!["list", "import", "export", "remove"].includes(body.action)) throw new Error("invalid_local_computer_files_request");
	if (body.action === "list" || body.action === "remove") {
		return taskAdminCall(worker, "local_computer_files", { fileOperation: body.action, transferId: body.transferId });
	}
	if (body.action === "import") {
		const response = await taskAdminCall(worker, "local_computer_files", { fileOperation: "import", transferId: body.transferId });
		const transfer = response?.result?.transfer;
		const data = Buffer.from(String(response?.result?.data || ""), "base64");
		if (!transfer || data.length < 1 || data.length > 100 * 1024 * 1024 || data.length !== transfer.size || createHash("sha256").update(data).digest("hex") !== transfer.sha256) throw new Error("invalid_local_computer_file_transfer");
		const tenant = await tenantFor(worker.principal);
		const project = tenant.navigation.list().find((item) => item.key === worker.projectKey);
		if (!project) throw new Error("invalid_local_computer_file_path");
		const artifactName = localComputerArtifactName(body.to);
		const artifactKey = createHash("sha256").update(String(body.transferId)).digest("hex").slice(0, 12);
		const artifactRelativePath = `generated/local-computer/${worker.taskKey}/${artifactKey}/${artifactName}`;
		const target = localComputerTaskPath(worker.projectRoot, artifactRelativePath);
		try { await stat(target); throw new Error("local_computer_workspace_file_exists"); } catch (error) { if (error?.message === "local_computer_workspace_file_exists" || error?.code !== "ENOENT") throw error; }
		await mkdir(resolvePath(target, ".."), { recursive: true });
		const nonce = randomBytes(8).toString("hex");
		const taskTemporary = `${target}.tugantry-${nonce}.tmp`;
		try {
			await writeFile(taskTemporary, data, { mode: 0o600, flag: "wx" });
			await rename(taskTemporary, target);
		} catch (error) {
			await unlink(taskTemporary).catch(() => {});
			throw error;
		}
		return {
			operation: "import",
			transfer: { ...transfer, projectPath: artifactRelativePath },
			artifacts: [{ version: 1, kind: "file", url: projectFileArtifactURL(project.id, artifactRelativePath), title: basename(String(body.to)) }],
		};
	}
	const source = localComputerTaskPath(worker.cwd, body.file);
	const metadata = await stat(source).catch(() => null);
	if (!metadata?.isFile() || metadata.size < 1 || metadata.size > 100 * 1024 * 1024) throw new Error("invalid_local_computer_file_path");
	const data = await readFile(source);
	const filename = source.split(sep).pop();
	return taskAdminCall(worker, "local_computer_files", { fileOperation: "export", fileName: filename, fileData: data.toString("base64") });
}

function resolveSkillCatalogModelId(requestedModelId) {
  if (requestedModelId !== null && requestedModelId !== "") {
    return requestedModelId;
  }
  if (isOpenAIModel(modelId) || isEnabledPlatformModel(modelId)) {
    return modelId;
  }
  if (isEnabledPlatformModel(defaultCompanyModel)) {
    return defaultCompanyModel;
  }
  return effectivePlatformModels.find((id) => isConfiguredPlatformModel(id, effectivePlatformModels)) || modelId;
}

const server = createServer(async (req, res) => {
  const requestURL = new URL(req.url, "http://runtime.local");
  const pathname = requestURL.pathname;
  let route = null;
  if (req.method === "GET" && pathname === "/healthz") return json(res, 200, { ok: true, engine: runtimeEngine, workers: workers.size });
  if (req.method === "GET" && pathname === "/readyz") return json(res, ready ? 200 : 503, { ok: ready, engine: runtimeEngine, llmConfigured: hasConfiguredModelKey(modelProvider, modelAPIKey, effectiveLiteLLMAPIKey), active: scheduler.active, queued: scheduler.queued, backgroundRunning: backgroundTasks.runningCount() + readonlySubagents.backgroundRunningCount(), restoreProtocolVersion: 1, emptyInitializationVersion: 1, restoreRequired: restoreGate.required, restoreActivated: restoreGate.activated });
  if (req.method === "POST" && pathname === "/internal/v1/project-files/publish") {
    if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
    const body = await readBody(req, 16384);
    const worker = [...publishingWorkers].find(candidate => ownsPublicationRequest(candidate, body));
    if (!worker) return json(res, 403, { error: "publication_context_unavailable" });
    try { return json(res, 200, await publishForWorker(worker, body)); }
    catch (error) {
      if (error instanceof PublishFileError) return json(res, 422, { error: error.message });
      log("warn", "file_publication_not_confirmed", { engine: worker.engine, reason: error.message === "publication_context_unavailable" ? "context_closed" : "persistence_failed" }, worker.active);
      return json(res, 503, { error: "publication_not_confirmed" });
    }
  }
  if (req.method === "POST" && pathname === "/internal/v1/scm/credential") {
    if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
    try {
      const worker = await ownerWorkerForCWD((await readBody(req, 4096)).cwd);
      const tenant = await tenantFor(worker.principal);
      const status = await scmProjectStatus(tenant.workspace, worker.projectKey);
      if (!status.connected) throw new Error("scm_project_not_connected");
      const repositoryPath = new URL(status.repositoryURL).pathname.replace(/^\/+|\/+$/gu, "");
      return json(res, 200, { username: "tugantry", password: mintSCMReadTicket(scmRuntimeToken, worker.principal, repositoryPath) });
    } catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
  }
  if (req.method === "POST" && ["/internal/v1/scm/agent", "/internal/v1/gitea/agent"].includes(pathname)) {
    if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
    const controller = new AbortController();
    res.once("close", () => controller.abort());
    try { return json(res, 200, await scmAgentRequest(await readBody(req, 128 * 1024), controller.signal)); }
    catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
  }
	if (req.method === "POST" && pathname === "/internal/v1/integrations/confirmation/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await confirmationAgentRequest(await readBody(req, 4096))); }
		catch (error) {
			const status = Number.isInteger(error.status) ? error.status : 400;
			const failure = { error: safeRequestError(error) };
			if (Number.isInteger(error.status)) failure.status = error.status;
			for (const key of ["payload", "traceId", "operation", "reasonCode", "field", "msg", "failurePhase", "errors", "errorCode", "errorCount", "unavailableCount", "hasMoreErrors", "result", "operationId", "clientRequestId", "nextStep", "businessStatus"]) {
				if (error[key] !== undefined) failure[key] = error[key];
			}
			if (typeof error.userMessage === "string") failure.message = error.userMessage;
			// Prefer the upstream business code when Backend already returned a concrete error string
			// that was collapsed by the allowlist (e.g. MCS 190501 → invalid_request).
			if (failure.error === "invalid_request" && typeof error.message === "string" && error.message && error.message !== "invalid_request") {
				failure.errorCode = failure.errorCode || error.message;
			}
			return json(res, status, failure);
		}
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/wecom/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try {
      const body = await readBody(req, 28 * 1024 * 1024);
      const result = ["send-self-file", "prepare-self-file"].includes(body.action)
        ? await withWeComFileRequest(req, res, signal => weComAgentRequest(body, signal))
        : await weComAgentRequest(body);
      if (res.destroyed) return;
      return json(res, 200, result);
    }
		catch (error) { if (!res.destroyed) return json(res, 400, { error: safeRequestError(error) }); return; }
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/dingtalk/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await dingTalkAgentRequest(await readBody(req, 4096))); }
		catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/scheduled-task/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await scheduledTaskAgentRequest(await readBody(req, 16 * 1024))); }
		catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/background-task/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await backgroundTaskAgentRequest(await readBody(req, 64 * 1024))); }
		catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/readonly-subagent/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		const controller = new AbortController();
		const abortSync = () => {
			if (!res.writableEnded) controller.abort();
		};
		res.once("close", abortSync);
		try {
			return json(res, 200, await readonlySubagentAgentRequest(await readBody(req, 32 * 1024), controller.signal));
		} catch (error) {
			return json(res, 400, { error: safeRequestError(error) });
		} finally {
			res.off("close", abortSync);
		}
	}
 if (req.method === "POST" && pathname === "/internal/v1/integrations/tencent-web-search/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await tencentWebSearchAgentRequest(await readBody(req, 8 * 1024))); }
		catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/video-library/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await videoLibraryAgentRequest(await readBody(req, 16 * 1024))); }
		catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/image-library/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await imageLibraryAgentRequest(await readBody(req, 16 * 1024))); }
		catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/niuflux/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await niuFluxAgentRequest(await readBody(req, 96 * 1024))); }
		catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/minimax/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await miniMaxAgentRequest(await readBody(req, 16 * 1024))); }
		catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/hunyuan-3d/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await hunyuan3DAgentRequest(await readBody(req, 10 * 1024 * 1024))); }
		catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/local-browser/agent") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await localBrowserAgentRequest(await readBody(req, 32 * 1024))); }
		catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
	}
	if (req.method === "POST" && pathname === "/internal/v1/integrations/local-computer/files") {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		try { return json(res, 200, await localComputerFilesAgentRequest(await readBody(req, 32 * 1024))); }
		catch (error) { return json(res, 400, { error: safeRequestError(error) }); }
	}
	if (req.method === "POST" && pathname.startsWith("/internal/v1/tool-proxy/")) {
		if (!loopbackRequest(req)) return json(res, 403, { error: "forbidden" });
		const toolKey = pathname.slice("/internal/v1/tool-proxy/".length);
		let workerContext = null;
		const cwd = String(req.headers["x-tugantry-cwd"] || "");
		if (cwd && (toolKey.startsWith("plugin/") || resourceKey === "*")) {
			const worker = await ownerWorkerForCWD(cwd).catch(() => null);
			if (toolKey.startsWith("plugin/")) {
				if (!worker) {
					return json(res, 403, { error: "plugin_worker_context_required" });
				}
				const pluginID = toolKey.slice("plugin/".length);
				if (worker.disabledSkills?.includes(pluginID)) {
					return json(res, 403, { error: "plugin_disabled" });
				}
			}
			if (worker) {
				workerContext = {
					principal: worker.principal,
					taskId: worker.legacyTaskID || worker.active?.taskId || "",
					runId: worker.active?.runId || "",
				};
			}
		}
		return forwardToolProxyRequest(toolProxyTargets, toolKey, req, res, workerContext);
	}
  if (!authorized(req)) return json(res, 401, { error: "unauthorized" });
  if (!ready) return json(res, 503, { error: "runtime_not_ready" });
  try {
    const requestPrincipal = String(req.headers["x-tugantry-principal"] || "");
    if (resourceKey !== "*" && requestPrincipal !== resourceKey) return json(res, 403, { error: "wrong_owner" });
    const rawPluginTokensHeader = req.headers["x-tugantry-plugin-tokens"];
    if (typeof rawPluginTokensHeader === "string" && rawPluginTokensHeader.trim() && syncedPluginBackendURL && requestPrincipal) {
      try {
        registerSyncedPluginTargets(toolProxyTargets, {
          plugins: parseDeclaredPlugins(),
          pluginBackendUrl: syncedPluginBackendURL,
          principal: requestPrincipal,
          tokens: JSON.parse(rawPluginTokensHeader),
          multiPrincipal: resourceKey === "*",
        });
      } catch {}
    }
    if (pathname === "/v1/plugins" && req.method === "POST") {
      let body;
      try { body = await readBody(req, 2 * 1024 * 1024); }
      catch { return json(res, 400, { error: "invalid_plugins_manifest" }); }
      const normalized = setDeclaredPlugins(Array.isArray(body?.plugins) ? body.plugins : []);
      materializePluginSkillDirs(normalized);
      ensurePluginShims(normalized, { ensureDir: true });
      if (typeof body?.pluginBackendUrl === "string" && body.pluginBackendUrl.trim()) {
        syncedPluginBackendURL = body.pluginBackendUrl.trim().replace(/\/+$/u, "");
      }
      const targetPrincipal = typeof body?.principal === "string" && body.principal.trim() ? body.principal.trim() : requestPrincipal;
      registerSyncedPluginTargets(toolProxyTargets, {
        plugins: normalized,
        pluginBackendUrl: syncedPluginBackendURL,
        principal: targetPrincipal,
        tokens: body?.tokens,
        multiPrincipal: resourceKey === "*",
      });
      return json(res, 200, { ok: true, count: normalized.length });
    }
    if (pathname === "/v1/llm-config" && req.method === "POST") {
      if (resourceKey !== "*") return json(res, 403, { error: "system_llm_config_forbidden" });
      let body;
      try { body = await readBody(req, 16 * 1024); }
      catch { return json(res, 400, { error: "invalid_llm_config" }); }
      try {
        const applied = await applyRuntimeLLMConfig(body);
        return json(res, 200, { ok: true, ...applied });
      } catch (error) {
        return json(res, 400, { error: safeRequestError(error) || "invalid_llm_config" });
      }
    }
    if (pathname === "/v1/storage/restore-check" && req.method === "GET") {
      return json(res, 200, await restoreGate.check(String(req.headers["x-tugantry-restore-attempt"] || "")));
    }
    if (pathname === "/v1/storage/restore-activate" && req.method === "POST") {
      let body;
      try { body = await readBody(req, 4096); }
      catch { return json(res, 400, { error: "invalid_restore_attempt" }); }
      if (!body || typeof body !== "object" || Array.isArray(body) || Object.keys(body).some((key) => !["attemptId", "digest"].includes(key))) return json(res, 400, { error: "invalid_restore_attempt" });
      return json(res, 200, await restoreGate.activate(body.attemptId, body.digest));
    }
    if (pathname === "/v1/storage/initialize-empty" && req.method === "POST") {
      if (resourceKey === "*") return json(res, 409, { error: "workspace_initialization_ineligible" });
      let body;
      try { body = await readBody(req, 4096); }
      catch { return json(res, 400, { error: "workspace_initialization_invalid" }); }
      const controller = new AbortController();
      res.once("close", () => controller.abort());
      return json(res, 200, await initializeEmptyWorkspace(workspace, body, {
        gate: restoreGate, engine: runtimeEngine, signal: controller.signal,
        allowedModels: [...new Set([...liteLLMModelIds, ...effectivePlatformModels])],
        busy: async () => tenants.size > 0 || scheduler.active > 0 || scheduler.queued > 0 || await hasBusyWorker(),
      }));
    }
    restoreGate.assertAccessible();
    const requestDomainUsername = String(req.headers["x-tugantry-domain-username"] || "");
    const projectOwnerUsername = String(req.headers["x-tugantry-owner-username"] || requestDomainUsername);
    if (requestDomainUsername && !validDomainUsername(requestDomainUsername)) return json(res, 400, { error: "invalid_domain_username" });
    if (projectOwnerUsername && !validDomainUsername(projectOwnerUsername)) return json(res, 400, { error: "invalid_domain_username" });
    if (pathname === "/v1/workspace/storage-summary" && req.method === "GET") {
      const tenant = await tenantFor(requestPrincipal, projectOwnerUsername);
      return json(res, 200, await workspaceStorageSummary(tenant.workspace, { totalBytes: workspaceQuotaBytes }));
    }
    if (pathname === "/v1/workspace/usage" && req.method === "GET") {
      const tenant = await tenantFor(requestPrincipal, projectOwnerUsername);
      return json(res, 200, await cachedWorkspaceUsage(tenant.workspace, tenant.navigation));
    }
    if (pathname === "/v1/workspace/development-cache/clear" && req.method === "POST") {
      if (await hasBusyWorker()) return json(res, 409, { error: "runtime_busy" });
      const tenant = await tenantFor(requestPrincipal, projectOwnerUsername);
      const result = await clearDevelopmentCaches(tenant.workspace);
      invalidateWorkspaceUsageCache(tenant.workspace);
      log("info", "development_cache_cleared", {
        before_bytes: result.before.totalBytes,
        after_bytes: result.after.totalBytes,
      }, { username: requestDomainUsername });
      return json(res, 200, await cachedWorkspaceUsage(tenant.workspace, tenant.navigation));
    }
    if (pathname.startsWith("/v1/openai/auth")) {
      if (!isCodexEngine(runtimeEngine)) return json(res, 409, { error: "codex_runtime_required" });
      const tenant = await tenantFor(requestPrincipal, projectOwnerUsername);
      if (pathname === "/v1/openai/auth" && req.method === "GET") return json(res, 200, await tenant.openAICodexHost.account());
      if (pathname === "/v1/openai/auth" && req.method === "POST") return json(res, 200, await tenant.openAICodexHost.startDeviceLogin());
      if (pathname === "/v1/openai/auth" && req.method === "DELETE") return json(res, 200, await tenant.openAICodexHost.logout());
      if (pathname === "/v1/openai/auth/snapshot-current" && req.method === "POST") return json(res, 200, await tenant.openAICodexHost.snapshotAuth(false));
      if (pathname === "/v1/openai/auth/snapshot" && req.method === "POST") return json(res, 200, await tenant.openAICodexHost.snapshotAuth());
    }
    if (pathname === "/v1/skills/transfer-policy" && req.method === "GET") {
      if (projectOwnerUsername !== requestDomainUsername) return json(res, 403, { error: "forbidden" });
      return json(res, 200, { supportedVersions });
    }
    if (pathname === "/v1/skills/transfer" && req.method === "POST") {
      if (projectOwnerUsername !== requestDomainUsername) return json(res, 403, { error: "forbidden" });
      const tenant = await tenantFor(requestPrincipal, requestDomainUsername);
      let release = null;
      const controller = new AbortController();
      const abort = () => controller.abort();
      res.on("close", abort);
      let policyVersion = 2;
      try {
        const body = await readSkillTransferBody(req);
        if (!body || typeof body !== "object" || Array.isArray(body)) throw new SkillFailure("invalid_skill_package", "invalid_json");
        const requestedVersion = body.policyVersion ?? 1;
        if (!Number.isSafeInteger(requestedVersion)) throw new SkillFailure("skill_policy_unsupported", "policy_version");
        policyVersion = skillPolicy(requestedVersion).version;
        if (policyVersion === 1 && body[skillTransferBodyBytes] > skillPolicy(1).messageBytes) throw new SkillFailure("skill_package_too_large", "message_too_large", { limit: skillPolicy(1).messageBytes, observed: body[skillTransferBodyBytes], unit: "bytes" });
        if (["import", "delete"].includes(body.action)) {
          release = personalSkillMaintenanceGate.tryEnterExclusive();
          if (!release) throw new SkillFailure("runtime_busy");
        }
        const options = { policyVersion, signal: controller.signal };
        let result;
        if (body.action === "import") result = await importPersonalSkill(tenant.workspace, body.files, options);
        else if (body.action === "export") result = await exportPersonalSkill(tenant.workspace, body.name, options);
        else if (body.action === "delete") result = await deletePersonalSkill(tenant.workspace, body.name, options);
        else throw new SkillFailure("invalid_skill_package", "invalid_action");
        return json(res, 200, result);
      } catch (error) {
        if (error.reason === "message_too_large") { res.setHeader("Connection", "close"); res.once("finish", () => req.destroy()); }
        const result = error instanceof SkillFailure ? error.toJSON() : { error: "skill_transfer_failed", reason: controller.signal.aborted ? "request_interrupted" : "storage_failed" };
        log("warn", "personal_skill_transfer_failed", { reason: error instanceof SkillFailure ? error.reason || error.code : "storage_failed", policyVersion });
        return json(res, 200, { ...result, policyVersion });
      } finally { res.off("close", abort); release?.(); }
    }
    if (pathname === "/v1/skills" && req.method === "GET") {
      const skillModelId = resolveSkillCatalogModelId(requestURL.searchParams.get("modelId"));
      const tenant = await tenantFor(requestPrincipal, projectOwnerUsername);
      const personal = (await scanPersonalSkills(tenant.workspace)).skills;
      if (isOpenAIModel(skillModelId)) return json(res, 200, { skills: [...installedSkillCatalog("openai", skillModelId), ...personal] });
      if (!isEnabledPlatformModel(skillModelId)) return json(res, 400, { error: "invalid_model_id" });
      return json(res, 200, { skills: [...installedSkillCatalog(modelProvider, skillModelId, runtimeEngine, effectivePlatformModels), ...personal] });
    }
    if (pathname === "/v1/dingtalk/auth/snapshot" && req.method === "POST") return snapshotDingTalkAuthorization(res);
    if (pathname === "/v1/dingtalk/auth" && req.method === "GET") return json(res, 200, await withDingTalkRuntimeUse(() => dingtalkAuth.refreshStatus(true)));
    if (pathname === "/v1/dingtalk/auth" && req.method === "POST") return json(res, 200, await withDingTalkRuntimeUse(() => dingtalkAuth.start()));
    if (pathname === "/v1/dingtalk/auth/ack" && req.method === "POST") return json(res, 200, await withDingTalkRuntimeUse(() => dingtalkAuth.acknowledge()));
    if (pathname === "/v1/dingtalk/staff-email" && req.method === "POST") {
      const body = await readBody(req, 4096);
      return json(res, 200, { email: await withDingTalkRuntimeUse(() => resolveDingTalkStaffEmail(body.staffId)) });
    }
    const navigationRequest = navigationRoute(pathname);
    if (navigationRequest) {
      const tenant = await tenantFor(requestPrincipal, projectOwnerUsername);
      const navigation = tenant.navigation;
      applyPersonalModelHeaders(req, navigation);
      if (navigationRequest.action === "migrate" && req.method === "POST") return json(res, 200, await navigation.migrate(await readBody(req, 4 << 20)));
      if (navigationRequest.action === "list" && req.method === "GET") return json(res, 200, { projects: navigation.list() });
      if (navigationRequest.action === "projects" && req.method === "POST") { const body = await readBody(req, 4096); return json(res, 201, navigation.createProject(body.name, body.engine, body.modelId, body.reasoningEffort)); }
      if (navigationRequest.action === "project" && req.method === "GET") { const project = navigation.list().find((item) => item.id === navigationRequest.id); return project ? json(res, 200, project) : json(res, 404, { error: "project_not_found" }); }
      if (navigationRequest.action === "project" && req.method === "PATCH") { const project = navigation.renameProject(navigationRequest.id, (await readBody(req, 4096)).name); return project ? json(res, 200, project) : json(res, 404, { error: "project_not_found" }); }
      if (navigationRequest.action === "projectTasks" && req.method === "POST") { const body = await readBody(req, 4096); const task = navigation.createTask(navigationRequest.id, body.name, body.engine, body.modelId, body.reasoningEffort, body.objectType, body.objectId); return task ? json(res, 201, task) : json(res, 404, { error: "project_not_found" }); }
      if (navigationRequest.action === "task" && req.method === "GET") { const task = navigation.taskRow(navigationRequest.id); return task ? json(res, 200, task) : json(res, 404, { error: "task_not_found" }); }
      if (navigationRequest.action === "task" && req.method === "PATCH") { const task = navigation.renameTask(navigationRequest.id, (await readBody(req, 4096)).name); return task ? json(res, 200, task) : json(res, 404, { error: "task_not_found" }); }
      if (navigationRequest.action === "taskModel" && req.method === "PUT") {
        const current = navigation.taskRow(navigationRequest.id);
        if (!current) return json(res, 404, { error: "task_not_found" });
        const id = workerID(tenant, current.projectKey, current.key);
        const worker = workers.has(id) ? await workers.get(id) : null;
        if (worker?.busy) return json(res, 409, { error: "task_busy" });
        const body = await readBody(req, 4096);
        const openAIModel = isOpenAIModel(body.modelId);
        if ((openAIModel && current.engine !== "codex") || (!openAIModel && !isEnabledPlatformModel(body.modelId))) return json(res, 400, { error: "invalid_model_id" });
        if (worker) await unloadWorker(id);
        return json(res, 200, navigation.setTaskModel(navigationRequest.id, body.modelId));
      }
      if (navigationRequest.action === "taskReasoning" && req.method === "PUT") {
        const current = navigation.taskRow(navigationRequest.id);
        if (!current) return json(res, 404, { error: "task_not_found" });
        const id = workerID(tenant, current.projectKey, current.key);
        const worker = workers.has(id) ? await workers.get(id) : null;
        if (worker?.busy) return json(res, 409, { error: "task_busy" });
        await readBody(req, 4096);
        if (!companyModel(current.modelId) && !liteLLMReasoningEffort(current.modelId, effectivePlatformModels)) return json(res, 400, { error: "reasoning_not_supported" });
        if (worker) await unloadWorker(id);
        return json(res, 200, navigation.setTaskReasoning(navigationRequest.id, "high"));
      }
      if (navigationRequest.action === "archived" && req.method === "GET") return json(res, 200, { tasks: navigation.archived() });
      if (navigationRequest.action === "archivedProjects" && req.method === "GET") return json(res, 200, { projects: navigation.archivedProjects() });
      if (navigationRequest.action === "archivedProject" && req.method === "GET") { const project = navigation.archivedProjects().find((item) => item.id === navigationRequest.id); return project ? json(res, 200, project) : json(res, 404, { error: "archived_project_not_found" }); }
      if (navigationRequest.action === "archivedProject" && req.method === "DELETE") {
        const project = navigation.archivedProjects().find((item) => item.id === navigationRequest.id);
        if (!project) return json(res, 404, { error: "archived_project_not_found" });
        await deleteArchivedProjectWorkspace(tenant.workspace, project.key, project.id, workspace);
        invalidateWorkspaceUsageCache(tenant.workspace);
        return navigation.deleteArchivedProject(project.id) ? json(res, 200, { deleted: true }) : json(res, 404, { error: "archived_project_not_found" });
      }
      if (navigationRequest.action === "archiveProject" && req.method === "POST") { const project = navigation.archiveProject(navigationRequest.id); invalidateWorkspaceUsageCache(tenant.workspace); return project ? json(res, 200, project) : json(res, 404, { error: "project_not_found" }); }
      if (navigationRequest.action === "restoreProject" && req.method === "POST") { const project = navigation.restoreProject(navigationRequest.id); invalidateWorkspaceUsageCache(tenant.workspace); return project ? json(res, 200, project) : json(res, 404, { error: "archived_project_not_found" }); }
      if (navigationRequest.action === "archivedTask" && req.method === "GET") { const task = navigation.taskRow(navigationRequest.id, true); return task ? json(res, 200, task) : json(res, 404, { error: "archived_task_not_found" }); }
      if (navigationRequest.action === "archivedTask" && req.method === "DELETE") {
        const task = navigation.taskRow(navigationRequest.id, true);
        if (!task) return json(res, 404, { error: "archived_task_not_found" });
        await deleteArchivedProjectTaskWorkspace(tenant.workspace, task.projectKey, task.key);
        invalidateWorkspaceUsageCache(tenant.workspace);
        return navigation.deleteArchivedTask(task.id) ? json(res, 200, { deleted: true }) : json(res, 404, { error: "archived_task_not_found" });
      }
      if (navigationRequest.action === "archive" && req.method === "POST") { const task = navigation.archiveTask(navigationRequest.id); return task ? json(res, 200, task) : json(res, 404, { error: "task_not_found" }); }
      if (navigationRequest.action === "restore" && req.method === "POST") {
        const archivedTask = navigation.taskRow(navigationRequest.id, true);
        if (!archivedTask) return json(res, 404, { error: "archived_task_not_found" });
        if (archivedTask.projectArchived) return json(res, 409, { error: "project_archived" });
        return json(res, 200, navigation.restoreTask(navigationRequest.id));
      }
      return json(res, 405, { error: "method_not_allowed" });
    }
    let taskKey = "default";
    let projectKey = "";
    if (pathname === "/v1/prompt" && req.method === "POST") route = { action: "turn" };
    else route = taskRoute(pathname);
    if (!route) return json(res, 404, { error: "not_found" });
    if (route.action === "attachmentPolicy" && req.method === "GET") {
      // Read-only: no tenant, navigation, workspace or model worker creation.
      return json(res, 200, attachmentCapabilities(runtimeEngine));
    }
    const tenant = await tenantFor(requestPrincipal, projectOwnerUsername);
    const navigation = tenant.navigation;
    if (route.taskKey) taskKey = route.taskKey;
    if (route.projectKey) projectKey = route.projectKey;
		if (route.action === "prepareFiles" && req.method === "POST") {
			const body = await readBody(req, 4096);
			if (typeof body.projectId !== "string") return json(res, 400, { error: "invalid_project_id" });
			await ensureProjectFileAlias(tenant.workspace, projectKey, body.projectId, workspace, projectOwnerUsername);
			return json(res, 200, { ok: true });
		}
    if (route.action.startsWith("scm")) {
      const project = navigation.list().find((item) => item.key === projectKey);
      if (!project) return json(res, 404, { error: "project_not_found" });
      if (route.action !== "scmStatus" && await projectHasBusyWorker(tenant, projectKey)) return json(res, 409, { error: "project_busy" });
      if (route.action === "scmStatus" && req.method === "GET") return json(res, 200, await scmProjectStatus(tenant.workspace, projectKey));
      const auth = {
        giteaGatewayURL, token: scmRuntimeToken, principal: tenant.principal,
        username: String(req.headers["x-tugantry-username"] || projectOwnerUsername),
        displayName: String(req.headers["x-tugantry-display-name"] || ""),
        email: String(req.headers["x-tugantry-email"] || ""),
      };
      if (!validDomainUsername(auth.username)) return json(res, 400, { error: "domain_username_required" });
      if (projectOwnerUsername && auth.username.toLowerCase() !== projectOwnerUsername.toLowerCase()) return json(res, 403, { error: "wrong_owner" });
      if (route.action === "scmImport" && req.method === "POST") {
        await assertWorkspaceWriteHeadroom(tenant.workspace, 0, { totalBytes: workspaceQuotaBytes });
        const body = await readBody(req, 4096);
        const result = await importSCMProject(tenant.workspace, projectKey, body.repositoryUrl, auth);
        navigation.setProjectSCMConnected(project.id, true, result.provider || "gitea");
        invalidateWorkspaceUsageCache(tenant.workspace);
        return json(res, 200, result);
      }
      if (route.action === "scmPull" && req.method === "POST") return json(res, 200, await pullSCMProject(tenant.workspace, projectKey, auth));
      if (route.action === "scmPrepare" && req.method === "POST") return json(res, 200, await prepareSCMPullRequest(tenant.workspace, projectKey, auth, generatePullRequestContent));
      if (route.action === "scmSubmit" && req.method === "POST") return json(res, 200, await submitSCMProject(tenant.workspace, projectKey, await readBody(req, 16 * 1024), auth));
      return json(res, 405, { error: "method_not_allowed" });
    }
    const legacyTaskID = String(req.headers["x-tugantry-legacy-task-id"] || "");
    const id = workerID(tenant, projectKey, taskKey);
    if (route.action === "attachment") {
      if (req.method === "POST" && !route.attachmentID) {
        const declaredLength = Number(req.headers["content-length"] || 0);
        await assertWorkspaceWriteHeadroom(tenant.workspace, Number.isFinite(declaredLength) && declaredLength > 0 ? declaredLength : 0, { totalBytes: workspaceQuotaBytes });
      }
      const spec = req.method === "POST"
        ? await ensureProjectTaskWorkspace(tenant.workspace, projectKey, taskKey, legacyTaskID, projectOwnerUsername)
        : await resolveProjectTaskHistorySpec(tenant.workspace, projectKey, taskKey, legacyTaskID, projectOwnerUsername);
      if (req.method === "POST" && !route.attachmentID) {
        if (req.headers["content-type"] === "application/octet-stream") {
          if (req.headers["x-tugantry-attachment-instance"] !== attachmentInstance || attachmentPolicy().version < 2) return json(res, 409, { error: "attachment_policy_unconfirmed" });
          if (activeAttachmentUploads >= 2) return json(res, 429, { error: "attachment_busy" });
          const raw = String(req.headers["x-tugantry-attachment-metadata"] || "");
          if (raw.length > 5500) return json(res, 400, { error: "invalid_attachment" });
          const metadata = JSON.parse(Buffer.from(raw, "base64url").toString("utf8"));
          await assertWorkspaceWriteHeadroom(tenant.workspace, Number(metadata?.size) || 0, { totalBytes: workspaceQuotaBytes });
          activeAttachmentUploads++;
          try {
            const stored = await storeTaskAttachmentStream(spec.uploadsDir, metadata, req);
            invalidateWorkspaceUsageCache(tenant.workspace);
            return json(res, 201, stored);
          }
          finally { activeAttachmentUploads--; }
        }
        const stored = await storeTaskAttachment(spec.uploadsDir, await readBody(req, maxTaskAttachmentRequestBytes));
        invalidateWorkspaceUsageCache(tenant.workspace);
        return json(res, 201, stored);
      }
      if (req.method === "GET" && route.attachmentID) {
        if (requestURL.searchParams.get("metadata") === "1") {
          const { path: _path, ...metadata } = await taskAttachment(spec.uploadsDir, route.attachmentID);
          return json(res, 200, metadata);
        }
        const { metadata: attachment, stream } = await openTaskAttachment(spec.uploadsDir, route.attachmentID);
        res.writeHead(200, {
          "content-type": attachment.mimeType,
          "content-length": String(attachment.size),
          "cache-control": "private, max-age=3600",
          "content-disposition": `inline; filename="${attachment.id}"`,
          "x-content-type-options": "nosniff",
        });
        await pipeline(stream, res);
        return;
      }
      if (req.method === "DELETE" && route.attachmentID) {
        const worker = workers.has(id) ? await workers.get(id) : null;
        if (worker?.busy) return json(res, 409, { error: "attachment_in_use" });
        await deleteTaskAttachment(spec.uploadsDir, route.attachmentID, spec.taskRoot);
        res.writeHead(204);
        return res.end();
      }
      return json(res, 405, { error: "method_not_allowed" });
    }
    if (route.action === "memberMessage" && req.method === "POST") {
      const spec = await resolveProjectTaskHistorySpec(tenant.workspace, projectKey, taskKey, legacyTaskID, projectOwnerUsername);
      return json(res, 201, await appendMemberChat(spec.taskRoot, await readBody(req)));
    }
    if (route.action === "turnEvents" && req.method === "GET") {
      const rawAfter = requestURL.searchParams.get("after") || "0";
      if (!/^(0|[1-9][0-9]{0,9})$/.test(rawAfter)) return json(res, 400, { error: "invalid_event_cursor" });
      const spec = projectKey
        ? await resolveProjectTaskHistorySpec(tenant.workspace, projectKey, taskKey, legacyTaskID, projectOwnerUsername)
        : taskKey.length === 32 ? workerSpec(tenant, taskKey) : await migrateLegacyTaskDirectory(tenant.workspace, taskKey, legacyTaskID);
      const runRoot = spec.taskRoot || join(spec.cwd, ".tugantry", "default");
      try {
        const { run } = await turnRuns.open(join(runRoot, "turn-runs"), route.runId);
        return await streamTurn(req, res, run, Number(rawAfter));
      } catch (error) {
        if (error?.message === "run_not_found") return json(res, 404, { error: "run_not_found" });
        throw error;
      }
    }
    if (route.action === "history" && req.method === "GET") {
      // History is a read-only snapshot and must remain available while a Turn
      // is running so a refreshed browser can restore persisted history before
      // subscribing to the active Run. Pi tolerates an incomplete final JSONL
      // record, while Codex thread/read returns the currently persisted state.
      const format = requestURL.searchParams.get("format") === "cursor-v3" || requestURL.searchParams.get("prefer") === "cursor-v3" ? 3 : 2;
      const v2 = ["cursor-v2", "cursor-v3"].includes(requestURL.searchParams.get("format"));
      const spec = projectKey ? await resolveProjectTaskHistorySpec(tenant.workspace, projectKey, taskKey, legacyTaskID, projectOwnerUsername, { readOnly: v2 })
        : taskKey.length === 32 ? workerSpec(tenant, taskKey)
          : await (v2 ? resolveTaskHistorySpec : migrateLegacyTaskDirectory)(tenant.workspace, taskKey, legacyTaskID);
      const task = projectKey ? navigation.taskByKey(projectKey, taskKey) : null;
      const taskEngine = task?.engine || "pi";
      if (taskEngine !== runtimeEngine) return json(res, 409, { error: "runtime_engine_mismatch", engine: taskEngine });
      if (v2 && runtimeEngine === "pi") {
        try {
          const page = await runtimeHealth.measure("history_read", () => readPiHistoryPage(spec.sessionDir, {
            taskRoot: spec.taskRoot, workspace: tenant.workspace,
            before: requestURL.searchParams.get("before") || "", detail: requestURL.searchParams.get("detail") === "1",
            format, section: requestURL.searchParams.get("section") || "",
            modelId: task?.modelId || modelId,
          }), { traceId: req.headers["x-trace-id"], taskId: legacyTaskID || taskKey });
          if (page.state === "indexing") res.setHeader("Retry-After", "2");
          return json(res, page.state === "indexing" ? 202 : 200, page);
        } catch (error) {
          if (error?.message === "invalid_history_cursor") return json(res, 400, { error: error.message });
          if (error?.message === "history_snapshot_changed") return json(res, 409, { error: "history_snapshot_expired" });
          return json(res, 503, { error: "history_incomplete" });
        }
      }
      const attachmentRecords = await readTurnAttachmentRecords(spec.taskRoot);
      const beforeCursor = requestURL.searchParams.get("before") || "";
      let engineTurns = [];
      let contextUsage = null;
      if (runtimeEngine === "pi") {
        try {
          engineTurns = mergeTurnAttachments(await runtimeHealth.measure("history_read", () => readTaskHistory(spec.sessionDir, { requireComplete: requestURL.searchParams.get("requireComplete") === "1" }), { traceId: req.headers["x-trace-id"], taskId: legacyTaskID || taskKey }), attachmentRecords, "pi").map((turn) => ({ ...turn, engine: "pi" }));
        } catch (error) {
          if (error?.message === "history_incomplete") return json(res, 503, { error: error.message });
          throw error;
        }
        engineTurns = mergePublishedTurns(spec.taskRoot, "pi", engineTurns);
        if (!beforeCursor) {
          contextUsage = await readTaskContextUsage(spec.sessionDir, { modelId: task?.modelId || modelId }).catch(() => null);
        }
      } else {
        const historyModelId = task?.modelId || codexModelId;
        const historyHost = isOpenAIModel(historyModelId) ? tenant.openAICodexHost : tenant.codexHost;
        engineTurns = mergeTurnAttachments(await runtimeHealth.measure("history_read", () => readCodexTaskHistory(
          historyHost,
          spec.codexDir,
          spec.taskRoot,
        ), { traceId: req.headers["x-trace-id"], taskId: legacyTaskID || taskKey }), attachmentRecords, runtimeEngine).map((turn) => ({ ...turn, engine: runtimeEngine }));
        if (!beforeCursor) {
          contextUsage = await readCodexTaskContextUsage(historyHost.stateRoot, spec.codexDir, historyModelId).catch(() => null);
        }
      }
      const memberMessages = await readMemberChat(spec.taskRoot);
      const turns = [...mergeGuidanceAttachments(engineTurns, await readGuidanceAttachments(spec.taskRoot)), ...memberMessages].sort(compareHistoryTurns);
      if (requestURL.searchParams.get("limit") !== "6") return json(res, 200, { turns, ...(contextUsage ? { contextUsage } : {}) });
      try {
        const page = paginateHistoryTurns(turns, beforeCursor);
        if (!beforeCursor && contextUsage) page.contextUsage = contextUsage;
        return json(res, 200, page);
      } catch (error) {
        if (error?.message === "invalid_history_cursor") return json(res, 400, { error: "invalid_history_cursor" });
        throw error;
      }
    }
    if (route.action === "state" && req.method === "GET") {
      const worker = workers.has(id) ? await workers.get(id) : null;
      const task = navigation.taskByKey(projectKey, taskKey);
      return json(res, 200, { projectKey, taskKey, engine: worker?.engine || task?.engine || "pi", modelId: worker?.modelId || task?.modelId || modelId, state: worker?.state || "idle", loaded: Boolean(worker), active: scheduler.active, queued: scheduler.queued });
    }
    if (route.action === "steer" && req.method === "POST") {
      await assertWorkspaceWriteHeadroom(tenant.workspace, 0, { totalBytes: workspaceQuotaBytes });
      const runID = String(req.headers["x-tugantry-run-id"] || "");
      if (!validTurnRunID(runID)) return json(res, 400, { error: "invalid_run_id" });
      const body = await readBody(req);
      if (!validTurnRunID(body.guidanceId)) return json(res, 400, { error: "invalid_guidance_id" });
      if (typeof body.message !== "string" || !body.message.trim()) return json(res, 400, { error: "invalid_message" });
      if (body.actorUsername != null && body.actorUsername !== "" && (typeof body.actorUsername !== "string" || !/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(body.actorUsername))) return json(res, 400, { error: "invalid_actor_username" });
      const worker = workers.has(id) ? await workers.get(id) : null;
      if (!worker?.busy || worker.active?.id !== runID) return json(res, 409, { error: "task_not_running" });
      const fingerprint = createHash("sha256").update(JSON.stringify({ message: body.message.trim(), attachmentIds: body.attachmentIds || [], actorUsername: body.actorUsername || "" })).digest("hex");
      const previous = worker.guidance.get(body.guidanceId);
      if (previous) {
        if (previous.fingerprint !== fingerprint) return json(res, 409, { error: "guidance_id_conflict" });
        await previous.accepted;
        return json(res, 200, { accepted: true });
      }
      const guidanceCreatedAt = new Date().toISOString();
      const previousGuidance = [...worker.guidance.values()].at(-1)?.accepted;
      let acceptedAttachments = [], guidanceRecord = null, dispatched = false;
      const accepted = (async () => {
        if (previousGuidance) await previousGuidance;
        const attachments = await resolveTaskAttachments(worker.uploadsDir, body.attachmentIds || []);
        const nativeAttachments = modelSupportsImageInput(modelProvider, worker.modelId, effectivePlatformModels) ? attachments.filter(isImageAttachment) : [];
        if (attachments.some(isImageAttachment) && !modelSupportsImageInput(modelProvider, worker.modelId, effectivePlatformModels)) throw new Error("model_image_input_unsupported");
        acceptedAttachments = attachments.map(publicAttachment);
        const guidance = attachmentPrompt(body.message.trim(), attachments);
        await worker.toolBarrier.waitUntilIdle();
        if (!worker.busy || worker.active?.id !== runID) throw new Error("task_not_running");
        if (body.actorUsername) worker.runtime.recordActor?.(body.actorUsername);
        const record = { runId: runID, guidanceId: body.guidanceId, nativeTurnId: worker.runtime.turnID || "", ordinal: (worker.guidanceOrdinal || 0) + 1, message: body.message.trim(), createdAt: guidanceCreatedAt, attachments: acceptedAttachments };
        guidanceRecord = record;
        await recordGuidanceAttachments(worker.taskRoot, { ...record, state: "pending" });
        dispatched = true;
        if (isCodexEngine(worker.engine)) {
          await worker.runtime.steer(guidance, nativeAttachments);
        } else {
          worker.runtime.recordGuidance?.(body.guidanceId, guidanceCreatedAt);
          try {
            const images = await piImageContents(worker.uploadsDir, nativeAttachments);
            const steering = worker.runtime.session.steer(guidance, images);
            worker.scmContinuation?.guidanceQueued(body.message);
            await steering;
          } catch (error) {
            worker.runtime.cancelGuidance?.(body.guidanceId);
            throw error;
          }
        }
        worker.guidanceOrdinal = record.ordinal;
        await recordGuidanceAttachments(worker.taskRoot, { ...record, state: "accepted" });
      })();
      worker.guidance.set(body.guidanceId, { fingerprint, accepted });
      try {
        await accepted;
      } catch (error) {
        if (!dispatched || error?.message === "task_not_running") {
          if (guidanceRecord) await recordGuidanceAttachments(worker.taskRoot, { ...guidanceRecord, state: "failed" }).catch(() => {});
          if (worker.guidance.get(body.guidanceId)?.accepted === accepted) worker.guidance.delete(body.guidanceId);
        }
        // An uncertain native steer remains reserved; do not reuse its ordinal
        // or replay external work under another guidance id.
        if (error?.message === "task_not_running") return json(res, 409, { error: "task_not_running" });
        throw error;
      }
      worker.active?.send({
        type: "user_guidance",
        data: {
          id: body.guidanceId,
          runId: runID,
          attachments: acceptedAttachments,
          message: body.message.trim(),
          actorUsername: body.actorUsername || "",
          createdAt: guidanceCreatedAt,
        },
      });
      return json(res, 200, { accepted: true });
    }
    if (route.action === "abort" && req.method === "POST") {
      const runID = req.headers["x-tugantry-run-id"];
      if (!validTurnRunID(runID)) return json(res, 400, { error: "invalid_run_id" });
      const spec = await resolveProjectTaskHistorySpec(tenant.workspace, projectKey, taskKey, legacyTaskID, projectOwnerUsername);
      const runRoot = spec.taskRoot || join(spec.cwd, ".tugantry", "default");
      try {
        const { run } = await turnRuns.open(join(runRoot, "turn-runs"), runID);
        const result = abortTurnRun(run);
        return json(res, result.status, result.body);
      } catch (error) {
        if (error?.message === "run_not_found") return json(res, 409, { error: "task_not_running" });
        throw error;
      }
    }
    if (route.action === "archive" && req.method === "POST") {
      try { await unloadWorker(id); }
      catch (error) { if (error?.message === "task_busy") return json(res, 409, { error: "task_busy" }); throw error; }
      await archiveProjectTaskWorkspace(tenant.workspace, projectKey, taskKey, legacyTaskID, projectOwnerUsername);
      return json(res, 200, { ok: true });
    }
    if (route.action === "restore" && req.method === "POST") {
      await unloadWorker(id);
      await restoreProjectTaskWorkspace(tenant.workspace, projectKey, taskKey, projectOwnerUsername);
      return json(res, 200, { ok: true });
    }
    if (route.action !== "turn" || req.method !== "POST") return json(res, 405, { error: "method_not_allowed" });
    const body = await readBody(req);
    if (typeof body.message !== "string" || !body.message.trim()) return json(res, 400, { error: "invalid_message" });
    if (body.replaceLatest !== undefined && typeof body.replaceLatest !== "boolean") return json(res, 400, { error: "invalid_replace_latest" });
    if (resourceKey !== "*" && body.principal !== resourceKey) return json(res, 403, { error: "wrong_owner" });
    return await startTurn(req, res, tenant, projectKey, taskKey, legacyTaskID, body);
  } catch (error) {
    if (error instanceof RestoreCheckError) return json(res, error.code === "workspace_restore_pending" ? 425 : 409, { error: error.code });
    if (error instanceof QueueFullError) return json(res, 429, { error: "runtime_queue_full" });
    const diskFull = error instanceof WorkspaceDiskFullError || isDiskFullError(error);
    const systemErrorCode = diskFull ? (diskFullSystemCode(error) || "ENOSPC") : "";
    const errorCode = diskFull ? "workspace_disk_full" : safeRequestError(error);
    log("error", "supervisor_request_failed", {
      error_type: error instanceof Error ? error.name : "UnknownError",
      ...(isCodexEngine(runtimeEngine) ? error?.diagnostic || {} : {}),
      error_code: errorCode,
      ...(systemErrorCode ? { system_error_code: systemErrorCode } : {}),
      method: req.method,
      path: requestURL.pathname,
    }, {
      traceId: validTraceId(req.headers["x-trace-id"]) ? req.headers["x-trace-id"] : "",
      taskId: req.headers["x-tugantry-legacy-task-id"] || "",
      runId: route?.runId || "",
      username: validDomainUsername(req.headers["x-tugantry-domain-username"]) ? req.headers["x-tugantry-domain-username"] : "",
    });
    if (!res.headersSent) {
      if (diskFull) {
        const body = { error: "workspace_disk_full" };
        if (error instanceof WorkspaceDiskFullError) {
          body.availableBytes = error.availableBytes;
          body.totalBytes = error.totalBytes;
        }
        return json(res, 507, body);
      }
      return json(res, 400, { error: errorCode });
    }
    if (!res.writableEnded) res.end();
  }
});

server.listen(port, "0.0.0.0", () => log("info", "supervisor_listening", { port: server.address().port }));
async function shutdown() {
  ready = false;
  clearInterval(workerEvictionTimer);
  backgroundTasks.killAll();
  readonlySubagents.cancelAll();
  dingtalkAuth.shutdown();
  server.close();
  const activeWorkers = await Promise.allSettled([...workers.values()]);
  for (const result of activeWorkers) if (result.status === "fulfilled") {
    const worker = result.value;
    if (worker.busy) {
      worker.diagnostics?.cancelRequested("supervisor_shutdown");
      await (isCodexEngine(worker.engine) ? worker.runtime.abort() : worker.runtime.session.abort()).catch(() => {});
    }
    worker.unsubscribe();
    worker.runtime.dispose();
  }
  const tenantResults = await Promise.allSettled([...tenants.values()]);
  for (const result of tenantResults) if (result.status === "fulfilled") {
    result.value.navigation.close();
    await result.value.codexHost.stop();
    await result.value.codexNormalizer?.stop?.();
  }
  if (codexResponsesNormalizer) await codexResponsesNormalizer.stop();
  if (modelProxyRelay) await modelProxyRelay.stop();
  runtimeHealth.stop();
  await shutdownTracing();
}
process.once("SIGTERM", () => { void shutdown(); });
process.once("SIGINT", () => { void shutdown(); });
