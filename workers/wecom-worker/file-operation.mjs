// Process-local monotonic deadlines; only the trusted Backend supplies a budget.
export function fileBudget(value) {
  if (value === undefined) return 50_000; // Older Backend compatibility.
  if (typeof value !== "string" || !/^[1-9][0-9]{0,8}$/u.test(value)) {
    throw Object.assign(new Error("invalid_wecom_budget"), { code: "invalid_wecom_budget", status: 400 });
  }
  return Math.min(Number(value), 50_000);
}

export function checkFileControl(control, reserveMs = 0) {
  if (control.signal.aborted || performance.now() >= control.deadlineAt - reserveMs) {
    throw Object.assign(new Error("file_operation_stopped"), {
      kind: control.signal.aborted && control.signal.reason?.kind !== "budget_exhausted" ? "aborted" : "budget_exhausted",
    });
  }
}

export function createFileOperation({ req, res, startedAt = performance.now(), budgetMs = 50_000, onMetric } = {}) {
  const controller = new AbortController();
  const deadlineAt = startedAt + Math.min(budgetMs, 50_000);
  const abort = (kind = "aborted") => controller.abort(Object.assign(new Error(kind), { kind }));
  const disconnected = () => abort();
  // IncomingMessage.close also fires on a normal, fully read request body.
  const responseClosed = () => { if (!res.writableFinished) abort(); };
  req?.once("aborted", disconnected);
  res?.once("close", responseClosed);
  if (req?.aborted || res?.destroyed) abort();
  const timer = setTimeout(() => abort("budget_exhausted"), Math.max(1, deadlineAt - performance.now()));
  return { signal: controller.signal, deadlineAt, onMetric, abort,
    dispose() { clearTimeout(timer); req?.off("aborted", disconnected); res?.off("close", responseClosed); },
  };
}

export function fileDiagnostics(req, logger = console) {
  // Copy bounded correlation, never retain the request/body in late-ACK callbacks.
  const correlation = {};
  for (const [key, header, pattern] of [
    ["trace_id", "x-trace-id", /^[a-f0-9]{32}$/u],
    ["task_id", "x-tugantry-task-id", /^[A-Za-z0-9._:-]{1,128}$/u],
    ["run_id", "x-tugantry-run-id", /^[A-Za-z0-9._:-]{1,128}$/u],
  ]) if (pattern.test(req?.headers?.[header] || "")) correlation[key] = req.headers[header];
  let chunks = 0, retries = 0;
  return event => {
    if (!["init", "chunk", "finish", "send", "cleanup", "operation"].includes(event.phase) ||
        !["success", "ack_timeout", "ack_rejected", "disconnected", "aborted", "budget_exhausted", "retry", "late_ack", "written", "invalid_response", "queue_full", "cleanup_failed"].includes(event.outcome)) return;
    if (event.phase === "chunk" && event.outcome === "success") chunks++;
    if (event.outcome === "retry") retries++;
    logger.info(JSON.stringify({ msg: "WeCom file phase", ...correlation, phase: event.phase, outcome: event.outcome,
      elapsed_ms: Math.min(120_000, Math.max(0, Math.round(event.elapsedMs || 0))), chunks, retries,
      ...(Number.isSafeInteger(event.chunkIndex) && event.chunkIndex >= 0 && event.chunkIndex < 100 ? { chunk_index: event.chunkIndex } : {}),
      ...(Number.isFinite(event.queueMs) ? { queue_ms: Math.min(120_000, Math.max(0, Math.round(event.queueMs))) } : {}),
      ...(Number.isFinite(event.writeMs) ? { write_ms: Math.min(120_000, Math.max(0, Math.round(event.writeMs))) } : {}),
      ...(Number.isFinite(event.bufferedBytes) ? { buffered_bytes: Math.min(64 * 1024 * 1024, Math.max(0, Math.round(event.bufferedBytes))) } : {}),
      ...(Number.isSafeInteger(event.connectionGeneration) && event.connectionGeneration >= 0 ? { connection_generation: event.connectionGeneration } : {}),
      ...(Number.isSafeInteger(event.errcode) ? { error_code: event.errcode } : {}) }));
  };
}
