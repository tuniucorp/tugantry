import { createHash } from "node:crypto";
import { readHistoryRecord, readHistoryText } from "./history-jsonl.mjs";
import { buildCompactionEvent } from "./context-usage.mjs";

import { withPublicationReader } from "./file-publications.mjs";

export const conversationPageBytes = 64 * 1024;

export function historyEncodedBytes(value) {
  return Buffer.byteLength(JSON.stringify(value).replace(/[<>&\u2028\u2029]/gu, value => `\\u${value.charCodeAt(0).toString(16).padStart(4, "0")}`));
}

export function createProjectionTables(db) {
  db.exec(`CREATE TABLE projection (turn_key INTEGER NOT NULL, lane TEXT NOT NULL, position INTEGER NOT NULL, payload TEXT NOT NULL, PRIMARY KEY(turn_key,lane,position));
    CREATE TABLE projected_turns (turn_key INTEGER PRIMARY KEY);`);
}

export function projectionCursor(snapshot, key, lane, position = 0, chunk = 0) {
  return Buffer.from(JSON.stringify([3, snapshot, key, lane, position, chunk])).toString("base64url");
}

export function parseProjectionCursor(value, snapshot, section) {
  let parts;
  try { parts = JSON.parse(Buffer.from(value, "base64url").toString()); } catch { throw new Error("invalid_history_cursor"); }
  if (typeof value !== "string" || value.length > 512 || !Array.isArray(parts) || parts.length !== 6 ||
      projectionCursor(parts[1], parts[2], parts[3], parts[4], parts[5]) !== value || parts[0] !== 3 ||
      !/^[a-f0-9]{32}$/.test(parts[1]) || !Number.isSafeInteger(parts[2]) || parts[2] < 1 ||
      !/^(page|input|content|p[1-9][0-9]*)$/.test(parts[3]) ||
      !parts.slice(4).every(number => Number.isSafeInteger(number) && number >= 0) ||
      (section === "page" ? parts[3] !== "page" || parts[4] !== 0 || parts[5] !== 0
        : section === "content" ? !["input", "content"].includes(parts[3]) : !/^p[1-9][0-9]*$/.test(parts[3]))) throw new Error("invalid_history_cursor");
  if (parts[1] !== snapshot) throw new Error("history_snapshot_changed");
  return { key: parts[2], lane: parts[3], position: parts[4], chunk: parts[5] };
}

export function uniqueHistoryTurn(cache, id) {
  return !cache.db.prepare("SELECT 1 FROM turns WHERE id=? LIMIT 1 OFFSET 1").get(id);
}

function publicTurn(cache, turn) {
  return {
    id: uniqueHistoryTurn(cache, turn.id) ? turn.id : `pi-${createHash("sha256").update(turn.source).digest("hex").slice(0, 12)}:${turn.id}`,
    message: "", events: [], createdAt: turn.created_at, engine: "pi",
    ...(turn.actor ? { actorUsername: turn.actor } : {}), inputDigest: turn.input_digest,
  };
}

function category(name) {
  const value = String(name || "").toLowerCase();
  if (["apply_patch", "edit", "filechange", "write", "write_file"].includes(value)) return "write";
  if (["read", "read_file", "view_image"].includes(value)) return "read";
  if (["bash", "commandexecution", "exec_command", "shell"].includes(value)) return "bash";
  return "other";
}

