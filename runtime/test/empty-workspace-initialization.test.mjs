import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdtemp, mkdir, readFile, readdir, realpath, rm, writeFile, symlink, link } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { initializeEmptyWorkspace } from "../empty-workspace-initialization.mjs";
import { WorkspaceRestoreGate } from "../restore-check.mjs";
import { NavigationStore } from "../navigation-store.mjs";

const attemptId = "a".repeat(32);
const input = { attemptId, modelId: "deepseek-flash" };
async function fixture(t) {
  const root = await realpath(await mkdtemp(join(tmpdir(), "empty-workspace-test-")));
  t.after(() => rm(root, { recursive: true, force: true }));
  for (const path of [".tugantry/filebrowser", "projects/.tugantry-browser", "shared-workbenches", "lost+found"]) await mkdir(join(root, path), { recursive: true });
  await writeFile(join(root, ".tugantry/filebrowser/filebrowser.db"), "synthetic auxiliary preferences");
  const gate = new WorkspaceRestoreGate(root, true);
  const run = (extra = {}, request = input) => initializeEmptyWorkspace(root, request, { gate, engine: "pi", busy: async () => false, ...extra });
  return { root, gate, run, db: join(root, ".tugantry/state/navigation.db") };
}

for (const engine of ["pi", "codex"]) test(`${engine}: missing navigation initializes once, then ordinary restore/bootstrap/create work`, async t => {
  const { root, gate, run, db } = await fixture(t);
  await assert.rejects(gate.check(attemptId), { code: "navigation_missing" });
  const before = await readFile(join(root, ".tugantry/filebrowser/filebrowser.db"));
  const result = await run({ engine });
  assert.match(result.inventoryDigest, /^[a-f0-9]{64}$/);
  assert.equal(result.report.projects, 1);
  assert.equal(result.report.tasks, 1);
  assert.equal(gate.activated, false, "initialization cannot activate the gate");
  const checked = await gate.check(attemptId);
  assert.equal(checked.digest, result.report.digest);
  assert.equal((await gate.activate(attemptId, checked.digest)).activated, true);
  const bytes = await readFile(db);
  await assert.rejects(run({ engine }), { code: "workspace_initialization_ineligible" });
  assert.deepEqual(await readFile(db), bytes);
  const store = await NavigationStore.open(root);
  t.after(() => store.close());
  const original = store.list();
  await store.migrate({ version: 3, projects: [], archivedTasks: [] });
  await store.migrate({ version: 3, projects: [], archivedTasks: [] });
  assert.equal(store.list()[0].id, original[0].id);
  assert.equal(store.list()[0].tasks[0].id, original[0].tasks[0].id);
  assert.equal(store.list()[0].tasks[0].engine, engine);
  store.createProject("第二个项目", engine, "deepseek-flash", "high");
  assert.equal(store.list().length, 2);
  assert.deepEqual(await readFile(join(root, ".tugantry/filebrowser/filebrowser.db")), before);
  assert.deepEqual(await readdir(join(root, ".tugantry/state")), ["navigation.db", "navigation.db-shm", "navigation.db-wal"]);
});

for (const path of ["projects/abcd", "projects/nested/private.txt", "shared-workbenches/output.txt", ".agents/skills/mine/SKILL.md", ".tugantry/pi/sessions/old.jsonl", ".tugantry/codex/history.jsonl", ".tugantry/state/navigation.db-wal", ".tugantry/state/.initialize-old", "unknown", "lost+found/recovered"]) {
  test(`reject business or unknown residue: ${path}`, async t => {
    const { root, run, db } = await fixture(t);
    const target = join(root, path);
    if (["projects/abcd", "unknown", ".tugantry/state/.initialize-old"].includes(path)) await mkdir(target, { recursive: true });
    else { await mkdir(join(target, ".."), { recursive: true }); await writeFile(target, "retained"); }
    await assert.rejects(run(), { code: "workspace_initialization_has_data" });
    await assert.rejects(readFile(db), { code: "ENOENT" });
  });
}

test("valid and corrupt existing databases are never overwritten", async t => {
  const { root, run, db } = await fixture(t);
  const existing = await NavigationStore.open(root); existing.createProject("existing"); existing.close();
  for (const bytes of [await readFile(db), Buffer.from("corrupt existing database")]) {
    await writeFile(db, bytes);
    await assert.rejects(run(), { code: "workspace_initialization_exists" });
    assert.deepEqual(await readFile(db), bytes);
  }
});

