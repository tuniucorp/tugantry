import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { EventEmitter } from "node:events";
import { existsSync, readFileSync } from "node:fs";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { PassThrough } from "node:stream";
import test from "node:test";

import { buildCodexInstructions, CodexAppServer, CODEX_MODEL_CATALOG_PATH, CODEX_VERSION, codexConfig, codexRolloutProcessEvents, codexSkillConfig, codexSkillFingerprint, createCodexRuntime, isApprovedResponsesURL, readCodexTaskHistory, reasoningForModel } from "../codex-runtime.mjs";
import { platformSkillPaths } from "../model-config.mjs";

const abortedControl = `<turn_aborted>
The user interrupted the previous turn on purpose. Any running unified exec processes may still be running in the background. If any tools/commands were aborted, they may have partially executed.
</turn_aborted>`;

test("Codex rollout recovery preserves reasoning, command execution, and answer order", () => {
  const turnId = "turn-1";
  const metadata = { turn_id: turnId };
  const events = codexRolloutProcessEvents([
    { type: "response_item", payload: { type: "reasoning", summary: [{ type: "summary_text", text: "先检查" }], internal_chat_message_metadata_passthrough: metadata } },
    { type: "response_item", payload: { type: "function_call", call_id: "call-1", name: "exec_command", arguments: JSON.stringify({ cmd: "pwd" }), internal_chat_message_metadata_passthrough: metadata } },
    { type: "response_item", payload: { type: "function_call_output", call_id: "call-1", output: "Process exited with code 0\nOutput:\n/workspace\n", internal_chat_message_metadata_passthrough: metadata } },
    { type: "response_item", payload: { type: "message", role: "assistant", content: [{ type: "output_text", text: "/workspace" }], internal_chat_message_metadata_passthrough: metadata } },
  ]).get(turnId);
  assert.deepEqual(events.map((event) => event.type), ["thinking_start", "thinking_delta", "thinking_end", "tool_start", "tool_end", "text_delta"]);
  assert.deepEqual(events[3].data, { id: "call-1", name: "bash", summary: "pwd" });
  assert.equal(events[4].data.output, "/workspace\n");
  assert.equal(events[4].data.state, "completed");
});

test("Codex rollout recovery keeps later user input as guidance in timeline order", () => {
  const turnId = "turn-guidance";
  const metadata = { turn_id: turnId };
  const events = codexRolloutProcessEvents([
    { timestamp: "2026-08-08T11:25:50.712Z", type: "response_item", payload: { type: "message", role: "user", content: [{ type: "input_text", text: "运行一个长任务" }], internal_chat_message_metadata_passthrough: metadata } },
    { timestamp: "2026-08-08T11:25:53.238Z", type: "response_item", payload: { type: "reasoning", summary: [{ type: "summary_text", text: "先启动" }], internal_chat_message_metadata_passthrough: metadata } },
    { timestamp: "2026-08-08T11:25:55.427Z", type: "response_item", payload: { type: "message", role: "assistant", content: [{ type: "output_text", text: "任务运行中" }], internal_chat_message_metadata_passthrough: metadata } },
    { timestamp: "2026-08-08T11:25:59.209Z", type: "response_item", payload: { type: "message", role: "user", content: [{ type: "input_text", text: "测试引导" }], internal_chat_message_metadata_passthrough: metadata } },
    { timestamp: "2026-08-08T11:26:28.542Z", type: "response_item", payload: { type: "reasoning", summary: [{ type: "summary_text", text: "收到引导" }], internal_chat_message_metadata_passthrough: metadata } },
    { timestamp: "2026-08-08T11:26:28.731Z", type: "response_item", payload: { type: "message", role: "assistant", content: [{ type: "output_text", text: "继续执行" }], internal_chat_message_metadata_passthrough: metadata } },
  ]).get(turnId);
  assert.deepEqual(events.map((event) => event.type), [
    "thinking_start", "thinking_delta", "thinking_end", "text_delta", "user_guidance",
    "thinking_start", "thinking_delta", "thinking_end", "text_delta",
  ]);
  assert.deepEqual(events[4].data, {
    id: "guidance-1",
    message: "测试引导",
    createdAt: "2026-08-08T11:25:59.209Z",
  });
});

test("Codex rollout anchors image history after environment context and preserves real repeated guidance", () => {
  const id = "a".repeat(32);
  const message = "看图";
  const tag = `<image name=[Image #1] path="/workspace/.tugantry/projects/p/tasks/t/uploads/${id}.attachment/${id}.png">\n</image>\n`;
  const environment = "<environment_context>\n<cwd>/workspace/test</cwd>\n</environment_context>";
  const records = [environment, tag + message, message, environment].map(text => ({ type: "response_item", payload: {
    type: "message", role: "user", content: [{ type: "input_text", text }],
    internal_chat_message_metadata_passthrough: { turn_id: "native" },
  } }));
  const events = codexRolloutProcessEvents(records, new Map([["native", message]])).get("native");
  assert.equal(events.length, 2);
  assert.equal(events[0].data.message, message);
  assert.equal(events[0].data.id, "guidance-1");
  assert.equal(events[1].data.message, environment);
  assert.equal(events[1].data.id, "guidance-2");
});

