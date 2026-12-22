import { createHash } from "node:crypto";
import { jsonParser } from "stream-json/core/parser.js";
import { none, isMany } from "stream-chain/core";

import { artifactEventsFromToolOutput } from "./artifact-event.mjs";
import { buildCompactionEvent, extractMessageContextTokens } from "./context-usage.mjs";

export const historyReadChunkBytes = 64 * 1024;
export const historyTextChunkChars = 1024;
// Policy 3 allows 150 MiB of images per turn, or 200 MiB as Base64.
const maxHistoryRecordBytes = 256 * 1024 * 1024;
const maxParsedRecordBytes = 32 * 1024 * 1024;
const metadataLimit = 4096;
const requestSizeFields = new Set(["data.reason", "data.source", "data.retryable", "data.requestBytes", "data.limitBytes"]);
const contextUsageFields = new Set(["tokensBefore", "data.systemTokens", "data.compactedTokens", "message.usage.totalTokens", "message.usage.input", "message.usage.output", "message.usage.cacheRead", "message.usage.cacheWrite"]);
const outputLimit = 65536;

export function historyMessageDigest(message) {
  return createHash("sha256").update(message, "utf16le").digest("hex");
}

// The parser never packs strings. In particular, a base64 image in a single
// JSONL record does not become a JavaScript string or an indexed body copy.
function recordReader({ from = 0, to = 0 } = {}) {
  const parse = jsonParser({ packValues: false });
  const decoder = new TextDecoder("utf-8", { fatal: true });
  const stack = [];
  const meta = {};
  const parts = [];
  let scalar = null;
  let part = null;
  let partPosition = 0;
  let textParts = 0;
  let userHash = createHash("sha256");
  let toolOutput = "";
  let outputTruncated = false;
  let rootEnded = false;
  let rootObject = false;
  let stringOrdinal = 0;
  let rawOrdinal = 0;
  let rawOffset = 0;
  let parsedBytes = 0;
  let rawStart = -1;
  let rawEscaped = false;
  let rawPlainString = true;
  const ignoredStrings = new Set();
  const skippedRanges = [];
  const rawStringsByOrdinal = new Map();
  let rawString = null;
  let unicodeDigits = 0, unicodeValue = 0, highSurrogate = false;

  function rawStrings(bytes) {
    for (let index = 0; index < bytes.length; index += 1) {
      const byte = bytes[index];
      if (rawStart < 0) {
        if (byte === 34) {
          rawStart = rawOffset + index + 1; rawOrdinal += 1; rawPlainString = true;
          rawString = { start: rawStart, end: rawStart, cuts: [rawStart] };
          rawStringsByOrdinal.set(rawOrdinal, rawString);
          highSurrogate = false;
        }
      } else if (unicodeDigits) {
        unicodeValue = unicodeValue * 16 + parseInt(String.fromCharCode(byte), 16);
        if (--unicodeDigits === 0) highSurrogate = unicodeValue >= 0xd800 && unicodeValue <= 0xdbff;
      } else if (rawEscaped) {
        rawEscaped = false;
        if (byte === 117) { unicodeDigits = 4; unicodeValue = 0; }
        else highSurrogate = false;
      } else if (byte === 92) { rawEscaped = true; rawPlainString = false; }
      else if (byte === 34) {
        if (rawOffset + index - rawStart > historyReadChunkBytes && ignoredStrings.has(rawOrdinal)) {
          if (skippedRanges.length >= 4096) throw new Error("history_unavailable");
          skippedRanges.push([rawStart, rawOffset + index]);
        }
        ignoredStrings.delete(rawOrdinal);
        rawString.end = rawOffset + index;
        rawStart = -1;
      } else {
        highSurrogate = false;
        if (!(byte >= 65 && byte <= 90 || byte >= 97 && byte <= 122 || byte >= 48 && byte <= 57 || byte === 43 || byte === 47 || byte === 61)) rawPlainString = false;
      }
      // Checkpoints are inside a JSON string, after a complete escape/code point.
      // They let display reads seek directly instead of parsing a 32 MiB record
      // for every small page. The streaming parser still validates all bytes.
      const next = bytes[index + 1];
      if (rawStart >= 0 && !rawEscaped && !unicodeDigits && !highSurrogate && next !== undefined &&
          (next & 0xc0) !== 0x80 && next !== 34 && rawOffset + index + 1 - rawString.cuts.at(-1) >= 1024) {
        rawString.cuts.push(rawOffset + index + 1);
      }
    }
    rawOffset += bytes.length;
  }

  function valuePath() {
    const parent = stack.at(-1);
    return parent ? [...parent.path, parent.array ? parent.index++ : parent.key] : [];
  }
  function keepUnit(value, position) {
    if (position >= from && position < to) part.units.push(value);
  }
  function textPiece(value, last = false) {
    if (!value && !last) return;
    keepUnit({ value, first: part.piece === 0, last }, partPosition + part.piece);
    part.piece += 1;
  }
  function textChunk(value) {
    part.nonblank ||= /\S/u.test(value);
    userHash.update(value, "utf16le");
    if (toolOutput.length < outputLimit) {
      const remaining = outputLimit - toolOutput.length;
      toolOutput += value.slice(0, remaining);
      outputTruncated ||= value.length > remaining;
    }
    else if (value) outputTruncated = true;
    // One extra chunk is held so the final chunk can carry the end marker.
    part.pending += value;
    while (part.pending.length > historyTextChunkChars) {
      let end = historyTextChunkChars;
      const code = part.pending.charCodeAt(end - 1);
      if (code >= 0xd800 && code <= 0xdbff) end -= 1;
      textPiece(part.pending.slice(0, end));
      part.pending = part.pending.slice(end);
    }
  }
  function scalarStart(path, kind) {
    if (kind === "string" && path.length === 2 && path[0] === "data" && path[1] === "scmAnswer") meta.hasSCMAnswer = true;
    const contentField = path.length === 4 && path[0] === "message" && path[1] === "content" &&
      (path[3] === "text" || path[3] === "thinking");
    const joined = path.join(".");
    const wanted = ["id", "parentId", "type", "timestamp", "customType", "kind", "createdAt", "actorUsername", "engine"].includes(joined) ||
      ["message.role", "message.timestamp", "message.stopReason", "message.errorMessage", "message.toolCallId", "message.toolName", "message.isError", "data.id", "data.createdAt", "data.username", "data.turnId", "data.runId", "data.type", "data.code"].includes(joined) ||
      requestSizeFields.has(joined) || contextUsageFields.has(joined) ||
      (part && path.length === 4 && ["type", "id", "name"].includes(path[3])) ||
      (part && path.length === 5 && path[3] === "arguments" && ["command", "path", "filePath", "file_path"].includes(path[4]));
    scalar = { path, kind, wanted, contentField, value: "", overflow: false };
    if (contentField) {
      if (kind !== "string") throw new Error("history_unavailable");
      if (!part || part.field) throw new Error("history_unavailable");
      part.field = path[3];
      part.span = rawStringsByOrdinal.get(stringOrdinal) || rawString;
      part.hashBefore = userHash.copy();
      if (textParts && path[3] === "text") {
        userHash.update("\n", "utf16le");
        if (toolOutput.length < outputLimit) toolOutput += "\n";
      }
    }
    if (kind === "string" && !wanted && !contentField && stringOrdinal === rawOrdinal && rawStart >= 0) ignoredStrings.add(stringOrdinal);
  }
  function scalarChunk(value) {
    if (scalar.contentField) {
      if ((part.preview || "").length < 240) part.preview = (part.preview || "") + value.slice(0, 240 - (part.preview || "").length);
      textChunk(value);
    }
    else if (scalar.wanted) {
      const remaining = metadataLimit - scalar.value.length;
      scalar.value += value.slice(0, remaining);
      scalar.overflow ||= value.length > remaining;
    }
  }
  function scalarEnd(directValue) {
    if (scalar.contentField) {
      textPiece(part.pending, true);
      part.pending = "";
    } else if (scalar.wanted) {
      const path = scalar.path;
      const value = directValue === undefined ? scalar.value : directValue;
      const summary = path.length === 5 && path[3] === "arguments";
      // Other custom entries may use the same field names for arbitrary text.
      const joined = path.join(".");
      if (scalar.overflow && (requestSizeFields.has(joined) || contextUsageFields.has(joined))) { scalar = null; return; }
      if (scalar.overflow && !summary && joined !== "message.errorMessage") throw new Error("history_unavailable");
      if (part && path.length === 4) part[path[3]] = value;
      else if (summary) part.summary ||= value;
      else meta[joined] = value;
    }
    scalar = null;
  }
  function tokens(result) {
    if (!isMany(result)) return;
    for (const token of result.values) {
      switch (token.name) {
        case "startObject": case "startArray": {
          const path = valuePath();
          if (stack.length >= 64) throw new Error("history_unavailable");
          if (!path.length) rootObject = token.name === "startObject";
          stack.push({ path, array: token.name === "startArray", index: 0, key: "" });
          if (path.length === 3 && path[0] === "message" && path[1] === "content") {
            if (parts.length >= 4096) throw new Error("history_unavailable");
            part = { type: "", units: [], piece: 0, pending: "", nonblank: false };
          }
          break;
        }
        case "endObject": case "endArray": {
          const item = stack.pop();
          if (!item) throw new Error("history_unavailable");
          if (part && item.path.length === 3 && item.path[0] === "message" && item.path[1] === "content") {
            if (part.type === "text" || part.type === "thinking") {
              if (part.type === "text" && part.field === "text") textParts += 1;
              else userHash = part.hashBefore || userHash;
              partPosition += part.piece;
            } else {
              userHash = part.hashBefore || userHash;
              part.units = [];
              part.piece = part.type === "toolCall" ? 1 : 0;
              if (part.piece && partPosition >= from && partPosition < to) part.units.push({ tool: true });
              partPosition += part.piece;
            }
            parts.push(part);
            part = null;
          }
          if (!stack.length) rootEnded = true;
          break;
        }
        case "startKey": stringOrdinal += 1; stack.at(-1).key = ""; break;
        case "endKey": break;
        case "startString": stringOrdinal += 1; scalarStart(valuePath(), "string"); break;
        case "endString": scalarEnd(); break;
        case "startNumber": scalarStart(valuePath(), "number"); break;
        case "numberChunk": scalarChunk(token.value); break;
        case "endNumber": scalarEnd(Number(scalar.value)); break;
        case "stringChunk":
          if (scalar) scalarChunk(token.value);
          else {
            const item = stack.at(-1);
            item.key += token.value;
            if (item.key.length > metadataLimit) throw new Error("history_unavailable");
          }
          break;
        case "trueValue": case "falseValue": case "nullValue":
          scalarStart(valuePath(), "literal"); scalarEnd(token.value); break;
      }
    }
  }
  return {
    write(bytes) {
      // Once a discarded string is known to contain plain base64, validate
      // each continuation block directly. Avoid allocating thousands of SAX
      // stringChunk objects for bytes that cannot affect the projection. A
      // quote, escape, non-ASCII byte or control always returns to the parser.
      if (rawStart >= 0 && rawPlainString && !rawEscaped && ignoredStrings.has(rawOrdinal) && /^[A-Za-z0-9+/=]+$/.test(bytes.toString("latin1"))) {
        rawOffset += bytes.length;
        return;
      }
      parsedBytes += bytes.length;
      if (parsedBytes > maxParsedRecordBytes) throw new Error("history_incomplete");
      rawStrings(bytes); tokens(parse(decoder.decode(bytes, { stream: true })));
      rawStringsByOrdinal.clear();
    },
    finish() {
      tokens(parse(decoder.decode()));
      tokens(parse(none));
      if (!rootEnded || !rootObject || stack.length || typeof meta.type !== "string") throw new Error("history_unavailable");
      if (meta.type === "message" && (typeof meta.id !== "string" || !meta.id || typeof meta["message.role"] !== "string")) throw new Error("history_unavailable");
      const role = meta["message.role"];
      const type = meta.type;
      const error = typeof meta["message.errorMessage"] === "string";
      const date = meta.timestamp || (typeof meta["message.timestamp"] === "number" ? new Date(meta["message.timestamp"]).toISOString() : "");
      const aborted = meta["message.stopReason"] === "aborted";
      const failed = !aborted && (meta["message.stopReason"] === "error" || error);
      const tokensBefore = type === "compaction" && Number.isSafeInteger(meta.tokensBefore) && meta.tokensBefore >= 0 ? meta.tokensBefore : undefined;
      const contextTokens = type === "message" && role === "assistant" && !aborted && !failed
        ? extractMessageContextTokens({
            totalTokens: meta["message.usage.totalTokens"],
            input: meta["message.usage.input"],
            output: meta["message.usage.output"],
            cacheRead: meta["message.usage.cacheRead"],
            cacheWrite: meta["message.usage.cacheWrite"],
          })
        : null;
      const units = role === "toolResult" || type === "compaction" ? 1 : type === "message" && ["user", "assistant"].includes(role)
        ? Math.max(role === "user" ? 1 : 0, partPosition) + (role === "assistant" && aborted ? 1 : 0) : 0;
      const result = {
        id: typeof meta.id === "string" ? meta.id : "", parentId: typeof meta.parentId === "string" ? meta.parentId : "",
        type, role, createdAt: Number.isFinite(Date.parse(date)) ? date : new Date(0).toISOString(),
        stopReason: meta["message.stopReason"] || "", error, failed, units,
        ...(tokensBefore !== undefined ? { tokensBefore } : {}),
        ...(contextTokens !== null ? { contextTokens } : {}),
        digest: role === "user" ? userHash.digest("hex") : "",
        customType: meta.customType || "", actor: meta["data.username"] || "",
        terminal: meta.customType === "tugantry.turn_terminal" ? { turnId: meta["data.turnId"], runId: meta["data.runId"], type: meta["data.type"], code: meta["data.code"],
          reason: meta["data.reason"], source: meta["data.source"], retryable: meta["data.retryable"],
          requestBytes: meta["data.requestBytes"], limitBytes: meta["data.limitBytes"],
          ...(Number.isSafeInteger(meta["data.systemTokens"]) && meta["data.systemTokens"] >= 0 ? { systemTokens: meta["data.systemTokens"] } : {}),
          ...(Number.isSafeInteger(meta["data.compactedTokens"]) && meta["data.compactedTokens"] >= 0 ? { compactedTokens: meta["data.compactedTokens"] } : {}),
          ...(meta.hasSCMAnswer ? { hasSCMAnswer: true } : {}) } : undefined,
        guidanceId: meta["data.id"] || "", guidanceAt: meta["data.createdAt"] || "", skippedRanges,
        displayParts: parts.filter(item => ["text", "thinking", "toolCall"].includes(item.type)).map(item => ({
          type: item.type, ...(item.span ? { span: item.span, nonblank: item.nonblank, preview: item.preview || "" } : {}),
          ...(item.type === "toolCall" ? { id: item.id, name: item.name, summary: (item.summary || "").slice(0, 2048) } : {}),
        })),
        ...(role === "toolResult" ? {
          toolCallId: meta["message.toolCallId"], toolName: meta["message.toolName"], toolFailed: Boolean(meta["message.isError"]),
          artifacts: !meta["message.isError"] && !outputTruncated ? artifactEventsFromToolOutput(toolOutput) : [],
        } : {}),
      };
      const output = [];
      let position = 0;
      let seenText = false;
      for (const item of parts) {
        for (const unit of item.units) {
          if (role === "user") {
            if (item.type === "text") output.push({ message: (seenText && unit.first ? "\n" : "") + unit.value });
          } else if (role === "assistant") {
            if (item.type === "text") output.push({ events: item.nonblank ? [{ type: "text_delta", data: unit.value }] : [] });
            if (item.type === "thinking") output.push({ events: [
              ...(unit.first ? [{ type: "thinking_start", data: {} }] : []),
              { type: "thinking_delta", data: unit.value },
              ...(unit.last ? [{ type: "thinking_end", data: {} }] : []),
            ] });
            if (item.type === "toolCall" && typeof item.id === "string" && typeof item.name === "string") output.push({ events: [{ type: "tool_start", data: { id: item.id, name: item.name, summary: (item.summary || "").slice(0, 2048), state: "running" } }] });
          }
        }
        if (item.type === "text") seenText = true;
        position += item.piece;
      }
      if (role === "user" && !partPosition && from === 0 && to > 0) output.push({ message: "" });
      if (role === "assistant" && result.units > position && position >= from && position < to) output.push({ events: [{ type: "error", data: { code: "aborted" } }] });
      if (role === "toolResult" && from === 0 && to > 0) {
        const events = [];
        if (typeof meta["message.toolCallId"] === "string" && typeof meta["message.toolName"] === "string") {
          events.push({ type: "tool_end", data: { id: meta["message.toolCallId"], name: meta["message.toolName"], output: outputTruncated ? "" : toolOutput, truncated: outputTruncated, state: meta["message.isError"] ? "failed" : "completed" } });
          if (!meta["message.isError"] && !outputTruncated) events.push(...artifactEventsFromToolOutput(toolOutput));
        }
        output.push({ events });
      }
      if (type === "compaction" && from === 0 && to > 0) {
        output.push({ events: [buildCompactionEvent({ id: result.id || "compaction", reason: "auto", tokensBefore, timestamp: result.createdAt })] });
      }
      return { meta: result, output };
    },
  };
}

