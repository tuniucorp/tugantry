import { externalAuthTokens } from "./codex-external-auth.mjs";
import { startOpenAIEgress, withoutProxyEnvironment } from "./openai-egress.mjs";
import { isOpenAIModel, openAIReasoning } from "./openai-models.mjs";
import { scanPersonalSkills, personalSkillInstructions, personalSkillFingerprint, personalSkillConfig } from "./personal-skills.mjs";
import { spawn } from "node:child_process";
import { companyModel } from "./company-model-catalog.mjs";
import { createHash } from "node:crypto";
import { existsSync, readFileSync, statSync } from "node:fs";
import { mkdir, readFile, readdir, readlink, rename, rm, symlink, writeFile } from "node:fs/promises";

import { join } from "node:path";
import { fileURLToPath } from "node:url";

import { CodexEventMapper, codexThreadHistory, normalizeCodexUserText, reconcileRolloutArtifacts } from "./codex-event-map.mjs";
import { compactedContextUsage, estimateCodexSystemTokens, usageFromCodexTokenUsage } from "./context-usage.mjs";
import { artifactEventsFromToolOutput } from "./artifact-event.mjs";
import { mergePublishedTurns } from "./file-publications.mjs";
import { liteLLMReasoningEffort, modelAllowsInternalSkills, platformSkillPaths, niuFluxChatInstruction } from "./model-config.mjs";
import { compactPluginManifest, ensurePluginShims, parseDeclaredPlugins, pluginConfirmationInstructions, syncCodexPluginSkills } from "./plugin-loader.mjs";
import { disabledSkillPaths } from "./skill-catalog.mjs";
import { log } from "./structured-log.mjs";

const CODEX_VERSION = "0.172.0";
const CODEX_MODEL_CATALOG_PATH = "/opt/tugantry/runtime/codex-models.json";

export class CodexAppServer {
  constructor({ stateRoot, homeRoot, modelId, modelAPIKey = "", baseURL = "", provider = "litellm", homeName = ".codex-tugantry", proxyUsername = "", proxyPassword = "", proxyURL = "", command = "codex", spawnFn = spawn, enableDynamicTools = false, executionProfile = "default", externalAuth = null, stderrTelemetry = true }) {
    if (executionProfile !== "default") throw new Error("codex_execution_profile_invalid");
    if (externalAuth !== null && (provider !== "openai" || typeof externalAuth !== "function")) throw new Error("openai_external_auth_invalid");
    this.externalAuth = externalAuth;
    this.stderrTelemetry = stderrTelemetry !== false;
    this.externalAccountId = "";
    this.authRefresh = null;
    this.executionProfile = executionProfile;
    this.stateRoot = stateRoot;
    this.homeRoot = homeRoot;
    this.modelId = modelId;
    this.modelAPIKey = modelAPIKey;
    this.baseURL = baseURL;
    this.provider = provider;
    this.homeName = homeName;
    this.proxyUsername = proxyUsername;
    this.proxyPassword = proxyPassword;
    this.proxyURL = proxyURL;
    this.command = command;
    this.spawnFn = spawnFn;
    this.pending = new Map();
    this.listeners = new Map();
    this.nextID = 1;
    this.starting = null;
    this.child = null;
    this.loginState = null;
    this.enableDynamicTools = enableDynamicTools === true;
    this.dynamicHandlers = new Map();
    this.dynamicRequests = new Map();
  }

  async start() {
    if (this.starting) return this.starting;
    if (this.child) return;
    this.starting = this.#start();
    try { await this.starting; }
    catch (error) { await this.stop(); throw error; }
    finally { this.starting = null; }
  }