test("Codex keeps the running turn cancellable while app-server retries", async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-retry-state-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  let listener;
  const requests = [];
  const host = {
    async start() {},
    subscribe(_id, callback) { listener = callback; return () => { listener = null; }; },
    async request(method, params) {
      requests.push({ method, params });
      if (method === "thread/start") return { thread: { id: "thread" } };
      if (method === "turn/start") return { turn: { id: "native" } };
      if (method === "turn/interrupt") return {};
      throw new Error(`unexpected:${method}`);
    },
  };
  const runtime = await createCodexRuntime({ host, cwd: root, taskRoot: root, projectRoot: root, modelId: "deepseek-flash" });
  const events = [];
  runtime.subscribe(event => events.push(event));
  let settled = false;
  const prompt = runtime.prompt("看图");
  prompt.then(() => { settled = true; }, () => { settled = true; });
  await new Promise(resolve => setImmediate(resolve));
  listener("error", { turnId: "native", willRetry: true, error: { message: "private upstream error" } });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(settled, false);
  assert.equal(runtime.turnID, "native");
  assert.deepEqual(events, []);
  await runtime.abort();
  assert.deepEqual(requests.at(-1), { method: "turn/interrupt", params: { threadId: "thread", turnId: "native" } });
  listener("turn/completed", { turn: { id: "native", status: "interrupted" } });
  await prompt;
  assert.equal(events.at(-1).data.code, "aborted");
  assert.equal(runtime.turnID, "");
});

for (const accepted of [true, false]) test(`Codex reports native acceptance before a failure: accepted=${accepted}`, async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-accepted-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  let listener;
  const host = {
    async start() {},
    subscribe(_id, callback) { listener = callback; return () => { listener = null; }; },
    async request(method) {
      if (method === "thread/start") return { thread: { id: "thread" } };
      if (method === "turn/start") {
        if (!accepted) throw new Error("rejected before accepting input");
        queueMicrotask(() => listener?.("error", { turnId: "native", willRetry: false }));
        return { turn: { id: "native" } };
      }
      throw new Error(`unexpected:${method}`);
    },
  };
  const runtime = await createCodexRuntime({ host, cwd: root, taskRoot: root, projectRoot: root, modelId: "deepseek-flash" });
  const received = [];
  await assert.rejects(runtime.prompt("看图", [], id => received.push(id)));
  assert.deepEqual(received, accepted ? ["native"] : []);
  assert.equal(runtime.turnID, "");
});

test("Codex rollout recovery does not treat interruption controls as user input or guidance", () => {
  const turnId = "turn-after-abort";
  const metadata = { turn_id: turnId };
  const events = codexRolloutProcessEvents([
    { timestamp: "2026-08-08T11:25:50.712Z", type: "response_item", payload: { type: "message", role: "user", content: [{ type: "input_text", text: abortedControl }], internal_chat_message_metadata_passthrough: metadata } },
    { timestamp: "2026-08-08T11:25:51.000Z", type: "response_item", payload: { type: "message", role: "user", content: [{ type: "input_text", text: "继续执行" }], internal_chat_message_metadata_passthrough: metadata } },
    { timestamp: "2026-08-08T11:25:52.000Z", type: "response_item", payload: { type: "reasoning", summary: [{ type: "summary_text", text: "继续" }], internal_chat_message_metadata_passthrough: metadata } },
  ]).get(turnId);

  assert.deepEqual(events.map((event) => event.type), ["thinking_start", "thinking_delta", "thinking_end"]);
  assert.doesNotMatch(JSON.stringify(events), /turn_aborted/);
});

test("Codex rollout recovery preserves structured artifact events", () => {
  const turnId = "turn-artifact"; const task = "a".repeat(32); const chart = "b".repeat(32);
  const output = JSON.stringify({ artifacts: [{ version: 1, kind: "interactive-chart", url: `/api/v1/tasks/${task}/charts/${chart}`, title: "趋势" }] });
  const metadata = { turn_id: turnId };
  const events = codexRolloutProcessEvents([
    { type: "response_item", payload: { type: "function_call", call_id: "call-1", name: "exec_command", arguments: JSON.stringify({ cmd: "flint-chart render" }), internal_chat_message_metadata_passthrough: metadata } },
    { type: "response_item", payload: { type: "function_call_output", call_id: "call-1", output: `Process exited with code 0\nOutput:\n${output}\n`, internal_chat_message_metadata_passthrough: metadata } },
  ]).get(turnId);
  assert.deepEqual(events.map((event) => event.type), ["tool_start", "tool_end", "artifact"]);
});

test("Codex rollout recovery preserves DeepSeek hosted web search", () => {
  const turnId = "turn-search";
  const events = codexRolloutProcessEvents([{
    type: "response_item",
    payload: { type: "web_search_call", id: "ws_1", status: "completed", internal_chat_message_metadata_passthrough: { turn_id: turnId } },
  }]).get(turnId);
  assert.deepEqual(events, [
    { type: "tool_start", data: { id: "ws_1", name: "web_search", summary: "联网搜索" } },
    { type: "tool_end", data: { id: "ws_1", name: "web_search", summary: "联网搜索", output: "", truncated: false, state: "completed" } },
  ]);
});

