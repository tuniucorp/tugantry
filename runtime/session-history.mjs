import { constants } from "node:fs";
import { lstat, open, readdir } from "node:fs/promises";
import { join } from "node:path";

import { artifactEventsFromToolOutput } from "./artifact-event.mjs";
import { buildCompactionEvent, buildContextUsage, compactedContextUsage, DEFAULT_PI_SYSTEM_TOKENS, extractMessageContextTokens, resolveContextLimits } from "./context-usage.mjs";

const maxSessionBytes = 20 * 1024 * 1024;
const maxHistoryBytes = 50 * 1024 * 1024;

export async function readTaskHistory(sessionDir, { requireComplete = false } = {}) {
  const selected = await readSelectedSessionSources(sessionDir, requireComplete);
  const turns = [];
  for (const { source } of selected) turns.push(...parseSessionJSONL(source));
  return turns;
}

export async function readTaskContextUsage(sessionDir, { modelId = "" } = {}) {
  const limits = resolveContextLimits(modelId);
  if (!limits) return null;
  const selected = await readSelectedSessionSources(sessionDir);
  for (const { source } of selected.toReversed()) {
    const branch = activeBranch(parseEntries(source));
    let terminalSystemTokens = null;
    let terminalCompactedTokens = null;
    for (let index = branch.length - 1; index >= 0; index -= 1) {
      const entry = branch[index];
      if (entry?.type === "custom" && entry.customType === "tugantry.turn_terminal" && entry.data) {
        if (terminalSystemTokens === null && Number.isSafeInteger(entry.data.systemTokens) && entry.data.systemTokens >= 0) {
          terminalSystemTokens = entry.data.systemTokens;
        }
        if (terminalCompactedTokens === null && Number.isSafeInteger(entry.data.compactedTokens) && entry.data.compactedTokens > 0) {
          terminalCompactedTokens = entry.data.compactedTokens;
        }
        continue;
      }
      if (entry?.type === "compaction") {
        return compactedContextUsage(modelId, {
          engine: "pi",
          systemTokens: terminalSystemTokens,
          compactedTokens: terminalCompactedTokens,
          updatedAt: entry.timestamp,
        });
      }
      if (entry?.type === "message" && entry.message?.role === "assistant") {
        const aborted = entry.message.stopReason === "aborted";
        const failed = !aborted && (entry.message.stopReason === "error" || typeof entry.message.errorMessage === "string");
        if (aborted || failed) continue;
        const usedTokens = extractMessageContextTokens(entry.message.usage);
        if (usedTokens !== null) {
          const ts = entry.timestamp || (typeof entry.message.timestamp === "number" ? new Date(entry.message.timestamp).toISOString() : undefined);
          return buildContextUsage({
            usedTokens,
            ...limits,
            systemTokens: terminalSystemTokens ?? DEFAULT_PI_SYSTEM_TOKENS,
            state: "active",
            updatedAt: ts,
          });
        }
      }
    }
  }
  return null;
}

export async function piTurnCompletedAfter(sessionDir, message, startedAt) {
  if (typeof message !== "string" || !Number.isFinite(startedAt)) return false;
  const selected = await readSelectedSessionSources(sessionDir);
  return selected.toReversed().some(({ source }) => piTurnCompletedAfterJSONL(source, message, startedAt));
}

async function readSelectedSessionSources(sessionDir, requireComplete = false) {
  let names;
  try { names = (await readdir(sessionDir)).filter((name) => name.endsWith(".jsonl")).sort().reverse(); }
  catch (error) { if (error?.code === "ENOENT") return []; throw error; }
  const selected = []; let total = 0;
  for (const name of names) {
    const path = join(sessionDir, name);
    const stat = await lstat(path);
    if (!stat.isFile() || stat.size > maxSessionBytes || total + stat.size > maxHistoryBytes) {
      if (requireComplete) throw new Error("history_incomplete");
      if (!stat.isFile() || stat.size > maxSessionBytes) continue;
      break;
    }
    total += stat.size; selected.push({ path, name });
  }
  const sources = [];
  for (const { path } of selected.reverse()) {
    const handle = await open(path, constants.O_RDONLY | (constants.O_NOFOLLOW || 0));
    try { sources.push({ path, source: await handle.readFile({ encoding: "utf8" }) }); }
    finally { await handle.close(); }
  }
  return sources;
}

