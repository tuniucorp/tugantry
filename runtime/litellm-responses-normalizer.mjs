import { createHash, timingSafeEqual } from "node:crypto";
import { createServer } from "node:http";
import { once } from "node:events";
import { readModelRequest, MAX_MODEL_REQUEST_BYTES } from "./model-request-body.mjs";
import { buildLiteLLMRoutingHeaders, firstHeaderValue, safeRoutingId } from "./litellm-routing-headers.mjs";

const MAX_RESPONSE_BYTES = 16 * 1024 * 1024;
const MAX_CONCURRENT_REQUESTS = 3;
const MAX_THREAD_TASK_ENTRIES = 512;
const UPSTREAM_IDLE_TIMEOUT_MS = 300_000;

export class LiteLLMResponsesNormalizer {
  constructor({ apiKey, clientAPIKey, models, upstreamBaseURL, fetchFn = fetch, idleTimeoutMs = UPSTREAM_IDLE_TIMEOUT_MS, observeResponse, normalizeReplay = true, serialTools = false, resolveSessionId = null }) {
    if (!isApprovedLiteLLMBaseURL(upstreamBaseURL)) throw new Error("codex_litellm_upstream_not_allowed");
    if (typeof apiKey !== "string" || apiKey.length < 8) throw new Error("codex_litellm_key_required");
    if (typeof clientAPIKey !== "string" || clientAPIKey.length < 24) throw new Error("codex_litellm_client_key_required");
    if (!Number.isSafeInteger(idleTimeoutMs) || idleTimeoutMs < 1 || idleTimeoutMs > 2_147_483_647) throw new Error("invalid_upstream_idle_timeout");
    this.observeResponse = observeResponse; this.normalizeReplay = normalizeReplay; this.serialTools = serialTools === true;
    this.resolveSessionId = typeof resolveSessionId === "function" ? resolveSessionId : null;
    this.threadTasks = new Map();
    this.apiKey = apiKey;
    this.clientAPIKey = clientAPIKey;
    this.models = [...models];
    this.upstreamURL = `${upstreamBaseURL.replace(/\/$/, "")}/responses`;
    this.fetchFn = fetchFn;
    this.idleTimeoutMs = idleTimeoutMs;
    this.activeRequests = new Set();
    this.server = null;
    this.starting = null;
    this.baseURL = "";
  }

  async start() {
    if (this.server) return this.baseURL;
    if (this.starting) return this.starting;
    this.starting = new Promise((resolve, reject) => {
      const server = createServer((req, res) => void this.#handle(req, res));
      server.once("error", reject);
      server.listen(0, "127.0.0.1", () => {
        server.removeListener("error", reject);
        this.server = server;
        this.baseURL = `http://127.0.0.1:${server.address().port}/v1`;
        resolve(this.baseURL);
      });
    });
    try { return await this.starting; }
    finally { this.starting = null; }
  }

  async stop() {
    const server = this.server;
    this.server = null;
    this.baseURL = "";
    for (const controller of this.activeRequests) controller.abort();
    if (server) await new Promise((resolve) => server.close(resolve));
  }

  registerThreadTask(threadId, taskId) {
    const safeThread = safeRoutingId(threadId);
    const safeTask = safeRoutingId(taskId);
    if (!safeThread || !safeTask) return;
    this.threadTasks.delete(safeThread);
    this.threadTasks.set(safeThread, safeTask);
    while (this.threadTasks.size > MAX_THREAD_TASK_ENTRIES) {
      const oldest = this.threadTasks.keys().next().value;
      if (oldest === undefined) break;
      this.threadTasks.delete(oldest);
    }
  }

  #resolveUpstreamSessionId(req, body) {
    const rawCandidate = firstHeaderValue(req.headers["x-litellm-session-id"])
      || firstHeaderValue(req.headers["session_id"])
      || firstHeaderValue(req.headers["conversation_id"])
      || (typeof body?.prompt_cache_key === "string" ? body.prompt_cache_key : "");
    const safeCandidate = safeRoutingId(rawCandidate);
    if (!safeCandidate) return "";
    const resolved = this.resolveSessionId ? safeRoutingId(this.resolveSessionId(safeCandidate)) : "";
    return resolved || this.threadTasks.get(safeCandidate) || safeCandidate;
  }

  async #handle(req, res) {
    if (req.method !== "POST" || req.url !== "/v1/responses") return json(res, 404, { error: { message: "not found", type: "invalid_request_error" } });
    if (!authorized(req.headers.authorization, this.clientAPIKey)) return json(res, 401, { error: { message: "unauthorized", type: "authentication_error" } });