test("Runtime builds mutually exclusive pinned Pi and Codex engine images", async (t) => {
  for (const name of ["Dockerfile", "Dockerfile.local"]) {
    let source;
    try { source = await readFile(new URL(`../${name}`, import.meta.url), "utf8"); }
    catch (error) { if (error?.code === "ENOENT") return t.skip("source-level packaging assertions run before image build"); throw error; }
    assert.match(source, /ARG PI_VERSION=0\.84\.0/);
    assert.match(source, /ARG CODEX_VERSION=0\.172\.0/);
    assert.match(source, /ARG RUNTIME_ENGINE=pi/);
    assert.match(source, /FROM runtime-common AS runtime-pi/);
    assert.match(source, /FROM runtime-common AS runtime-codex-agent/);
    assert.match(source, /FROM runtime-codex-agent AS runtime-codex/);
    assert.match(source, /FROM runtime-\$\{RUNTIME_ENGINE\} AS runtime-engine/);
    assert.match(source, /npm install -g "@earendil-works\/pi-coding-agent@\$PI_VERSION"/);
    assert.match(source, /npm install -g "@openai\/codex@\$CODEX_VERSION"/);
    assert.doesNotMatch(source, /npm install -g "@earendil-works\/pi-coding-agent@\$PI_VERSION" "@openai\/codex@\$CODEX_VERSION"/);
    assert.match(source, /@openai\/codex@\$CODEX_VERSION/);
    assert.match(source, /require\("\/usr\/local\/lib\/node_modules\/@openai\/codex\/package\.json"\)\.version/);
    assert.match(source, /npm cache clean --force/);
    assert.doesNotMatch(source, /codex --version/);
    assert.doesNotMatch(source, /npm root -g/);
    assert.match(source, /CLIPBOARD_PACKAGE=clipboard-linux-x64-gnu/);
    assert.match(source, /find "\$PI_ROOT" -type f -name '\*\.map' -delete/);
    assert.match(source, /rm -rf "\$PI_ROOT\/docs" "\$PI_ROOT\/examples"/);
    assert.match(source, /rm -rf \.\/node_modules\/dingtalk-workspace-cli\/assets/);
    assert.match(source, /COPY runtime\/bridge\.mjs runtime\/turn-diagnostics\.mjs runtime\/runtime-health-diagnostics\.mjs runtime\/tool-execution-barrier\.mjs runtime\/structured-log\.mjs runtime\/telemetry\.mjs runtime\/turn-runs\.mjs /);
    assert.doesNotMatch(source, /runtime\/skill-policy\.mjs/);
    assert.match(source, /runtime\/codex-models\.json/);
    assert.match(source, /COPY [^\n]*runtime\/restore-check\.mjs [^\n]*runtime\/empty-workspace-initialization\.mjs \/opt\/tugantry\/runtime\//);
    assert.match(source, /runtime\/litellm-responses-normalizer\.mjs/);
    assert.match(source, /runtime\/model-request-body\.mjs/);
    assert.doesNotMatch(source, /runtime\/deepseek-web-search/);
  }
});

test("Codex Runtime does not load the Pi-only hosted search adapter", async () => {
  const source = await readFile(new URL("../codex-runtime.mjs", import.meta.url), "utf8");
  assert.doesNotMatch(source, /from "\.\/deepseek-web-search-policy\.mjs"/);
  assert.doesNotMatch(source, /from "\.\/deepseek-web-search-tool\.mjs"/);
});

test("Runtime Supervisor routes Codex through the authenticated model-aware LiteLLM router", async () => {
  const source = await readFile(new URL("../bridge.mjs", import.meta.url), "utf8");
  assert.match(source, /new LiteLLMResponsesNormalizer/);
  assert.match(source, /modelAPIKey: codexResponsesNormalizer \? codexRouterClientKey : codexModelAPIKey/);
  assert.match(source, /baseURL: codexBaseURL/);
  assert.match(source, /await tenant\.codexHost\.start\(\)/);
});

test("Codex config pins LiteLLM and excludes every model key from tool subprocesses", () => {
  const config = codexConfig("deepseek-flash", "http://127.0.0.1:4000/v1");
  assert.match(config, /model = "deepseek-flash"/);
  assert.match(config, /model_catalog_json = "\/opt\/tugantry\/runtime\/codex-models\.json"/);
  assert.match(config, /model_context_window = 256000/);
  assert.match(config, /model_auto_compact_token_limit = 220000/);
  assert.doesNotMatch(config, /model_supports_reasoning_summaries/);
  assert.match(config, /sandbox_mode = "danger-full-access"/);
  assert.match(config, /web_search = "disabled"/);
  assert.match(codexConfig("kimi-k3", "http:\/\/127.0.0.1:4000\/v1"), /web_search = "disabled"/);
  assert.match(config, /base_url = "http:\/\/127\.0\.0\.1:4000\/v1"/);
  assert.match(config, /wire_api = "responses"/);
  assert.match(config, /model_provider = "litellm"/);
  assert.match(config, /\[model_providers\.litellm\]/);
  assert.match(config, /env_key = "TUGANTRY_LITELLM_CODEX_API_KEY"/);
  assert.match(config, /exclude = \["TUGANTRY_MODEL_API_KEY", "TUGANTRY_DEEPSEEK_API_KEY", "TUGANTRY_LITELLM_API_KEY", "TUGANTRY_LITELLM_CODEX_API_KEY", "BRIDGE_TOKEN", "ALL_PROXY", "all_proxy"\]/);
  assert.equal(CODEX_VERSION, "0.172.0");
  assert.equal(CODEX_MODEL_CATALOG_PATH, "/opt/tugantry/runtime/codex-models.json");
});

test("native OpenAI Codex uses ChatGPT auth and strips proxy credentials from shell", () => {
  const config = codexConfig("gpt-5.6-sol", "", "openai");
  assert.match(config, /model_provider = "openai"/);
  assert.match(config, /forced_login_method = "chatgpt"/);
  assert.match(config, /cli_auth_credentials_store = "file"/);
  assert.match(config, /exclude = \["HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "TUGANTRY_OPENAI_PROXY_USERNAME", "TUGANTRY_OPENAI_PROXY_PASSWORD"/);
  assert.doesNotMatch(config, /model_catalog_json/);
  assert.equal(platformSkillPaths("openai", "gpt-5.6-sol").includes("/opt/tugantry/pi/skills/qichacha"), true);
  assert.equal(platformSkillPaths("openai", "gpt-5.6-sol").includes("/opt/tugantry/pi/skills/markitdown"), true);
  for (const skill of ["dws", "wecom-cli", "bind-dingtalk-group"]) {
    assert.equal(platformSkillPaths("openai", "gpt-5.6-sol").includes(`/opt/tugantry/pi/skills/${skill}`), false);
  }
  assert.deepEqual(reasoningForModel("gpt-5.6-sol", "high"), { effort: "high", summary: "detailed" });
});

test("Codex app-server exposes native ChatGPT device authorization", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-openai-auth-"));
  const codeHome = join(root, "home", ".codex-openai-tugantry");
  await mkdir(join(codeHome, "shell_snapshots"), { recursive: true });
  await writeFile(join(codeHome, "shell_snapshots", "old.sh"), "export HTTPS_PROXY=old-proxy-credential");
  await writeFile(join(codeHome, "auth.json"), "retained-auth");
  const spawnFn = (_command, _args, options) => {
    assert.equal(existsSync(join(codeHome, "shell_snapshots")), false);
    const child = new EventEmitter(); child.stdin = new PassThrough(); child.stdout = new PassThrough(); child.stderr = new PassThrough(); child.kill = () => child.emit("close", 0);
    let pending = "";
    child.stdin.on("data", (chunk) => {
      pending += chunk;
      for (;;) {
        const index = pending.indexOf("\n"); if (index < 0) break;
        const message = JSON.parse(pending.slice(0, index)); pending = pending.slice(index + 1);
        if (!message.id) continue;
        if (message.method === "initialize") child.stdout.write(`${JSON.stringify({ id: message.id, result: {} })}\n`);
        if (message.method === "account/read") child.stdout.write(`${JSON.stringify({ id: message.id, result: { account: null } })}\n`);
        if (message.method === "account/login/start") child.stdout.write(`${JSON.stringify({ id: message.id, result: { loginId: "login-1", verificationUrl: "https://auth.openai.com/device", userCode: "ABCD-EFGH" } })}\n`);
      }
    });
    assert.match(options.env.HTTPS_PROXY, /^http:\/\/127\.0\.0\.1:\d+$/);
    assert.equal(JSON.stringify(options.env).includes("employee:secret@"), false);
    assert.equal(options.env.TUGANTRY_OPENAI_PROXY_PASSWORD, undefined);
    assert.equal(options.env.NO_PROXY, undefined);
    return child;
  };
  const host = new CodexAppServer({ stateRoot: join(root, "state"), homeRoot: join(root, "home"), homeName: ".codex-openai-tugantry", modelId: "gpt-5.6-sol", provider: "openai", proxyURL: "http://proxy.example:7890", proxyUsername: "employee", proxyPassword: "secret", spawnFn });
  const login = await host.startDeviceLogin();
  assert.equal(await readFile(join(codeHome, "auth.json"), "utf8"), "retained-auth");
  assert.deepEqual(login, { state: "pending", loginId: "login-1", verificationUri: "https://auth.openai.com/device", userCode: "ABCD-EFGH" });
  assert.equal((await host.account()).state, "pending");
  await host.stop();
});

test("Codex model catalog pins reviewed DeepSeek V4 Flash capabilities", async () => {
  const catalog = JSON.parse(await readFile(new URL("../codex-models.json", import.meta.url), "utf8"));
  assert.equal(catalog.models.length, 1);
  const model = catalog.models.find(model => model.slug === "deepseek-flash");
  assert.equal(model.slug, "deepseek-flash");
  assert.equal(model.minimal_client_version, "0.144.0");
  assert.equal(model.context_window, 256000);
  assert.equal(model.max_context_window, 256000);
  assert.equal(model.auto_compact_token_limit, 220000);
  assert.equal(model.apply_patch_tool_type, "freeform");
  assert.equal(model.shell_type, "shell_command");
  assert.equal(model.supports_parallel_tool_calls, true);
  assert.equal(model.supports_reasoning_summaries, true);
  assert.equal(model.supports_search_tool, false);
  assert.equal(model.default_reasoning_level, "high");
  assert.deepEqual(model.supported_reasoning_levels.map(({ effort }) => effort), ["low", "high", "max"]);
  assert.match(model.base_instructions, /You are Codex/);
  assert.match(model.model_messages.instructions_template, /You are Codex/);
});

test("Codex thread config disables employee and model-ineligible skills", () => {
  assert.deepEqual(codexSkillConfig("deepseek-flash", ["markitdown"]), {
    web_search: "disabled",
    skills: {
      config: [
        {
          path: "/opt/tugantry/pi/skills/niuflux/SKILL.md",
          enabled: false,
        },
        {
          path: "/opt/tugantry/pi/skills/markitdown/SKILL.md",
          enabled: false,
        },
      ],
    },
  });
  assert.deepEqual(codexSkillConfig("deepseek-flash", [], {
    taskID: "a".repeat(32),
    projectID: "b".repeat(32),
    projectRoot: "/workspace/projects/abcd",
  }).shell_environment_policy, {
    set: {
      TUGANTRY_TASK_ID: "a".repeat(32),
      TUGANTRY_PROJECT_ID: "b".repeat(32),
      TUGANTRY_PROJECT_ROOT: "/workspace/projects/abcd",
      TUGANTRY_DREAMINA_OUTPUT_ROOT: "/workspace/projects/abcd/generated/dreamina",
      TUGANTRY_MINIMAX_OUTPUT_ROOT: "/workspace/projects/abcd/generated/minimax",
      TUGANTRY_HUNYUAN_3D_OUTPUT_ROOT: "/workspace/projects/abcd/generated/hunyuan-3d",
    },
  });
  const openAIConfig = codexSkillConfig("gpt-5.6-sol", [], { provider: "openai" });
  for (const skill of ["dws", "wecom-cli", "bind-dingtalk-group"]) {
    assert.equal(openAIConfig.skills.config.some((entry) => entry.path === `/opt/tugantry/pi/skills/${skill}/SKILL.md` && entry.enabled === false), true);
  }
  assert.equal(openAIConfig.skills.config.some((entry) => entry.path === "/opt/tugantry/pi/skills/markitdown/SKILL.md"), false);
});

test("Codex accepts valid HTTP/HTTPS LiteLLM endpoints without embedded credentials or query strings", () => {
  assert.equal(isApprovedResponsesURL("http://127.0.0.1:4000/v1"), true);
  assert.equal(isApprovedResponsesURL("http://localhost:4000/v1"), true);
  assert.equal(isApprovedResponsesURL("https://litellm.example/v1"), true);
  assert.equal(isApprovedResponsesURL("http://adapter.default.svc/v1"), true);
  assert.equal(isApprovedResponsesURL("https://litellm.example/v1?target=other"), false);
  assert.equal(isApprovedResponsesURL("https://user:pass@litellm.example/v1"), false);
});

test("Codex history does not start app-server when a task has no Codex locator", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-empty-codex-history-"));
  try {
    const turns = await readCodexTaskHistory({
      async readHistory() { assert.fail("empty history must not start app-server"); },
    }, root);
    assert.deepEqual(turns, []);
  } finally { await rm(root, { recursive: true, force: true }); }
});

test("Codex history remains readable without refreshing expired model authorization", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-history-"));
  try {
    await writeFile(join(root, "codex-thread-id"), "12345678-1234-1234-1234-123456789abc\n");
    const turns = await readCodexTaskHistory({
      async account() { assert.fail("local history must not refresh model credentials"); },
      async readHistory(threadID) {
        assert.equal(threadID, "12345678-1234-1234-1234-123456789abc");
        return [{ id: "turn-1" }];
      },
    }, root);
    assert.deepEqual(turns, [{ id: "turn-1" }]);
  } finally { await rm(root, { recursive: true, force: true }); }
});

