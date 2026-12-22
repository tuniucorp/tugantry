import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdtemp, mkdir, readFile, readdir, rm, symlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { DatabaseSync } from "node:sqlite";
import { NavigationStore } from "../navigation-store.mjs";
import { inspectRestoredNavigation, WorkspaceRestoreGate } from "../restore-check.mjs";

async function fixture(t) {
  const root = await mkdtemp(join(tmpdir(), "restore-check-test-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  return root;
}
const hash = async (path) => createHash("sha256").update(await readFile(path)).digest("hex");
const attempt = "1".repeat(32);

async function historicalFixture(t, schema, seed = () => {}) {
  const root = await fixture(t);
  await mkdir(join(root, ".tugantry/state"), { recursive: true });
  const db = new DatabaseSync(join(root, ".tugantry/state/navigation.db"));
  try {
    db.exec(await readFile(new URL(`./fixtures/${schema}.sql`, import.meta.url), "utf8"));
    seed(db);
  } finally { db.close(); }
  return root;
}

const historicalProjectID = "a".repeat(32);
const historicalTaskID = "b".repeat(32);
const historicalArchivedTaskID = "c".repeat(32);
const historicalTime = "2026-07-14T12:00:00.000Z";
function seedHistoricalProject(db) {
  db.prepare("INSERT INTO projects(id,project_key,name,created_at) VALUES(?,?,?,?)")
    .run(historicalProjectID, "0001", "历史项目", historicalTime);
}

test("initial schema 1 snapshots activate without writes and retain records through normal migration", async (t) => {
  for (const populated of [false, true]) {
    await t.test(populated ? "existing project and archived task" : "empty workspace", async (t) => {
      const root = await historicalFixture(t, "navigation-schema-v1", (db) => {
        if (!populated) return;
        seedHistoricalProject(db);
        db.prepare("INSERT INTO tasks(id,task_key,project_id,name,created_at) VALUES(?,?,?,?,?)")
          .run(historicalTaskID, "0002", historicalProjectID, "历史任务", historicalTime);
        db.prepare("INSERT INTO archived_tasks(id,task_key,project_id,name,created_at,archived_at) VALUES(?,?,?,?,?,?)")
          .run(historicalArchivedTaskID, "0003", historicalProjectID, "历史归档任务", historicalTime, historicalTime);
      });
      const path = join(root, ".tugantry/state/navigation.db");
      const before = await hash(path);
      const gate = new WorkspaceRestoreGate(root, true);
      const report = await gate.check(attempt);
      assert.equal(report.schemaVersion, 1);
      assert.equal(report.projects, populated ? 1 : 0);
      assert.equal(report.archivedProjects, 0);
      assert.equal(report.tasks, populated ? 1 : 0);
      assert.equal(report.archivedTasks, populated ? 1 : 0);
      assert.equal((await gate.activate(attempt, report.digest)).activated, true);
      gate.assertAccessible();
      assert.equal(await hash(path), before, "validation and activation must not migrate the source database");

      const migrated = await NavigationStore.open(root);
      try {
        assert.equal(migrated.db.prepare("SELECT value FROM metadata WHERE key='schema_version'").get().value, "5");
        assert.deepEqual(migrated.list().map((project) => project.id), populated ? [historicalProjectID] : []);
        assert.deepEqual(migrated.archived().map((task) => task.id), populated ? [historicalArchivedTaskID] : []);
        if (populated) assert.equal(migrated.list()[0].tasks[0].id, historicalTaskID);
      } finally { migrated.close(); }
    });
  }
});

test("schema 1 project archives remain archived through validation, activation and migration", async (t) => {
  const root = await historicalFixture(t, "navigation-schema-v1-project-archive", (db) => {
    seedHistoricalProject(db);
    db.prepare("UPDATE projects SET archived_at=? WHERE id=?").run(historicalTime, historicalProjectID);
    db.prepare("INSERT INTO archived_tasks(id,task_key,project_id,name,created_at,archived_at,archived_by_project) VALUES(?,?,?,?,?,?,1)")
      .run(historicalArchivedTaskID, "0003", historicalProjectID, "随项目归档的历史任务", historicalTime, historicalTime);
  });
  const path = join(root, ".tugantry/state/navigation.db");
  const before = await hash(path);
  const gate = new WorkspaceRestoreGate(root, true);
  const report = await gate.check(attempt);
  assert.equal(report.schemaVersion, 1);
  assert.equal(report.projects, 0);
  assert.equal(report.archivedProjects, 1);
  assert.equal(report.tasks, 0);
  assert.equal(report.archivedTasks, 1);
  assert.equal((await gate.activate(attempt, report.digest)).activated, true);
  assert.equal(await hash(path), before);
  const migrated = await NavigationStore.open(root);
  try {
    assert.deepEqual(migrated.list(), []);
    const [project] = migrated.archivedProjects();
    assert.equal(project.id, historicalProjectID);
    assert.equal(project.tasks[0].id, historicalArchivedTaskID);
  } finally { migrated.close(); }
});

test("legacy compatibility does not allow missing archive columns in newer or inconsistent schemas", async (t) => {
  const cases = [
    ...[2, 3, 4, 5, 6].map((version) => ({
      name: `schema ${version} without project archival columns`,
      alter: (db) => db.prepare("UPDATE metadata SET value=? WHERE key='schema_version'").run(String(version)),
    })),
    {
      name: "schema 1 with project-archived tasks but no project archival column",
      alter: (db) => db.exec("ALTER TABLE archived_tasks ADD COLUMN archived_by_project INTEGER NOT NULL DEFAULT 0"),
    },
    {
      name: "schema 1 without a required task column",
      alter: (db) => db.exec("ALTER TABLE tasks RENAME COLUMN created_at TO unknown_column"),
    },
  ];
  for (const scenario of cases) {
    await t.test(scenario.name, async (t) => {
      const root = await historicalFixture(t, "navigation-schema-v1", scenario.alter);
      const path = join(root, ".tugantry/state/navigation.db");
      const before = await hash(path);
      const gate = new WorkspaceRestoreGate(root, true);
      await assert.rejects(gate.check(attempt), /navigation_schema_unsupported/);
      assert.throws(() => gate.assertAccessible(), /workspace_restore_pending/);
      assert.equal(await hash(path), before);
    });
  }
});

test("initial schema 1 still rejects orphaned tasks without changing the source", async (t) => {
  const root = await historicalFixture(t, "navigation-schema-v1", (db) => {
    db.exec("PRAGMA foreign_keys=OFF");
    db.prepare("INSERT INTO tasks(id,task_key,project_id,name,created_at) VALUES(?,?,?,?,?)")
      .run(historicalTaskID, "0002", historicalProjectID, "孤儿任务", historicalTime);
  });
  const path = join(root, ".tugantry/state/navigation.db");
  const before = await hash(path);
  await assert.rejects(inspectRestoredNavigation(root), /navigation_invalid_relations/);
  assert.equal(await hash(path), before);
});

test("valid empty and archived-only workspaces pass without changing originals", async (t) => {
  const root = await fixture(t);
  let store = await NavigationStore.open(root);
  store.close();
  const path = join(root, ".tugantry/state/navigation.db");
  const before = await hash(path);
  const empty = await inspectRestoredNavigation(root);
  assert.equal(empty.projects, 0);
  assert.equal(empty.integrity, "ok");
  assert.equal(await hash(path), before);
  store = await NavigationStore.open(root);
  const project = store.createProject("仅归档项目");
  store.archiveProject(project.id);
  store.close();
  const archivedBefore = await hash(path);
  const report = await inspectRestoredNavigation(root);
  assert.equal(report.projects, 0);
  assert.equal(report.archivedProjects, 1);
  assert.equal(report.archivedTasks, 1);
  assert.notEqual(report.digest, empty.digest);
  assert.equal(await hash(path), archivedBefore);
});

test("inspection includes committed WAL pages without modifying source files", async (t) => {
  const root = await fixture(t);
  const store = await NavigationStore.open(root);
  t.after(() => store.close());
  store.db.exec("PRAGMA wal_autocheckpoint=0");
  store.createProject("WAL 项目");
  const path = join(root, ".tugantry/state/navigation.db");
  const before = [await hash(path), await hash(path + "-wal")];
  const result = await inspectRestoredNavigation(root);
  assert.equal(result.projects, 1);
  assert.equal(result.tasks, 1);
  assert.deepEqual([await hash(path), await hash(path + "-wal")], before);
});

test("missing, corrupt, unsupported and symlink databases fail without initialization", async (t) => {
  const root = await fixture(t);
  await mkdir(join(root, ".tugantry/state"), { recursive: true });
  const path = join(root, ".tugantry/state/navigation.db");
  await assert.rejects(inspectRestoredNavigation(root), /navigation_missing/);
  assert.deepEqual(await readdir(join(root, ".tugantry/state")), []);
  await writeFile(path, "not a database");
  await assert.rejects(inspectRestoredNavigation(root), /navigation_corrupt/);
  await rm(path);
  const empty = new DatabaseSync(path); empty.close();
  await assert.rejects(inspectRestoredNavigation(root), /navigation_schema_unsupported/);
  await rm(path);
  await symlink(join(root, "outside.db"), path);
  await assert.rejects(inspectRestoredNavigation(root), /navigation_invalid_file/);
});

test("restore gate rejects stale activation and changed data, and activates idempotently", async (t) => {
  const root = await fixture(t);
  let store = await NavigationStore.open(root); store.close();
  const gate = new WorkspaceRestoreGate(root, true);
  assert.throws(() => gate.assertAccessible(), /workspace_restore_pending/);
  const checked = await gate.check(attempt);
  await assert.rejects(gate.activate("2".repeat(32), checked.digest), /restore_attempt_mismatch/);
  store = await NavigationStore.open(root); store.createProject("校验后变化"); store.close();
  await assert.rejects(gate.activate(attempt, checked.digest), /navigation_changed/);
  assert.throws(() => gate.assertAccessible(), /workspace_restore_pending/);
  const second = await gate.check(attempt);
  const activated = await gate.activate(attempt, second.digest);
  assert.equal(activated.activated, true);
  assert.deepEqual(await gate.activate(attempt, second.digest), activated);
  gate.assertAccessible();
  await assert.rejects(gate.check("2".repeat(32)), /restore_attempt_mismatch/);
  new WorkspaceRestoreGate(root, false).assertAccessible();
});

test("inspection rejects orphaned tasks even when SQLite foreign keys were disabled", async (t) => {
  const root = await fixture(t);
  const store = await NavigationStore.open(root);
  const project = store.createProject("关联校验");
  store.db.exec("PRAGMA foreign_keys=OFF");
  store.db.prepare("UPDATE tasks SET project_id=? WHERE id=?").run("missing", project.tasks[0].id);
  store.close();
  await assert.rejects(inspectRestoredNavigation(root), /navigation_invalid_relations/);
});
