const stopReasons = new Set(["stop", "length", "toolUse", "tool_use", "error", "aborted", "pending"]);
const cancellationSources = new Set(["backend_abort_request", "event_buffer_limit", "journal_persist_failed", "workspace_disk_full", "supervisor_shutdown"]);
const internalFailures = new Set(["event_buffer_limit", "journal_persist_failed"]);
const stages = new Set(["admission", "input_prepare", "agent_prompt", "post_turn"]);
const errorTypes = new Set(["Error", "TypeError", "ReferenceError", "RangeError", "SyntaxError", "AbortError"]);
const journalErrorCodes = new Set(["ENOSPC", "EDQUOT", "EACCES", "EPERM", "ENOENT", "EROFS", "EIO", "EMFILE", "ENFILE"]);
const terminalCodes = new Set([
  "pi_rejected", "codex_rejected", "codex_retry_failed", "aborted", "event_buffer_limit",
  "journal_persist_failed", "workspace_disk_full", "runtime_restarted", "runtime_error", "task_busy", "runtime_queue_full",
  "scm_pr_preparation_incomplete",
]);

// Only fixed categories and an explicitly labelled HTTP status leave this module.
// Text matches are diagnostic hints, not a confirmed upstream root cause.
export function classifyModelFailure(errorMessage, stopReason, source) {
  const text = typeof errorMessage === "string" ? errorMessage.slice(0, 16384) : "";
  const status = text.match(/\b(?:HTTP(?:\s+status)?|status(?:_code)?|Error code)\s*[:=]?\s*([45]\d\d)\b/i);
  const httpStatus = status ? Number(status[1]) : undefined;
  let category = "unclassified";
  if (stopReason === "aborted" || /\babort(?:ed)?\b|\bcancel(?:led|ed)?\b/i.test(text)) category = "cancellation";
  else if (/budget|quota|insufficient.{0,20}(?:credit|balance)|余额|额度/i.test(text)) category = "budget_or_quota";
  else if (httpStatus === 401 || httpStatus === 403 || /unauthorized|forbidden|invalid.?api.?key|authentication|permission|权限/i.test(text)) category = "authentication_or_permission";
  else if (httpStatus === 429 || /rate.?limit|too many requests/i.test(text)) category = "rate_limit";
  else if (/context.{0,30}(?:length|window|limit)|too many tokens/i.test(text)) category = "context_limit";
  else if (/model.{0,30}(?:not found|not supported|not available)|no healthy deployment/i.test(text)) category = "model_route";
  else if (/bad request|invalid.{0,30}(?:request|parameter|input|message)|unsupported.{0,30}(?:parameter|input|content)/i.test(text)) category = "request_format";
  else if (httpStatus >= 500 || httpStatus === 408 || /connection|connect|timeout|timed out|service unavailable|bad gateway|internal server error/i.test(text)) category = "upstream_or_transport";
  return {
    pi_failure_source: source,
    pi_stop_reason: stopReasons.has(stopReason) ? stopReason : stopReason == null ? "missing" : "unrecognized",
    pi_error_category: category,
    ...(httpStatus === undefined ? {} : { pi_http_status: httpStatus }),
  };
}

// The entire observer is isolated, including classification and field access.
function safely(action, fallback) {
  try { return action(); } catch { return fallback; }
}

export class TurnDiagnostics {
  constructor(write) {
    this.write = write;
    this.piFailure = null;
    this.piErrorAttempts = 0;
    this.piRecoveredAttempts = 0;
    this.cancellations = new Set();
    this.failures = new Set();
    this.stage = "admission";
    this.startedAt = performance.now();
    this.finished = false;
    this.batcher = null;
  }

  attachBatcher(batcher) {
    safely(() => { this.batcher = batcher || null; });
  }

  emit(event, fields) {
    // Observability must never change the Agent's result or interrupt cleanup.
    safely(() => this.write(event, { diagnostic_version: 1, stage: this.stage, ...fields }));
  }

  enterStage(stage) {
    safely(() => { if (stages.has(stage)) this.stage = stage; });
  }

  observePiEvent(value) {
    return safely(() => {
      const message = value?.message;
      if (value?.type === "message_end" && message?.role === "assistant") {
        if (message.stopReason === "error" || typeof message.errorMessage === "string") {
          this.piFailure = classifyModelFailure(message.errorMessage, message.stopReason, "assistant_message");
        } else if (message.stopReason === "aborted") {
          this.emit("pi_stop_observed", { pi_stop_reason: "aborted", pi_failure_source: "assistant_message" });
          return;
        } else {
          if (this.piFailure) this.piRecoveredAttempts++;
          this.piFailure = null;
          return;
        }
      } else if (value?.type === "response" && value.success === false) {
        this.piFailure = classifyModelFailure(value.error, undefined, "response");
      } else return;
      this.piErrorAttempts++;
      this.emit("pi_error_observed", { ...this.piFailure, pi_error_attempt: this.piErrorAttempts });
    });
  }

