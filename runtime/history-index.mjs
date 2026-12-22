import { constants } from "node:fs";
import { lstat, open, readdir } from "node:fs/promises";
import { createHash, randomBytes } from "node:crypto";
import { join, dirname, resolve, relative, sep } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { publicationRevision, withPublicationReader } from "./file-publications.mjs";
import { historyTerminalEvent, validTurnTerminal } from "./session-history.mjs";

import { historyMessageDigest, historyReadChunkBytes, historyTextChunkChars, readHistoryRecord, scanHistoryFile } from "./history-jsonl.mjs";
import { buildConversationPage, createProjectionTables, parseProjectionCursor, uniqueHistoryTurn } from "./history-projection.mjs";
import { buildContextUsage, compactedContextUsage, DEFAULT_PI_SYSTEM_TOKENS, resolveContextLimits } from "./context-usage.mjs";

const historyPageMaxBytes = 100_000;
const maxIndexBytes = 64 * 1024 * 1024;
const maxRecords = 100_000;
const nativeBuildBudgetMs = 15_000;
const displayIndexIdleMs = 10 * 60_000;
const caches = new Map();
let buildQueue = Promise.resolve();

const usernamePattern = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const guidancePattern = /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/;
const safeOpen = constants.O_RDONLY | (constants.O_NOFOLLOW || 0);

function sameFile(left, right) { return left && right && left.dev === right.dev && left.ino === right.ino && left.size === right.size && left.mtimeMs === right.mtimeMs && left.ctimeMs === right.ctimeMs; }
function identity(stat) { return { dev: stat.dev, ino: stat.ino, size: stat.size, mtimeMs: stat.mtimeMs, ctimeMs: stat.ctimeMs }; }
async function regular(path) {
  const stat = await lstat(path);
  if (!stat.isFile() || stat.nlink !== 1) throw new Error("history_unavailable");
  return identity(stat);
}
async function directory(path) {
  const stat = await lstat(path);
  if (!stat.isDirectory() || stat.isSymbolicLink()) throw new Error("history_unavailable");
}
async function safeParents(path, boundary) {
  const suffix = relative(resolve(boundary), resolve(path));
  if (suffix.startsWith(`..${sep}`) || suffix === "..") throw new Error("history_unavailable");
  let current = resolve(boundary);
  await directory(current);
  for (const item of suffix.split(sep).filter(Boolean)) {
    current = join(current, item);
    try { await directory(current); } catch (error) { if (error?.code === "ENOENT") break; throw error; }
  }
}

async function sourcesFor(sessionDir, taskRoot) {
  const result = [];
  let exists = true;
  try { await directory(sessionDir); } catch (error) { if (error?.code !== "ENOENT") throw error; exists = false; }
  if (exists) {
    const names = (await readdir(sessionDir)).filter((name) => name.endsWith(".jsonl")).sort();
    if (names.length > 4096) throw new Error("history_unavailable");
    for (const name of names) result.push({ name: `pi/${name}`, path: join(sessionDir, name), kind: "pi", stat: await regular(join(sessionDir, name)) });
  }
  if (taskRoot) for (const [name, kind] of [["member-chat.jsonl", "chat"], ["turn-attachments.jsonl", "attachments"], ["guidance-attachments.jsonl", "guidance"]]) {
    try { result.push({ name, path: join(taskRoot, name), kind, stat: await regular(join(taskRoot, name)) }); }
    catch (error) { if (error?.code !== "ENOENT") throw error; }
  }
  return result;
}

function createCache(key, taskRoot, mode) {
  const db = new DatabaseSync(":memory:");
  db.exec(`PRAGMA page_size=4096; PRAGMA max_page_count=16384; PRAGMA temp_store=MEMORY;
    CREATE TABLE IF NOT EXISTS config (key TEXT PRIMARY KEY, value TEXT NOT NULL);
    CREATE TABLE IF NOT EXISTS sources (name TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, digest TEXT NOT NULL, complete INTEGER NOT NULL);
    CREATE TABLE IF NOT EXISTS records (source TEXT NOT NULL, seq INTEGER NOT NULL, start INTEGER NOT NULL, length INTEGER NOT NULL, id TEXT NOT NULL, parent TEXT NOT NULL, metadata TEXT NOT NULL, active INTEGER, PRIMARY KEY(source,seq));
    -- Seek directly to the newest occurrence of a parent ID during branch traversal.
    CREATE INDEX IF NOT EXISTS record_id ON records(source,id,seq);
    CREATE TABLE IF NOT EXISTS turns (key INTEGER PRIMARY KEY, id TEXT NOT NULL, source TEXT NOT NULL, created_at TEXT NOT NULL, time INTEGER NOT NULL, actor TEXT NOT NULL, units INTEGER NOT NULL, attachment_seq INTEGER, user_digest TEXT NOT NULL, input_digest TEXT NOT NULL, outcome TEXT);
    CREATE INDEX IF NOT EXISTS turn_order ON turns(time,id,key);
    CREATE INDEX IF NOT EXISTS turn_id ON turns(id);
    CREATE TABLE IF NOT EXISTS branch (turn_key INTEGER NOT NULL, source TEXT NOT NULL, seq INTEGER NOT NULL, position INTEGER NOT NULL, units INTEGER NOT NULL, actor TEXT NOT NULL, guidance_id TEXT NOT NULL, guidance_at TEXT NOT NULL, guidance_seq INTEGER);
    CREATE INDEX IF NOT EXISTS branch_turn ON branch(turn_key,position);
    CREATE INDEX turn_user_digest ON turns(user_digest,key);
    CREATE TABLE guidance (id TEXT PRIMARY KEY, seq INTEGER NOT NULL, units INTEGER NOT NULL, failed INTEGER NOT NULL);
  `);
  createProjectionTables(db);
  const cache = { key, db, taskRoot, mode, sources: [], snapshot: "", iterator: null, ready: false };
  caches.set(key, cache);
  return cache;
}