test("Codex exposes platform skills to the fixed DeepSeek model", () => {
  const deepSeek = buildCodexInstructions("deepseek-flash", [], new Date("2026-08-09T00:00:00Z"));
  assert.match(deepSeek, /qichacha/);
  assert.match(deepSeek, /zhihu/);
  assert.match(deepSeek, /scm-git/);
  assert.match(deepSeek, /bind-dingtalk-group/);
  assert.match(deepSeek, /Current date in Asia\/Shanghai is 2026-08-09/);
  assert.doesNotMatch(deepSeek, /BI capabilities are explicit-invocation only/);
  assert.doesNotMatch(deepSeek, /finalize_current_task_dingtalk_group_binding/);
  assert.doesNotMatch(deepSeek, /flint-chart Skill/);
  assert.doesNotMatch(deepSeek, /office-python/);
  assert.match(deepSeek, /Follow each loaded Skill's risk classification and confirmation contract/);
  assert.match(deepSeek, /do not invent an extra confirmation requirement/);
  assert.match(deepSeek, /ordinary chat message grants authorization but never executes a prepared operation automatically/);
  assert.match(deepSeek, /tugantry-confirm confirm --confirmation-key/);
  assert.match(deepSeek, /only after that command returns a successful result/);
  assert.match(deepSeek, /corresponding tool call completed successfully in the current Turn/);
  assert.match(deepSeek, /project-files publish/);
  assert.match(deepSeek, /Never expose `\/workspace` paths/);
  assert.doesNotMatch(deepSeek, /服务端联网搜索/);
  assert.throws(() => buildCodexInstructions("glm-5.2"), /unsupported_model_id/);
  assert.throws(() => buildCodexInstructions("kimi-k3"), /unsupported_model_id/);
  const employeeFiltered = buildCodexInstructions("deepseek-flash", ["dws", "zhihu"]);
  assert.match(employeeFiltered, /employee disabled these platform skills: dws, zhihu/i);
  assert.match(employeeFiltered, /Do not read or invoke them/);
});

test("Codex synchronizes the Job model and supported reasoning once after Worker load", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-task-"));
  const requests = [];
  let listener;
  const host = {
    async start() {},
    subscribe(_threadID, value) { listener = value; return () => { listener = null; }; },
    async request(method, params) {
      requests.push({ method, params });
      if (method === "thread/start") return { thread: { id: "thread-deepseek" } };
      if (method === "turn/start") {
        queueMicrotask(() => listener?.("turn/completed", { turn: { id: "turn-deepseek" } }));
        return { turn: { id: "turn-deepseek" } };
      }
      throw new Error(`unexpected:${method}`);
    },
  };
  const runtime = await createCodexRuntime({
    host,
    cwd: join(root, "worktree"),
    taskRoot: join(root, "task"),
    modelId: "deepseek-flash",
    projectRoot: join(root, "project"),
  });
  await runtime.prompt("hello", [{ path: join(root, "uploads", "image.png") }]);
  await runtime.prompt("continue");
  const turns = requests.filter((value) => value.method === "turn/start");
  assert.equal(turns[0]?.params.model, "deepseek-flash");
  assert.equal(turns[0]?.params.effort, "high");
  assert.equal(turns[0]?.params.summary, "auto");
  assert.deepEqual(turns[0]?.params.input, [
    { type: "localImage", path: join(root, "uploads", "image.png") },
    { type: "text", text: "hello" },
  ]);
  assert.equal(Object.hasOwn(turns[1]?.params || {}, "model"), false);
  assert.equal(Object.hasOwn(turns[1]?.params || {}, "effort"), false);
  assert.equal(Object.hasOwn(turns[1]?.params || {}, "summary"), false);
});