  async #start() {
    const codeHome = join(this.homeRoot, this.homeName);
    this.codeHome = codeHome;
    const sessions = join(this.stateRoot, "sessions");
    const sqlite = join(this.stateRoot, "sqlite");
    await Promise.all([mkdir(codeHome, { recursive: true }), mkdir(sessions, { recursive: true }), mkdir(sqlite, { recursive: true })]);
    await ensureLink(join(codeHome, "sessions"), sessions);
    // Snapshots can restore excluded proxy credentials into tool shells. They are
    // disposable shell setup, not conversation history or authentication state.
    await rm(join(codeHome, "shell_snapshots"), { recursive: true, force: true });
    const configPath = join(codeHome, "config.toml");
    await rm(configPath, { force: true });
    if (this.provider === "litellm" && !isApprovedResponsesURL(this.baseURL)) throw new Error("codex_responses_endpoint_not_allowed");
    if (!["litellm", "openai"].includes(this.provider)) throw new Error("codex_provider_not_allowed");
    let config = codexConfig(this.modelId, this.baseURL, this.provider);
    if (!this.externalAuth) {
      config = config.replace("[features]", "[agents]\nenabled = false\n\n[features]\nmulti_agent_v2 = false");
    }
    if (this.externalAuth) {
      config = config.replace("[features]", "[features]\nmulti_agent_v2 = false\ngoals = false\napps = false\nplugins = false");
      config = config.replace(/cli_auth_credentials_store\s*=\s*"file"/, 'cli_auth_credentials_store="ephemeral"');
      await rm(join(codeHome, "auth.json"), { force: true });
    }
    await writeFile(configPath, config, { mode: 0o400 });
    const declaredPlugins = parseDeclaredPlugins();
    const pluginBinDir = ensurePluginShims(declaredPlugins, { ensureDir: true });
    syncCodexPluginSkills(codeHome, declaredPlugins);
    const env = {
      ...withoutProxyEnvironment(process.env),
      ...(pluginBinDir ? { PATH: `${pluginBinDir}:${process.env.PATH || "/usr/local/bin:/usr/bin:/bin"}` } : {}),
      CODEX_HOME: codeHome,
      CODEX_SQLITE_HOME: sqlite,
      TUGANTRY_LITELLM_CODEX_API_KEY: this.modelAPIKey,
      CODEX_NON_INTERACTIVE: "1",
    };
    delete env.BRIDGE_TOKEN;
    delete env.TUGANTRY_RUNTIME_BRIDGE_TOKEN;
    delete env.TUGANTRY_LITELLM_API_KEY;
    delete env.TUGANTRY_MODEL_API_KEY;
    delete env.TUGANTRY_DEEPSEEK_API_KEY;
    if (this.provider === "openai") {
      this.egress = await startOpenAIEgress({ proxyURL: this.proxyURL, username: this.proxyUsername, password: this.proxyPassword });
      if (this.egress) Object.assign(env, this.egress.environment);
    }
    const child = this.spawnFn(this.command, ["app-server", "--listen", "stdio://", "--strict-config"], { env, stdio: ["pipe", "pipe", "pipe"] });
    this.child = child;
    child.stdout.setEncoding("utf8");
    child.stderr.setEncoding("utf8");
    // JSON-RPC stdio is LF-delimited, not Unicode-line-delimited. Node readline
    // also splits U+2028/U+2029 inside valid JSON strings (source/tool content).
    let frame = "";
    child.stdout.on("data", chunk => {
      if (this.child !== child) return;
      frame += chunk;
      let end;
      while (this.child === child && (end = frame.indexOf("\n")) !== -1) {
        const line = frame.slice(0, end);
        frame = frame.slice(end + 1);
        this.#receive(line);
      }
    });
    let stderrBytes = 0;
    child.stderr.on("data", (value) => {
      // Single-result Jobs cannot mix telemetry into Kubernetes' merged logs.
      // Always drain stderr; never forward its untrusted content.
      const chunkBytes = Buffer.byteLength(String(value));
      stderrBytes += chunkBytes;
      if (this.stderrTelemetry) log("warn", "codex_app_server_stderr", { bytes: chunkBytes });
    });
    child.on("error", (error) => { if (this.child === child) this.#fail(error); });
    child.on("close", (code) => {
      if (this.stderrTelemetry && code && code !== 0 && stderrBytes > 0) {
        log("warn", "codex_app_server_exit", { code, stderrBytes });
      }
      if (this.child === child) this.#fail(new Error(`codex_app_server_exit:${code}`));
    });
    await this.request("initialize", { clientInfo: { name: "tugantry", title: "TuGantry", version: "0.1.0" }, ...((this.enableDynamicTools || this.externalAuth) ? { capabilities: { experimentalApi: true } } : {}) });
    this.notify("initialized", {});
    if (this.externalAuth) {
      const auth = await this.refreshExternalAuth(false);
      await this.request("account/login/start", { type: "chatgptAuthTokens", ...auth });
    }
  }

  #receive(line) {
    let message;
    try { message = JSON.parse(line); }
    catch { return this.#fail(new Error("codex_app_server_invalid_json")); }
    if (Object.hasOwn(message, "id") && (Object.hasOwn(message, "result") || Object.hasOwn(message, "error"))) {
      const pending = this.pending.get(String(message.id));
      if (!pending) return;
      this.pending.delete(String(message.id));
      if (message.error) pending.reject(codexRPCError(pending.method, message.error));
      else pending.resolve(message.result);
      return;
    }
    if (Object.hasOwn(message, "id") && typeof message.method === "string") {
      if (this.externalAuth && message.method === "account/chatgptAuthTokens/refresh") {
        const child = this.child;
        void this.refreshExternalAuth(true, message.params?.previousAccountId).then(result => {
          if (this.child === child) this.#write({ id: message.id, result });
        }, () => { if (this.child === child) this.#write({ id: message.id, error: { code: -32000, message: "openai_external_auth_unavailable" } }); });
        return;
      }
      if (this.enableDynamicTools && message.method === "item/tool/call") {
        void this.#dynamicTool(message);
        return;
      }
      // TuGantry does not yet expose interactive Codex approvals. Fail closed.
      this.#write({ id: message.id, error: { code: -32000, message: "approval not available in TuGantry" } });
      return;
    }
    if (typeof message.method === "string") {
      if (message.method === "account/login/completed" && this.loginState?.loginId === message.params?.loginId) {
        this.loginState = message.params?.success === false ? { state: "failed" } : null;
      }
      const threadID = message.params?.threadId;
      for (const listener of this.listeners.get(threadID) || []) listener(message.method, message.params || {});
      for (const listener of this.listeners.get("*") || []) listener(message.method, message.params || {});
    }
  }

  #write(message) {
    if (!this.child?.stdin?.writable) throw new Error("codex_app_server_not_running");
    this.child.stdin.write(`${JSON.stringify(message)}\n`);
  }

  request(method, params) {
    const id = String(this.nextID++);
    return new Promise((resolve, reject) => {
      this.pending.set(id, { resolve, reject, method });
      try { this.#write({ method, id, params }); }
      catch (error) { this.pending.delete(id); reject(error); }
    });
  }

  notify(method, params) { this.#write({ method, params }); }

  subscribe(threadID, listener) {
    const values = this.listeners.get(threadID) || new Set();
    values.add(listener);
    this.listeners.set(threadID, values);
    return () => { values.delete(listener); if (!values.size) this.listeners.delete(threadID); };
  }

  subscribeAll(listener) { return this.subscribe("*", listener); }

  registerDynamicTools(threadID, handler) {
    if (!this.enableDynamicTools || typeof threadID !== "string" || !threadID || typeof handler !== "function" || this.dynamicHandlers.has(threadID)) throw new Error("codex_dynamic_tools_invalid");
    this.dynamicHandlers.set(threadID, handler);
    return () => {
      if (this.dynamicHandlers.get(threadID) === handler) this.dynamicHandlers.delete(threadID);
      for (const request of this.dynamicRequests.values()) if (request.threadID === threadID) request.controller.abort();
    };
  }

  async #dynamicTool(message) {
    const params = message.params;
    const handler = this.dynamicHandlers.get(params?.threadId);
    const child = this.child;
    const key = String(message.id);
    if (this.dynamicRequests.has(key)) return; // one reply per in-flight RPC ID
    const failed = { contentItems: [{ type: "inputText", text: "dynamic_tool_unavailable" }], success: false };
    const reply = result => { if (this.child === child && child?.stdin?.writable) this.#write({ id: message.id, result }); };
    if (!handler || !params?.callId || !params?.turnId || typeof params.tool !== "string" || Buffer.byteLength(JSON.stringify(params)) > 32 * 1024 || this.dynamicRequests.size >= 8) { reply(failed); return; }
    const controller = new AbortController();
    this.dynamicRequests.set(key, { threadID: params.threadId, controller });
    let timer;
    try {
      const aborted = new Promise((_, reject) => controller.signal.addEventListener("abort", () => reject(new Error("aborted")), { once: true }));
      // Review source HTTP waits up to 60s (controller write deadline 65s).
      // Keep the outer wall-clock bound above both; employee tools retain 15s.
      timer = setTimeout(() => controller.abort(), dynamicToolTimeout(this.executionProfile, params.tool));
      const text = await Promise.race([Promise.resolve().then(() => handler(params, { signal: controller.signal })), aborted]);
      if (typeof text !== "string" || Buffer.byteLength(text) > 128 * 1024 || this.dynamicHandlers.get(params.threadId) !== handler) throw new Error("invalid tool output");
      reply({ contentItems: [{ type: "inputText", text }], success: true });
    } catch { reply(failed); }
    finally { clearTimeout(timer); this.dynamicRequests.delete(key); }
  }

  clearDynamicTools() {
    this.dynamicHandlers.clear();
    for (const request of this.dynamicRequests.values()) request.controller.abort();
    this.dynamicRequests.clear();
  }

  async refreshExternalAuth(refresh, previousAccountId = "") {
    if (previousAccountId && previousAccountId !== this.externalAccountId) throw new Error("openai_external_auth_unavailable");
    if (!this.authRefresh) {
      this.authRefresh = Promise.resolve().then(() => this.externalAuth({ refresh, previousAccountId: this.externalAccountId })).then(value => {
        const auth = externalAuthTokens(value, this.externalAccountId);
        this.externalAccountId = auth.chatgptAccountId;
        return auth;
      }).finally(() => { this.authRefresh = null; });
    }
    return this.authRefresh;
  }

  async account() {
    await this.start();
    const account = (await this.request("account/read", { refreshToken: true }))?.account || null;
    return account ? { state: "authorized", email: account.email || "", planType: account.planType || "" } : (this.loginState || { state: "not_authorized" });
  }

  async startDeviceLogin() {
    await this.start();
    const result = await this.request("account/login/start", { type: "chatgptDeviceCode" });
    if (!result?.loginId || !result?.verificationUrl || !result?.userCode) throw new Error("openai_device_login_invalid_response");
    this.loginState = { state: "pending", loginId: result.loginId, verificationUri: result.verificationUrl, userCode: result.userCode };
    return this.loginState;
  }

  async logout() {
    await this.start();
    await this.request("account/logout", {});
    this.loginState = null;
    return { state: "not_authorized" };
  }

  async snapshotAuth(refresh = true) {
    if (this.externalAuth) throw new Error("openai_managed_auth_unavailable");
    if (this.provider !== "openai") throw new Error("openai_auth_unavailable");
    await this.start();
    // A fresh access token is reused; only the managed host rotates refresh tokens.
    if (!refresh) {
      try {
        const saved = JSON.parse(await readFile(join(this.codeHome, "auth.json"), "utf8"));
        const claims = JSON.parse(Buffer.from(saved.tokens.access_token.split(".")[1], "base64url").toString());
        refresh = !Number.isFinite(claims.exp) || claims.exp * 1000 < Date.now() + 120_000;
      } catch { refresh = true; }
    }
    const account = (await this.request("account/read", { refreshToken: refresh }))?.account;
    const status = account ? { state: "authorized", email: account.email || "", planType: account.planType || "" } : { state: "not_authorized" };
    if (status.state !== "authorized") return status;
    const auth = await readFile(join(this.codeHome, "auth.json"));
    if (auth.length > 512 * 1024) throw new Error("openai_auth_bundle_too_large");
    return { ...status, bundle: auth.toString("base64") };
  }

  async readHistory(threadID, { processEvents = true } = {}) {
    await this.start();
    const result = await this.request("thread/read", { threadId: threadID, includeTurns: true });
    const history = codexThreadHistory(result.thread);
    if (!processEvents) return history;
    const recovered = await readRolloutProcessEvents(this.stateRoot, threadID, new Map(history.map(turn => [turn.id, turn.message]))).catch(() => new Map());
    return history.map((turn) => {
      const events = recovered.get(turn.id);
      if (!events?.some((event) => event.type.startsWith("thinking_") || event.type.startsWith("tool_"))) return turn;
      return { ...turn, events: [...reconcileRolloutArtifacts(events, turn.events), turn.events.at(-1)] };
    });
  }

  readProcessEvents(threadID) {
    return readRolloutProcessEvents(this.stateRoot, threadID);
  }

  async stop() {
    this.clearDynamicTools();
    this.egress?.close(); this.egress = null;
    const child = this.child;
    this.child = null;
    if (!child) return;
    child.kill("SIGTERM");
  }

  #fail(error) {
    this.clearDynamicTools();
    this.egress?.close(); this.egress = null;
    if (!this.child && this.pending.size === 0) return;
    const child = this.child;
    this.child = null;
    // Protocol failure is terminal; never orphan a native process waiting for
    // replies after discarding its reference. The supervisor stops the Pod.
    child?.kill("SIGKILL");
    for (const pending of this.pending.values()) pending.reject(error);
    this.pending.clear();
    for (const listeners of this.listeners.values()) for (const listener of listeners) listener("error", { fatal: true, error: { message: "codex app-server stopped" } });
    this.listeners.clear();
  }
}

export async function createCodexRuntime({ host, cwd, taskRoot, taskID = "", projectID = "", publicationPort, modelId, reasoningEffort = "high", projectRoot, disabledSkills = [], provider = "litellm", liteLLMModels = [], personalWorkspace, personalSnapshot, executionProfile = "owner_normal", registerThreadTask = null }) {
  personalSnapshot ||= await scanPersonalSkills(personalWorkspace);
  const declaredPlugins = parseDeclaredPlugins();
  const collaboratorSafe = executionProfile === "collaborator_safe";
  if (collaboratorSafe) disabledSkills = [...disabledSkills, "niuflux", "skill-creator", "scheduled-task", "background-task", "readonly-subagent", ...declaredPlugins.map((p) => p.id), ...personalSnapshot.skills.map(skill => skill.id)];
  await host.start();
  if (declaredPlugins.length) {
    ensurePluginShims(declaredPlugins, { ensureDir: true });
    if (host?.codeHome) syncCodexPluginSkills(host.codeHome, declaredPlugins);
  }
  await mkdir(taskRoot, { recursive: true });
  const locator = join(taskRoot, "codex-thread-id");
  const skillFingerprintPath = join(taskRoot, "codex-skill-fingerprint");
  const expectedSkillFingerprint = codexSkillFingerprint(modelId, disabledSkills, provider, liteLLMModels) + personalSkillFingerprint(personalWorkspace, disabledSkills, personalSnapshot);
  let threadID = "";
  let storedSkillFingerprint = "";
  try { threadID = (await readFile(locator, "utf8")).trim(); } catch {}
  try { storedSkillFingerprint = (await readFile(skillFingerprintPath, "utf8")).trim(); } catch {}
  const common = {
    cwd,
    model: modelId,
    modelProvider: provider,
    // Codex supports thread-scoped config overrides. Disable both skills that
    // platform model routing excludes and skills the employee switched off,
    // without restarting the shared employee app-server process.
    config: codexSkillConfig(modelId, disabledSkills, { taskID, projectID, projectRoot, taskWorkdir: cwd, publicationPort, provider, liteLLMModels, personalWorkspace, personalSnapshot, codexHome: host?.codeHome || "", collaboratorSafe }),
    approvalPolicy: "never",
    // The employee Pod is the sandbox boundary. Nested Linux sandboxing requires
    // user-namespace/mount capabilities deliberately absent from that Pod.
    sandbox: "danger-full-access",
    developerInstructions: buildCodexInstructions(modelId, disabledSkills, new Date(), liteLLMModels) + (collaboratorSafe ? "" : "\n" + personalSkillInstructions(personalWorkspace, disabledSkills, personalSnapshot)),
  };
  let result;
  if (threadID) {
    try { result = await host.request("thread/resume", { ...common, threadId: threadID }); }
    catch { threadID = ""; }
    // app-server keeps thread-scoped model, instructions, and discovered Skill
    // state after the task Worker is disposed. Fork at the current tip when
    // either the model or effective platform Skill set changed, preserving the
    // complete conversation while applying current reviewed configuration.
    // Fork failures must not fall through to an empty thread and lose history.
    if (threadID && ((result?.model && result.model !== modelId) || storedSkillFingerprint !== expectedSkillFingerprint)) {
      result = await host.request("thread/fork", { ...common, threadId: threadID });
      const forkedThreadID = result?.thread?.id || "";
      if (!forkedThreadID) throw new Error("codex_forked_thread_id_missing");
      threadID = forkedThreadID;
      await writeFile(locator, `${threadID}\n`, { mode: 0o600 });
      await writeFile(skillFingerprintPath, `${expectedSkillFingerprint}\n`, { mode: 0o600 });
    }
  }
  if (!threadID) {
    result = await host.request("thread/start", common);
    threadID = result?.thread?.id || "";
    if (!threadID) throw new Error("codex_thread_id_missing");
    await writeFile(locator, `${threadID}\n`, { mode: 0o600 });
    await writeFile(skillFingerprintPath, `${expectedSkillFingerprint}\n`, { mode: 0o600 });
  }
  if (threadID && taskID) registerThreadTask?.(threadID, taskID);
  return new CodexTaskRuntime(host, threadID, cwd, modelId, reasoningEffort, { locator, common, taskID, registerThreadTask });
}

export function codexSkillFingerprint(modelId, disabledSkills = [], provider = "litellm", liteLLMModels = []) {
  const paths = platformSkillPaths(provider, modelId, disabledSkills, "codex", liteLLMModels);
  const generationRouting = niuFluxChatInstruction(paths);
  const enabledSkills = paths.map((path) => ({
      id: path.split("/").pop(),
      contentHash: platformSkillContentHash(path),
    }))
    .sort((left, right) => left.id.localeCompare(right.id));
  return createHash("sha256").update(JSON.stringify({ version: 3, platformInstructions: "project-file-artifacts-v5", ...(generationRouting ? { generationRouting } : {}), enabledSkills })).digest("hex");
}

const platformSkillHashCache = new Map();

function platformSkillContentHash(skillPath) {
  const id = skillPath.split("/").pop();
  const installedPath = join(skillPath, "SKILL.md");
  const sourcePath = fileURLToPath(new URL(`./skills/${id}/SKILL.md`, import.meta.url));
  const path = existsSync(installedPath) ? installedPath : sourcePath;
  if (!existsSync(path)) {
    const missingKey = `missing:${id}`;
    let hash = platformSkillHashCache.get(missingKey);
    if (!hash) {
      hash = createHash("sha256").update(Buffer.from(missingKey)).digest("hex");
      platformSkillHashCache.set(missingKey, hash);
    }
    return hash;
  }
  const info = statSync(path);
  const cached = platformSkillHashCache.get(path);
  if (cached && cached.mtimeMs === info.mtimeMs && cached.size === info.size) {
    return cached.hash;
  }
  const hash = createHash("sha256").update(readFileSync(path)).digest("hex");
  platformSkillHashCache.set(path, { mtimeMs: info.mtimeMs, size: info.size, hash });
  return hash;
}

export function codexSkillConfig(modelId, disabledSkills = [], { taskID = "", projectID = "", projectRoot = "", taskWorkdir, publicationPort, provider = "litellm", liteLLMModels = [], personalWorkspace, personalSnapshot, codexHome = "", collaboratorSafe = false } = {}) {
  const environment = {};
  const declaredPlugins = parseDeclaredPlugins();
  if (declaredPlugins.length) environment.TUGANTRY_PLUGINS = JSON.stringify(compactPluginManifest(declaredPlugins));
  if (!collaboratorSafe && personalWorkspace) environment.PI_WORKSPACE = personalWorkspace;
  if (/^[a-f0-9]{32}$/.test(taskID)) environment.TUGANTRY_TASK_ID = taskID;
  if (/^[a-f0-9]{32}$/.test(projectID)) environment.TUGANTRY_PROJECT_ID = projectID;
  if (publicationPort && environment.TUGANTRY_PROJECT_ID && taskWorkdir) {
    environment.TUGANTRY_FILE_PUBLISH_PORT = String(publicationPort);
    environment.TUGANTRY_TASK_WORKDIR = taskWorkdir;
  }
  if (projectRoot) {
    environment.TUGANTRY_PROJECT_ROOT = projectRoot;
    environment.TUGANTRY_DREAMINA_OUTPUT_ROOT = join(projectRoot, "generated", "dreamina");
    environment.TUGANTRY_MINIMAX_OUTPUT_ROOT = join(projectRoot, "generated", "minimax");
		environment.TUGANTRY_HUNYUAN_3D_OUTPUT_ROOT = join(projectRoot, "generated", "hunyuan-3d");
  }
  const shellEnvironmentPolicy = Object.keys(environment).length || provider === "openai" ? {
    ...(Object.keys(environment).length ? { set: environment } : {}),
    ...(provider === "openai" ? { exclude: ["HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "TUGANTRY_OPENAI_PROXY_USERNAME", "TUGANTRY_OPENAI_PROXY_PASSWORD", "TUGANTRY_OPENAI_PROXY_URL", "TUGANTRY_MODEL_API_KEY", "TUGANTRY_DEEPSEEK_API_KEY", "TUGANTRY_LITELLM_API_KEY", "TUGANTRY_LITELLM_CODEX_API_KEY", "BRIDGE_TOKEN", "ALL_PROXY", "all_proxy"] } : {}),
  } : null;
  return {
    ...(provider === "litellm" ? { web_search: "disabled" } : {}),
    skills: {
      config: disabledSkillPaths(provider, modelId, disabledSkills, "codex", liteLLMModels, { codexHome })
        .map((path) => ({ path, enabled: false })).concat(personalSkillConfig(personalWorkspace, disabledSkills, personalSnapshot)),
    },
    ...(shellEnvironmentPolicy ? { shell_environment_policy: shellEnvironmentPolicy } : {}),
  };
}

export function reasoningForModel(modelId, reasoningEffort = "high", liteLLMModels = []) {
  if (isOpenAIModel(modelId)) return { effort: openAIReasoning(modelId, reasoningEffort), summary: "detailed" };
  if (companyModel(modelId)) return { effort: companyModel(modelId).efforts.includes(reasoningEffort) ? reasoningEffort : companyModel(modelId).defaultEffort, summary: "auto" };
  const effort = liteLLMReasoningEffort(modelId, liteLLMModels);
  if (effort) return { effort, summary: "detailed" };
  return null;
}

class CodexTaskRuntime {
  constructor(host, threadID, cwd, modelId, reasoningEffort = "high", retryContext, liteLLMModels = []) {
    this.retryContext = retryContext;
    this.host = host;
    this.threadID = threadID;
    this.cwd = cwd;
    this.liteLLMModels = liteLLMModels;
    this.modelId = modelId;
    this.reasoningEffort = reasoningEffort;
    // Job metadata is the source of truth. Codex persists a turn-level model
    // override for subsequent turns, so synchronize it once after each Worker
    // load/model change instead of repeating it on every request.
    this.modelSyncPending = true;
    this.mapper = null;
    this.turnID = "";
    this.listener = null;
  }

  subscribe(listener) { this.listener = listener; return () => { this.listener = null; }; }

  async prompt(message, attachments = [], onAccepted) {
    this.mapper = new CodexEventMapper({
      modelId: this.modelId,
      systemTokens: estimateCodexSystemTokens(this.retryContext?.common?.developerInstructions),
    });
    let unsubscribe = () => {};
    let finishing = false;
    this.publicationTurn = "";
    const completion = new Promise((resolve, reject) => {
      unsubscribe = this.host.subscribe(this.threadID, (method, params) => {
        if (method === "turn/started" && params.turn?.id) this.publicationTurn = params.turn.id;
        if (method === "item/started" && params.turnId) this.publicationTurn = params.turnId;
        if (method === "turn/completed") {
          if (finishing) return;
          finishing = true;
          void (async () => {
            let completedParams = params;
            if (this.mapper.needsCompletionReadback()) {
              // A terminal notification can already contain receipts missing from a later partial snapshot.
              for (const event of this.mapper.completionItems(params.turn)) this.listener?.(event);
              // app-server publishes turn/completed before the fully assembled
              // command item is always visible through thread/read. A small,
              // bounded read-only convergence window prevents the first output
              // chunk from disappearing without retrying the command itself.
              for (const delayMs of [25, 75, 150, 300]) {
                await new Promise((resolveDelay) => setTimeout(resolveDelay, delayMs));
                if (typeof this.host.readProcessEvents === "function") {
                  try {
                    const recovered = await this.host.readProcessEvents(this.threadID);
                    const corrections = this.mapper.rolloutCorrections(recovered, params.turn?.id || this.turnID);
                    if (corrections.length > 0) {
                      for (const event of corrections) this.listener?.(event);
                      break;
                    }
                  } catch {}
                }
                try {
                  const result = await this.host.request("thread/read", { threadId: this.threadID, includeTurns: true });
                  const turns = Array.isArray(result?.thread?.turns) ? result.thread.turns : [];
                  // Some app-server/provider combinations omit the Turn ID in
                  // the terminal notification or expose a different transport
                  // ID through thread/read. Command item IDs remain stable, so
                  // use them as the authoritative fallback correlation key.
                  const notifiedTurnID = params.turn?.id || this.turnID;
                  const completedTurn = turns.find((turn) => turn?.id === notifiedTurnID) ||
                    turns.findLast((turn) => this.mapper.matchesCompletionReadbackTurn(turn));
                  if (!completedTurn) continue;
                  completedParams = { ...params, turn: completedTurn };
                  if (this.mapper.completionReadbackImproves(completedTurn)) break;
                } catch {
                  break;
                }
              }
            }
            // The terminal notification remains authoritative when best-effort
            // read-back is unavailable. Do not turn a completed Agent Turn
            // into a client-visible error because reconciliation failed.
            for (const event of this.mapper.map(method, completedParams)) this.listener?.(event);
            this.turnID = "";
            unsubscribe();
            resolve(completedParams.turn);
          })();
          return;
        }
        for (const event of this.mapper.map(method, params)) this.listener?.(event);
        // A retry notification does not end the native Turn. Retain its ID and
        // listener so cancellation and the employee execution slot stay valid.
        if (method === "error" && params.willRetry !== true) { finishing = true; this.turnID = ""; unsubscribe(); reject(new Error("codex_turn_error")); }
      });
    });
    try {
      const params = {
        threadId: this.threadID,
        cwd: this.cwd,
        input: [
          ...attachments.map((attachment) => ({ type: "localImage", path: attachment.path })),
          { type: "text", text: message },
        ],
      };
      if (this.modelSyncPending) {
        params.model = this.modelId;
        // Reasoning support is a reviewed deployment capability, not a generic
        // property of every LiteLLM model alias.
        const reasoning = reasoningForModel(this.modelId, this.reasoningEffort, this.liteLLMModels);
        if (reasoning) Object.assign(params, reasoning);
      }
      const result = await this.host.request("turn/start", params);
      this.modelSyncPending = false;
      const acceptedID = result?.turn?.id || "";
      if (!finishing) this.turnID = acceptedID;
      if (acceptedID) onAccepted?.(acceptedID);
      await completion;
    } catch (error) {
      unsubscribe();
      throw error;
    }
  }

  publicationTurnId() { return this.publicationTurn || this.turnID; }

  async abort() {
    if (!this.turnID) return;
    await this.host.request("turn/interrupt", { threadId: this.threadID, turnId: this.turnID });
  }

  async steer(message, attachments = []) {
    if (!this.turnID) throw new Error("task_not_running");
    const result = await this.host.request("turn/steer", {
      threadId: this.threadID,
      expectedTurnId: this.turnID,
      input: [
        ...attachments.map((attachment) => ({ type: "localImage", path: attachment.path })),
        { type: "text", text: message },
      ],
    });
    const returnedTurnID = result?.turnId || result?.turn?.id || "";
    if (returnedTurnID && returnedTurnID !== this.turnID) throw new Error("steer_turn_mismatch");
  }

  async replaceLatest() {
    // Paginated Codex threads cannot be rolled back. Preserve the original and
    // fork through the previous turn, excluding only the turn being replaced.
    let stage = "list";
    try {
      const turns = [];
      let cursor;
      for (let page = 0; page < 2; page++) {
        const result = await this.host.request("thread/turns/list", {
          threadId: this.threadID, sortDirection: "desc", limit: 2, itemsView: "summary", ...(cursor ? { cursor } : {}),
        });
        if (!Array.isArray(result?.data)) throw new Error("invalid_turn_list");
        turns.push(...result.data);
        cursor = result.nextCursor;
        if (turns.length >= 2 || !cursor) break;
      }
      if (!turns.length || (turns.length < 2 && cursor) || turns.slice(0, 2).some(turn => !turn?.id || !["completed", "interrupted", "failed"].includes(turn.status))) {
        throw new Error("invalid_retry_boundary");
      }
      stage = "fork";
      const result = turns.length > 1
        ? await this.host.request("thread/fork", { ...this.retryContext.common, threadId: this.threadID, lastTurnId: turns[1].id, excludeTurns: true })
        : await this.host.request("thread/start", this.retryContext.common);
      const nextID = result?.thread?.id;
      if (!nextID || nextID === this.threadID) throw new Error("invalid_retry_thread");
      stage = "persist";
      const temporary = this.retryContext.locator + ".retry.tmp";
      await writeFile(temporary, `${nextID}\n`, { mode: 0o600 });
      await rename(temporary, this.retryContext.locator);
      this.threadID = nextID;
      if (this.retryContext?.taskID) this.retryContext?.registerThreadTask?.(nextID, this.retryContext.taskID);
      this.turnID = "";
      this.modelSyncPending = true;
      return turns[0].id;
    } catch (cause) {
      const error = new Error("codex_retry_failed", { cause });
      error.code = "codex_retry_failed";
      error.diagnostic = { stage: `retry_${stage}`, ...(cause.diagnostic || {}) };
      throw error;
    }
  }

  async history(options) { return this.host.readHistory(this.threadID, options); }
  dispose() { this.listener = null; }
  setRequestContext(value) { this.requestContext = { ...value }; }
  clearRequestContext(runId) {
    if (!runId || this.requestContext?.runId === runId) this.requestContext = {};
  }
}

function codexConfig(modelId, baseURL, provider = "litellm") {
  if (provider === "openai") return `model = ${JSON.stringify(modelId)}
model_provider = "openai"
approval_policy = "never"
sandbox_mode = "danger-full-access"
web_search = "live"
forced_login_method = "chatgpt"
cli_auth_credentials_store = "file"

[features]
multi_agent = false
shell_snapshot = false
shell_snapshot_v2 = false

[shell_environment_policy]
inherit = "all"
ignore_default_excludes = true
exclude = ["HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "TUGANTRY_OPENAI_PROXY_USERNAME", "TUGANTRY_OPENAI_PROXY_PASSWORD", "TUGANTRY_OPENAI_PROXY_URL", "TUGANTRY_MODEL_API_KEY", "TUGANTRY_DEEPSEEK_API_KEY", "TUGANTRY_LITELLM_API_KEY", "TUGANTRY_LITELLM_CODEX_API_KEY", "BRIDGE_TOKEN", "ALL_PROXY", "all_proxy"]
`;
  const catalogModel = companyModel(modelId);
  const contextWindow = catalogModel?.contextWindow ?? 32768;
  const autoCompactLine = catalogModel?.autoCompactTokenLimit
    ? `model_auto_compact_token_limit = ${catalogModel.autoCompactTokenLimit}\n`
    : "";
  return `model = ${JSON.stringify(modelId)}
model_provider = "litellm"
model_catalog_json = ${JSON.stringify(CODEX_MODEL_CATALOG_PATH)}
model_context_window = ${contextWindow}
${autoCompactLine}approval_policy = "never"
sandbox_mode = "danger-full-access"
web_search = "disabled"

[features]
multi_agent = false
shell_snapshot = false
shell_snapshot_v2 = false

[model_providers.litellm]
name = "LiteLLM"
base_url = ${JSON.stringify(baseURL)}
wire_api = "responses"
env_key = "TUGANTRY_LITELLM_CODEX_API_KEY"

[shell_environment_policy]
inherit = "all"
ignore_default_excludes = true
exclude = ["TUGANTRY_MODEL_API_KEY", "TUGANTRY_DEEPSEEK_API_KEY", "TUGANTRY_LITELLM_API_KEY", "TUGANTRY_LITELLM_CODEX_API_KEY", "BRIDGE_TOKEN", "ALL_PROXY", "all_proxy"]
`;
}

export function buildCodexInstructions(modelId, disabledSkills = [], now = new Date(), liteLLMModels = []) {
  const provider = modelId.startsWith("gpt-") ? "openai" : "litellm";
	if (provider === "litellm" && !modelAllowsInternalSkills(provider, modelId, liteLLMModels)) throw new Error("unsupported_model_id");
  const skillPaths = platformSkillPaths(provider, modelId, disabledSkills, "codex", liteLLMModels);
  const availableSkills = skillPaths.map((path) => path.split("/").pop()).join(", ");
  const parts = [
    `You are the ${modelId} Codex Agent Runtime running inside TuGantry.`,
    `Current date in Asia/Shanghai is ${new Intl.DateTimeFormat("en-CA", { timeZone: "Asia/Shanghai", year: "numeric", month: "2-digit", day: "2-digit" }).format(now)}. Resolve relative dates such as today and tomorrow from this date.`,
    `Currently loaded platform skills: ${availableSkills || "none"}. Platform skills and their executables are version-pinned; never install or update them inside the Runtime.`,
    "Never read, print, persist, or disclose credential environment variables. Follow each loaded Skill's risk classification and confirmation contract: operations that the Skill marks as requiring confirmation must be confirmed and must not be retried automatically; do not invent an extra confirmation requirement for operations that the Skill explicitly classifies as direct platform configuration.",
    "An explicit confirmation in an ordinary chat message grants authorization but never executes a prepared operation automatically. In the next Turn, follow the loaded Skill immediately: run `tugantry-confirm confirm --confirmation-key '<key>'` for an explicit confirmation or its `reject` form for an explicit rejection. Treat the operation as executed only after that command returns a successful result. Never claim that an operation was started, retried, sent, or completed unless the corresponding tool call completed successfully in the current Turn; when a retry requires a new prepared operation, actually run its prepare command before saying it was started.",
    "When mentioning a task-local or project file in any response, show only its display filename as plain text or inline code, never as a Markdown link, HTML anchor, or bare file URL. This includes relative file paths such as output/report.html. Deliver clickable files through structured artifact cards; do not repeat their URLs in prose. Ordinary web-source links remain allowed.",
    "When a generated file should be opened or downloaded by the employee, run `project-files publish <file> [--title <title>]` exactly once after the file is complete, including standalone HTML pages. If the tool already returned structured artifacts (such as playwright-cli screenshot/pdf/render-pdf), use those artifacts without publishing again. Report each file as delivered only after its publish operation succeeds. If one file fails, identify that file and retain the successful deliveries. Never expose `/workspace` paths, internal project keys, file:// URLs, or hand-built File Browser links in the final answer.",
  ];
  const generationInstruction = niuFluxChatInstruction(skillPaths);
  if (generationInstruction) parts.push(generationInstruction);
  const pluginConfirmHint = pluginConfirmationInstructions(parseDeclaredPlugins(), modelAllowsInternalSkills(provider, modelId, liteLLMModels), disabledSkills);
  if (pluginConfirmHint) parts.push(pluginConfirmHint);
  if (disabledSkills.length) parts.push(`The employee disabled these platform skills: ${disabledSkills.join(", ")}. Do not read or invoke them unless the employee enables them again.`);
  return parts.join("\n");
}


async function ensureLink(path, target) {
  try {
    if (await readlink(path) !== target) throw new Error("codex_state_link_conflict");
  } catch (error) {
    if (error?.code === "EINVAL") throw new Error("codex_state_link_conflict");
    if (error?.code !== "ENOENT") throw error;
    await symlink(target, path, "dir");
  }
}

export { CODEX_MODEL_CATALOG_PATH, CODEX_VERSION, codexConfig };

export function isApprovedResponsesURL(value) {
  try {
    const url = new URL(value);
    return ["https:", "http:"].includes(url.protocol)
      && !url.username
      && !url.password
      && !url.search
      && !url.hash;
  } catch { return false; }
}

// Local history remains readable after a model credential expires. The host
// initializes app-server in readHistory; execution authorization belongs to Turns.
export async function readCodexTaskHistory(host, taskRoot, publicationRoot) {
  let threadID = "";
  try { threadID = (await readFile(join(taskRoot, "codex-thread-id"), "utf8")).trim(); } catch {}
  if (!threadID) return [];
  return mergePublishedTurns(publicationRoot, "codex", await host.readHistory(threadID), threadID);
}

export async function readCodexTaskContextUsage(stateRoot, taskRoot, modelId) {
  let threadID = "";
  try { threadID = (await readFile(join(taskRoot, "codex-thread-id"), "utf8")).trim(); } catch {}
  if (!/^[0-9a-f-]{36}$/.test(threadID)) return null;
  const sessionsRoot = join(stateRoot, "sessions");
  let entries;
  try { entries = await readdir(sessionsRoot, { recursive: true }); } catch { return null; }
  const relative = entries.find((entry) => typeof entry === "string" && entry.endsWith(`${threadID}.jsonl`));
  if (!relative) return null;
  let raw = "";
  try { raw = await readFile(join(sessionsRoot, relative), "utf8"); } catch { return null; }
  const lines = raw.split("\n").filter(Boolean);
  let lastWindow = null;
  let latestUsage = null;
  for (let index = lines.length - 1; index >= 0; index -= 1) {
    let record;
    try { record = JSON.parse(lines[index]); } catch { continue; }
    if (record?.type === "event_msg" && record.payload?.type === "token_count" && record.payload?.info) {
      const usage = usageFromCodexTokenUsage(record.payload.info, modelId, record.timestamp);
      if (usage) {
        latestUsage = usage;
        break;
      }
      if (Number.isSafeInteger(record.payload.info.model_context_window) && record.payload.info.model_context_window > 0) {
        lastWindow = record.payload.info.model_context_window;
      }
    }
    if (record?.type === "compacted" || (record?.type === "event_msg" && record.payload?.type === "context_compacted")) {
      latestUsage = compactedContextUsage(modelId, {
        reportedContextWindow: lastWindow,
        engine: "codex",
        updatedAt: record.timestamp,
      });
      break;
    }
  }
  return latestUsage;
}

async function readRolloutProcessEvents(stateRoot, threadID, primaryMessages) {
  if (!/^[0-9a-f-]{36}$/.test(threadID)) return new Map();
  const sessionsRoot = join(stateRoot, "sessions");
  const entries = await readdir(sessionsRoot, { recursive: true });
  const relative = entries.find((entry) => typeof entry === "string" && entry.endsWith(`${threadID}.jsonl`));
  if (!relative) return new Map();
  const lines = (await readFile(join(sessionsRoot, relative), "utf8")).split("\n").filter(Boolean);
  const records = [];
  for (let index = 0; index < lines.length; index += 1) {
    try {
      records.push(JSON.parse(lines[index]));
    } catch (error) {
      // Tolerate a single incomplete trailing line written concurrently.
      if (index !== lines.length - 1) throw error;
    }
  }
  return codexRolloutProcessEvents(records, primaryMessages);
}

function responseText(content) {
  return (Array.isArray(content) ? content : []).map((item) => typeof item?.text === "string" ? item.text : "").filter(Boolean).join("\n");
}

function limitedRollout(value, max = 65536) {
  const text = typeof value === "string" ? value : "";
  return text.length > max ? { text: text.slice(0, max), truncated: true } : { text, truncated: false };
}

function rolloutTool(payload) {
  const id = payload?.call_id || payload?.id;
  if (typeof id !== "string") return null;
  let name = typeof payload.name === "string" ? payload.name : "tool";
  let summary = "";
  try {
    const args = JSON.parse(payload.arguments || "{}");
    if (name === "exec_command") {
      name = "bash";
      summary = typeof args.cmd === "string" ? args.cmd : "";
    } else if (name === "apply_patch") {
      summary = "apply_patch";
    } else {
      summary = typeof args.command === "string" ? args.command : "";
    }
  } catch {}
  return { id, name, summary: limitedRollout(summary, 2048).text };
}

function rolloutCommandOutput(value) {
  const raw = typeof value === "string" ? value : "";
  const marker = raw.match(/(?:^|\n)Output:\n([\s\S]*)$/);
  return marker ? marker[1] : raw;
}

export function codexRolloutProcessEvents(records, primaryMessages = new Map()) {
  const turns = new Map();
  const calls = new Map();
  const userMessages = new Map();
  const append = (turnID, ...events) => {
    if (!turns.has(turnID)) turns.set(turnID, []);
    turns.get(turnID).push(...events);
  };
  for (const record of Array.isArray(records) ? records : []) {
    if (record?.type !== "response_item") continue;
    const payload = record.payload;
    const turnID = payload?.internal_chat_message_metadata_passthrough?.turn_id;
    if (typeof turnID !== "string") continue;
    if (payload.type === "message" && payload.role === "user") {
      const text = normalizeCodexUserText(responseText(payload.content));
      if (!text) continue;
      const seen = userMessages.get(turnID) || 0;
      // The rollout can prepend environment context as a user-role item.
      // Anchor on thread/read's actual user input instead of counting that
      // control item as the prompt and displaying the real prompt as guidance.
      const primary = primaryMessages.get(turnID);
      if (seen === 0 && typeof primary === "string" && text !== primary) continue;
      userMessages.set(turnID, seen + 1);
      if (seen > 0 && text) append(turnID, {
        type: "user_guidance",
        data: {
          id: `guidance-${seen}`,
          message: text,
          createdAt: typeof record.timestamp === "string" ? record.timestamp : new Date(0).toISOString(),
        },
      });
    } else if (payload.type === "reasoning") {
      const text = responseText(payload.summary) || responseText(payload.content);
      if (text) append(turnID, { type: "thinking_start", data: {} }, { type: "thinking_delta", data: text }, { type: "thinking_end", data: {} });
    } else if (payload.type === "message" && payload.role === "assistant") {
      const text = responseText(payload.content);
      if (text) append(turnID, { type: "text_delta", data: text });
    } else if (payload.type === "function_call") {
      const info = rolloutTool(payload);
      if (info) { calls.set(info.id, info); append(turnID, { type: "tool_start", data: info }); }
    } else if (payload.type === "function_call_output" && typeof payload.call_id === "string") {
      const info = calls.get(payload.call_id) || { id: payload.call_id, name: "tool", summary: "" };
      const value = limitedRollout(rolloutCommandOutput(payload.output));
      const failed = typeof payload.output === "string" && /Process exited with code (?!0\b)\d+/.test(payload.output);
      append(turnID, { type: "tool_end", data: { ...info, output: value.text, truncated: value.truncated, state: failed ? "failed" : "completed" } });
      if (!failed) append(turnID, ...artifactEventsFromToolOutput(value.text, info.id));
      calls.delete(payload.call_id);
    } else if (payload.type === "web_search_call" && typeof payload.id === "string") {
      const info = { id: payload.id, name: "web_search", summary: "联网搜索" };
      const failed = ["failed", "declined"].includes(payload.status);
      append(turnID,
        { type: "tool_start", data: info },
        { type: "tool_end", data: { ...info, output: "", truncated: false, state: failed ? "failed" : "completed" } },
      );
    }
  }
  return turns;
}

export function codexRPCError(method, value) {
  const reason = value?.message === "paginated threads do not support thread/rollback"
    ? "paginated_rollback_unsupported" : "rpc_rejected";
  const error = new Error(`codex_rpc_error:${reason}`);
  error.diagnostic = { rpc_method: /^[a-zA-Z]+(?:\/[a-zA-Z]+){1,2}$/.test(method || "") ? method : "unknown", rpc_code: Number.isSafeInteger(value?.code) ? value.code : null, rpc_reason: reason };
  return error;
}

export function dynamicToolTimeout(_profile, _tool) {
  return 15_000;
}