    if (this.activeRequests.size >= MAX_CONCURRENT_REQUESTS) return json(res, 503, { error: { message: "model requests busy", type: "api_error" } });
    if (Number(req.headers["content-length"]) > MAX_MODEL_REQUEST_BYTES) return json(res, 413, { error: { message: "model request too large", type: "invalid_request_error" } });
    let request;
    const controller = new AbortController();
    this.activeRequests.add(controller);
    const abort = () => controller.abort();
    const stopInput = () => { if (!req.complete) req.destroy(); };
    controller.signal.addEventListener("abort", stopInput, { once: true });
    const disconnected = () => { if (!res.writableFinished) abort(); };
    req.once("aborted", abort);
    res.once("close", disconnected);
    // Bound a stalled upstream, not the total duration of a healthy model
    // stream. Tool execution has its own independently bounded requests.
    let idleTimer;
    const touch = () => {
      clearTimeout(idleTimer);
      idleTimer = setTimeout(abort, this.idleTimeoutMs);
      idleTimer.unref?.();
    };
    req.on("data", touch);
    touch();
    try {
      try { request = await readModelRequest(req); }
      catch (error) { return json(res, error?.message === "request_too_large" ? 413 : 400, { error: { message: error?.message === "request_too_large" ? "model request too large" : "invalid request", type: "invalid_request_error" } }); }
      const body = request.body;
      if (!body || typeof body !== "object" || Array.isArray(body) || !this.models.includes(body.model)) {
        return json(res, 400, { error: { message: "unsupported model", type: "invalid_request_error" } });
      }
      // Optional serial tool execution mode disables parallel tool calls.
      if (this.serialTools) body.parallel_tool_calls = false;
      // Repair transport IDs and complete tool rounds exactly as before. The
      // image placeholders keep native payloads out of these in-memory copies.
      let upstreamBody;
      try { upstreamBody = request.serialize(this.normalizeReplay ? normalizeCodexReplayRequest(body) : body); }
      catch { return json(res, 400, { error: { message: "invalid request", type: "invalid_request_error" } }); }
      const routingHeaders = buildLiteLLMRoutingHeaders({
        taskId: this.#resolveUpstreamSessionId(req, body),
        source: "agent",
      });
      const observe = this.observeResponse?.();
      let upstream;
      try {
        upstream = await this.fetchFn(this.upstreamURL, {
          method: "POST",
          headers: {
            Authorization: `Bearer ${this.apiKey}`,
            "Content-Type": "application/json",
            Accept: req.headers.accept || "text/event-stream",
            ...routingHeaders,
          },
          body: upstreamBody,
          duplex: "half",
          signal: controller.signal,
        });
      } catch {
        observe?.finish(false);
        return json(res, 502, { error: { message: "LiteLLM unavailable", type: "api_error" } });
      }

      touch();
      const contentType = upstream.headers.get("content-type") || "application/json";
      observe?.headers(contentType, upstream.headers, upstream.ok);
      const headers = { "Content-Type": contentType };
      if (contentType.includes("text/event-stream")) Object.assign(headers, { "Cache-Control": "no-cache, no-transform", Connection: "keep-alive" });
      res.writeHead(upstream.status, headers);
      if (!upstream.body) { observe?.finish(false); return res.end(); }
      let received = 0;
      try {
        for await (const chunk of upstream.body) {
          observe?.chunk(chunk);
          touch();
          received += chunk.byteLength;
          if (received > MAX_RESPONSE_BYTES) throw new Error("upstream_response_too_large");
          if (!res.write(chunk)) await once(res, "drain", { signal: controller.signal });
        }
        observe?.finish(upstream.ok);
        res.end();
      } catch {
        observe?.finish(false);
        if (!res.writableEnded) res.destroy();
      }
    } finally {
      clearTimeout(idleTimer);
      req.off("data", touch);
      req.off("aborted", abort);
      res.off("close", disconnected);
      controller.signal.removeEventListener("abort", stopInput);
      controller.abort();
      try { await request?.close(); }
      catch { if (!res.writableFinished) res.destroy(); }
      finally { this.activeRequests.delete(controller); }
    }
  }
}