async function* readPrefixHash(handle, length) {
  const hash = createHash("sha256");
  const buffer = Buffer.allocUnsafe(historyReadChunkBytes);
  for (let offset = 0; offset < length;) {
    const { bytesRead } = await handle.read(buffer, 0, Math.min(buffer.length, length - offset), offset);
    if (!bytesRead) throw new Error("history_snapshot_changed");
    hash.update(buffer.subarray(0, bytesRead)); offset += bytesRead;
    yield;
  }
  return hash;
}

// Bind offsets to the bytes the parser actually saw. A partial final record
// belongs to the next scan, so also checkpoint the hash at the last whole line.
function scannedSourceHash(hash) {
  let completeLines = hash.copy();
  return {
    update(bytes, completeBytes) {
      if (completeBytes > 0) {
        hash.update(bytes.subarray(0, completeBytes));
        completeLines = hash.copy();
        bytes = bytes.subarray(completeBytes);
      }
      hash.update(bytes);
    },
    digest(completeFile) { return (completeFile ? hash : completeLines).digest("hex"); },
  };
}

async function* scanAuxFile(handle, size, start, onRecord, onChunk) {
  const buffer = Buffer.allocUnsafe(historyReadChunkBytes);
  let pending = Buffer.alloc(0), recordStart = start;
  for (let offset = start; offset < size;) {
    const { bytesRead } = await handle.read(buffer, 0, Math.min(buffer.length, size - offset), offset);
    if (!bytesRead) throw new Error("history_snapshot_changed");
    let cursor = 0;
    while (cursor < bytesRead) {
      const next = buffer.indexOf(10, cursor);
      const end = next >= 0 && next < bytesRead ? next : bytesRead;
      if (pending.length + end - cursor > 1024 * 1024) throw new Error("history_unavailable");
      pending = Buffer.concat([pending, buffer.subarray(cursor, end)]);
      if (end < bytesRead) {
        if (pending.length) onRecord(JSON.parse(pending.toString("utf8")), recordStart, offset + end - recordStart);
        recordStart = offset + end + 1; pending = Buffer.alloc(0);
      }
      cursor = end + 1;
    }
    onChunk(buffer.subarray(0, bytesRead), recordStart - offset);
    offset += bytesRead; yield;
  }
  if (pending.length) {
    let parsed;
    try { parsed = JSON.parse(pending.toString("utf8")); } catch { return recordStart; }
    onRecord(parsed, recordStart, size - recordStart); recordStart = size;
  }
  return recordStart;
}