test("Codex steers an in-flight Turn without starting a second Turn", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-steer-"));
  const requests = [];
  let listener;
  let releaseTurn;
  const host = {
    async start() {},
    subscribe(_threadID, value) { listener = value; return () => { listener = null; }; },
    async request(method, params) {
      requests.push({ method, params });
      if (method === "thread/start") return { thread: { id: "thread-steer" } };
      if (method === "turn/start") {
        releaseTurn = () => listener?.("turn/completed", { turn: { id: "turn-steer", status: "completed" } });
        return { turn: { id: "turn-steer" } };
      }
      if (method === "turn/steer") return { turnId: "turn-steer" };
      throw new Error(`unexpected:${method}`);
    },
  };
  const runtime = await createCodexRuntime({
    host,
    cwd: join(root, "worktree"),
    taskRoot: join(root, "task"),
    modelId: "deepseek-flash",
    projectRoot: join(root, "project"),
  });
  const prompt = runtime.prompt("original");
  while (!releaseTurn) await new Promise((resolve) => setImmediate(resolve));
  await new Promise((resolve) => setImmediate(resolve));
  await runtime.steer("new direction", [{ path: join(root, "uploads", "guide.png") }]);
  releaseTurn();
  await prompt;
  const steer = requests.find((value) => value.method === "turn/steer");
  assert.equal(requests.filter((value) => value.method === "turn/start").length, 1);
  assert.equal(steer.params.threadId, "thread-steer");
  assert.equal(steer.params.expectedTurnId, "turn-steer");
  assert.deepEqual(steer.params.input, [
    { type: "localImage", path: join(root, "uploads", "guide.png") },
    { type: "text", text: "new direction" },
  ]);
});