export function normalizeDuplicateToolCallIDs(body) {
  if (!body || typeof body !== "object" || Array.isArray(body) || !Array.isArray(body.input)) return body;
  const counts = new Map();
  const reserved = new Set();
  for (const item of body.input) {
    if ((item?.type === "function_call" || item?.type === "function_call_output") && typeof item.call_id === "string") {
      reserved.add(item.call_id);
      if (item.type === "function_call") counts.set(item.call_id, (counts.get(item.call_id) || 0) + 1);
    }
  }
  const duplicates = new Set([...counts].filter(([, count]) => count > 1).map(([callID]) => callID));
  if (!duplicates.size) return body;

  const occurrences = new Map();
  const pending = new Map();
  let changed = false;
  const input = body.input.map((item) => {
    const callID = item?.call_id;
    if (typeof callID !== "string" || !duplicates.has(callID)) return item;
    if (item.type === "function_call") {
      const occurrence = (occurrences.get(callID) || 0) + 1;
      occurrences.set(callID, occurrence);
      const replacement = occurrence === 1 ? callID : uniqueReplayCallID(callID, occurrence, reserved);
      const queue = pending.get(callID) || [];
      queue.push(replacement);
      pending.set(callID, queue);
      if (replacement === callID) return item;
      changed = true;
      return {
        ...item,
        ...(item.id === callID ? { id: replacement } : {}),
        call_id: replacement,
      };
    }
    if (item.type === "function_call_output") {
      const replacement = pending.get(callID)?.shift();
      if (!replacement || replacement === callID) return item;
      changed = true;
      return { ...item, call_id: replacement };
    }
    return item;
  });
  return changed ? { ...body, input } : body;
}

export function normalizeCodexReplayRequest(body) {
  // Chat-backed Kimi rejects empty assistant placeholders emitted alongside
  // streamed tool calls. Remove only content-free messages, never tool results.
  const cleaned = body?.model === 'kimi-k3' && Array.isArray(body.input)
    ? { ...body, input: body.input.filter(item => !isEmptyAssistantMessage(item)) } : body;
  const normalized = normalizeDuplicateToolCallIDs(cleaned);
  if (!normalized || typeof normalized !== "object" || Array.isArray(normalized) || !Array.isArray(normalized.input)) return normalized;
  const input = normalizeToolRounds(normalized.input);
  return input.every((item, index) => item === normalized.input[index]) ? normalized : { ...normalized, input };
}

function uniqueReplayCallID(callID, occurrence, reserved) {
  let salt = 0;
  let candidate;
  do {
    const digest = createHash("sha256").update(`${callID}\0${occurrence}\0${salt++}`).digest("hex").slice(0, 32);
    candidate = `call_tugantry_${digest}`;
  } while (reserved.has(candidate));
  reserved.add(candidate);
  return candidate;
}

function normalizeToolRounds(input) {
  const result = [];
  for (let index = 0; index < input.length;) {
    if (input[index]?.type !== "function_call") { result.push(input[index++]); continue; }
    const calls = [];
    while (input[index]?.type === "function_call") calls.push(input[index++]);
    const narration = [];
    while (input[index]?.type === "message" && input[index]?.role === "assistant") narration.push(input[index++]);
    const outputs = [];
    while (input[index]?.type === "function_call_output") outputs.push(input[index++]);
    const callIDs = new Set(calls.map((item) => item.call_id));
    const outputIDs = new Set(outputs.map((item) => item.call_id));
    const complete = calls.length > 0
      && callIDs.size === calls.length
      && outputIDs.size === outputs.length
      && callIDs.size === outputIDs.size
      && calls.every((item) => typeof item.call_id === "string" && outputIDs.has(item.call_id))
      && outputs.every((item) => callIDs.has(item.call_id));
    // LiteLLM maps sibling Responses message/function_call items to separate
    // Chat assistant messages. Put narration before a complete call group so
    // every tool result immediately follows the assistant tool_calls message.
    result.push(...(complete ? [...narration, ...calls, ...outputs] : [...calls, ...narration, ...outputs]));
  }
  return result;
}

export function isApprovedLiteLLMBaseURL(value) {
  try {
    const url = new URL(value);
    return ["https:", "http:"].includes(url.protocol)
      && !url.username
      && !url.password
      && !url.search
      && !url.hash;
  } catch { return false; }
}

function authorized(header, key) {
  const expected = Buffer.from(`Bearer ${key}`);
  const actual = Buffer.from(typeof header === "string" ? header : "");
  return expected.length === actual.length && timingSafeEqual(expected, actual);
}

function json(res, status, value) {
  if (res.destroyed) return;
  res.writeHead(status, { "Content-Type": "application/json", Connection: "close" });
  res.end(JSON.stringify(value));
}

function isEmptyAssistantMessage(item) {
  if (item?.type !== 'message' || item.role !== 'assistant') return false;
  if (typeof item.content === 'string') return item.content.trim() === '';
  return Array.isArray(item.content) && item.content.every(part =>
    ['input_text', 'output_text'].includes(part?.type) && typeof part.text === 'string' && part.text.trim() === '');
}