async function* updateIndex(cache, sources, publicationVersion) {
  const { db } = cache;
  cache.ready = false;
  let recordCount = db.prepare("SELECT COUNT(*) AS count FROM records").get().count;
  const insert = db.prepare("INSERT INTO records(source,seq,start,length,id,parent,metadata) VALUES(?,?,?,?,?,?,?)");
  for (const existing of db.prepare("SELECT name FROM sources").all()) if (!sources.some((source) => source.name === existing.name)) {
    recordCount -= db.prepare("DELETE FROM records WHERE source=?").run(existing.name).changes;
    db.prepare("DELETE FROM sources WHERE name=?").run(existing.name);
  }
  for (const source of sources) {
    const previous = db.prepare("SELECT * FROM sources WHERE name=?").get(source.name);
    if (previous && sameFile(JSON.parse(previous.fingerprint), source.stat)) continue;
    const handle = await open(source.path, safeOpen);
    try {
      if (!sameFile(identity(await handle.stat()), source.stat)) throw new Error("history_snapshot_changed");
      let start = 0;
      let prefix;
      const old = previous && JSON.parse(previous.fingerprint);
      if (old && source.stat.dev === old.dev && source.stat.ino === old.ino && source.stat.size >= old.size) {
        const candidate = yield* readPrefixHash(handle, previous.complete);
        if (candidate.copy().digest("hex") === previous.digest) {
          prefix = candidate;
          start = previous.complete;
        }
      }
      if (!start) recordCount -= db.prepare("DELETE FROM records WHERE source=?").run(source.name).changes;
      else recordCount -= db.prepare("DELETE FROM records WHERE source=? AND start>=?").run(source.name, start).changes;
      let seq = db.prepare("SELECT COALESCE(MAX(seq),0) AS seq FROM records WHERE source=?").get(source.name).seq;
      const add = (metadata, recordStart, length) => {
        if (++recordCount > maxRecords) throw new Error("history_incomplete");
        seq += 1;
        insert.run(source.name, seq, recordStart, length, metadata.id || "", metadata.parentId || "", JSON.stringify(metadata));
        if (seq % 1000 === 0 && db.prepare("PRAGMA page_count").get().page_count * 4096 > maxIndexBytes) throw new Error("history_unavailable");
      };
      const onAux = (record, recordStart, length) => {
        if (source.kind === "chat") {
          if (record?.kind !== "chat" || !/^[a-f0-9]{32}$/.test(record.id || "") || !usernamePattern.test(record.actorUsername || "") || typeof record.message !== "string" || !record.message.startsWith("@") || record.message.length > 32000 || !Number.isFinite(Date.parse(record.createdAt))) return;
          add({ id: record.id, createdAt: record.createdAt, actor: record.actorUsername, units: 1, type: "chat" }, recordStart, length);
        } else if (source.kind === "guidance") {
          if (!/^[a-f0-9]{32}$/.test(record?.guidanceId || "") || !/^[a-f0-9]{32}$/.test(record?.runId || "") || typeof record.message !== "string" || !Array.isArray(record.attachments)) return;
          add({ id: record.guidanceId, units: displayTextPieces(record.message).length, failed: record.state === "failed" }, recordStart, length);
        } else {
          if (!["pi", "codex"].includes(record?.engine) || typeof record.message !== "string" || !Array.isArray(record.attachments)) return;
          add({ type: "attachments", engine: record.engine, digest: historyMessageDigest(record.sessionMessage || record.message), displayDigest: historyMessageDigest(record.message), units: displayTextPieces(record.message).length, nativeTurnId: typeof record.nativeTurnId === "string" ? record.nativeTurnId : "" }, recordStart, length);
        }
      };
      const scanned = scannedSourceHash(prefix || createHash("sha256"));
      const complete = source.kind === "pi"
        ? yield* scanHistoryFile(handle, source.stat.size, { start, onRecord: add, onChunk: scanned.update })
        : yield* scanAuxFile(handle, source.stat.size, start, onAux, scanned.update);
      const digest = scanned.digest(complete === source.stat.size);
      // An append is a valid later snapshot. Replacement/truncation while reading
      // must never publish offsets into a different file.
      const after = identity(await handle.stat());
      if (!sameFile(after, source.stat) && (after.dev !== source.stat.dev || after.ino !== source.stat.ino ||
        after.size <= source.stat.size || (yield* readPrefixHash(handle, complete)).digest("hex") !== digest)) {
        throw new Error("history_snapshot_changed");
      }
      db.prepare("INSERT OR REPLACE INTO sources VALUES(?,?,?,?)").run(source.name, JSON.stringify(source.stat), digest, complete);
    } finally { await handle.close(); }
    yield;
  }
  db.exec("DELETE FROM projection; DELETE FROM projected_turns; DELETE FROM branch; DELETE FROM turns; DELETE FROM guidance; UPDATE records SET active=NULL");
  for (const row of db.prepare("SELECT id,seq,metadata FROM records WHERE source='guidance-attachments.jsonl' ORDER BY seq").iterate()) {
    const { units, failed } = JSON.parse(row.metadata);
    db.prepare("INSERT OR REPLACE INTO guidance VALUES(?,?,?,?)").run(row.id, row.seq, units, Number(failed));
    if (row.seq % 100 === 0) yield;
  }
  const lookup = db.prepare("SELECT seq,parent FROM records WHERE source=? AND id=? ORDER BY seq DESC LIMIT 1");
  const mark = db.prepare("UPDATE records SET active=? WHERE source=? AND seq=? AND active IS NULL");
  for (const source of sources.filter((item) => item.kind === "pi")) {
    let row = db.prepare("SELECT seq,parent FROM records WHERE source=? AND id!='' ORDER BY seq DESC LIMIT 1").get(source.name);
    let order = 0;
    while (row) {
      if (!mark.run(order++, source.name, row.seq).changes) throw new Error("history_unavailable");
      row = row.parent ? lookup.get(source.name, row.parent) : null;
      if (order % 100 === 0) yield;
    }
    const active = db.prepare("SELECT seq,metadata FROM records WHERE source=? AND active IS NOT NULL ORDER BY active DESC");
    if (cache.mode === "native") continue;
    const explicitTurns = new Set();
    for (const record of active.iterate(source.name)) {
      const { terminal } = JSON.parse(record.metadata);
      if (validTurnTerminal(terminal)) explicitTurns.add(terminal.turnId);
      if (record.seq % 100 === 0) yield;
    }
    const finalizedRuns = new Set();
    let turnKey = 0, turnID = "", position = 0, actor = "", pending = null, canGuide = false, outcome = null, explicit = false;
    const finishTurn = () => {
      if (turnKey && outcome) db.prepare("UPDATE turns SET units=units+1,outcome=? WHERE key=?").run(JSON.stringify(outcome), turnKey);
    };
    for (const record of active.iterate(source.name)) {
      if (record.seq % 100 === 0) yield;
      const meta = JSON.parse(record.metadata);
      if (meta.customType === "tugantry.turn_terminal") {
        const { terminal } = meta;
        if (turnKey && !explicit && validTurnTerminal(terminal) && terminal.turnId === turnID && !finalizedRuns.has(terminal.runId)) {
          outcome = historyTerminalEvent(terminal);
          // Index only the source location; load the answer body when this terminal is requested.
          if (terminal.hasSCMAnswer) outcome.scmSource = { seq: record.seq, runId: terminal.runId };
          explicit = true;
          finalizedRuns.add(terminal.runId);
          canGuide = false;
          pending = null;
        }
      }
      if (meta.customType === "tugantry.turn_actor") actor = typeof meta.actor === "string" && usernamePattern.test(meta.actor) ? meta.actor : "";
      if (meta.customType === "tugantry.turn_guidance") pending = typeof meta.guidanceId === "string" && guidancePattern.test(meta.guidanceId) ? { id: meta.guidanceId, createdAt: typeof meta.guidanceAt === "string" ? meta.guidanceAt : "" } : null;
      if (meta.customType === "tugantry.turn_guidance_cancelled" && pending?.id === meta.guidanceId) pending = null;
      if (meta.type === "compaction") {
        if (turnKey && meta.units) {
          db.prepare("INSERT INTO branch VALUES(?,?,?,?,?,?,?,?,?)").run(turnKey, source.name, record.seq, position, meta.units, "", "", "", null);
          position += meta.units;
          db.prepare("UPDATE turns SET units=? WHERE key=?").run(position, turnKey);
        }
        continue;
      }
      if (meta.type !== "message") continue;
      let guidanceId = "", guidanceAt = "", guidanceSeq = null;
      if (meta.role === "user") {
        if (turnKey && !explicitTurns.has(meta.id) && (pending || canGuide)) {
          guidanceId = pending?.id || meta.id; guidanceAt = pending?.createdAt || meta.createdAt;
          const guidance = db.prepare("SELECT seq,units FROM guidance WHERE id=? AND failed=0").get(guidanceId);
          if (guidance) { guidanceSeq = guidance.seq; meta.units = guidance.units; }
        } else {
          finishTurn();
          turnKey = Number(db.prepare("INSERT INTO turns(id,source,created_at,time,actor,units,user_digest,input_digest) VALUES(?,?,?,?,?,0,?,?)").run(meta.id, source.name, meta.createdAt, Date.parse(meta.createdAt) || 0, actor, meta.digest, meta.digest).lastInsertRowid);
          turnID = meta.id; position = 0; explicit = false; outcome = null;
        }
        pending = null; canGuide = true;
      } else if (meta.role === "assistant") {
        if (!explicit && meta.failed) outcome = { type: "error", data: { code: "pi_rejected", historyOnly: true } };
        else if (!explicit && ["stop", "length", "toolUse", "tool_use", "aborted"].includes(meta.stopReason)) outcome = null;
        canGuide = ["toolUse", "tool_use"].includes(meta.stopReason);
      }
      if (turnKey && meta.units) {
        db.prepare("INSERT INTO branch VALUES(?,?,?,?,?,?,?,?,?)").run(turnKey, source.name, record.seq, position, meta.units, actor, guidanceId, guidanceAt, guidanceSeq);
        position += meta.units;
        db.prepare("UPDATE turns SET units=? WHERE key=?").run(position, turnKey);
      }
      if (meta.role === "user") actor = "";
    }
    finishTurn();
  }
  // Preserve the legacy newest-to-oldest, one-to-one attachment association,
  // including native IDs and repeated user prompts across session files.
  let nextTurn = Number.MAX_SAFE_INTEGER;
  const turnByID = db.prepare("SELECT key FROM turns WHERE id=? AND key<? ORDER BY key DESC LIMIT 1");
  const turnByDigest = db.prepare("SELECT key FROM turns WHERE user_digest=? AND key<? ORDER BY key DESC LIMIT 1");
  for (const row of db.prepare("SELECT seq,metadata FROM records WHERE source='turn-attachments.jsonl' ORDER BY seq DESC").iterate()) {
    if (row.seq % 100 === 0) yield;
    const meta = JSON.parse(row.metadata);
    if (meta.engine !== "pi") continue;
    const turn = meta.nativeTurnId ? turnByID.get(meta.nativeTurnId, nextTurn) : turnByDigest.get(meta.digest, nextTurn);
    if (!turn) continue;
    const user = db.prepare("SELECT rowid,units FROM branch WHERE turn_key=? ORDER BY position LIMIT 1").get(turn.key);
    const delta = meta.units - user.units;
    db.prepare("UPDATE branch SET position=position+? WHERE turn_key=? AND position>0").run(delta, turn.key);
    db.prepare("UPDATE branch SET units=? WHERE rowid=?").run(meta.units, user.rowid);
    db.prepare("UPDATE turns SET attachment_seq=?,units=units+?,input_digest=? WHERE key=?").run(row.seq, delta, meta.displayDigest, turn.key);
    nextTurn = turn.key;
  }
  for (const record of db.prepare("SELECT metadata FROM records WHERE source='member-chat.jsonl' ORDER BY seq").iterate()) {
    const meta = JSON.parse(record.metadata);
    db.prepare("INSERT INTO turns(id,source,created_at,time,actor,units,user_digest,input_digest) VALUES(?,?,?,?,?,1,'','')").run(meta.id, "member-chat.jsonl", meta.createdAt, Date.parse(meta.createdAt), meta.actor);
    yield;
  }
  const hasHistory = db.prepare("SELECT 1 FROM turns WHERE units>0 LIMIT 1").get();
  if (cache.mode === "display" && !hasHistory && (db.prepare("SELECT 1 FROM config WHERE key='had_history'").get() ||
      sources.some(source => db.prepare("SELECT complete FROM sources WHERE name=?").get(source.name).complete < source.stat.size))) {
    throw new Error("history_unavailable");
  }
  if (hasHistory) db.prepare("INSERT OR REPLACE INTO config VALUES('had_history','1')").run();
  if (db.prepare("PRAGMA page_count").get().page_count * 4096 > maxIndexBytes) throw new Error("history_unavailable");
  cache.sources = sources;
  cache.publicationRevision = publicationVersion;
  cache.v2Publications = new Map();
  cache.snapshot = randomBytes(16).toString("hex");
  cache.ready = true;
}