test("Codex read-back repairs command output by tool ID when Turn IDs do not align", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-output-readback-"));
  let listener;
  let readCount = 0;
  const events = [];
  const host = {
    async start() {},
    subscribe(_threadID, value) { listener = value; return () => { listener = null; }; },
    async request(method) {
      if (method === "thread/start") return { thread: { id: "thread-output" } };
      if (method === "turn/start") {
        queueMicrotask(() => {
          listener?.("item/started", { item: { id: "cmd-output", type: "commandExecution", command: "ticks" } });
          listener?.("item/commandExecution/outputDelta", { itemId: "cmd-output", delta: "tick-2\n" });
          listener?.("item/completed", { item: { id: "cmd-output", type: "commandExecution", command: "ticks", status: "completed", aggregatedOutput: "tick-2\n" } });
          listener?.("turn/completed", { turn: { status: "completed" } });
        });
        return { turn: { id: "turn-output" } };
      }
      if (method === "thread/read") {
        readCount++;
        return { thread: { turns: [{
        id: "transport-turn-output", status: "completed", items: [{
          id: "cmd-output", type: "commandExecution", command: "ticks", status: "completed",
          aggregatedOutput: readCount === 1 ? "tick-2\n" : "tick-1\ntick-2\n",
        }],
      }] } };
      }
      throw new Error(`unexpected:${method}`);
    },
  };
  const runtime = await createCodexRuntime({
    host,
    cwd: join(root, "worktree"),
    taskRoot: join(root, "task"),
    modelId: "deepseek-flash",
    projectRoot: join(root, "project"),
  });
  runtime.subscribe((event) => events.push(event));
  await runtime.prompt("run ticks");
  assert.equal(readCount, 2);
  assert.deepEqual(events.slice(-2), [
    { type: "tool_end", data: { id: "cmd-output", name: "bash", summary: "ticks", output: "tick-1\ntick-2\n", truncated: false, state: "completed" } },
    { type: "done", data: { reason: "complete" } },
  ]);
});

test("Codex read-back reuses complete rollout output before publishing Turn completion", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-output-rollout-"));
  let listener;
  let rolloutReads = 0;
  const events = [];
  const host = {
    async start() {},
    subscribe(_threadID, value) { listener = value; return () => { listener = null; }; },
    async readProcessEvents() {
      rolloutReads++;
      return new Map([["rollout-turn", [
        { type: "tool_start", data: { id: "cmd-rollout", name: "bash", summary: "ticks" } },
        { type: "tool_end", data: { id: "cmd-rollout", name: "bash", summary: "ticks", output: rolloutReads === 1 ? "tick-2\n" : "tick-1\ntick-2\n", state: "completed" } },
      ]]]);
    },
    async request(method) {
      if (method === "thread/start") return { thread: { id: "thread-rollout" } };
      if (method === "turn/start") {
        queueMicrotask(() => {
          listener?.("item/started", { item: { id: "cmd-rollout", type: "commandExecution", command: "ticks" } });
          listener?.("item/commandExecution/outputDelta", { itemId: "cmd-rollout", delta: "tick-2\n" });
          listener?.("item/completed", { item: { id: "cmd-rollout", type: "commandExecution", command: "ticks", status: "completed", aggregatedOutput: "tick-2\n" } });
          listener?.("turn/completed", { turn: { status: "completed" } });
        });
        return { turn: { id: "turn-rollout" } };
      }
      if (method === "thread/read") return { thread: { turns: [] } };
      throw new Error(`unexpected:${method}`);
    },
  };
  const runtime = await createCodexRuntime({
    host,
    cwd: join(root, "worktree"),
    taskRoot: join(root, "task"),
    modelId: "deepseek-flash",
    projectRoot: join(root, "project"),
  });
  runtime.subscribe((event) => events.push(event));
  await runtime.prompt("run ticks");
  assert.equal(rolloutReads, 2);
  assert.deepEqual(events.slice(-2), [
    { type: "tool_end", data: { id: "cmd-rollout", name: "bash", summary: "ticks", output: "tick-1\ntick-2\n", truncated: false, state: "completed" } },
    { type: "done", data: { reason: "complete" } },
  ]);
});

test("Codex forks a still-loaded thread when task model overrides are ignored", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-model-switch-"));
  const taskRoot = join(root, "task");
  await mkdir(taskRoot, { recursive: true });
  await writeFile(join(taskRoot, "codex-thread-id"), "thread-kimi\n");
  const requests = [];
  let listener;
  const host = {
    async start() {},
    subscribe(threadID, value) {
      assert.equal(threadID, "thread-deepseek-fork");
      listener = value;
      return () => { listener = null; };
    },
    async request(method, params) {
      requests.push({ method, params });
      if (method === "thread/resume") return { thread: { id: "thread-kimi" }, model: "kimi-k3" };
      if (method === "thread/fork") return { thread: { id: "thread-deepseek-fork" }, model: "deepseek-flash" };
      if (method === "turn/start") {
        queueMicrotask(() => listener?.("turn/completed", { turn: { id: "turn-deepseek" } }));
        return { turn: { id: "turn-deepseek" } };
      }
      throw new Error(`unexpected:${method}`);
    },
  };
  const runtime = await createCodexRuntime({
    host,
    cwd: join(root, "worktree"),
    taskRoot,
    modelId: "deepseek-flash",
    projectRoot: join(root, "project"),
  });
  await runtime.prompt("continue after switching model");

  assert.deepEqual(requests.slice(0, 2).map(({ method }) => method), ["thread/resume", "thread/fork"]);
  assert.equal(requests[1].params.threadId, "thread-kimi");
  assert.equal(requests[1].params.model, "deepseek-flash");
  assert.equal(await readFile(join(taskRoot, "codex-thread-id"), "utf8"), "thread-deepseek-fork\n");
  assert.equal(requests[2].params.threadId, "thread-deepseek-fork");
});