// Yields at each bounded input chunk so an index build can checkpoint and give
// the HTTP request a 202 without holding a task execution lock.
export async function* scanHistoryFile(handle, size, { start = 0, onRecord, onPartial, onChunk } = {}) {
  const buffer = Buffer.allocUnsafe(historyReadChunkBytes);
  let offset = start;
  let recordStart = start;
  let reader = recordReader();
  let nonblank = false;
  while (offset < size) {
    const { bytesRead } = await handle.read(buffer, 0, Math.min(buffer.length, size - offset), offset);
    if (!bytesRead) throw new Error("history_snapshot_changed");
    let cursor = 0;
    while (cursor < bytesRead) {
      const newline = buffer.indexOf(10, cursor);
      const end = newline >= 0 && newline < bytesRead ? newline : bytesRead;
      if (offset + end - recordStart > maxHistoryRecordBytes) throw new Error("history_incomplete");
      const bytes = buffer.subarray(cursor, end);
      nonblank ||= /\S/.test(bytes.toString("latin1"));
      if (nonblank) reader.write(bytes);
      if (end < bytesRead) {
        if (nonblank) await onRecord(reader.finish().meta, recordStart, offset + end - recordStart);
        recordStart = offset + end + 1;
        reader = recordReader(); nonblank = false;
      }
      cursor = end + 1;
    }
    onChunk?.(buffer.subarray(0, bytesRead), recordStart - offset);
    offset += bytesRead;
    yield offset;
  }
  if (recordStart < size && nonblank) {
    let metadata;
    try { metadata = reader.finish().meta; }
    catch (error) {
      if (!/^Parser\b/.test(error?.message || "") && error?.code !== "ERR_ENCODING_INVALID_ENCODED_DATA") throw error;
      onPartial?.(recordStart);
    }
    if (metadata) { await onRecord(metadata, recordStart, size - recordStart); recordStart = size; }
  }
  return recordStart;
}