// Index only display metadata and source offsets. Bodies remain in the original
// files. A process batch occupies one main-lane item even with thousands of tools.
function ensureProjection(cache, turn) {
  const { db } = cache;
  if (db.prepare("SELECT 1 FROM projected_turns WHERE turn_key=?").get(turn.key)) return;
  db.prepare("DELETE FROM projection WHERE turn_key=?").run(turn.key);
  const rows = db.prepare("SELECT b.*,r.metadata FROM branch b JOIN records r ON r.source=b.source AND r.seq=b.seq WHERE turn_key=? ORDER BY position");
  const publications = cache.publicationRevision ? withPublicationReader(cache.taskRoot, lookup => lookup("pi", turn.id)) : null;
  const results = new Map();
  const calls = new Set();
  for (const row of rows.iterate(turn.key)) {
    const meta = JSON.parse(row.metadata);
    if (meta.role === "toolResult" && meta.toolCallId) results.set(meta.toolCallId, { source: row.source, seq: row.seq, failed: meta.toolFailed });
    if (meta.role === "assistant") for (const part of meta.displayParts || []) if (part.type === "toolCall" && part.id && part.name) calls.add(part.id);
  }
  const counts = new Map();
  const insert = db.prepare("INSERT INTO projection VALUES(?,?,?,?)");
  const add = (lane, item) => {
    const position = counts.get(lane) || 0;
    insert.run(turn.key, lane, position, JSON.stringify(item));
    counts.set(lane, position + 1);
    return position;
  };
  let batch = null, batchNumber = 0;
  const finishBatch = () => {
    if (!batch) return;
    db.prepare("UPDATE projection SET payload=? WHERE turn_key=? AND lane='content' AND position=?")
      .run(JSON.stringify({ kind: "process", lane: batch.lane, names: [...batch.names], preview: batch.preview }), turn.key, batch.position);
    batch = null;
  };
  const process = (item, preview, name) => {
    if (!batch) {
      const lane = `p${++batchNumber}`;
      batch = { lane, position: add("content", { kind: "process", lane }), names: new Set(), preview: "" };
    }
    if (name) batch.names.add(category(name));
    batch.preview = (preview || "").slice(0, 240);
    add(batch.lane, item);
  };
  function addEvents(events) {
    for (const event of events || []) { finishBatch(); add("content", { kind: "event", event }); }
  }
  const anchored = new Set();
  function addPublications(call) {
    if (!publications?.calls.has(call) || anchored.has(call)) return;
    anchored.add(call);
    addEvents(publications.calls.get(call));
  }
  let aborted = false;
  for (const row of rows.iterate(turn.key)) {
    const meta = JSON.parse(row.metadata);
    const reference = { source: row.source, seq: row.seq };
    if (row.position === 0 && turn.attachment_seq !== null) {
      add("input", { kind: "aux", source: "turn-attachments.jsonl", seq: turn.attachment_seq });
    } else if (meta.role === "user") {
      const lane = row.position === 0 ? "input" : "content";
      const guidance = row.guidance_id ? { id: row.guidance_id, createdAt: row.guidance_at, ...(row.actor ? { actorUsername: row.actor } : {}) } : undefined;
      if (guidance) finishBatch();
      if (row.guidance_seq !== null) add(lane, { kind: "aux", source: "guidance-attachments.jsonl", seq: row.guidance_seq, guidance });
      else {
        let separator = "";
        for (const [part, item] of (meta.displayParts || []).entries()) if (item.type === "text") {
          add(lane, { kind: "text", ...reference, part, input: lane === "input", guidance, separator }); separator = "\n";
        }
      }
    } else if (meta.role === "assistant") {
      for (const [part, item] of (meta.displayParts || []).entries()) {
        if (item.type === "text" && item.nonblank) {
          finishBatch(); add("content", { kind: "text", ...reference, part });
        } else if (item.type === "thinking") {
          process({ kind: "thinking", ...reference, part }, item.preview);
        } else if (item.type === "toolCall" && item.id && item.name) {
          const result = results.get(item.id);
          process({ kind: "tool", id: item.id, name: item.name, summary: item.summary, result,
            state: result ? result.failed ? "failed" : "completed" : "stopped" }, item.summary, item.name);
          if (!result) addPublications(item.id);
        }
      }
      if (meta.stopReason) aborted = meta.stopReason === "aborted";
    } else if (meta.type === "compaction") {
      finishBatch();
      add("content", {
        kind: "event",
        event: buildCompactionEvent({
          id: meta.id || `compact-${row.seq}`,
          reason: "auto",
          tokensBefore: meta.tokensBefore,
          timestamp: meta.createdAt,
        }),
      });
    } else if (meta.role === "toolResult") {
      if (meta.toolCallId && meta.toolName && !calls.has(meta.toolCallId)) process({
        kind: "tool", id: meta.toolCallId, name: meta.toolName, result: reference,
        state: meta.toolFailed ? "failed" : "completed",
      }, "", meta.toolName);
      addPublications(meta.toolCallId);
      addEvents(meta.artifacts?.filter(event => !publications?.isRecorded(event)));
    }
  }
  if (publications && anchored.size < publications.calls.size && uniqueHistoryTurn(cache, turn.id))
    addEvents(publications.eventsWithoutAnchor(anchored));
  finishBatch();
  if (turn.outcome) add("content", { kind: "event", event: JSON.parse(turn.outcome) });
  else if (aborted) add("content", { kind: "event", event: { type: "error", data: { code: "aborted" } } });
  db.prepare("INSERT INTO projected_turns VALUES(?)").run(turn.key);
}

