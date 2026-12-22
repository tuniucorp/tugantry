const SAFE_ROUTING_ID = /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/;
const CALL_SOURCES = new Set(["agent", "compaction"]);
const COMPACTION_SESSION_PREFIX = "compact-";
const MAX_ROUTING_ID_LENGTH = 128;

export function safeRoutingId(value) {
  if (typeof value !== "string") return "";
  const trimmed = value.trim();
  return SAFE_ROUTING_ID.test(trimmed) ? trimmed : "";
}

export function firstHeaderValue(value) {
  if (typeof value === "string") return value;
  if (Array.isArray(value)) return typeof value[0] === "string" ? value[0] : "";
  return "";
}

export function buildLiteLLMRoutingHeaders({ taskId = "", callId = "", source = "agent" } = {}) {
  const normalizedSource = CALL_SOURCES.has(source) ? source : "agent";
  const headers = { "X-TuGantry-Call-Source": normalizedSource };
  if (normalizedSource === "compaction") {
    const safeCall = safeRoutingId(callId);
    if (safeCall) {
      headers["X-Litellm-Session-Id"] = `${COMPACTION_SESSION_PREFIX}${safeCall}`.slice(0, MAX_ROUTING_ID_LENGTH);
    }
    return headers;
  }
  const safeTask = safeRoutingId(taskId);
  if (safeTask) headers["X-Litellm-Session-Id"] = safeTask;
  return headers;
}
