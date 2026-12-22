import { randomBytes } from "node:crypto";

const idPattern = /^[0-9a-f]{32}$/;
const domainUsernamePattern = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;

export function validTraceId(value) {
  return typeof value === "string" && idPattern.test(value);
}

export function newTraceId() {
  return randomBytes(16).toString("hex");
}

export function validDomainUsername(value) {
  return typeof value === "string" && domainUsernamePattern.test(value);
}

export function correlation(value = {}) {
  return {
    trace_id: validTraceId(value.traceId) ? value.traceId : "",
    task_id: safeID(value.taskId),
    run_id: safeID(value.runId),
    username: validDomainUsername(value.username) ? value.username : "",
  };
}

export function correlationHeaders(environment = process.env) {
  const headers = {};
  if (validTraceId(environment.TUGANTRY_TRACE_ID)) headers["x-trace-id"] = environment.TUGANTRY_TRACE_ID;
  const taskId = safeID(environment.TUGANTRY_TASK_ID);
  const runId = safeID(environment.TUGANTRY_RUN_ID);
  const username = environment.TUGANTRY_DOMAIN_USERNAME;
  if (taskId) headers["x-tugantry-task-id"] = taskId;
  if (runId) headers["x-tugantry-run-id"] = runId;
  if (validDomainUsername(username)) headers["x-tugantry-domain-username"] = username;
  return headers;
}

export function safeBackendErrorCode(body) {
  try {
    const code = JSON.parse(body)?.error;
    return typeof code === "string" && /^[a-z][a-z0-9_]{0,63}$/.test(code) ? code : "";
  } catch {
    return "";
  }
}

export function proxyTimeoutSignal(defaultMs = 150_000, environment = process.env) {
  const configured = Number(environment.TUGANTRY_PROXY_TIMEOUT_MS);
  const ms = Number.isFinite(configured) && configured >= 1_000 && configured <= 900_000
    ? Math.trunc(configured)
    : defaultMs;
  return AbortSignal.timeout(ms);
}

export function log(level, event, fields = {}, ids = {}) {
  const record = {
    timestamp: new Date().toISOString(),
    level,
    service: "tugantry-runtime",
    event,
    ...correlation(ids),
    ...safeFields(fields),
  };
  process.stderr.write(`${JSON.stringify(record)}\n`);
}

function safeID(value) {
  return typeof value === "string" && value.length <= 128 && !/[\u0000-\u001f\u007f]/.test(value) ? value : "";
}

function safeFields(fields) {
  const result = {};
  for (const [key, value] of Object.entries(fields || {})) {
    if (["trace_id", "task_id", "run_id", "username"].includes(key)) continue;
    if (typeof value === "string") result[key] = value.slice(0, 2048);
    else if (typeof value === "number" || typeof value === "boolean" || value == null) result[key] = value;
  }
  return result;
}
