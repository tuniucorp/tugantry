// Test-process preload only: no production switch and no real upstream traffic.
import { AgentSession, SessionManager } from "@earendil-works/pi-coding-agent";
import fs from "node:fs/promises";
import { syncBuiltinESMExports } from "node:module";
import { TurnRunRegistry } from "../../turn-runs.mjs";

const scenario = process.env.TUGANTRY_TEST_SCENARIO;
const privateMarker = "diagnostics-private-fixture-do-not-log";
if (scenario === "health_sync_pause") {
  const append = SessionManager.prototype.appendMessage;
  let stalled = false;
  SessionManager.prototype.appendMessage = function (message) {
    if (!stalled && message.role === "assistant") {
      stalled = true;
      Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 1100);
    }
    return append.call(this, message);
  };
}
if (scenario === "codex_attachment_failure") {
  const { CodexAppServer } = await import("../../codex-runtime.mjs");
  const threads = new Map();
  let threadNumber = 0, turnNumber = 0;
  CodexAppServer.prototype.start = async function () {};
  CodexAppServer.prototype.request = async function (method, params) {
    if (method === "thread/start" || method === "thread/fork") {
      const id = `fixture-thread-${++threadNumber}`;
      const source = threads.get(params.threadId)?.turns || [];
      const boundary = params.lastTurnId ? source.findIndex(turn => turn.id === params.lastTurnId) + 1 : source.length;
      const thread = { id, turns: method === "thread/fork" ? structuredClone(source.slice(0, boundary)) : [] };
      threads.set(id, thread);
      return { thread };
    }
    const thread = threads.get(params.threadId);
    if (!thread) throw new Error("fixture_unknown_thread");
    if (method === "thread/read" || method === "thread/resume") return { thread };
    if (method === "thread/turns/list") return { data: thread.turns.toReversed().slice(0, params.limit) };
    if (method === "turn/start") {
      const message = params.input.find(item => item.type === "text").text;
      if (message.startsWith("reject")) throw new Error("fixture_input_not_accepted");
      const failed = message.startsWith("fail");
      const turn = { id: `fixture-turn-${++turnNumber}`, startedAt: Date.now() / 1000, status: failed ? "failed" : "completed", items: [{ type: "userMessage", content: [{ type: "text", text: message }] }] };
      thread.turns.push(turn);
      setImmediate(() => {
        const emit = (name, value) => { for (const listener of [...(this.listeners.get(thread.id) || [])]) listener(name, value); };
        if (failed) emit("error", { threadId: thread.id, turnId: turn.id, willRetry: false, error: { message: privateMarker } });
        emit("turn/completed", { threadId: thread.id, turn });
      });
      return { turn };
    }
    throw new Error(`fixture_unexpected_codex_method:${method}`);
  };
}
if (scenario === "file_publication" && process.env.TUGANTRY_TEST_CODEX_BIN) {
  const { CodexAppServer } = await import("../../codex-runtime.mjs");
  const { spawn } = await import("node:child_process");
  const { fileURLToPath } = await import("node:url");
  const start = CodexAppServer.prototype.start;
  const catalog = fileURLToPath(new URL("../../codex-models.json", import.meta.url));
  CodexAppServer.prototype.start = function () {
    this.spawnFn = (_, args, options) => spawn(process.env.TUGANTRY_TEST_CODEX_BIN,
      ["-c", "model_catalog_json=" + JSON.stringify(catalog), ...args], options);
    return start.call(this);
  };
}
const originalPrompt = AgentSession.prototype.prompt;
AgentSession.prototype.prompt = async function (...args) {
  if (scenario === "continuation_before") throw new Error("Cannot continue from message role: assistant");
  if (scenario === "aborted_without_message") {
    this._emit({ type: "message_end", message: { role: "assistant", stopReason: "aborted", content: [] } });
    this._emit({ type: "agent_end", messages: [] });
    return;
  }
  const result = await originalPrompt.apply(this, args);
  if (scenario === "continuation_after") throw new Error("Cannot continue from message role: assistant");
  return result;
};