export function parseSessionJSONL(source) {
  const entries = parseEntries(source);
  const branch = activeBranch(entries);
  const terminalTurnIDs = new Set(branch.filter(entry => entry.type === "custom" && entry.customType === "tugantry.turn_terminal" && validTurnTerminal(entry.data)).map(entry => entry.data.turnId));
  const turns = [];
  let turn = null;
  let turnCanAcceptGuidance = false;
  let modelFailureProjected = false;
  let actorUsername = "";
  let pendingGuidance = null;
  const finalizedTurns = new Map();
  const finalizedRuns = new Set();
  for (const entry of branch) {
    if (entry.type === "custom" && entry.customType === "tugantry.turn_terminal") {
      const terminal = entry.data;
      if (!validTurnTerminal(terminal) || !turn || terminal.turnId !== turn.id ||
          finalizedTurns.has(turn.id) || finalizedRuns.has(terminal.runId)) continue;
      finalizedTurns.set(turn.id, historyTerminalEvent(terminal));
      finalizedRuns.add(terminal.runId);
      modelFailureProjected = false;
      turnCanAcceptGuidance = false;
      pendingGuidance = null;
      continue;
    }
    if (entry.type === "custom" && entry.customType === "tugantry.turn_actor") {
      const username = entry.data?.username;
      actorUsername = typeof username === "string" && /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(username) ? username : "";
      continue;
    }
    if (entry.type === "custom" && entry.customType === "tugantry.turn_guidance") {
      const id = entry.data?.id;
      const createdAt = entry.data?.createdAt;
      pendingGuidance = typeof id === "string" && /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/.test(id)
        ? { id, ...(typeof createdAt === "string" ? { createdAt } : {}) }
        : null;
      continue;
    }
    if (entry.type === "custom" && entry.customType === "tugantry.turn_guidance_cancelled") {
      if (pendingGuidance?.id === entry.data?.id) pendingGuidance = null;
      continue;
    }
    if (entry.type === "compaction") {
      if (turn) {
        turn.events.push(buildCompactionEvent({
          id: entry.id || `compact-${turn.events.length + 1}`,
          reason: "auto",
          tokensBefore: entry.tokensBefore,
          timestamp: entry.timestamp,
        }));
      }
      continue;
    }
    if (entry.type !== "message" || !entry.message) continue;
    const message = entry.message;
    if (message.role === "user") {
      const text = contentText(message.content);
      const createdAt = entry.timestamp || new Date(message.timestamp || 0).toISOString();
      if (turn && !terminalTurnIDs.has(entry.id) && (pendingGuidance || turnCanAcceptGuidance)) {
        turn.events.push({ type: "user_guidance", data: { id: pendingGuidance?.id || entry.id, message: text, createdAt: pendingGuidance?.createdAt || createdAt, ...(actorUsername ? { actorUsername } : {}) } });
      } else {
        turn = { id: entry.id, message: text, events: [], createdAt };
        if (actorUsername) turn.actorUsername = actorUsername;
        turns.push(turn);
        modelFailureProjected = false;
      }
      pendingGuidance = null;
      actorUsername = "";
      turnCanAcceptGuidance = true;
      continue;
    }
    if (!turn) continue;
    if (message.role === "assistant") {
      const failed = message.stopReason !== "aborted" && (message.stopReason === "error" || typeof message.errorMessage === "string");
      const recovered = !failed && ["stop", "length", "toolUse", "tool_use", "aborted"].includes(message.stopReason);
      if (modelFailureProjected && recovered) {
        // Only the current Turn's transient model errors are superseded.
        // Native Session records and diagnostic logs remain unchanged; do not
        // turn this history projection into an authoritative Run terminal.
        turn.events = turn.events.filter(event => event.type !== "error" || event.data?.code !== "pi_rejected");
        modelFailureProjected = false;
      }
      appendAssistant(turn.events, message, failed);
      if (message.stopReason === "aborted") turn.events.push({ type: "error", data: { code: "aborted" } });
      if (failed) modelFailureProjected = true;
      turnCanAcceptGuidance = message.stopReason === "toolUse" || message.stopReason === "tool_use";
    }
    if (message.role === "toolResult") appendToolResult(turn.events, message);
  }
  for (const turn of turns) {
    const terminal = finalizedTurns.get(turn.id);
    // Partial output with an unknown stop reason does not prove recovery.
    const outcome = terminal || turn.events.findLast(event => event.type === "error" && event.data?.code === "pi_rejected");
    if (!outcome) continue;
    turn.events = turn.events.filter(event => event.type !== "error" ||
      (event.data?.code !== "pi_rejected" && (!terminal || event.data?.code !== "aborted")));
    turn.events.push(outcome);
  }
  return turns;
}

export function validTurnTerminal(value) {
  return value && typeof value.turnId === "string" && value.turnId.length > 0 && value.turnId.length <= 128 &&
    typeof value.runId === "string" && /^[a-f0-9]{32}$/.test(value.runId) &&
    (value.type === "done" || (value.type === "error" && typeof value.code === "string" && /^[a-z][a-z0-9_]{0,63}$/.test(value.code)));
}