test("symlinks and hardlinks fail closed", async t => {
  const { root, run, db } = await fixture(t);
  await symlink(join(root, "shared-workbenches"), join(root, ".tugantry/state"));
  await assert.rejects(run(), { code: "workspace_initialization_unsafe" });
  await rm(join(root, ".tugantry/state"));
  await link(join(root, ".tugantry/filebrowser/filebrowser.db"), join(root, "aux-link"));
  await assert.rejects(run());
  await rm(join(root, "aux-link"));
  await assert.rejects(readFile(db), { code: "ENOENT" });
});

test("unreadable directories fail closed under a non-root Runtime identity", async () => {
  // Image build tests run as root. The fixture permanently drops privileges in
  // its own process so chmod(000) exercises real EACCES without changing peers.
  const { stdout } = await promisify(execFile)(process.execPath, [
    fileURLToPath(new URL("./fixtures/empty-workspace-unreadable.mjs", import.meta.url)),
  ], { timeout: 10_000, maxBuffer: 8192 });
  const result = JSON.parse(stdout);
  assert.ok(Number.isInteger(result.uid) && result.uid > 0);
  assert.equal(result.projects, 1);
  assert.equal(result.tasks, 1);
});

test("busy, cancelled, normal-runtime and invalid requests cannot create a DB", async t => {
  const { root, run, db } = await fixture(t);
  await assert.rejects(run({ busy: async () => true }), { code: "workspace_initialization_busy" });
  await assert.rejects(run({ signal: AbortSignal.abort() }), { code: "workspace_initialization_interrupted" });
  await assert.rejects(run({ gate: new WorkspaceRestoreGate(root, false) }), { code: "workspace_initialization_ineligible" });
  for (const request of [null, {}, { ...input, attemptId: "invalid" }, { ...input, path: "/elsewhere" }, { ...input, modelId: "unsupported" }]) await assert.rejects(run({}, request), { code: "workspace_initialization_invalid" });
  await assert.rejects(readFile(db), { code: "ENOENT" });
});

test("simultaneous confirmations publish only one default project and task", async t => {
  const { run, gate } = await fixture(t);
  const results = await Promise.allSettled([run(), run()]);
  assert.equal(results.filter(r => r.status === "fulfilled").length, 1);
  assert.equal(results.filter(r => r.status === "rejected").length, 1);
  assert.equal((await gate.check(attemptId)).projects, 1);
});

test("a pre-install interruption retains staging and prevents blind retry", async t => {
  const { root, run, db } = await fixture(t);
  let probes = 0;
  await assert.rejects(run({ busy: async () => ++probes === 2 }), { code: "workspace_initialization_busy" });
  await assert.rejects(readFile(db), { code: "ENOENT" });
  assert.ok((await readdir(join(root, ".tugantry/state"))).some(name => name.startsWith(".initialize-")));
  await assert.rejects(run(), { code: "workspace_initialization_has_data" });
});

test("a business file arriving before installation is detected", async t => {
  const { root, run, db } = await fixture(t);
  let probes = 0;
  await assert.rejects(run({ busy: async () => {
    if (++probes === 2) await writeFile(join(root, "projects/arriving.txt"), "keep");
    return false;
  } }), { code: "workspace_initialization_has_data" });
  await assert.rejects(readFile(db), { code: "ENOENT" });
  assert.equal(await readFile(join(root, "projects/arriving.txt"), "utf8"), "keep");
});

test("unexpected staging content is retained after an interrupted installation", async t => {
  const { root, run, gate, db } = await fixture(t);
  const unexpected = join(root, ".tugantry/state/.initialize-" + attemptId, "unexpected.txt");
  let probes = 0;
  await assert.rejects(run({ busy: async () => {
    if (++probes === 2) await writeFile(unexpected, "retain for investigation");
    return false;
  } }), { code: "workspace_initialization_scan_failed" });
  assert.ok((await readFile(db)).length > 0);
  assert.equal(await readFile(unexpected, "utf8"), "retain for investigation");
  assert.equal(gate.activated, false);
  await assert.rejects(run());
});