test("Codex forks an existing thread when the effective platform Skill set changes", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-skill-refresh-"));
  const taskRoot = join(root, "task");
  await mkdir(taskRoot, { recursive: true });
  await writeFile(join(taskRoot, "codex-thread-id"), "thread-before-skill-update\n");
  await writeFile(join(taskRoot, "codex-skill-fingerprint"), "stale-skill-set\n");
  const requests = [];
  const host = {
    async start() {},
    async request(method, params) {
      requests.push({ method, params });
      if (method === "thread/resume") return { thread: { id: "thread-before-skill-update" }, model: "deepseek-flash" };
      if (method === "thread/fork") return { thread: { id: "thread-after-skill-update" }, model: "deepseek-flash" };
      throw new Error(`unexpected:${method}`);
    },
  };

  await createCodexRuntime({ host, cwd: join(root, "worktree"), taskRoot, modelId: "deepseek-flash", projectRoot: join(root, "project") });

  assert.deepEqual(requests.map(({ method }) => method), ["thread/resume", "thread/fork"]);
  assert.equal(requests[1].params.threadId, "thread-before-skill-update");
  assert.equal(await readFile(join(taskRoot, "codex-thread-id"), "utf8"), "thread-after-skill-update\n");
  assert.equal(await readFile(join(taskRoot, "codex-skill-fingerprint"), "utf8"), `${codexSkillFingerprint("deepseek-flash")}\n`);
});

test("Codex resumes without forking when the effective platform Skill set is unchanged", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-skill-stable-"));
  const taskRoot = join(root, "task");
  await mkdir(taskRoot, { recursive: true });
  await writeFile(join(taskRoot, "codex-thread-id"), "thread-current-skills\n");
  await writeFile(join(taskRoot, "codex-skill-fingerprint"), `${codexSkillFingerprint("deepseek-flash")}\n`);
  const requests = [];
  const host = {
    async start() {},
    async request(method, params) {
      requests.push({ method, params });
      if (method === "thread/resume") return { thread: { id: "thread-current-skills" }, model: "deepseek-flash" };
      throw new Error(`unexpected:${method}`);
    },
  };

  await createCodexRuntime({ host, cwd: join(root, "worktree"), taskRoot, modelId: "deepseek-flash", projectRoot: join(root, "project") });

  assert.deepEqual(requests.map(({ method }) => method), ["thread/resume"]);
  assert.notEqual(codexSkillFingerprint("deepseek-flash"), codexSkillFingerprint("deepseek-flash", ["qichacha"]));
});

test("Codex Skill fingerprint includes reviewed Skill instructions", () => {
  const skillContent = (path) => {
    const id = path.split("/").pop();
    const installed = join(path, "SKILL.md");
    const source = new URL(`../skills/${id}/SKILL.md`, import.meta.url);
    if (existsSync(installed)) return readFileSync(installed);
    return existsSync(source) ? readFileSync(source) : Buffer.from(`missing:${id}`);
  };
  const skillPaths = platformSkillPaths("litellm", "deepseek-flash");
  const weComPath = skillPaths.find((path) => path.endsWith("/wecom-cli"));
  const expectedWeComContent = skillContent(weComPath);
  const expectedWeComHash = createHash("sha256").update(expectedWeComContent).digest("hex");
  const enabledSkills = skillPaths
    .map((path) => ({
      id: path.split("/").pop(),
      contentHash: createHash("sha256").update(skillContent(path)).digest("hex"),
    }))
    .sort((left, right) => left.id.localeCompare(right.id));
  const expected = createHash("sha256").update(JSON.stringify({ version: 3, platformInstructions: "project-file-artifacts-v5", enabledSkills })).digest("hex");

  assert.equal(enabledSkills.find((skill) => skill.id === "wecom-cli")?.contentHash, expectedWeComHash);
  assert.equal(codexSkillFingerprint("deepseek-flash"), expected);
});

test("Codex uses reviewed reasoning settings per LiteLLM model", () => {
  assert.deepEqual(reasoningForModel("deepseek-flash"), { effort: "high", summary: "auto" });
  assert.deepEqual(reasoningForModel("deepseek-flash", "low"), { effort: "low", summary: "auto" });
  assert.deepEqual(reasoningForModel("deepseek-flash", "max"), { effort: "max", summary: "auto" });
  assert.equal(reasoningForModel("glm-5.2"), null);
  assert.equal(reasoningForModel("kimi-k3"), null);
});

test("Codex app-server performs the required initialize handshake over JSONL stdio", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-"));
  let child;
  const spawnFn = (_command, args, options) => {
    child = new EventEmitter();
    child.stdin = new PassThrough(); child.stdout = new PassThrough(); child.stderr = new PassThrough();
    child.kill = () => { child.emit("close", 0); };
    child.stdin.setEncoding("utf8");
    let pending = "";
    child.stdin.on("data", (chunk) => {
      pending += chunk;
      for (;;) {
        const index = pending.indexOf("\n"); if (index < 0) break;
        const message = JSON.parse(pending.slice(0, index)); pending = pending.slice(index + 1);
        if (message.method === "initialize") child.stdout.write(`${JSON.stringify({ id: message.id, result: { userAgent: "test" } })}\n`);
      }
    });
    assert.deepEqual(args, ["app-server", "--listen", "stdio://", "--strict-config"]);
    assert.equal(options.env.TUGANTRY_LITELLM_CODEX_API_KEY, "model-secret");
    return child;
  };
  const host = new CodexAppServer({ stateRoot: join(root, "state"), homeRoot: join(root, "home"), modelId: "deepseek-flash", modelAPIKey: "model-secret", baseURL: "http://127.0.0.1:4000/v1", spawnFn });
  await host.start();
  const config = await readFile(join(root, "home", ".codex-tugantry", "config.toml"), "utf8");
  assert.doesNotMatch(config, /model-secret/);
  await host.stop();
});