export function requestSizeDetails(data) {
  if (data?.code !== "pi_rejected" || data.reason !== "model_request_too_large" ||
      !["local", "upstream"].includes(data.source) || data.retryable !== false) return undefined;
  const bytes = key => Number.isSafeInteger(data[key]) && data[key] >= 0 ? { [key]: data[key] } : {};
  return { reason: data.reason, source: data.source, retryable: false, ...bytes("requestBytes"), ...bytes("limitBytes") };
}

export function historyTerminalEvent(terminal) {
  const data = terminal.type === "done" ? { reason: "complete" } : { code: terminal.code, ...requestSizeDetails(terminal) };
  if ((terminal.type === "done" || ["scm_pr_preparation_incomplete", "aborted", "pi_rejected"].includes(terminal.code)) &&
      typeof terminal.scmAnswer === "string" && Buffer.byteLength(terminal.scmAnswer) <= 12 * 1024) data.scmAnswer = terminal.scmAnswer;
  return { type: terminal.type, data };
}

export function piTurnCompletedAfterJSONL(source, expectedMessage, startedAt) {
  if (typeof expectedMessage !== "string" || !Number.isFinite(startedAt)) return false;
  const branch = activeBranch(parseEntries(source));
  let userIndex = -1;
  for (let index = branch.length - 1; index >= 0; index -= 1) {
    const entry = branch[index];
    if (entry?.type !== "message" || entry.message?.role !== "user" || contentText(entry.message.content) !== expectedMessage) continue;
    const createdAt = Date.parse(entry.timestamp || new Date(entry.message.timestamp || 0).toISOString());
    if (Number.isFinite(createdAt) && createdAt >= startedAt - 1000) {
      userIndex = index;
      break;
    }
  }
  if (userIndex < 0) return false;
  let finalAssistant = null;
  for (const entry of branch.slice(userIndex + 1)) {
    if (entry?.type !== "message" || !entry.message) continue;
    if (entry.message.role === "user") break;
    if (entry.message.role === "assistant") finalAssistant = entry.message;
  }
  return finalAssistant?.stopReason === "stop" && typeof finalAssistant.errorMessage !== "string";
}

function parseEntries(source) {
  const lines = source.split("\n").filter(Boolean);
  return lines.flatMap((line, index) => {
    try { return [JSON.parse(line)]; }
    catch (error) { if (index === lines.length - 1) return []; throw error; }
  });
}

function activeBranch(entries) {
  const byId = new Map(entries.filter((entry) => typeof entry.id === "string").map((entry) => [entry.id, entry]));
  let cursor = [...entries].reverse().find((entry) => typeof entry.id === "string");
  const branch = [];
  const seen = new Set();
  while (cursor && !seen.has(cursor.id)) {
    seen.add(cursor.id); branch.push(cursor); cursor = typeof cursor.parentId === "string" ? byId.get(cursor.parentId) : null;
  }
  branch.reverse();
  return branch;
}

function appendAssistant(events, message, failed) {
  for (const content of Array.isArray(message.content) ? message.content : []) {
    if (content?.type === "thinking" && typeof content.thinking === "string") {
      events.push({ type: "thinking_start", data: {} }, { type: "thinking_delta", data: content.thinking }, { type: "thinking_end", data: {} });
    } else if (content?.type === "text" && typeof content.text === "string" && content.text.trim()) {
      events.push({ type: "text_delta", data: content.text });
    } else if (content?.type === "toolCall" && typeof content.id === "string" && typeof content.name === "string") {
      events.push({ type: "tool_start", data: { id: content.id, name: content.name, summary: summarize(content.name, content.arguments), state: "running" } });
    }
  }
  if (failed) events.push({ type: "error", data: { code: "pi_rejected", historyOnly: true } });
}

function appendToolResult(events, message) {
  if (typeof message.toolCallId !== "string" || typeof message.toolName !== "string") return;
  const output = contentText(message.content);
  events.push({ type: "tool_end", data: { id: message.toolCallId, name: message.toolName, output, state: message.isError ? "failed" : "completed" } });
  if (!message.isError) events.push(...artifactEventsFromToolOutput(output));
}

function contentText(content) {
  return Array.isArray(content) ? content.filter((part) => part?.type === "text" && typeof part.text === "string").map((part) => part.text).join("\n") : "";
}

function summarize(name, args) {
  if (!args || typeof args !== "object") return "";
  if (name === "bash" && typeof args.command === "string") return args.command.slice(0, 2048);
  for (const key of ["path", "filePath", "file_path"]) if (typeof args[key] === "string") return args[key].slice(0, 2048);
  return "";
}