  cancelRequested(source) {
    return safely(() => {
      const safeSource = cancellationSources.has(source) ? source : "unspecified";
      if (this.cancellations.has(safeSource)) return;
      this.cancellations.add(safeSource);
      this.emit("turn_cancel_requested", { cancellation_source: safeSource, ...(safeSource === "supervisor_shutdown" ? { stage: "shutdown" } : {}) });
    });
  }

  runFailure(source, error) {
    return safely(() => {
      if (!internalFailures.has(source) || this.failures.has(source)) return;
      this.failures.add(source);
      this.emit("turn_internal_failure", { failure_source: source, ...(source === "journal_persist_failed" ? {
        stage: "journal_persist", journal_error_code: journalErrorCodes.has(error?.code) ? error.code : "other",
      } : {}) });
    });
  }

  terminalFields(run, proposedTerminal, error = null) {
    return safely(() => {
      const terminal = run.terminal || proposedTerminal;
      const failed = terminal?.type === "error";
      const failure = failed ? this.piFailure || (error ? classifyModelFailure(error.message, undefined, "exception") : null) : null;
      const batchStats = this.batcher && typeof this.batcher.stats === "function" ? safely(() => this.batcher.stats(), null) : null;
      const safeCount = (value) => (Number.isSafeInteger(value) && value >= 0 ? value : 0);
      return {
        state: failed ? "error" : terminal?.type === "done" ? "done" : "unknown",
        terminal_code: terminal?.data?.code == null ? "none" : terminalCodes.has(terminal.data.code) ? terminal.data.code : "other",
        cancellation_source: this.cancellations.values().next().value
          || (failure?.pi_stop_reason === "aborted" ? "sdk_abort_unattributed" : error?.name === "AbortError" ? "exception_abort_unattributed" : "none"),
        journal_event_count: Number.isSafeInteger(run?.totalEventCount) && run.totalEventCount >= 0
          ? run.totalEventCount
          : Array.isArray(run.events) ? run.events.length : 0,
        journal_event_bytes: Number.isSafeInteger(run?.totalEventBytes) && run.totalEventBytes >= 0
          ? run.totalEventBytes
          : Number.isSafeInteger(run.bytes) && run.bytes >= 0 ? run.bytes : 0,
        journal_persist_failed: Boolean(run.persistenceError),
        ...(batchStats ? {
          raw_text_deltas: safeCount(batchStats.raw_text_deltas),
          raw_thinking_deltas: safeCount(batchStats.raw_thinking_deltas),
          raw_tool_updates: safeCount(batchStats.raw_tool_updates),
          emitted_text_deltas: safeCount(batchStats.emitted_text_deltas),
          emitted_thinking_deltas: safeCount(batchStats.emitted_thinking_deltas),
          emitted_tool_updates: safeCount(batchStats.emitted_tool_updates),
          tool_events: safeCount(batchStats.tool_events),
        } : {}),
        ...(Number.isSafeInteger(run?.foldedProcessCount) && run.foldedProcessCount > 0 ? {
          journal_process_folded_count: run.foldedProcessCount,
        } : {}),
        ...(Number.isSafeInteger(run?.essentialEventCount) && run.essentialEventCount >= 0 ? {
          journal_essential_events: run.essentialEventCount,
          journal_essential_bytes: safeCount(run.essentialBytes),
          journal_process_disk_bytes: safeCount(run.processDiskBytes),
        } : {}),
        pi_error_attempts: this.piErrorAttempts,
        pi_recovered_attempts: this.piRecoveredAttempts,
        ...(error ? { error_type: errorTypes.has(error.name) ? error.name : "UnknownError" } : {}),
        ...failure,
      };
    }, { state: "unknown", terminal_code: "other" });
  }

  finish(run, proposedTerminal, error = null, rejected = false) {
    return safely(() => {
      if (this.finished) return;
      this.finished = true;
      this.emit(rejected ? "turn_rejected" : "turn_finished", {
        ...this.terminalFields(run, proposedTerminal, error),
        duration_ms: Math.max(0, Math.round(performance.now() - this.startedAt)),
      });
    });
  }
}
