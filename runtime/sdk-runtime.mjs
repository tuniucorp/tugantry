import { AsyncLocalStorage } from "node:async_hooks";
import { randomUUID } from "node:crypto";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { scanPersonalSkills, personalSkillsRoot, personalSkillInstructions } from "./personal-skills.mjs";

import { InMemoryCredentialStore } from "@earendil-works/pi-ai";
import { Type } from "typebox";
import {
  createBashToolDefinition,
  createAgentSession,
  createSyntheticSourceInfo,
  DefaultResourceLoader,
  ModelRuntime,
  SessionManager,
  SettingsManager,
} from "@earendil-works/pi-coding-agent";

import { companyModel } from "./company-model-catalog.mjs";
import { createPiImageContext, needsReceiptRecovery } from "./pi-image-context.mjs";
import { buildModelConfig, modelAllowsInternalSkills, modelSupportsImageInput, piThinkingLevel, platformSkillPaths, niuFluxChatInstruction } from "./model-config.mjs";
import {
  collaboratorCommandViolation,
  collaboratorEnvironment,
  createCollaboratorBashOperations,
  resolveCollaboratorSandbox,
} from "./collaborator-policy.mjs";
import { ownerCommandViolation } from "./owner-policy.mjs";
import { createTaskAdminTools } from "./task-admin-tool.mjs";
import { log } from "./structured-log.mjs";
import { normalizeLegacyPiMessageImages } from "./task-attachments.mjs";
import { installModelCallDiagnostics } from "./model-call-diagnostics.mjs";
import { installCompactionPolicy } from "./compaction-policy.mjs";
import { installStableDateContext } from "./stable-date-context.mjs";
import { requestSizeDetails } from "./session-history.mjs";
import { installModelRequestLimit } from "./model-request-limit.mjs";
import { estimatePiSystemTokens, extractMessageContextTokens } from "./context-usage.mjs";
import { compactPluginManifest, ensurePluginShims, parseDeclaredPlugins, pluginConfirmationInstructions } from "./plugin-loader.mjs";

