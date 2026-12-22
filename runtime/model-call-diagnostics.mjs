import { randomBytes } from "node:crypto";
import { classifyModelFailure } from "./turn-diagnostics.mjs";
import { correlation, log, validTraceId } from "./structured-log.mjs";
import { createInputByteMeter, requestBodyBytes } from "./model-input-bytes.mjs";
import { buildLiteLLMRoutingHeaders, safeRoutingId } from "./litellm-routing-headers.mjs";

const id = () => randomBytes(16).toString("hex");
const requestID = value => typeof value === "string" && /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/.test(value) ? value : "";
const safeModel = value => typeof value === "string" && /^[A-Za-z0-9._:/-]{1,128}$/.test(value) ? value : "unknown";
const safe = action => { try { return action(); } catch {} };
const transportCodes = new Set(["ECONNRESET", "EPIPE", "ETIMEDOUT", "ECONNREFUSED", "ENOTFOUND", "EAI_AGAIN", "UND_ERR_CONNECT_TIMEOUT", "UND_ERR_HEADERS_TIMEOUT", "UND_ERR_BODY_TIMEOUT", "ABORT_ERR"]);
const cancellations = new Set(["backend_abort_request", "event_buffer_limit", "journal_persist_failed", "supervisor_shutdown"]);
const compactionReasons = new Set(["threshold", "overflow", "manual"]);
const nonNegInt = value => Number.isSafeInteger(value) && value >= 0 ? value : undefined;

function tokenUsageFields(usage, contextWindow) {
  const fields = {};
  for (const [key, raw] of [
    ["input_tokens", usage?.input],
    ["cache_read_tokens", usage?.cacheRead],
    ["cache_write_tokens", usage?.cacheWrite],
    ["output_tokens", usage?.output],
    ["reasoning_tokens", usage?.reasoning],
    ["total_tokens", usage?.totalTokens],
    ["context_window", contextWindow],
  ]) {
    const value = nonNegInt(raw);
    if (value !== undefined) fields[key] = value;
  }
  return fields;
}

