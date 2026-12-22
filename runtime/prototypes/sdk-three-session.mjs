import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

import { InMemoryCredentialStore } from "@earendil-works/pi-ai";
import { buildModelConfig, platformSkillPaths } from "../model-config.mjs";

const defaultSDKPath = "@earendil-works/pi-coding-agent";
const sdkPath = process.env.PI_SDK_MODULE || defaultSDKPath;

export async function loadPiSDK(modulePath = sdkPath) {
  const sdk = await import(modulePath.startsWith("/") ? pathToFileURL(modulePath).href : modulePath);
  for (const name of ["createAgentSession", "SessionManager", "SettingsManager", "ModelRuntime", "DefaultResourceLoader"]) {
    assert.ok(sdk[name], `Pi SDK export ${name} is required`);
  }
  return sdk;
}

export function resolveLiveConfig(env = process.env) {
  const provider = env.LOCAL_MODEL_PROVIDER || env.TUGANTRY_MODEL_PROVIDER || "deepseek";
  const modelId = env.LOCAL_MODEL_ID || env.TUGANTRY_MODEL_ID || "deepseek-flash";
  const apiKey = provider === "litellm"
    ? env.LITELLM_API_KEY || env.TUGANTRY_LITELLM_API_KEY
    : env.DEEPSEEK_API_KEY || env.TUGANTRY_MODEL_API_KEY;
  if (!apiKey) throw new Error(`No API key configured for ${provider}; use --env-file .env without printing the key`);
  if (provider === "litellm") {
    const liteLLMBaseURL = env.LOCAL_LITELLM_BASE_URL || env.TUGANTRY_LITELLM_BASE_URL || "";
    const liteLLMModels = (env.LOCAL_LITELLM_MODELS || env.TUGANTRY_LITELLM_MODELS || "").split(",").map((value) => value.trim()).filter(Boolean);
    if (!liteLLMBaseURL) throw new Error("LOCAL_LITELLM_BASE_URL is required");
    if (!liteLLMModels.includes(modelId)) throw new Error(`Model ${modelId} is not in LOCAL_LITELLM_MODELS`);
    return { provider, modelId, apiKey, liteLLMBaseURL, liteLLMModels };
  }
  return { provider, modelId, apiKey };
}

async function createHarness({ live, root, sdk }) {
  const { createAgentSession, SessionManager, SettingsManager, ModelRuntime, DefaultResourceLoader } = sdk;
  const config = live ? resolveLiveConfig() : { provider: "deepseek", modelId: "deepseek-flash", apiKey: "prototype-not-used" };
  const agentDir = join(root, "agent");
  const modelsPath = join(agentDir, "models.json");
  await mkdir(agentDir, { recursive: true });
  await writeFile(modelsPath, JSON.stringify(buildModelConfig(config.provider, config.modelId, {
    liteLLMBaseURL: config.liteLLMBaseURL,
    liteLLMModels: config.liteLLMModels,
  })), { mode: 0o600 });

  const credentials = new InMemoryCredentialStore();
  const modelRuntime = await ModelRuntime.create({
    credentials,
    modelsPath,
    allowModelNetwork: false,
  });
  await modelRuntime.setRuntimeApiKey(config.provider, config.apiKey);
  const model = modelRuntime.getModel(config.provider, config.modelId);
  assert.ok(model, `model ${config.provider}/${config.modelId} was not registered`);
  const workers = [];
  for (let index = 1; index <= 3; index++) {
    const key = `task-${index}`;
    const marker = `TUGANTRY-SDK-${index}`;
    const cwd = join(root, "worktrees", key);
    const sessionDir = join(root, "sessions", key);
    await mkdir(cwd, { recursive: true });
    await mkdir(sessionDir, { recursive: true });
    const settingsManager = SettingsManager.inMemory({ compaction: { enabled: false }, retry: { enabled: false } });
    const resourceLoader = new DefaultResourceLoader({ cwd, agentDir, settingsManager, additionalSkillPaths: platformSkillPaths(config.provider, config.modelId), noExtensions: true });
    await resourceLoader.reload();
    const loadedSkills = resourceLoader.getSkills().skills.map((skill) => skill.name);
    const { session } = await createAgentSession({
      cwd,
      agentDir,
      model,
      modelRuntime,
      resourceLoader,
      settingsManager,
      sessionManager: SessionManager.create(cwd, sessionDir),
      tools: ["read", "bash", "write"],
      thinkingLevel: "off",
    });
    const events = [];
    const unsubscribe = session.subscribe((event) => events.push({ at: Date.now(), event }));
    workers.push({ key, marker, cwd, sessionDir, session, events, unsubscribe, loadedSkills });
  }
  return { workers };
}