function appendEvents(events, additions) {
  for (const event of additions) {
    const last = events.at(-1);
    if (["text_delta", "thinking_delta"].includes(event.type) && last?.type === event.type) last.data += event.data;
    else if (event.type === "user_guidance" && last?.type === event.type && last.data.id === event.data.id) {
      last.data = { ...last.data, message: last.data.message + event.data.message };
    } else events.push(event);
  }
}

async function readLane(cache, turn, lane, from, budget, io) {
  const get = cache.db.prepare("SELECT payload FROM projection WHERE turn_key=? AND lane=? AND position=?");
  const recordCache = new Map();
  const record = (item) => {
    const key = `${item.source}:${item.seq}`;
    if (!recordCache.has(key)) {
      const row = cache.db.prepare("SELECT start,length,metadata FROM records WHERE source=? AND seq=?").get(item.source, item.seq);
      if (!row) throw new Error("history_snapshot_changed");
      recordCache.set(key, { ...row, meta: JSON.parse(row.metadata) });
    }
    return recordCache.get(key);
  };
  let position = from.position, chunk = from.chunk;
  let result = { message: "", events: [] }, accepted = false;
  for (;;) {
    const row = get.get(turn.key, lane, position);
    if (!row) {
      if (chunk) throw new Error("invalid_history_cursor");
      return { ...result, next: null };
    }
    const item = JSON.parse(row.payload);
    let piece = { message: "", events: [] }, nextChunk = 0;
    if (item.kind === "text" || item.kind === "thinking") {
      const source = record(item), part = source.meta.displayParts[item.part];
      if (!part?.span || chunk >= part.span.cuts.length) throw new Error("invalid_history_cursor");
      const text = (chunk === 0 ? item.separator || "" : "") + await readHistoryText(await io.handle(item.source), source.start, part.span, chunk);
      nextChunk = chunk + 1 < part.span.cuts.length ? chunk + 1 : 0;
      if (item.input) piece.message = text;
      else if (item.guidance) piece.events = [{ type: "user_guidance", data: { ...item.guidance, message: text } }];
      else if (item.kind === "thinking") piece.events = [
        ...(chunk === 0 ? [{ type: "thinking_start", data: {} }] : []), { type: "thinking_delta", data: text },
        ...(!nextChunk ? [{ type: "thinking_end", data: {} }] : []),
      ];
      else piece.events = [{ type: "text_delta", data: text }];
    } else if (item.kind === "aux") {
      const value = await io.aux(item.source, item.seq);
      let end = Math.min(value.message.length, chunk + 1024);
      if (end < value.message.length && /[\ud800-\udbff]/u.test(value.message[end - 1])) end--;
      if (chunk > value.message.length) throw new Error("invalid_history_cursor");
      const message = value.message.slice(chunk, end);
      nextChunk = end < value.message.length ? end : 0;
      if (item.guidance) piece.events = [{ type: "user_guidance", data: { ...item.guidance, message,
        ...(chunk === 0 ? { attachments: value.attachments, runId: value.runId, createdAt: value.createdAt } : {}) } }];
      else { piece.message = message; if (chunk === 0) piece.attachments = value.attachments; }
    } else {
      if (chunk) throw new Error("invalid_history_cursor");
      if (item.kind === "process") piece.events = [{ type: "history_process", data: {
        id: item.lane, names: item.names, preview: item.preview,
        cursor: projectionCursor(cache.snapshot, turn.key, item.lane),
      } }];
      else if (item.kind === "tool") {
        let output = "", truncated = false;
        if (item.result) {
          const source = record(item.result);
          const read = await readHistoryRecord(await io.handle(item.result.source), source.start, source.length, { from: 0, to: 1 }, source.meta.skippedRanges);
          const event = read.output.flatMap(piece => piece.events || []).find(event => event.type === "tool_end");
          output = event?.data.output || ""; truncated = Boolean(event?.data.truncated);
        }
        piece.events = [{ type: "tool_end", data: { id: item.id, name: item.name, summary: item.summary, state: item.state, output, truncated } }];
      } else if (item.kind === "event") piece.events = [item.event.scmSource ? await io.terminal(turn, item.event) : item.event];
    }
    const candidate = { ...result, ...piece, message: result.message + piece.message, events: result.events.map(event => ({ ...event, ...(typeof event.data === "object" ? { data: { ...event.data } } : {}) })) };
    appendEvents(candidate.events, piece.events);
    if (historyEncodedBytes(candidate) > budget && accepted) return { ...result, next: { position, chunk } };
    if (historyEncodedBytes(candidate) > budget && !/^p[1-9]/.test(lane)) throw new Error("history_incomplete");
    result = candidate; accepted = true;
    if (nextChunk) chunk = nextChunk;
    else { position++; chunk = 0; }
  }
}

