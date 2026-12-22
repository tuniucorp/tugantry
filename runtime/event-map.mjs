import { artifactEventsFromToolOutput } from "./artifact-event.mjs";
import { buildCompactionEvent } from "./context-usage.mjs";

export function mapPiEvent(value, requestFailure) {
  if (!value || typeof value !== "object") return null;
  if (value.type === "message_update") {
    const event = value.assistantMessageEvent;
    if (event?.type === "text_delta" && typeof event.delta === "string") return send("text_delta", event.delta);
    if (event?.type === "thinking_start") return send("thinking_start", {});
    if (event?.type === "thinking_delta" && typeof event.delta === "string") return send("thinking_delta", event.delta);
    if (event?.type === "thinking_end") return send("thinking_end", {});
  }
  if (["tool_execution_start", "tool_execution_update", "tool_execution_end"].includes(value.type)) return mapToolEvent(value);
  if (value.type === "agent_start") return send("status", { state: "running" });
  if (value.type === "message_end" && value.message?.role === "assistant" &&
      (value.message.stopReason === "error" || typeof value.message.errorMessage === "string")) {
    return end("error", { code: "pi_rejected", ...requestFailure?.(value.message.errorMessage) });
  }
  if (value.type === "message_end" && value.message?.role === "assistant") return recover();
  if (value.type === "agent_end") return end("done", { reason: "complete" });
  if (value.type === "response" && value.success === false) return end("error", { code: "pi_rejected" });
  return null;
}

export function createPiEventMapper(requestFailure, options = {}) {
  let thinkingDeltaSeen = false;
  let compactionSeq = 0;
  const getContextUsage = typeof options?.getContextUsage === "function" ? options.getContextUsage : null;
  return (value) => {
    const event = value?.type === "message_update" ? value.assistantMessageEvent : null;
    if (event?.type === "thinking_start") thinkingDeltaSeen = false;
    if (event?.type === "thinking_delta" && typeof event.delta === "string" && event.delta) thinkingDeltaSeen = true;
    if (event?.type === "thinking_end") {
      const mapped = [];
      if (!thinkingDeltaSeen && typeof event.content === "string" && event.content) mapped.push(send("thinking_delta", event.content));
      mapped.push(send("thinking_end", {}));
      thinkingDeltaSeen = false;
      return mapped;
    }
    if (value?.type === "compaction_end") {
      if (value.aborted || value.errorMessage) return [];
      compactionSeq += 1;
      const compacted = buildCompactionEvent({
        id: value.result?.id || value.id || `compact-${compactionSeq}`,
        reason: value.reason,
        tokensBefore: value.result?.tokensBefore,
        timestamp: value.timestamp,
      });
      const events = [send(compacted.type, compacted.data)];
      const usage = getContextUsage?.({
        estimatedTokensAfter: value.result?.estimatedTokensAfter,
        state: "compacted",
        updatedAt: compacted.data.timestamp,
      });
      if (usage) events.push(send("context_usage", usage));
      return events;
    }
    const mapped = mapPiEvent(value, requestFailure);
    if (!mapped) return [];
    if (value?.type === "message_end" && value.message?.role === "assistant" && mapped.action === "recover" && value.message.stopReason !== "aborted") {
      const usage = getContextUsage?.({ messageUsage: value.message.usage, state: "active" });
      return usage ? [mapped, send("context_usage", usage)] : [mapped];
    }
    if (value?.type !== "tool_execution_end" || value.isError) return [mapped];
    return [mapped, ...artifactEventsFromToolOutput(mapped.event?.data?.output).map((event) => send(event.type, event.data))];
  };
}

export function forwardMappedEvent(active, mapped) {
  if (!active || !mapped) return;
  if (mapped.action === "send") active.send(mapped.event);
  else if (mapped.action === "recover") {
    // Pi may emit a failed assistant attempt, retry it internally, and then
    // emit a successful assistant message in the same Turn. The later
    // successful attempt supersedes that transient model error; an error
    // followed directly by agent_end remains terminal.
    if (active.terminal?.type === "error") active.terminal = null;
  }
  else if (!(active.terminal?.type === "error" && mapped.event.type === "done")) active.terminal = mapped.event;
}

function send(type, data) { return { action: "send", event: { type, data } }; }
function end(type, data) { return { action: "end", event: { type, data } }; }
function recover() { return { action: "recover" }; }

function mapToolEvent(value) {
  if (typeof value.toolCallId !== "string" || typeof value.toolName !== "string") return null;
  const base = { id: value.toolCallId, name: value.toolName, summary: summarizeArgs(value.toolName, value.args) };
  if (value.type === "tool_execution_start") return send("tool_start", base);
  const source = value.type === "tool_execution_update" ? value.partialResult : value.result;
  const extracted = extractText(source);
  if (value.type === "tool_execution_update") return send("tool_update", { ...base, ...extracted });
  return send("tool_end", { ...base, ...extracted, state: value.isError ? "failed" : "completed" });
}

function summarizeArgs(name, args) {
  if (!args || typeof args !== "object") return "";
  if (name === "bash" && typeof args.command === "string") return limited(args.command, 2048).text;
  if (name === "web_search" && typeof args.query === "string") return limited(args.query, 2048).text;
  for (const key of ["path", "filePath", "file_path"]) {
    if (typeof args[key] === "string") return limited(args[key], 2048).text;
  }
  return "";
}

function extractText(result) {
  const text = Array.isArray(result?.content)
    ? result.content.filter((item) => item?.type === "text" && typeof item.text === "string").map((item) => item.text).join("\n")
    : "";
  const value = limited(text, 65536);
  return { output: value.text, truncated: value.truncated || result?.details?.truncation != null };
}

function limited(value, max) { return value.length > max ? { text: value.slice(0, max), truncated: true } : { text: value, truncated: false }; }