async function prepare(sessionDir, { taskRoot, budgetMs = 5000, mode = "display", workspace, before, format, section } = {}) {
  const boundary = workspace || (taskRoot ? dirname(taskRoot) : dirname(sessionDir));
  await safeParents(sessionDir, boundary);
  if (taskRoot) await safeParents(taskRoot, boundary);
  const sources = await sourcesFor(sessionDir, mode === "native" ? undefined : taskRoot);
  const revision = mode === "native" ? "" : publicationRevision(taskRoot);
  const key = `${resolve(taskRoot || sessionDir)}:${mode}`;
  let cache = caches.get(key);
  const unchanged = cache?.ready && revision === cache.publicationRevision && sources.length === cache.sources.length && sources.every((source, index) => source.name === cache.sources[index].name && sameFile(source.stat, cache.sources[index].stat));
  if (before && !unchanged) {
    // A new index gets a fresh snapshot and can never serve this continuation.
    // Preserve the invalid-cursor response before reporting an expired snapshot.
    if (format === 3) parseProjectionCursor(before, cache?.snapshot, section || "page");
    else decodeCursor(before, cache?.snapshot);
    throw new Error("history_snapshot_changed");
  }
  cache ??= createCache(key, taskRoot, mode);
  cache.usedAt = Date.now();
  if (!unchanged && !cache.iterator) {
    cache.iterator = updateIndex(cache, sources, revision);
    cache.buildDeadline = cache.mode === "native" ? Date.now() + nativeBuildBudgetMs : Infinity;
  }
  if (cache.iterator) {
    clearTimeout(cache.idleTimer);
    cache.idleTimer = null;
    const deadline = Math.min(Date.now() + budgetMs, cache.buildDeadline);
    do {
      let result;
      try { result = await cache.iterator.next(); }
      catch (error) { await discardCache(cache); throw error; }
      if (result.done) { cache.iterator = null; break; }
    } while (Date.now() < deadline);
  }
  if (cache.iterator && Date.now() >= cache.buildDeadline) {
    await discardCache(cache);
    throw new Error("history_incomplete");
  }
  if (cache.iterator && cache.mode === "display") scheduleIdleEviction(cache);
  if (!unchanged) await trimCaches(cache);
  return cache;
}