if (scenario === "event_buffer") {
  const open = TurnRunRegistry.prototype.open;
  TurnRunRegistry.prototype.open = async function (...args) {
    const result = await open.apply(this, args);
    result.run.maxEvents = 2;
    return result;
  };
}
if (scenario === "journal_late") {
  const append = fs.appendFile;
  fs.appendFile = async (...args) => {
    if (String(args[0]).includes("a".repeat(32)) && String(args[1]).includes('"terminal":true')) {
      await new Promise(resolve => setTimeout(resolve, 1000));
      throw Object.assign(new Error(privateMarker), { code: "ENOSPC" });
    }
    return append(...args);
  };
  syncBuiltinESMExports();
}
if (scenario === "logger_throw") {
  const write = process.stderr.write.bind(process.stderr);
  process.stderr.write = (...args) => {
    if (String(args[0]).includes('"diagnostic_version":1')) throw new Error(privateMarker);
    return write(...args);
  };
}
let attempts = 0;
const nativeFetch = globalThis.fetch;
const browserBackendURL = process.env.TUGANTRY_TASK_ADMIN_URL;
globalThis.fetch = async (input, init) => {
  const url = typeof input === "string" ? input : input.url || String(input);
  if (scenario === "browser_bridge" && url === browserBackendURL) return nativeFetch(input, init);
  if (url !== "https://litellm.example/v1/responses") throw new Error("fixture_network_forbidden");
  attempts++;
  const errors = {
    http_401: [401, "unauthorized"], http_429: [429, "too many requests"],
    context: [400, "maximum context length exceeded"], format: [400, "invalid request parameter"],
    upstream: [502, "bad gateway"], unknown: [400, "unrecognized failure"],
    logger_throw: [401, "unauthorized"],
  };
  const failure = errors[scenario] || (scenario === "retry_success" && attempts === 1 ? [503, "service unavailable"] : null);
  if (failure) {
    return new Response(JSON.stringify({ error: { message: `HTTP status: ${failure[0]} ${failure[1]} ${privateMarker}`, type: "fixture_error" } }), {
      status: failure[0], headers: { "content-type": "application/json", "retry-after": "0" },
    });
  }
  if (scenario === "delayed" || scenario === "browser_bridge") {
    if (scenario === "browser_bridge") await fs.writeFile(`${process.cwd()}/browser-model-ready`, "ready");
    const signal = init?.signal || input?.signal;
    await new Promise((resolve, reject) => {
      const cleanup = () => { clearTimeout(deadline); clearInterval(poll); signal?.removeEventListener("abort", aborted); };
      const aborted = () => { cleanup(); reject(new DOMException("fixture aborted", "AbortError")); };
      const deadline = setTimeout(() => { cleanup(); reject(new Error("fixture release timeout")); }, scenario === "browser_bridge" ? 30000 : 15000);
      const poll = setInterval(() => {
        fs.access(`${process.cwd()}/release-model`).then(() => { cleanup(); resolve(); }, () => {});
      }, 20);
      if (signal?.aborted) aborted(); else signal?.addEventListener("abort", aborted, { once: true });
    });
  }
  if (scenario === "file_publication" && attempts === 1) {
    const names = JSON.parse(init.body).tools.map(tool => tool.name);
    const name = ["bash", "shell_command", "exec_command"].find(tool => names.includes(tool));
    const item = { type: "function_call", id: "fc_newfile", call_id: "call_newfile", name,
      arguments: JSON.stringify({ [name === "exec_command" ? "cmd" : "command"]: process.env.TUGANTRY_TEST_PUBLICATION_COMMAND }), status: "completed" };
    const response = { id: "resp_newfile", model: "deepseek-flash", status: "completed", output: [item],
      usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } };
    const events = [
      { type: "response.created", response: { ...response, status: "in_progress", output: [] } },
      { type: "response.output_item.added", output_index: 0, item: { ...item, status: "in_progress", arguments: "" } },
      { type: "response.function_call_arguments.delta", item_id: item.id, output_index: 0, delta: item.arguments },
      { type: "response.output_item.done", output_index: 0, item },
      { type: "response.completed", response },
    ];
    return new Response(events.map(event => `data: ${JSON.stringify(event)}\n\n`).join(""), { headers: { "content-type": "text/event-stream" } });
  }
  const item = { type: "message", id: "msg_fixture", role: "assistant", status: "completed", content: [{ type: "output_text", text: "Fixture answer", annotations: [] }] };
  const response = { id: "resp_fixture", object: "response", status: "completed", model: "deepseek-flash", output: [item], usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2, input_tokens_details: { cached_tokens: 0 }, output_tokens_details: { reasoning_tokens: 0 } } };
  const events = [
    { type: "response.created", response: { ...response, status: "in_progress", output: [] } },
    { type: "response.output_item.added", output_index: 0, item: { ...item, status: "in_progress", content: [] } },
    { type: "response.content_part.added", item_id: item.id, output_index: 0, content_index: 0, part: { type: "output_text", text: "", annotations: [] } },
    { type: "response.output_text.delta", item_id: item.id, output_index: 0, content_index: 0, delta: "Fixture answer" },
    { type: "response.output_text.done", item_id: item.id, output_index: 0, content_index: 0, text: "Fixture answer" },
    { type: "response.content_part.done", item_id: item.id, output_index: 0, content_index: 0, part: item.content[0] },
    { type: "response.output_item.done", output_index: 0, item },
    { type: "response.completed", response },
  ];
  return new Response(events.map(event => `data: ${JSON.stringify(event)}\n\n`).join(""), { status: 200, headers: { "content-type": "text/event-stream" } });
};

if (scenario?.startsWith("scm_")) await import("./scm-continuation-preload.mjs");