for (const stderrTelemetry of [undefined, false]) test(`Codex stderr telemetry opt-out: ${stderrTelemetry}`, async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-stderr-"));
  t.after(() => rm(root, {recursive:true, force:true}));
  let child;
  const spawnFn = () => {
    child = new EventEmitter();
    child.stdin = new PassThrough(); child.stdout = new PassThrough(); child.stderr = new PassThrough();
    child.kill = () => child.emit('close', 0);
    child.stdin.on('data', chunk => {
      for (const line of chunk.toString().trim().split('\n')) {
        const message = JSON.parse(line);
        if (message.method === 'initialize') child.stdout.write(JSON.stringify({id:message.id,result:{}})+'\n');
      }
    });
    return child;
  };
  const host = new CodexAppServer({stateRoot:join(root,'state'),homeRoot:join(root,'home'),modelId:'deepseek-flash',baseURL:'http://127.0.0.1:4000/v1',spawnFn,stderrTelemetry});
  await host.start();
  const writes=[];
  const mocked=t.mock.method(process.stderr,'write', chunk => { writes.push(String(chunk)); return true; });
  child.stderr.write('private upstream content');
  mocked.mock.restore();
  if (stderrTelemetry === false) assert.deepEqual(writes,[]);
  else { assert.equal(writes.length,1); assert.equal(JSON.parse(writes[0]).event,'codex_app_server_stderr'); assert.doesNotMatch(writes[0],/private upstream content/); }
  await host.stop();
});

test("Codex disables shell snapshots for both model providers", () => {
  for (const provider of ["openai", "litellm"]) {
    const config = codexConfig("gpt-5.6-sol", "https://litellm.example/v1", provider);
    assert.match(config, /shell_snapshot = false/);
    assert.match(config, /shell_snapshot_v2 = false/);
    assert.match(config, /"ALL_PROXY", "all_proxy"/);
  }
});

test('employee execution configuration keeps native shell settings', async () => {
  for (const provider of ['litellm', 'openai']) {
    const root = await mkdtemp(join(tmpdir(), 'codex-wait-config-'));
    const spawnFn = () => {
      const child = new EventEmitter(); child.stdin = new PassThrough(); child.stdout = new PassThrough(); child.stderr = new PassThrough();
      child.kill = () => child.emit('close', 0);
      let pending = '';
      child.stdin.on('data', b => { pending += b; while (pending.includes('\n')) {
        const i = pending.indexOf('\n'), m = JSON.parse(pending.slice(0, i)); pending = pending.slice(i + 1);
        if (m.method === 'initialize') child.stdout.write(JSON.stringify({id:m.id,result:{}})+'\n');
      } }); return child;
    };
    const host = new CodexAppServer({ stateRoot: join(root,'state'), homeRoot: join(root,'home'), modelId: provider === 'litellm' ? 'deepseek-flash' : 'gpt-5.6-sol', provider, modelAPIKey:'test', baseURL:'http://127.0.0.1:4000/v1', spawnFn });
    try {
      await host.start();
      const config = await readFile(join(root,'home','.codex-tugantry','config.toml'),'utf8');
      assert.doesNotMatch(config,/^unified_exec=false$/m);
      assert.doesNotMatch(config,/^(stream_idle_timeout_ms|request_max_retries|stream_max_retries)=/m);
    } finally { await host.stop(); await rm(root, {recursive: true, force: true}); }
  }
});

test("Codex app-server strips bridge and gateway secret environment variables at spawn", async () => {
  const root = await mkdtemp(join(tmpdir(), "codex-env-scrub-"));
  const keys = ["BRIDGE_TOKEN", "TUGANTRY_RUNTIME_BRIDGE_TOKEN", "TUGANTRY_LITELLM_API_KEY", "TUGANTRY_MODEL_API_KEY", "TUGANTRY_DEEPSEEK_API_KEY"];
  const prev = new Map(keys.map((k) => [k, process.env[k]]));
  for (const k of keys) process.env[k] = `secret-${k}`;
  let spawnedEnv = null;
  const spawnFn = (_cmd, _args, options) => {
    spawnedEnv = options?.env || {};
    const child = new EventEmitter(); child.stdin = new PassThrough(); child.stdout = new PassThrough(); child.stderr = new PassThrough();
    child.kill = () => child.emit("close", 0);
    let pending = "";
    child.stdin.on("data", b => {
      pending += b;
      while (pending.includes("\n")) {
        const i = pending.indexOf("\n"); const m = JSON.parse(pending.slice(0, i)); pending = pending.slice(i + 1);
        if (m.method === "initialize") child.stdout.write(JSON.stringify({ id: m.id, result: {} }) + "\n");
      }
    });
    return child;
  };
  const host = new CodexAppServer({ stateRoot: join(root, "state"), homeRoot: join(root, "home"), modelId: "deepseek-flash", modelAPIKey: "scoped-key", baseURL: "http://127.0.0.1:4000/v1", spawnFn });
  try {
    await host.start();
    for (const k of keys) assert.equal(spawnedEnv[k], undefined, `${k} must be scrubbed from codex app-server env`);
    assert.equal(spawnedEnv.TUGANTRY_LITELLM_CODEX_API_KEY, "scoped-key");
  } finally {
    await host.stop();
    for (const [k, v] of prev.entries()) {
      if (v === undefined) delete process.env[k];
      else process.env[k] = v;
    }
    await rm(root, { recursive: true, force: true });
  }
});