function scheduleIdleEviction(cache) {
  const timer = setTimeout(() => {
    queueIndexWork(() => {
      // A queued read may have resumed, completed, or evicted this build.
      if (cache.idleTimer === timer) return discardCache(cache);
    });
  }, displayIndexIdleMs);
  timer.unref();
  cache.idleTimer = timer;
}

async function discardCache(cache) {
  clearTimeout(cache.idleTimer);
  cache.idleTimer = null;
  caches.delete(cache.key);
  try { await cache.iterator?.return(); }
  finally { cache.db.close(); }
}

async function trimCaches(current) {
  const size = (cache) => cache.db.prepare("PRAGMA page_count").get().page_count * 4096;
  let bytes = [...caches.values()].reduce((total, cache) => total + size(cache), 0);
  for (const cache of [...caches.values()].sort((left, right) => left.usedAt - right.usedAt)) {
    if (bytes <= maxIndexBytes && caches.size <= 32) break;
    if (cache === current) continue;
    bytes -= size(cache);
    await discardCache(cache);
  }
}

function serializedBytes(page) {
  // Match Go's JSON escaping, since the public API applies its sanitizer and
  // encodes the envelope again after Runtime pagination.
  return Buffer.byteLength(JSON.stringify(page).replace(/[<>&\u2028\u2029]/gu, (value) => `\\u${value.charCodeAt(0).toString(16).padStart(4, "0")}`));
}
function cursor(snapshot, key, position) { return Buffer.from(`v2:${snapshot}:${key}:${position}`).toString("base64url"); }
function decodeCursor(value, snapshot) {
  if (typeof value !== "string" || value.length > 512) throw new Error("invalid_history_cursor");
  const text = Buffer.from(value, "base64url").toString("utf8");
  const match = /^v2:([a-f0-9]{32}):([1-9][0-9]*):(0|[1-9][0-9]*)$/.exec(text);
  if (!match || Buffer.from(text).toString("base64url") !== value || !Number.isSafeInteger(Number(match[2])) || !Number.isSafeInteger(Number(match[3]))) throw new Error("invalid_history_cursor");
  if (match[1] !== snapshot) throw new Error("history_snapshot_changed");
  return { key: Number(match[2]), position: Number(match[3]) };
}

async function readAux(cache, sourceName, seq, maxBytes = 1024 * 1024) {
  const record = cache.db.prepare("SELECT start,length FROM records WHERE source=? AND seq=?").get(sourceName, seq);
  if (!record || record.length > maxBytes) throw new Error("history_unavailable");
  const source = cache.sources.find((item) => item.name === sourceName);
  const handle = await sourceHandle(cache, source);
  const buffer = Buffer.allocUnsafe(record.length);
  const { bytesRead } = await handle.read(buffer, 0, buffer.length, record.start);
  if (bytesRead !== buffer.length) throw new Error("history_snapshot_changed");
  return JSON.parse(new TextDecoder("utf-8", { fatal: true }).decode(buffer));
}

async function readTerminalEvent(cache, turn, event) {
  if (!event.scmSource) return event;
  const { seq, runId } = event.scmSource;
  const entry = await readAux(cache, turn.source, seq, 64 * 1024);
  const terminal = entry.data;
  if (entry.type !== "custom" || entry.customType !== "tugantry.turn_terminal" || !validTurnTerminal(terminal) ||
      terminal.turnId !== turn.id || terminal.runId !== runId || terminal.type !== event.type || terminal.code !== event.data.code) throw new Error("history_snapshot_changed");
  return historyTerminalEvent(terminal);
}