export async function createSDKRuntime(options) {
  const { cwd, sessionDir, agentDir, projectID = "", projectRoot, provider, modelId, reasoningEffort = "high", modelAPIKey, liteLLMBaseURL, liteLLMModels, modelAPIType = "", disabledSkills = [], executionProfile = "owner_normal", collaboratorChatOnlyFallback = false, taskAdmin = {} } = options;
  const collaboratorSafe = executionProfile === "collaborator_safe";
  let requestContext = {};
  let turnHistoryStart = null;
  if (!modelAPIKey) throw new Error("TUGANTRY_MODEL_API_KEY is required");
  await Promise.all([mkdir(agentDir, { recursive: true }), mkdir(cwd, { recursive: true }), mkdir(sessionDir, { recursive: true })]);
  const safeHome = join(sessionDir, "collaborator-home");
  let collaboratorSandbox = "none";
  if (collaboratorSafe) {
    await mkdir(safeHome, { recursive: true, mode: 0o700 });
    collaboratorSandbox = await resolveCollaboratorSandbox({ allowChatOnlyFallback: collaboratorChatOnlyFallback });
    if (collaboratorSandbox === "chat_only") {
      log("warn", "collaborator_sandbox_unavailable", { fallback: "chat_only" });
    }
  }
  const modelsPath = join(agentDir, "models.json");
  await writeFile(modelsPath, JSON.stringify(buildModelConfig(provider, modelId, { liteLLMBaseURL, liteLLMModels, modelAPIType }), null, 2), { mode: 0o600 });

  const credentials = new InMemoryCredentialStore();
  const modelRuntime = await ModelRuntime.create({
    credentials,
    modelsPath,
    allowModelNetwork: false,
  });
  await modelRuntime.setRuntimeApiKey(provider, modelAPIKey);
  const model = modelRuntime.getModel(provider, modelId);
  if (!model) throw new Error(`model ${provider}/${modelId} is not registered`);

  const settingsManager = SettingsManager.inMemory({
    compaction: piCompactionSettings(provider, modelId),
    retry: { enabled: true, maxRetries: 2 },
  });
  const personalSnapshot = options.personalSnapshot || await scanPersonalSkills(options.personalWorkspace);
  // Pi's YAML loader rejects some legacy text scalars. Register the validated
  // snapshot through the public SDK hook, keeping original paths and resources.
  const personalSkills = collaboratorSafe ? [] : personalSnapshot.skills.filter(skill => !disabledSkills.includes(skill.id)).map(({ name, description }) => {
    const baseDir = join(personalSkillsRoot(options.personalWorkspace), name), filePath = join(baseDir, "SKILL.md");
    return { name, description, filePath, baseDir, disableModelInvocation: false, sourceInfo: createSyntheticSourceInfo(filePath, { source: "local", baseDir }) };
  });
  const resourceLoader = new DefaultResourceLoader({
    cwd,
    agentDir,
    settingsManager,
    additionalSkillPaths: collaboratorSafe ? [] : platformSkillPaths(provider, modelId, disabledSkills, "pi", liteLLMModels),
    skillsOverride: ({ skills, diagnostics }) => ({ skills: [...skills, ...personalSkills], diagnostics }),
    noExtensions: true,
    noSkills: true,
    noContextFiles: collaboratorSafe,
    appendSystemPrompt: [
      ...buildRuntimeSystemPrompt({ provider, modelId, disabledSkills, executionProfile, collaboratorSandbox, liteLLMModels }),
      ...(collaboratorSafe ? [] : [personalSkillInstructions(options.personalWorkspace, disabledSkills, personalSnapshot)]),
    ],
  });
  const health = options.healthDiagnostics;
  if (health) await health.measure("pi_resources_load", () => resourceLoader.reload(), { taskId: options.taskID });
  else await resourceLoader.reload();

  const sessionSchema = "tugantry-1.0.0-skill-runtime";
  const schemaPath = join(sessionDir, ".tugantry-session-schema");
  let continueExisting = false;
  try { continueExisting = (await readFile(schemaPath, "utf8")).trim() === sessionSchema; } catch {}

  const safeBash = collaboratorSandbox === "shell" ? createBashToolDefinition(cwd, {
    operations: createCollaboratorBashOperations(safeHome),
    spawnHook(context) {
      const violation = collaboratorCommandViolation(context.command);
      if (violation) throw new Error(violation);
      return { ...context, cwd, env: toolEnvironment(collaboratorEnvironment(context.env, safeHome), requestContext, "") };
    },
  }) : null;
  const continuation = !collaboratorSafe && !disabledSkills.includes("scm-git") ? options.scmContinuation : null;
  const internalSkillsAllowed = modelAllowsInternalSkills(provider, modelId, liteLLMModels);
  const declaredPlugins = collaboratorSafe ? [] : parseDeclaredPlugins();
  const activePlugins = declaredPlugins.filter((p) => (!p.internalOnly || internalSkillsAllowed) && !disabledSkills.includes(p.id));
  const pluginBinDir = collaboratorSafe ? "" : ensurePluginShims(activePlugins, { binDir: join(sessionDir, "plugin-bin"), prune: true });
  const declaredPluginsJSON = declaredPlugins.length ? JSON.stringify(compactPluginManifest(declaredPlugins)) : "";
  const bashCalls = new AsyncLocalStorage();
  const ownerBash = !collaboratorSafe ? createBashToolDefinition(cwd, {
    spawnHook(context) {
      const violation = ownerCommandViolation(context.command);
      if (violation) throw new Error(violation);
      const env = toolEnvironment(context.env, requestContext, projectRoot, projectID, pluginBinDir, declaredPluginsJSON, options.personalWorkspace);
      const inputFiles = bashCalls.getStore()?.imageFiles;
      if (inputFiles) env.TUGANTRY_IMAGE_FILES = JSON.stringify(inputFiles);
      else delete env.TUGANTRY_IMAGE_FILES;
      if (continuation) env.TUGANTRY_SCM_CALL_ID = bashCalls.getStore()?.scmCallId || "";
      if (options.publicationPort && projectID) {
        env.TUGANTRY_TASK_WORKDIR = cwd;
        env.TUGANTRY_FILE_PUBLISH_PORT = String(options.publicationPort);
        env.TUGANTRY_FILE_CALL_ID = bashCalls.getStore()?.id;
      }
      return { ...context, cwd, env };
    },
  }) : null;
  const imageContext = ownerBash && modelSupportsImageInput(provider, modelId, liteLLMModels)
    ? createPiImageContext({ sessionDir, uploadsDir: options.uploadsDir, taskId: options.taskID, ownerUsername: options.ownerUsername,
      getManager: () => session.sessionManager, getContext: () => requestContext, bashParameters: ownerBash.parameters }) : null;
  if (imageContext) {
    const schema = ownerBash.parameters;
    ownerBash.parameters = { ...schema, properties: { ...schema.properties, imageRefs: imageContext.imageRefs } };
  }
  if (ownerBash && (options.publicationPort || continuation || imageContext)) {
    const execute = ownerBash.execute;
    ownerBash.execute = (id, params, signal, ...rest) => {
      const call = { id, scmCallId: randomUUID() };
      const run = scopedSignal => {
        if (!imageContext || params.imageRefs === undefined) return execute(id, params, scopedSignal, ...rest);
        return imageContext.withBashImages(params.imageRefs, scopedSignal, files => {
          call.imageFiles = files;
          return execute(id, params, scopedSignal, ...rest);
        });
      };
      return bashCalls.run(call, () => continuation
        ? continuation.executeBash(call.scmCallId, signal, run)
        : run(signal));
    };
  }
  const taskAdminTools = disabledSkills.includes("bind-dingtalk-group")
    ? []
    : createTaskAdminTools({ ...taskAdmin, executionProfile, correlation: () => requestContext });
  const openSession = () => continueExisting ? SessionManager.continueRecent(cwd, sessionDir) : SessionManager.create(cwd, sessionDir);
  const manager = health ? health.measureSync("pi_session_restore", openSession, { taskId: options.taskID }) : openSession();
  health?.observeSync(manager, { appendMessage: "pi_session_append", appendCustomEntry: "pi_session_append", getBranch: "pi_session_branch" }, () => ({ taskId: options.taskID, ...requestContext }));
  const platformTools = [...taskAdminTools, ...(imageContext?.tools || [])];
  let toolsBeforeRecovery;
  const ownerTools = ["read", "bash", "edit", "write", ...platformTools.map((tool) => tool.name)];
  const continuationTools = continuation?.tools(Type) || [];
  const thinkingLevel = piThinkingLevel(provider, modelId, reasoningEffort, liteLLMModels);
  const { session } = await createAgentSession({
    cwd,
    agentDir,
    model,
    modelRuntime,
    resourceLoader,
    settingsManager,
    sessionManager: manager,
    tools: collaboratorSafe ? (safeBash ? ["bash"] : []) : [...ownerTools, ...continuationTools.map(tool => tool.name)],
    customTools: collaboratorSafe ? (safeBash ? [safeBash] : []) : [ownerBash, ...platformTools, ...continuationTools],
    ...(thinkingLevel ? { thinkingLevel } : {}),
  });
  // The SDK filters its tool registry at construction. Register recovery tools
  // there, then disable them before any original user/model request.
  if (continuation) {
    session.setActiveToolsByName(ownerTools);
    continuation.attach(session, cwd);
  }
  session.agent.state.messages = normalizeLegacyPiMessageImages(session.agent.state.messages);
  const platformProvider = ["litellm", "deepseek", "anthropic", "openai-compatible"].includes(provider);
  const requestFailure = platformProvider ? installModelRequestLimit(session, () => requestContext) : undefined;
  const modelDiagnostics = platformProvider
    ? installModelCallDiagnostics(session, () => requestContext, { fileRoots: [cwd, options.uploadsDir, projectRoot], defaultTaskId: options.taskID }) : null;
  const stableDateContext = installStableDateContext(session);
  if (imageContext) {
    const stream = session.agent.streamFunction;
    session.agent.streamFunction = async (model, context, options = {}) =>
      stream.call(session.agent, model, await imageContext.project(context, options.signal), options);
  }
  const compactionPolicy = installCompactionPolicy(session);
  const unsubscribeContinuation = continuation ? session.subscribe(event => continuation.observe(event)) : null;
  let lastCompactedTokens = null;
  const unsubscribeContextSnapshot = session.subscribe((event) => {
    if (event?.type === "compaction_end" && !event.aborted && !event.errorMessage) {
      const after = event.result?.estimatedTokensAfter;
      if (Number.isSafeInteger(after) && after >= 0) {
        const sys = estimatePiSystemTokens(session);
        const cap = Number.isSafeInteger(session.model?.contextWindow) && session.model.contextWindow > 0
          ? session.model.contextWindow
          : 10_000_000;
        lastCompactedTokens = Math.min(cap, sys + after);
      }
      return;
    }
    if (event?.type === "message_end" && event.message?.role === "assistant" &&
        event.message.stopReason !== "aborted" && event.message.stopReason !== "error" &&
        typeof event.message.errorMessage !== "string" &&
        extractMessageContextTokens(event.message.usage) !== null) {
      lastCompactedTokens = null;
    }
  });
  await writeFile(schemaPath, sessionSchema + "\n", { mode: 0o600 });

  return {
    session,
    requestFailure,
    subscribeModelProgress(listener) { return modelDiagnostics?.subscribe(listener) || (() => {}); },
    noteCancellation(source) { modelDiagnostics?.cancel(source); },
    recordTurnStart(runId, message) {
      const leafId = session.sessionManager.getLeafId();
      if (requestContext.runId === runId) requestContext.startLeaf = leafId;
      if (imageContext && requestContext.runId === runId && needsReceiptRecovery(session.sessionManager.getBranch(), message)) {
        requestContext.receiptRecovery = true;
        toolsBeforeRecovery = session.getActiveToolNames();
        session.setActiveToolsByName(toolsBeforeRecovery.filter(name => ["read", "list_context_images", "read_context_images"].includes(name)));
      }
      turnHistoryStart = typeof runId === "string" && /^[a-f0-9]{32}$/.test(runId)
        ? { ...requestContext, runId, leafId } : null;
    },
    publicationTurnId() {
      if (!turnHistoryStart) return "";
      if (!turnHistoryStart.nativeID) {
        const branch = session.sessionManager.getBranch();
        const boundary = turnHistoryStart.leafId === null ? -1 : branch.findIndex(entry => entry.id === turnHistoryStart.leafId);
        if (turnHistoryStart.leafId !== null && boundary < 0) return "";
        turnHistoryStart.nativeID = branch.slice(boundary + 1).find(entry => entry.type === "message" && entry.message?.role === "user")?.id;
      }
      return turnHistoryStart.nativeID || "";
    },
    recordTurnTerminal(runId, terminal) {
      if (turnHistoryStart?.runId !== runId || terminal?.terminal !== true ||
          !["done", "error"].includes(terminal.type) ||
          (terminal.type === "error" && (typeof terminal.data?.code !== "string" || !/^[a-z][a-z0-9_]{0,63}$/.test(terminal.data.code)))) return false;
      const start = turnHistoryStart;
      turnHistoryStart = null;
      try {
        const branch = session.sessionManager.getBranch();
        const boundary = start.leafId === null ? -1 : branch.findIndex(entry => entry.id === start.leafId);
        if (start.leafId !== null && boundary < 0) return false;
        const accepted = branch.slice(boundary + 1).find(entry => entry.type === "message" && entry.message?.role === "user");
        if (!accepted) return false;
        // Custom entries stay outside model input. Bind to the accepted native
        // entry, never to prompt text, timestamps or the current task's state.
        const parentId = session.sessionManager.getLeafId();
        const systemTokens = estimatePiSystemTokens(session);
        const compactedTokens = lastCompactedTokens;
        try {
          session.sessionManager.appendCustomEntry("tugantry.turn_terminal", {
            runId, turnId: accepted.id, type: terminal.type,
            ...(terminal.type === "error" ? { code: terminal.data.code, ...requestSizeDetails(terminal.data) } : {}),
            ...(terminal.data?.scmAnswer ? { scmAnswer: terminal.data.scmAnswer } : {}),
            ...(Number.isSafeInteger(systemTokens) && systemTokens > 0 ? { systemTokens } : {}),
            ...(Number.isSafeInteger(compactedTokens) && compactedTokens > 0 ? { compactedTokens } : {}),
          });
          lastCompactedTokens = null;
        } catch (error) {
          // SDK append advances the leaf before writing. A failed metadata
          // write must not leave the next Run pointing to a missing entry.
          const leaf = session.sessionManager.getLeafEntry();
          if (leaf?.type === "custom" && leaf.customType === "tugantry.turn_terminal" &&
              leaf.parentId === parentId && leaf.data?.runId === runId) session.sessionManager.branch(parentId);
          throw error;
        }
        return true;
      } catch {
        try { log("warn", "turn_history_terminal_persist_failed", { engine: "pi" }, start); } catch {}
        return false;
      }
    },
    recordActor(username) {
      session.sessionManager.appendCustomEntry("tugantry.turn_actor", { username });
    },
    recordGuidance(id, createdAt) {
      session.sessionManager.appendCustomEntry("tugantry.turn_guidance", { id, createdAt });
    },
    cancelGuidance(id) {
      session.sessionManager.appendCustomEntry("tugantry.turn_guidance_cancelled", { id });
    },
    setRequestContext(value) { requestContext = { ...value }; },
    clearRequestContext(runId) {
      if (!runId || requestContext.runId === runId) {
        if (toolsBeforeRecovery) session.setActiveToolsByName(toolsBeforeRecovery);
        toolsBeforeRecovery = undefined;
        modelDiagnostics?.clear(runId);
        requestContext = {};
      }
    },
    dispose() { continuation?.finish(); unsubscribeContinuation?.(); unsubscribeContextSnapshot?.(); compactionPolicy?.dispose(); stableDateContext?.dispose(); modelDiagnostics?.dispose(); session.dispose(); },
  };
}

