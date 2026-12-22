import { createHash } from "node:crypto";
import { constants } from "node:fs";
import { lstat, mkdtemp, open, realpath, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";

const maxDatabaseBytes = 256 * 1024 * 1024;
const attemptPattern = /^[a-f0-9]{32}$/;
const digestPattern = /^[a-f0-9]{64}$/;

export class RestoreCheckError extends Error {
  constructor(code) { super(code); this.name = "RestoreCheckError"; this.code = code; }
}

function reject(code) { throw new RestoreCheckError(code); }
function sameFile(a, b) {
  return a && b && ["dev", "ino", "size", "mtimeMs", "ctimeMs"].every((key) => a[key] === b[key]);
}
async function metadata(path, optional = false) {
  try {
    const value = await lstat(path);
    if (!value.isFile() || value.isSymbolicLink()) reject("navigation_invalid_file");
    if (value.size > maxDatabaseBytes) reject("navigation_too_large");
    return value;
  } catch (error) {
    if (error.code === "ENOENT") {
      if (optional) return null;
      reject("navigation_missing");
    }
    throw error;
  }
}

async function copyStableFile(source, destination, before) {
  const input = await open(source, constants.O_RDONLY | constants.O_NOFOLLOW);
  let output;
  try {
    if (!sameFile(before, await input.stat())) reject("navigation_changed");
    output = await open(destination, "wx", 0o600);
    const buffer = Buffer.alloc(64 * 1024);
    for (let position = 0; position < before.size;) {
      const { bytesRead } = await input.read(buffer, 0, Math.min(buffer.length, before.size - position), position);
      if (!bytesRead) reject("navigation_changed");
      let written = 0;
      while (written < bytesRead) {
        const result = await output.write(buffer, written, bytesRead - written, position + written);
        if (!result.bytesWritten) reject("navigation_check_unavailable");
        written += result.bytesWritten;
      }
      position += bytesRead;
    }
    if (!sameFile(before, await input.stat())) reject("navigation_changed");
  } finally {
    await output?.close();
    await input.close();
  }
}

// Inspect a private copy, including committed WAL pages. Never call
// NavigationStore.open here: it creates databases and migrates their contents.
export async function inspectRestoredNavigation(workspace) {
  let directory;
  let db;
  try {
    const root = await realpath(workspace);
    for (const part of [".tugantry", ".tugantry/state"]) {
      const path = join(root, part);
      const info = await lstat(path);
      if (!info.isDirectory() || info.isSymbolicLink() || await realpath(path) !== resolve(path)) reject("navigation_invalid_file");
    }
    const source = join(root, ".tugantry", "state", "navigation.db");
    const before = await metadata(source);
    const walBefore = await metadata(source + "-wal", true);
    directory = await mkdtemp(join(tmpdir(), "tugantry-restore-check-"));
    const copied = join(directory, "navigation.db");
    await copyStableFile(source, copied, before);
    if (walBefore) await copyStableFile(source + "-wal", copied + "-wal", walBefore);
    const after = await metadata(source);
    const walAfter = await metadata(source + "-wal", true);
    if (!sameFile(before, after) || (walBefore || walAfter) && !sameFile(walBefore, walAfter)) reject("navigation_changed");

    db = new DatabaseSync(copied, { readOnly: true });
    db.exec("PRAGMA query_only=ON; BEGIN");
    const integrity = db.prepare("PRAGMA integrity_check").all();
    if (integrity.length !== 1 || Object.values(integrity[0])[0] !== "ok") reject("navigation_corrupt");
    const tables = new Set(db.prepare("SELECT name FROM sqlite_master WHERE type='table'").all().map((row) => row.name));
    for (const table of ["metadata", "projects", "tasks", "archived_tasks"]) {
      if (!tables.has(table)) reject("navigation_schema_unsupported");
    }
    const schemaVersion = Number(db.prepare("SELECT value FROM metadata WHERE key='schema_version'").get()?.value);
    if (!Number.isInteger(schemaVersion) || schemaVersion < 1 || schemaVersion > 5) reject("navigation_schema_unsupported");
    if (db.prepare("PRAGMA foreign_key_check").all().length) reject("navigation_invalid_relations");
    const requirements = {
      metadata: ["key", "value"],
      projects: ["id", "project_key", "name", "created_at"],
      tasks: ["id", "task_key", "project_id", "name", "created_at"],
      archived_tasks: ["id", "task_key", "project_id", "name", "created_at", "archived_at"],
      ...(tables.has("task_objects") ? { task_objects: ["task_id", "object_type", "object_id"] } : {}),
    };
    const tableColumns = {};
    for (const [table, columns] of Object.entries(requirements)) {
      const actual = new Set(db.prepare(`PRAGMA table_info(${table})`).all().map((column) => column.name));
      if (columns.some((column) => !actual.has(column))) reject("navigation_schema_unsupported");
      tableColumns[table] = actual;
    }
    // Initial schema 1 predates project archival. Later schema 1 snapshots
    // already have both archive columns; preserve their actual archive state.
    const hasProjectArchive = tableColumns.projects.has("archived_at");
    if (!hasProjectArchive && (schemaVersion !== 1 || tableColumns.archived_tasks.has("archived_by_project"))) reject("navigation_schema_unsupported");
    for (const table of ["tasks", "archived_tasks"]) {
      if (db.prepare(`SELECT 1 FROM ${table} t LEFT JOIN projects p ON p.id=t.project_id WHERE p.id IS NULL LIMIT 1`).get()) reject("navigation_invalid_relations");
    }
    if (db.prepare("SELECT 1 FROM tasks t JOIN archived_tasks a ON a.id=t.id OR a.task_key=t.task_key LIMIT 1").get()) reject("navigation_invalid_relations");
    if (tables.has("task_objects") && db.prepare("SELECT 1 FROM task_objects o LEFT JOIN tasks t ON t.id=o.task_id LEFT JOIN archived_tasks a ON a.id=o.task_id WHERE t.id IS NULL AND a.id IS NULL LIMIT 1").get()) reject("navigation_invalid_relations");
    const digest = createHash("sha256");
    // Hash complete logical rows; exclude physical SQLite/WAL layout and
    // migration timestamps. No row content leaves this process.
    for (const table of ["projects", "tasks", "archived_tasks", "task_objects"]) {
      if (!tables.has(table)) continue;
      const order = table === "task_objects" ? "task_id" : "id";
      for (const row of db.prepare(`SELECT * FROM ${table} ORDER BY ${order}`).iterate()) {
        if (!attemptPattern.test(row[order]) || table === "projects" && !/^[a-f0-9]{4}$/.test(row.project_key) || ["tasks", "archived_tasks"].includes(table) && !/^[a-f0-9]{4}$/.test(row.task_key)) reject("navigation_invalid_relations");
        if (Object.values(row).some((value) => value !== null && (typeof value !== "string" && typeof value !== "number" || typeof value === "string" && value.length > 1024 * 1024))) reject("navigation_schema_unsupported");
        const values = Object.keys(row).sort().map((key) => [key, row[key]]);
        digest.update(JSON.stringify([table, values]) + "\n");
      }
    }
    const count = (query) => Number(db.prepare(query).get().count);
    const result = {
      version: 1, schemaVersion, integrity: "ok",
      projects: count(hasProjectArchive ? "SELECT count(*) AS count FROM projects WHERE archived_at IS NULL" : "SELECT count(*) AS count FROM projects"),
      archivedProjects: hasProjectArchive ? count("SELECT count(*) AS count FROM projects WHERE archived_at IS NOT NULL") : 0,
      tasks: count("SELECT count(*) AS count FROM tasks"),
      archivedTasks: count("SELECT count(*) AS count FROM archived_tasks"),
      digest: digest.digest("hex"),
    };
    db.exec("ROLLBACK");
    return result;
  } catch (error) {
    if (error instanceof RestoreCheckError) throw error;
    if (error.code === "ENOENT") reject("navigation_missing");
    if (error.code?.startsWith("ERR_SQLITE") || /database|SQLite/i.test(error.message || "")) reject("navigation_corrupt");
    reject("navigation_check_unavailable");
  } finally {
    db?.close();
    if (directory) await rm(directory, { recursive: true, force: true });
  }
}

export class WorkspaceRestoreGate {
  constructor(workspace, required = false) {
    this.workspace = workspace;
    this.required = required;
    this.activated = !required;
    this.attemptId = "";
    this.report = null;
    this.pending = Promise.resolve();
  }

  assertAccessible() {
    if (!this.activated) reject("workspace_restore_pending");
  }

  exclusive(action) {
    const next = this.pending.then(action);
    this.pending = next.catch(() => undefined);
    return next;
  }

  check(attemptId) {
    return this.exclusive(async () => {
      if (!attemptPattern.test(attemptId || "")) reject("invalid_restore_attempt");
      if (!this.required) reject("restore_gate_missing");
      // A completed activation is immutable in this process. A late attempt
      // cannot inspect/mutate an already serving workspace under a new ID.
      if (this.activated) {
        if (attemptId !== this.attemptId) reject("restore_attempt_mismatch");
        return { ...this.report, attemptId, activated: true };
      }
      this.report = await inspectRestoredNavigation(this.workspace);
      this.attemptId = attemptId;
      return { ...this.report, attemptId, activated: false };
    });
  }

  activate(attemptId, digest) {
    return this.exclusive(async () => {
      if (!this.required || !attemptPattern.test(attemptId || "") || !digestPattern.test(digest || "")) reject("invalid_restore_attempt");
      if (attemptId !== this.attemptId || digest !== this.report?.digest) reject("restore_attempt_mismatch");
      if (!this.activated) {
        const current = await inspectRestoredNavigation(this.workspace);
        if (current.digest !== digest || current.schemaVersion !== this.report.schemaVersion) reject("navigation_changed");
        this.activated = true;
      }
      return { ...this.report, attemptId, activated: true };
    });
  }
}