export async function readHistoryRecord(handle, start, length, window, skippedRanges = []) {
  const reader = recordReader(window);
  const buffer = Buffer.allocUnsafe(historyReadChunkBytes);
  let offset = start;
  for (const [skipStart, skipEnd] of [...skippedRanges, [length, length]]) {
    const end = start + skipStart;
    while (offset < end) {
      const { bytesRead } = await handle.read(buffer, 0, Math.min(buffer.length, end - offset), offset);
      if (!bytesRead) throw new Error("history_snapshot_changed");
      reader.write(buffer.subarray(0, bytesRead)); offset += bytesRead;
    }
    offset = start + skipEnd;
  }
  return reader.finish();
}

export async function readHistoryText(handle, recordStart, span, chunk) {
  const start = span.cuts[chunk], end = span.cuts[chunk + 1] ?? span.end;
  if (!Number.isSafeInteger(start) || !Number.isSafeInteger(end) || end < start || end - start > 65536) throw new Error("history_incomplete");
  const buffer = Buffer.allocUnsafe(end - start);
  const { bytesRead } = await handle.read(buffer, 0, buffer.length, recordStart + start);
  if (bytesRead !== buffer.length) throw new Error("history_snapshot_changed");
  return JSON.parse(`"${new TextDecoder("utf-8", { fatal: true }).decode(buffer)}"`);
}
