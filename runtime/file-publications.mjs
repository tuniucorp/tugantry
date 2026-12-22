import { createHash } from "node:crypto";
import { closeSync, lstatSync, openSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { validArtifact } from "./artifact-event.mjs";
import { publicationTitle } from "./project-file-publisher.mjs";

const filename = "file-publications.sqlite";
const schema = `
  CREATE TABLE IF NOT EXISTS publications (
    seq INTEGER PRIMARY KEY, engine TEXT NOT NULL, turn TEXT NOT NULL, run TEXT NOT NULL,
    call TEXT NOT NULL, resource TEXT NOT NULL, ordinal INTEGER, receipt TEXT NOT NULL,
    UNIQUE(run,resource)
  );
  CREATE INDEX IF NOT EXISTS publications_by_turn ON publications(engine,turn,seq);
  CREATE INDEX IF NOT EXISTS publications_by_call ON publications(run,call,ordinal);
  CREATE TABLE IF NOT EXISTS codex_publication_calls (
    thread TEXT NOT NULL, call TEXT NOT NULL, turn TEXT NOT NULL, PRIMARY KEY(thread,call,turn)
  );
`;

function databaseStat(taskRoot) {
  if (!taskRoot) return;
  const file = lstatSync(join(taskRoot, filename), { throwIfNoEntry: false, bigint: true });
  if (file && (!file.isFile() || file.nlink !== 1n)) throw new Error("publication_store_unavailable");
  return file;
}

export function publicationRevision(taskRoot) {
  const stat = databaseStat(taskRoot);
  return stat ? [stat.ino, stat.size, stat.mtimeNs, stat.ctimeNs].join(":") : "";
}

function openDatabase(taskRoot, write) {
  const path = join(taskRoot, filename);
  if (!databaseStat(taskRoot)) {
    if (!write) return null;
    try { closeSync(openSync(path, "wx", 0o600)); }
    catch (error) { if (error.code !== "EEXIST" || !databaseStat(taskRoot)) throw error; }
  }
  const db = new DatabaseSync(path, { readOnly: !write });
  try {
    db.exec("PRAGMA trusted_schema=OFF");
    if (write) db.exec(schema);
    return db;
  } catch (error) { db.close(); throw error; }
}

function recordedEvent(row) {
  const receipt = JSON.parse(row.receipt);
  if (receipt.error) {
    return { type: "tool_end", data: { id: row.resource, name: "project-files", summary: publicationTitle(receipt.title),
      output: String(receipt.error).slice(0, 240), state: "failed" } };
  }
  const data = validArtifact(receipt.artifacts?.[0]);
  if (data?.kind !== "file") throw new Error("invalid_publication_record");
  return { type: "artifact", data: { ...data, toolCallId: row.call, artifactIndex: row.ordinal } };
}

// A synchronous transaction has one decision point for deduplication, sequence, and acknowledgement.
// Bytes already have a versioned filename, so the same file can be registered after an interrupted write.
export function recordPublication(taskRoot, { engine, thread, turn, run, call }, receipt) {
  const db = openDatabase(taskRoot, true);
  try {
    db.exec("BEGIN IMMEDIATE");
    const resource = receipt.error ? "publish-" + createHash("sha256").update(JSON.stringify([run, call, receipt.title, receipt.error])).digest("hex").slice(0, 32) : receipt.projectPath;
    let row = db.prepare("SELECT * FROM publications WHERE run=? AND resource=?").get(run, resource);
    if (!row) {
      const ordinal = receipt.error ? null : db.prepare("SELECT COALESCE(MAX(ordinal)+1,0) AS n FROM publications WHERE run=? AND call=?").get(run, call).n;
      if (ordinal !== null && ordinal >= 65536) throw new Error("publication_limit");
      row = { resource, ordinal, call, receipt: JSON.stringify(receipt) };
      db.prepare("INSERT INTO publications(engine,turn,run,call,resource,ordinal,receipt) VALUES(?,?,?,?,?,?,?)")
        .run(engine, turn, run, call, resource, ordinal, row.receipt);
      if (engine === "codex" && thread) db.prepare("INSERT OR IGNORE INTO codex_publication_calls VALUES(?,?,?)").run(thread, call, turn);
    }
    const event = recordedEvent(row);
    db.exec("COMMIT");
    return event;
  } finally { db.close(); }
}

export class TurnPublications {
  constructor(rows) {
    this.calls = new Map();
    this.resourceIDs = new Set();
    for (const row of rows) {
      if (!this.calls.has(row.call)) this.calls.set(row.call, []);
      const event = recordedEvent(row);
      this.calls.get(row.call).push(event);
      if (event.type === "artifact") this.resourceIDs.add(event.data.id);
    }
  }

  isRecorded(event) {
    return event?.type === "artifact" && this.resourceIDs.has(event.data.id);
  }

  eventsWithoutAnchor(anchored) {
    const missing = [];
    for (const [call, events] of this.calls) if (!anchored.has(call)) missing.push(...events);
    return missing;
  }

  merge(events, exactTurn) {
    const ends = new Set(events.filter(event => event.type === "tool_end").map(event => event.data.id));
    const delivered = new Set();
    const merged = [];
    for (const event of events) {
      if (this.isRecorded(event)) continue;
      merged.push(event);
      const id = event.data?.id;
      if (event.type !== "tool_end" && !(event.type === "tool_start" && !ends.has(id))) continue;
      if (this.calls.has(id) && !delivered.has(id)) {
        merged.push(...this.calls.get(id));
        delivered.add(id);
      }
    }
    if (exactTurn && delivered.size < this.calls.size) {
      const tail = ["done", "error"].includes(merged.at(-1)?.type) ? merged.pop() : null;
      merged.push(...this.eventsWithoutAnchor(delivered));
      if (tail) merged.push(tail);
    }
    return merged;
  }
}

export function withPublicationReader(taskRoot, read) {
  const db = taskRoot ? openDatabase(taskRoot, false) : null;
  try {
    const select = db?.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='publications'").get()
      ? db.prepare("SELECT call,resource,ordinal,receipt FROM publications WHERE engine=? AND turn=? ORDER BY seq") : null;
    return read((engine, turn) => {
      const rows = select?.all(engine, turn);
      return rows?.length ? new TurnPublications(rows) : null;
    }, select ? db : null);
  } finally { db?.close(); }
}

function setUnique(map, key, value) {
  map.set(key, map.has(key) && map.get(key) !== value ? null : value);
}

// app-server may present a different turn ID on readback. Require a unique command
// in the same native thread and an unambiguous one-to-one turn match.
function codexHistoryAliases(db, thread, turns) {
  const aliases = new Map();
  if (!thread || !db?.prepare("SELECT 1 FROM sqlite_master WHERE type='table' AND name='codex_publication_calls'").get()) return aliases;
  const presented = new Set(turns.map(turn => turn.id));
  const recorded = new Set();
  const nativeByCall = new Map();
  for (const row of db.prepare("SELECT call,turn FROM codex_publication_calls WHERE thread=?").iterate(thread)) {
    recorded.add(row.turn);
    setUnique(nativeByCall, row.call, row.turn);
  }
  if ([...recorded].every(turn => presented.has(turn))) return aliases;

  const historyByCall = new Map();
  for (const turn of turns) for (const event of turn.events) {
    if ((event.type === "tool_start" || event.type === "tool_end") && event.data?.name === "bash" && nativeByCall.has(event.data.id))
      setUnique(historyByCall, event.data.id, turn.id);
  }
  const historyByNative = new Map();
  for (const [call, history] of historyByCall) {
    const native = nativeByCall.get(call);
    if (!native || !history || presented.has(native) || recorded.has(history)) continue;
    setUnique(aliases, history, native);
    setUnique(historyByNative, native, history);
  }
  for (const [history, native] of aliases) if (historyByNative.get(native) !== history) aliases.delete(history);
  return aliases;
}

export function mergePublishedTurns(taskRoot, engine, turns, thread) {
  if (!turns.length || !databaseStat(taskRoot)) return turns;
  return withPublicationReader(taskRoot, (lookup, db) => {
    const aliases = engine === "codex" ? codexHistoryAliases(db, thread, turns) : null;
    const counts = new Map();
    for (const turn of turns) counts.set(turn.id, (counts.get(turn.id) || 0) + 1);
    return turns.map(turn => {
      const publications = lookup(engine, aliases?.get(turn.id) || turn.id);
      return publications ? { ...turn, events: publications.merge(turn.events, counts.get(turn.id) === 1 && !aliases?.has(turn.id)) } : turn;
    });
  });
}