async function verifySource(cache, source, handle, deadline) {
  const stat = identity(await handle.stat());
  if (sameFile(stat, source.stat)) return stat;
  if (stat.dev !== source.stat.dev || stat.ino !== source.stat.ino || stat.size < source.stat.size) throw new Error("history_snapshot_changed");
  const indexed = cache.db.prepare("SELECT complete,digest FROM sources WHERE name=?").get(source.name);
  const verification = readPrefixHash(handle, indexed.complete);
  let result;
  do {
    if (deadline !== undefined && Date.now() >= deadline) throw new Error("history_incomplete");
    result = await verification.next();
  } while (!result.done);
  if (result.value.digest("hex") !== indexed.digest) throw new Error("history_snapshot_changed");
  return stat;
}

async function verifyNativeSource(cache, source, deadline) {
  if (sameFile(source.stat, await regular(source.path))) return;
  const handle = await open(source.path, safeOpen);
  try {
    const verified = await verifySource(cache, source, handle, deadline);
    if (!sameFile(verified, await regular(source.path))) throw new Error("history_snapshot_changed");
  } finally { await handle.close(); }
}

async function sourceHandle(cache, source) {
  let reader = cache.readers.get(source.name);
  if (!reader) {
    const handle = await open(source.path, safeOpen);
    try { reader = { handle, source, stat: await verifySource(cache, source, handle) }; }
    catch (error) { await handle.close(); throw error; }
    cache.readers.set(source.name, reader);
  }
  return reader.handle;
}

// V2 cursors count fragments. Give each registered result its own fragment even when a single
// command published more files than fit on one page. Only materialize the requested turn.
function prepareV2Publications(cache, turn) {
  if (!turn || !cache.publicationRevision || cache.v2Publications.has(turn.key)) return;
  const files = withPublicationReader(cache.taskRoot, lookup => lookup("pi", turn.id));
  cache.v2Publications.set(turn.key, null);
  if (!files) return;
  const rows = cache.db.prepare("SELECT b.rowid,b.seq,r.metadata FROM branch b JOIN records r ON r.source=b.source AND r.seq=b.seq WHERE b.turn_key=? ORDER BY b.position").all(turn.key);
  const anchors = new Map();
  for (const row of rows) {
    const meta = JSON.parse(row.metadata);
    if (meta.role === "toolResult") anchors.set(meta.toolCallId, row.seq);
    if (meta.role === "assistant") for (const part of meta.displayParts || []) {
      if (part.type === "toolCall" && !anchors.has(part.id)) anchors.set(part.id, row.seq);
    }
  }
  const additions = new Map();
  const last = uniqueHistoryTurn(cache, turn.id) ? rows.at(-1)?.seq : undefined;
  for (const [call, events] of files.calls) {
    const seq = anchors.get(call) ?? last;
    if (seq !== undefined) additions.set(seq, [...(additions.get(seq) || []), ...events]);
  }
  let shift = 0;
  const update = cache.db.prepare("UPDATE branch SET position=position+?,units=units+? WHERE rowid=?");
  for (const row of rows) {
    const count = additions.get(row.seq)?.length || 0;
    if (shift || count) update.run(shift, count, row.rowid);
    shift += count;
  }
  if (shift) cache.db.prepare("UPDATE turns SET units=units+? WHERE key=?").run(shift, turn.key);
  turn.units += shift;
  cache.v2Publications.set(turn.key, { files, additions });
}

async function fragments(cache, turn, from, to) {
  if (turn.source === "member-chat.jsonl") {
    const record = cache.db.prepare("SELECT seq FROM records WHERE source=? AND id=?").get(turn.source, turn.id);
    const { id, kind, message, actorUsername, createdAt } = await readAux(cache, turn.source, record.seq);
    return [{ id, kind, message, actorUsername, createdAt, events: [] }];
  }
  const publications = cache.v2Publications.get(turn.key);
  const output = [];
  const id = uniqueHistoryTurn(cache, turn.id) ? turn.id : `pi-${createHash("sha256").update(turn.source).digest("hex").slice(0, 12)}:${turn.id}`;
  for (const branch of cache.db.prepare("SELECT b.*,r.start,r.length,r.metadata FROM branch b JOIN records r ON r.source=b.source AND r.seq=b.seq WHERE turn_key=? AND position<? AND position+units>? ORDER BY position").all(turn.key, to, from)) {
    const start = Math.max(0, from - branch.position), end = Math.min(branch.units, to - branch.position);
    const extra = publications?.additions.get(branch.seq) || [];
    const nativeUnits = branch.units - extra.length;
    let pieces;
    let guidance;
    if (start >= nativeUnits) pieces = [];
    else if (branch.position === 0 && turn.attachment_seq !== null) {
      const attachment = await readAux(cache, "turn-attachments.jsonl", turn.attachment_seq);
      pieces = displayTextPieces(attachment.message).slice(start, end).map((message, index) => ({ message, ...(start + index === 0 ? { attachments: attachment.attachments } : {}) }));
    } else if (branch.guidance_seq !== null) {
      guidance = await readAux(cache, "guidance-attachments.jsonl", branch.guidance_seq);
      pieces = displayTextPieces(guidance.message).slice(start, end).map((message) => ({ message }));
    } else {
      const source = cache.sources.find((item) => item.name === branch.source);
      const handle = await sourceHandle(cache, source);
      pieces = (await readHistoryRecord(handle, branch.start, branch.length, { from: start, to: Math.min(end, nativeUnits) }, JSON.parse(branch.metadata).skippedRanges)).output;
    }
    for (const event of extra.slice(Math.max(0, start - nativeUnits), Math.max(0, end - nativeUnits))) pieces.push({ events: [event] });
    for (let index = 0; index < pieces.length; index += 1) {
      let piece = pieces[index];
      if (publications && start + index < nativeUnits && piece.events) {
        piece = { ...piece, events: piece.events.filter(event => !publications.files.isRecorded(event)) };
      }
      if (turn.outcome && JSON.parse(turn.outcome).data.code !== "pi_rejected" && piece.events) piece.events = piece.events.filter(event => event.type !== "error" || event.data.code !== "aborted");
      if (branch.guidance_id && start + index < nativeUnits) piece = { events: [{ type: "user_guidance", data: { id: branch.guidance_id, message: piece.message || "", createdAt: branch.guidance_at, ...(branch.actor ? { actorUsername: branch.actor } : {}), ...(guidance && start + index === 0 ? { attachments: guidance.attachments, runId: guidance.runId, createdAt: guidance.createdAt } : {}) } }] };
      output.push({ id, message: "", events: [], createdAt: turn.created_at, engine: "pi", ...(turn.actor ? { actorUsername: turn.actor } : {}), ...piece, fragment: { position: branch.position + start + index } });
    }
  }
  if (turn.outcome && from <= turn.units - 1 && to >= turn.units) {
    output.push({ id, message: "", events: [await readTerminalEvent(cache, turn, JSON.parse(turn.outcome))], createdAt: turn.created_at, engine: "pi", fragment: { position: turn.units - 1 } });
  }
  return output;
}