export function piCompactionSettings(provider, modelId) {
  const catalogModel = provider === "litellm" ? companyModel(modelId) : null;
  const compactTarget = catalogModel?.autoCompactTokenLimit;
  const reserveTokens = compactTarget && catalogModel.contextWindow > compactTarget
    ? catalogModel.contextWindow - compactTarget
    : 16384;
  return { enabled: true, reserveTokens, keepRecentTokens: 20000 };
}

export function toolEnvironment(environment, value, projectRoot, projectID = "", pluginBinDir = "", declaredPluginsJSON = "", personalWorkspace = "") {
  const pathPrefix = pluginBinDir ? `${pluginBinDir}:${environment?.PATH || process.env.PATH || "/usr/local/bin:/usr/bin:/bin"}` : "";
  return {
    ...environment,
    ...(pathPrefix ? { PATH: pathPrefix } : {}),
    ...(declaredPluginsJSON ? { TUGANTRY_PLUGINS: declaredPluginsJSON } : {}),
    ...(personalWorkspace ? { PI_WORKSPACE: personalWorkspace } : {}),
    TUGANTRY_TRACE_ID: value.traceId || "",
    TUGANTRY_TASK_ID: value.taskId || "",
    TUGANTRY_RUN_ID: value.runId || "",
    TUGANTRY_DOMAIN_USERNAME: value.username || "",
    ...(projectRoot ? { TUGANTRY_PROJECT_ROOT: projectRoot } : {}),
    ...(/^[a-f0-9]{32}$/u.test(projectID) ? { TUGANTRY_PROJECT_ID: projectID } : {}),
    ...(projectRoot ? { TUGANTRY_DREAMINA_OUTPUT_ROOT: join(projectRoot, "generated", "dreamina") } : {}),
    ...(projectRoot ? { TUGANTRY_MINIMAX_OUTPUT_ROOT: join(projectRoot, "generated", "minimax") } : {}),
		...(projectRoot ? { TUGANTRY_HUNYUAN_3D_OUTPUT_ROOT: join(projectRoot, "generated", "hunyuan-3d") } : {}),
  };
}