export async function buildConversationPage(cache, before, section, io) {
  const { db, snapshot } = cache;
  const page = { turns: [], nextCursor: "", hasMore: false, pagination: "cursor-v3", formatVersion: 3, state: "empty", snapshot };
  const current = before ? parseProjectionCursor(before, snapshot, section || "page") : null;
  let turn = current ? db.prepare("SELECT * FROM turns WHERE key=?").get(current.key) : db.prepare("SELECT * FROM turns WHERE units>0 ORDER BY time DESC,id DESC,key DESC LIMIT 1").get();
  if (current && !turn || section && !current) throw new Error("invalid_history_cursor");
  if (section) {
    await io.handle(turn.source);
    ensureProjection(cache, turn);
    if (!db.prepare("SELECT 1 FROM projection WHERE turn_key=? AND lane=? AND position=?").get(turn.key, current.lane, current.position)) throw new Error("invalid_history_cursor");
    const content = await readLane(cache, turn, current.lane, current, conversationPageBytes, io);
    const field = section === "process" ? "detailCursor" : current.lane === "input" ? "inputCursor" : "contentCursor";
    const next = content.next ? projectionCursor(snapshot, turn.key, current.lane, content.next.position, content.next.chunk) : "";
    return { ...page, state: "ready", turns: [{ ...publicTurn(cache, turn), message: content.message, events: content.events, readCursor: before, [field]: next }] };
  }
  while (turn && page.turns.length < 6) {
    let item;
    if (turn.source === "member-chat.jsonl") {
      const row = db.prepare("SELECT seq FROM records WHERE source=? AND id=?").get(turn.source, turn.id);
      const value = await io.aux(turn.source, row.seq);
      item = { ...publicTurn(cache, turn), kind: "chat", message: value.message };
    } else {
      await io.handle(turn.source);
      ensureProjection(cache, turn);
      const input = await readLane(cache, turn, "input", { position: 0, chunk: 0 }, 8192, io);
      const content = await readLane(cache, turn, "content", { position: 0, chunk: 0 }, conversationPageBytes - historyEncodedBytes(input) - 2048, io);
      item = { ...publicTurn(cache, turn), message: input.message, events: content.events, ...(input.attachments ? { attachments: input.attachments } : {}),
        contentCursor: content.next ? projectionCursor(snapshot, turn.key, "content", content.next.position, content.next.chunk) : "",
        inputCursor: input.next ? projectionCursor(snapshot, turn.key, "input", input.next.position, input.next.chunk) : "" };
    }
    const next = db.prepare("SELECT * FROM turns WHERE units>0 AND (time<? OR (time=? AND (id<? OR (id=? AND key<?)))) ORDER BY time DESC,id DESC,key DESC LIMIT 1").get(turn.time, turn.time, turn.id, turn.id, turn.key);
    const candidate = { ...page, state: "ready", turns: [item, ...page.turns], nextCursor: next ? projectionCursor(snapshot, next.key, "page") : "", hasMore: Boolean(next) };
    if (historyEncodedBytes(candidate) > conversationPageBytes && page.turns.length) break;
    if (historyEncodedBytes(candidate) > 96_000) throw new Error("history_incomplete");
    Object.assign(page, candidate); turn = next;
  }
  return page;
}