async function pageFromIndex(cache, before, detail, format, section) {
  cache.readers = new Map();
  try {
    return format === 3 ? await buildConversationPage(cache, before, section, {
      handle: (name) => sourceHandle(cache, cache.sources.find(source => source.name === name)),
      aux: (name, seq) => readAux(cache, name, seq),
      terminal: (turn, event) => readTerminalEvent(cache, turn, event),
    }) : await buildPage(cache, before, detail);
  }
  finally {
    let failure;
    for (const { handle, source, stat } of cache.readers.values()) {
      try {
        const pathStat = await regular(source.path);
        if (pathStat.ino !== source.stat.ino || pathStat.dev !== source.stat.dev) throw new Error("history_snapshot_changed");
        if (!sameFile(stat, pathStat) || !sameFile(stat, identity(await handle.stat()))) await verifySource(cache, source, handle);
      } catch (error) { failure ||= error; }
      finally { await handle.close(); }
    }
    cache.readers = null;
    // Materializing this page can grow a warm index even without a new build.
    await trimCaches(cache);
    if (failure) throw failure;
    if (publicationRevision(cache.taskRoot) !== cache.publicationRevision) throw new Error("history_snapshot_changed");
  }
}

function combinePieces(pieces) {
  const [first, ...rest] = pieces;
  const turn = { ...first, events: [...first.events] };
  delete turn.fragment;
  for (const piece of rest) {
    turn.message += piece.message;
    for (const event of piece.events) {
      const previous = turn.events.at(-1);
      if (event.type === "user_guidance" && previous?.type === event.type && previous.data.id === event.data.id) {
        previous.data = { ...previous.data, message: previous.data.message + event.data.message };
      } else turn.events.push(event);
    }
  }
  return turn;
}

async function buildPage(cache, before, detail) {
  const { db, snapshot } = cache;
  const page = { turns: [], nextCursor: "", hasMore: false, pagination: "cursor-v2", formatVersion: 2, state: "empty", snapshot };
  const current = before ? decodeCursor(before, snapshot) : null;
  let turn = current ? db.prepare("SELECT * FROM turns WHERE key=?").get(current.key) : db.prepare("SELECT * FROM turns WHERE units>0 ORDER BY time DESC,id DESC,key DESC LIMIT 1").get();
  prepareV2Publications(cache, turn);
  if (current && (!turn || (detail ? current.position < 1 || current.position >= turn.units : current.position !== 0))) throw new Error("invalid_history_cursor");
  if (detail) {
    if (!current) throw new Error("invalid_history_cursor");
    let textBytes = 0;
    const end = Math.min(current.position + 12, turn.units);
    for (const piece of await fragments(cache, turn, current.position, end)) {
      const tool = piece.events.some(event => event.type === "tool_start" || event.type === "tool_end");
      if (tool && page.turns.length) break;
      const bytes = Buffer.byteLength(piece.message) + piece.events.reduce((total, event) =>
        total + Buffer.byteLength(typeof event.data === "string" ? event.data : event.data?.message || ""), 0);
      if (textBytes + bytes > 12 * 1024 || (page.turns.length && serializedBytes([...page.turns, piece]) > 80_000)) break;
      page.turns.push(piece);
      textBytes += bytes;
      if (tool) break;
    }
    if (!page.turns.length) throw new Error("history_incomplete");
    const last = page.turns.at(-1);
    if (last.fragment.position + 1 < turn.units) last.detailCursor = cursor(snapshot, turn.key, last.fragment.position + 1);
    return { ...page, state: "ready" };
  }
  while (turn && page.turns.length < 6) {
    prepareV2Publications(cache, turn);
    let item;
    if (turn.units <= 12) {
      const pieces = await fragments(cache, turn, 0, turn.units);
      if (pieces.length !== turn.units) throw new Error("history_incomplete");
      const combined = combinePieces(pieces);
      if (serializedBytes(combined) <= 14_000 || combined.kind === "chat") item = combined;
    }
    if (!item) {
      const [preview] = await fragments(cache, turn, 0, 1);
      if (!preview || turn.units < 2) throw new Error("history_incomplete");
      item = { ...preview, inputDigest: turn.input_digest, detailCursor: cursor(snapshot, turn.key, 1) };
    }
    const next = db.prepare("SELECT * FROM turns WHERE units>0 AND (time<? OR (time=? AND (id<? OR (id=? AND key<?)))) ORDER BY time DESC,id DESC,key DESC LIMIT 1").get(turn.time, turn.time, turn.id, turn.id, turn.key);
    const candidate = { ...page, turns: [item, ...page.turns], state: "ready", nextCursor: next ? cursor(snapshot, next.key, 0) : "", hasMore: Boolean(next) };
    if (serializedBytes(candidate) >= historyPageMaxBytes - 4096) {
      if (!page.turns.length) throw new Error("history_incomplete");
      break;
    }
    Object.assign(page, candidate);
    turn = next;
  }
  return page;
}