// Per Session and per invocation: never change global fetch, SDK retry policy,
// payloads or response bodies. Observers cannot fail the execution they observe.
export function installModelCallDiagnostics(session, getContext, { write = (event, fields, ids) => log("info", event, fields, ids), fileRoots = [], defaultTaskId = "" } = {}) {
  const fallbackTaskId = safeRoutingId(defaultTaskId);
  const original = session.agent.streamFunction;
  const listeners = new Set();
  const measureInput = createInputByteMeter(fileRoots);
  const pendingRetry = new Map();
  let current = null;
  let source = "agent";
  let disposed = false;
  const emit = (event, fields, call) => safe(() => write(event, { diagnostic_version: 1, engine: "pi", model_id: call.model, model_call_id: call.id, source: call.source, ...fields }, call.ids));
  const active = call => !disposed && Boolean(call.ids.runId) && safe(() => getContext()?.runId === call.ids.runId);
  const progress = (call, phase, extra = {}) => {
    if (!active(call)) return;
    const data = { state: "running", phase, startedAt: new Date().toISOString(), ...extra };
    for (const listener of listeners) safe(() => listener(data));
  };
  const elapsed = call => Math.max(0, Math.round(performance.now() - call.started));
  const wrapped = async (model, context, options = {}) => {
    // Capture only controlled correlation fields, not mutable worker metadata.
    const value = safe(() => getContext()) || {};
    const normalized = correlation(value);
    const call = { id: id(), ids: { traceId: normalized.trace_id, taskId: normalized.task_id, runId: normalized.run_id, username: normalized.username }, model: safeModel(model.id), contextWindow: nonNegInt(model?.contextWindow), source, started: performance.now(), attempts: 0, headers: false, firstEvent: false, cancellation: "none", finished: false };
    const retry = pendingRetry.get(source);
    pendingRetry.delete(source);
    const isRetry = Boolean(call.ids.runId && retry?.runId === call.ids.runId);
    call.step = isRetry ? retry.step : call.id;
    current = call;
    emit("model_call_started", {}, call);
    progress(call, source === "compaction" ? "model_compacting" : "model_waiting");
    const baseFetch = options.fetch || globalThis.fetch;
    let measurement;
    const onPayload = async (payload, model) => {
      const replacement = await options.onPayload?.(payload, model);
      measurement = safe(() => measureInput(replacement === undefined ? payload : replacement, context, call.step, call.source));
      return replacement;
    };
    const observedFetch = async (input, init) => {
      const attemptID = id();
      const attempt = ++call.attempts;
      const started = performance.now();
      // fetch init overrides Request headers. Preserve every existing header and
      // option, and inject only platform-generated observation identifiers.
      const headers = safe(() => {
        const result = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined));
        result.set("X-TuGantry-Model-Call-Id", call.id);
        result.set("X-TuGantry-Http-Attempt-Id", attemptID);
        for (const [key, value] of Object.entries(buildLiteLLMRoutingHeaders({
          taskId: call.ids.taskId || fallbackTaskId,
          callId: call.id,
          source: call.source,
        }))) {
          result.set(key, value);
        }
        if (validTraceId(call.ids.traceId) && !/^0+$/.test(call.ids.traceId)) result.set("traceparent", `00-${call.ids.traceId}-${randomBytes(8).toString("hex")}-01`);
        return result;
      });
      const attemptFields = { http_attempt_id: attemptID, http_attempt: attempt };
      const signal = init?.signal ?? (input instanceof Request ? input.signal : undefined);
      let receivedHeaders = false;
      const onAbort = () => emit("model_http_abort_observed", { ...attemptFields, stage: receivedHeaders ? "after_headers" : "before_headers", cancellation_source: call.cancellation, duration_ms: Math.max(0, Math.round(performance.now() - started)) }, call);
      signal?.addEventListener("abort", onAbort, { once: true });
      const bodyBytes = safe(() => requestBodyBytes(init?.body));
      const bytes = measurement?.bytes;
      const measured = bytes && bytes.history_image_bytes + bytes.file_text_bytes + bytes.unknown_source_bytes <= bodyBytes;
      if (measured) safe(() => measurement.submitted());
      emit("model_http_started", { ...attemptFields, attempt_kind: isRetry || attempt > 1 ? "retry" : "normal",
        ...(bodyBytes === undefined ? {} : { request_body_bytes: bodyBytes }), ...(measured ? bytes : {}) }, call);
      try {
        const response = await baseFetch(input, headers ? { ...init, headers } : init);
        receivedHeaders = true;
        call.headers = true;
        safe(() => emit("model_http_headers", { ...attemptFields, http_status: response.status, headers_elapsed_ms: Math.max(0, Math.round(performance.now() - started)), response_request_id: requestID(response.headers.get("x-request-id")), litellm_call_id: requestID(response.headers.get("x-litellm-call-id")) }, call));
        // Keep the listener through stream consumption; it is removed when the
        // logical call finishes. No reader/tee or replacement Response is used.
        call.abortListeners ??= [];
        call.abortListeners.push(() => signal?.removeEventListener("abort", onAbort));
        return response;
      } catch (error) {
        signal?.removeEventListener("abort", onAbort);
        safe(() => emit("model_http_failed", { ...attemptFields, stage: "before_headers", duration_ms: Math.max(0, Math.round(performance.now() - started)), transport_code: transportCodes.has(error?.cause?.code) ? error.cause.code : transportCodes.has(error?.code) ? error.code : "unknown", ...classifyModelFailure(error?.message, undefined, "exception") }, call));
        throw error;
      }
    };
    const finish = (message, error) => {
      if (call.finished) return;
      call.finished = true;
      for (const remove of call.abortListeners || []) remove();
      const failed = Boolean(error) || message?.stopReason === "error" || message?.stopReason === "aborted";
      emit("model_call_finished", { state: failed ? "error" : "done", stage: call.firstEvent ? "after_sdk_event" : call.headers ? "after_headers" : "before_headers", duration_ms: elapsed(call), http_attempts: call.attempts, cancellation_source: call.cancellation, ...tokenUsageFields(message?.usage, call.contextWindow), ...(failed ? classifyModelFailure(message?.errorMessage || error?.message, message?.stopReason, "assistant_message") : {}) }, call);
    };
    try {
      const stream = await original.call(session.agent, model, context, { ...options, fetch: observedFetch, onPayload });
      // result() observes a shared promise; it does not consume stream events.
      safe(() => { void stream.result().then(message => finish(message), error => finish(null, error)).catch(() => {}); });
      return stream;
    } catch (error) {
      safe(() => finish(null, error));
      throw error;
    }
  };
  session.agent.streamFunction = wrapped;
  const unsubscribe = session.subscribe(value => safe(() => {
    if (value.type === "compaction_start") source = "compaction";
    if (value.type === "compaction_end") {
      pendingRetry.delete("compaction");
      const compactionCall = current;
      if (compactionCall) {
        const tokensBefore = nonNegInt(value.result?.tokensBefore);
        emit("model_compaction_finished", {
          compaction_reason: compactionReasons.has(value.reason) ? value.reason : "unknown",
          ...(tokensBefore === undefined ? {} : { tokens_before: tokensBefore }),
          aborted: Boolean(value.aborted),
          will_retry: Boolean(value.willRetry),
          failed: Boolean(value.errorMessage),
        }, compactionCall);
      }
      source = "agent";
    }
    if (value.type === "auto_retry_end") pendingRetry.delete("agent");
    if (value.type === "summarization_retry_finished") pendingRetry.delete("compaction");
    const call = current;
    if (!call) return;
    if (value.type === "message_update" && ["text_delta", "thinking_delta"].includes(value.assistantMessageEvent?.type) && !call.firstEvent) {
      call.firstEvent = true;
      emit("model_call_first_event", { first_sdk_event_elapsed_ms: elapsed(call) }, call);
    }
    if (["auto_retry_start", "summarization_retry_scheduled"].includes(value.type)) {
      if (active(call)) pendingRetry.set(call.source, { runId: call.ids.runId, step: call.step });
      emit("model_retry_scheduled", { retry_attempt: value.attempt, retry_max: value.maxAttempts, delay_ms: value.delayMs }, call);
      progress(call, "model_retrying", { retryAttempt: value.attempt, retryMax: value.maxAttempts });
    }
  }));
  return {
    subscribe(listener) { listeners.add(listener); return () => listeners.delete(listener); },
    cancel(reason) { if (current) current.cancellation = cancellations.has(reason) ? reason : "unspecified"; },
    clear(runId) { if (!runId || current?.ids.runId === runId) { current = null; source = "agent"; pendingRetry.clear(); } },
    dispose() {
      disposed = true;
      for (const remove of current?.abortListeners || []) remove();
      unsubscribe();
      listeners.clear();
      if (session.agent.streamFunction === wrapped) session.agent.streamFunction = original;
    },
  };
}