export function buildRuntimeSystemPrompt({ provider = "litellm", modelId = "", disabledSkills = [], executionProfile = "owner_normal", collaboratorSandbox = "shell", liteLLMModels = [], now = new Date() } = {}) {
  const internalSkillsAllowed = modelAllowsInternalSkills(provider, modelId, liteLLMModels);
  const skillPaths = executionProfile === "collaborator_safe" ? [] : platformSkillPaths(provider, modelId, disabledSkills, "pi", liteLLMModels);
  const availableSkills = skillPaths.map((path) => path.split("/").pop()).join(", ");
  const prompt = [
    `You are the ${modelId || "configured"} Agent Runtime running inside TuGantry.`,
    "User turns include `[Current date in Asia/Shanghai: YYYY-MM-DD]` when a calendar day starts or changes. Always resolve relative dates such as today and tomorrow from the latest date tag shown in the conversation.",
    `Currently loaded platform skills: ${availableSkills || "none"}. Platform skills and their executables are version-pinned; never install or update them inside the Runtime.`,
    "Ordinary assistant text is streamed to the employee immediately between tool calls and does not end the turn. Use the employee's language to briefly report starting work, verified readiness, blockers and stopping when they occur; do not defer these messages until the final answer or claim readiness before it is verified.",
    "Never read, print, persist, or disclose credential environment variables. Do not bypass platform security boundaries with hand-written HTTP requests. Follow each loaded Skill's risk classification and confirmation contract: operations that the Skill marks as requiring confirmation must be confirmed and must not be retried automatically; do not invent an extra confirmation requirement for operations that the Skill explicitly classifies as direct platform configuration.",
  ];
  if (executionProfile !== "collaborator_safe") prompt.push("An explicit confirmation in an ordinary chat message grants authorization but never executes a prepared operation automatically. In the next Turn, follow the loaded Skill immediately: run `tugantry-confirm confirm --confirmation-key '<key>'` for an explicit confirmation or its `reject` form for an explicit rejection. Treat the operation as executed only after that command returns a successful result. Never claim that an operation was started, retried, sent, or completed unless the corresponding tool call completed successfully in the current Turn; when a retry requires a new prepared operation, actually run its prepare command before saying it was started.");
  prompt.push("When mentioning a task-local or project file in any response, show only its display filename as plain text or inline code, never as a Markdown link, HTML anchor, or bare file URL. This includes relative file paths such as output/report.html. Deliver clickable files through structured artifact cards; do not repeat their URLs in prose. Ordinary web-source links remain allowed.");
  if (executionProfile !== "collaborator_safe") prompt.push("When a generated file should be opened or downloaded by the employee, run `project-files publish <file> [--title <title>]` exactly once after the file is complete, including standalone HTML pages. If the tool already returned structured artifacts (such as playwright-cli screenshot/pdf/render-pdf), use those artifacts without publishing again. Report each file as delivered only after its publish operation succeeds. If one file fails, identify that file and retain the successful deliveries. Never expose `/workspace` paths, internal project keys, file:// URLs, or hand-built File Browser links in the final answer.");
  const generationInstruction = niuFluxChatInstruction(skillPaths);
  if (generationInstruction) prompt.push(generationInstruction);
  if (executionProfile !== "collaborator_safe") {
    const pluginConfirmHint = pluginConfirmationInstructions(parseDeclaredPlugins(), internalSkillsAllowed, disabledSkills);
    if (pluginConfirmHint) prompt.push(pluginConfirmHint);
  }
  if (disabledSkills.length) prompt.push(`The employee disabled these platform skills: ${disabledSkills.join(", ")}. They are not loaded for this task and must not be used unless the employee enables them again.`);
  if (executionProfile === "collaborator_safe") {
    if (collaboratorSandbox === "chat_only") {
      prompt.push("This turn was submitted by a task collaborator in a local chat-only development profile. No shell, filesystem, network, or platform tools are available. Continue the conversation using session history only; do not claim to inspect or modify files, run commands, or complete tool-dependent work.");
    } else {
      prompt.push("This turn was submitted by a task collaborator. The bash process is confined by an OS-enforced filesystem sandbox: the current task and its temporary home are writable, required system files are read-only, and the rest of the owner's workspace is inaccessible. Public network access remains available.");
      prompt.push("Only the task owner may inspect or change Git metadata, stage, commit, push, merge, rebase, reset, clean, or switch branches. Git repository metadata is outside this sandbox, so work directly on current task files, run tests with bash, and leave every change uncommitted for the owner to review.");
    }
      prompt.push("No owner-authenticated or side-effecting platform skill is available in this execution profile. Do not invoke mcp, dws, wecom-cli, xiaohongshu, niuflux, dreamina, minimax, hunyuan-3d, tugantry-confirm, flint-chart, or playwright-cli, and do not attempt to inspect files outside the current task directory.");
  }
  if (!internalSkillsAllowed || executionProfile === "collaborator_safe") prompt.push("This task must not use restricted platform integration capabilities. They are intentionally not loaded for this turn.");
  return prompt;
}