async function validateStructure(workers) {
  assert.equal(new Set(workers.map((worker) => worker.cwd)).size, 3);
  assert.equal(new Set(workers.map((worker) => worker.sessionDir)).size, 3);
  assert.equal(new Set(workers.map((worker) => worker.session.sessionId)).size, 3);
  assert.ok(workers.every((worker) => worker.session.isStreaming === false));
}

async function runLive(workers) {
  const intervals = new Map();
  for (const worker of workers) {
    worker.unsubscribe();
    worker.events.length = 0;
    worker.unsubscribe = worker.session.subscribe((event) => {
      const at = Date.now();
      worker.events.push({ at, event });
      if (event.type === "agent_start") intervals.set(worker.key, { start: at });
      if (event.type === "agent_end") intervals.set(worker.key, { ...intervals.get(worker.key), end: at });
    });
  }

  await Promise.all(workers.map((worker) => {
    return worker.session.prompt(`Use the write tool to create marker.txt with exactly ${worker.marker} and no newline. Then use bash to run sleep 3. Reply with only ${worker.marker}.`);
  }));

  for (const worker of workers) {
    assert.equal(await readFile(join(worker.cwd, "marker.txt"), "utf8"), worker.marker);
    const serialized = JSON.stringify(worker.events.map(({ event }) => event));
    for (const other of workers) {
      if (other !== worker) assert.equal(serialized.includes(other.marker), false, `${worker.key} received ${other.key} events`);
    }
    const interval = intervals.get(worker.key);
    assert.ok(interval?.start && interval?.end && interval.end >= interval.start, `${worker.key} did not complete`);
  }
  const starts = [...intervals.values()].map(({ start }) => start);
  const ends = [...intervals.values()].map(({ end }) => end);
  assert.ok(Math.max(...starts) < Math.min(...ends), "AgentSession intervals did not overlap");
}

async function validateAbortIsolation(workers) {
  const [aborted, survivor] = workers;
  const survivorMarker = `${survivor.marker}-AFTER-ABORT`;
  const abortedPrompt = aborted.session.prompt("Use bash to run sleep 20, then reply with only ABORT-FINISHED.");
  const survivorPrompt = survivor.session.prompt(
    `Use the write tool to create after-abort.txt with exactly ${survivorMarker} and no newline. Then use bash to run sleep 4. Reply with only ${survivorMarker}.`,
  );
  await new Promise((resolve) => setTimeout(resolve, 2_000));
  await aborted.session.abort();
  await Promise.allSettled([abortedPrompt, survivorPrompt]);
  assert.equal(aborted.session.isStreaming, false, "aborted session remained active");
  assert.equal(survivor.session.isStreaming, false, "surviving session did not complete");
  assert.equal(await readFile(join(survivor.cwd, "after-abort.txt"), "utf8"), survivorMarker);
}

async function main() {
  const live = process.argv.includes("--live");
  const keep = process.argv.includes("--keep");
  const root = await mkdtemp(join(tmpdir(), "tugantry-sdk-prototype-"));
  const sdk = await loadPiSDK();
  let workers = [];
  try {
    ({ workers } = await createHarness({ live, root, sdk }));
    await validateStructure(workers);
    if (live) {
      await runLive(workers);
      await validateAbortIsolation(workers);
    }
    const eventCounts = Object.fromEntries(workers.map((worker) => [worker.key, worker.events.length]));
    const memory = process.memoryUsage();
    process.stdout.write(`${JSON.stringify({ ok: true, mode: live ? "live" : "structure", sessions: workers.length, eventCounts, rssMiB: Math.round(memory.rss / 1024 / 1024), abortIsolation: live })}\n`);
  } finally {
    for (const worker of workers) {
      worker.unsubscribe?.();
      worker.session.dispose();
    }
    if (!keep) await rm(root, { recursive: true, force: true });
    else process.stderr.write(`prototype data retained at ${root}\n`);
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  main().catch((error) => {
    process.stderr.write(`SDK prototype failed: ${error.message}\n`);
    process.exitCode = 1;
  });
}