// Reads and cleanup share one queue per employee Runtime. A failed read must
// release the queue without hiding its error from the caller.
function queueIndexWork(action) {
  const result = buildQueue.then(action);
  buildQueue = result.then(() => {}, () => {});
  return result;
}

function withIndex(sessionDir, options, action) {
  return queueIndexWork(async () => action(await prepare(sessionDir, options)));
}

function latestPiContextUsage(cache, modelId) {
  const limits = resolveContextLimits(modelId);
  if (!limits) return null;
  for (const source of cache.sources.filter((item) => item.kind === "pi").toReversed()) {
    let terminalSystemTokens = null;
    let terminalCompactedTokens = null;
    for (const record of cache.db.prepare("SELECT metadata FROM records WHERE source=? AND active IS NOT NULL ORDER BY active ASC").iterate(source.name)) {
      const meta = JSON.parse(record.metadata);
      if (meta.customType === "tugantry.turn_terminal" && meta.terminal) {
        if (terminalSystemTokens === null && Number.isSafeInteger(meta.terminal.systemTokens) && meta.terminal.systemTokens >= 0) {
          terminalSystemTokens = meta.terminal.systemTokens;
        }
        if (terminalCompactedTokens === null && Number.isSafeInteger(meta.terminal.compactedTokens) && meta.terminal.compactedTokens > 0) {
          terminalCompactedTokens = meta.terminal.compactedTokens;
        }
        continue;
      }
      if (meta.type === "compaction") {
        return compactedContextUsage(modelId, {
          engine: "pi",
          systemTokens: terminalSystemTokens,
          compactedTokens: terminalCompactedTokens,
          updatedAt: meta.createdAt,
        });
      }
      if (meta.type === "message" && meta.role === "assistant" && typeof meta.contextTokens === "number") {
        return buildContextUsage({
          usedTokens: meta.contextTokens,
          ...limits,
          systemTokens: terminalSystemTokens ?? DEFAULT_PI_SYSTEM_TOKENS,
          state: "active",
          updatedAt: meta.createdAt,
        });
      }
    }
  }
  return null;
}

export async function readPiHistoryPage(sessionDir, { before = "", detail = false, format = 2, section = "", modelId = "", ...options } = {}) {
  return withIndex(sessionDir, { ...options, before, format, section }, async (cache) => {
    if (!cache.ready) {
      return { turns: [], nextCursor: "", hasMore: false, pagination: `cursor-v${format}`, formatVersion: format, state: "indexing" };
    }
    const page = await pageFromIndex(cache, before, detail, format, section);
    if (!before && !detail && !section && page.state === "ready") {
      const contextUsage = latestPiContextUsage(cache, modelId);
      if (contextUsage) page.contextUsage = contextUsage;
    }
    return page;
  });
}

export async function piTurnPersistence(sessionDir, message, startedAt, { completed = false, taskRoot, workspace } = {}) {
  if (typeof message !== "string" || !Number.isFinite(startedAt)) return false;
  // This checks native message digests and terminal metadata, never a UI page.
  const deadline = Date.now() + nativeBuildBudgetMs;
  let result;
  do {
    result = await withIndex(sessionDir, { budgetMs: 5000, mode: "native", taskRoot, workspace }, async (cache) => {
      if (!cache.ready) return null;
      const expected = historyMessageDigest(message);
      for (const source of cache.sources.filter((item) => item.kind === "pi").toReversed()) {
        let final = null;
        // The leaf has active=0. Match the latest native user record in the
        // time window, exactly as piTurnCompletedAfterJSONL did before paging.
        for (const record of cache.db.prepare("SELECT metadata FROM records WHERE source=? AND active IS NOT NULL ORDER BY active").iterate(source.name)) {
          const meta = JSON.parse(record.metadata);
          if (meta.role === "user") {
            if (meta.digest === expected && Date.parse(meta.createdAt) >= startedAt - 1000) {
              if (!completed || final?.stopReason === "stop" && !final.error) {
                await verifyNativeSource(cache, source, deadline);
                return true;
              }
              break;
            }
            final = null;
          } else if (meta.role === "assistant" && !final) final = meta;
        }
      }
      return false;
    });
  } while (result === null);
  return result;
}

export function closeHistoryIndexes() {
  return queueIndexWork(async () => {
    for (const cache of caches.values()) await discardCache(cache);
  });
}

function displayTextPieces(text) {
  if (!text) return [""];
  const pieces = [];
  for (let start = 0; start < text.length;) {
    let end = Math.min(text.length, start + historyTextChunkChars);
    const code = text.charCodeAt(end - 1);
    if (end < text.length && code >= 0xd800 && code <= 0xdbff) end -= 1;
    pieces.push(text.slice(start, end)); start = end;
  }
  return pieces;
}
