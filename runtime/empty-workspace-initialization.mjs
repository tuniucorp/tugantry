import { createHash } from "node:crypto";
import { constants } from "node:fs";
import { link, lstat, mkdir, open, opendir, realpath, rmdir, unlink } from "node:fs/promises";
import { join, resolve } from "node:path";
import { NavigationStore, liteLLMModelIds } from "./navigation-store.mjs";
import { inspectRestoredNavigation, RestoreCheckError } from "./restore-check.mjs";

// Only known, empty system directories and File Browser's auxiliary DB are
// eligible. Even an empty project directory is evidence of previous business.
const directories = new Set([
  "", ".tugantry", ".tugantry/state", ".tugantry/filebrowser", "projects",
  "projects/.tugantry-browser", "shared-workbenches", "lost+found",
  ".agents", ".agents/skills", ".tugantry/projects", ".tugantry/pi",
  ".tugantry/pi/sessions", ".tugantry/codex", ".tugantry/codex-openai",
]);
const fail = (code) => { throw new RestoreCheckError(code); };
const sameIdentity = (a, b) => a.dev === b.dev && a.ino === b.ino;

async function inspectEmptyWorkspace(workspace, staging) {
  const root = await realpath(workspace);
  if (root !== resolve(workspace)) fail("workspace_initialization_unsafe");
  const device = (await lstat(root)).dev;
  const deadline = Date.now() + 3000;
  let entries = 0;
  const inventory = [];
  async function visit(relative) {
    if (++entries > 128 || Date.now() > deadline) fail("workspace_initialization_scan_failed");
    const path = join(root, relative);
    const before = await lstat(path);
    if (before.dev !== device || before.isSymbolicLink()) fail("workspace_initialization_unsafe");
    if (staging && path === staging.path) {
      if (!before.isDirectory() || !sameIdentity(before, staging.stat)) fail("workspace_initialization_unsafe");
      return;
    }
    if (before.isDirectory()) {
      if (!directories.has(relative)) fail("workspace_initialization_has_data");
      const dir = await opendir(path);
      for await (const entry of dir) await visit(relative ? relative + "/" + entry.name : entry.name);
      const after = await lstat(path);
      if (!sameIdentity(before, after) || before.mtimeMs !== after.mtimeMs || before.ctimeMs !== after.ctimeMs) fail("workspace_initialization_changed");
    } else if (relative !== ".tugantry/filebrowser/filebrowser.db" || !before.isFile() || before.nlink !== 1 || before.size > 64 * 1024 * 1024) {
      fail(relative === ".tugantry/state/navigation.db" ? "workspace_initialization_exists" : "workspace_initialization_has_data");
    }
    inventory.push([relative, before.dev, before.ino, before.size, before.mtimeMs]);
  }
  await visit("");
  if (Date.now() > deadline) fail("workspace_initialization_scan_failed");
  return createHash("sha256").update(JSON.stringify(inventory.sort((a, b) => a[0].localeCompare(b[0])))).digest("hex");
}

async function syncPath(path) {
  const handle = await open(path, constants.O_RDONLY | constants.O_NOFOLLOW);
  try { await handle.sync(); } finally { await handle.close(); }
}

// Called only inside the restore gate's exclusive section, before activation.
// No paths, SQL, recovery seeds or account identifiers come from the browser.
export async function initializeEmptyWorkspace(workspace, input, { gate, engine, busy, signal, allowedModels = liteLLMModelIds }) {
  const validModels = Array.isArray(allowedModels) && allowedModels.length > 0 ? allowedModels : liteLLMModelIds;
  if (!input || typeof input !== "object" || Array.isArray(input) ||
      Object.keys(input).some(key => !["attemptId", "modelId"].includes(key)) ||
      !/^[a-f0-9]{32}$/.test(input.attemptId || "") || !validModels.includes(input.modelId) ||
      !["pi", "codex"].includes(engine) || input.modelId.startsWith("gpt-")) fail("workspace_initialization_invalid");
  return gate.exclusive(async () => {
    if (!gate.required || gate.activated || gate.workspace !== workspace) fail("workspace_initialization_ineligible");
    if (gate.attemptId && gate.attemptId !== input.attemptId) fail("restore_attempt_mismatch");
    if (await busy()) fail("workspace_initialization_busy");
    const checkCancelled = () => { if (signal?.aborted) fail("workspace_initialization_interrupted"); };
    let store;
    try {
      checkCancelled();
      await inspectEmptyWorkspace(workspace);
      checkCancelled();
      // The inventory already rejected DB/WAL/journal remnants and symlinks.
      for (const relative of [".tugantry", ".tugantry/state"]) {
        const path = join(workspace, relative);
        try { await mkdir(path, { mode: 0o700 }); } catch (error) { if (error.code !== "EEXIST") throw error; }
      }
      await inspectEmptyWorkspace(workspace);
      checkCancelled();
      const state = join(workspace, ".tugantry/state");
      await syncPath(workspace);
      await syncPath(join(workspace, ".tugantry"));
      const staging = { path: join(state, ".initialize-" + input.attemptId) };
      await mkdir(staging.path, { mode: 0o700 }); // EEXIST is never reused or removed.
      staging.stat = await lstat(staging.path);
      checkCancelled();
      store = await NavigationStore.open(staging.path);
      store.createProject("项目 1", engine, input.modelId, "high");
      await store.migrate({ version: 3, projects: [], archivedTasks: [] });
      store.db.exec("PRAGMA wal_checkpoint(TRUNCATE)");
      store.close(); store = null;
      const expected = await inspectRestoredNavigation(staging.path);
      const source = join(staging.path, ".tugantry/state/navigation.db");
      await syncPath(source);
      if (await busy()) fail("workspace_initialization_busy");
      const inventoryDigest = await inspectEmptyWorkspace(workspace, staging);
      checkCancelled();
      // Same-volume link is atomic and fails if any target already exists.
      // Never use overwriting rename or open the real workspace to create it.
      await link(source, join(state, "navigation.db"));
      await syncPath(state);
      await unlink(source);
      // Only remove known empty directories. Unexpected additions are retained,
      // even inside our staging directory, rather than recursively deleted.
      await rmdir(join(staging.path, ".tugantry/state"));
      await rmdir(join(staging.path, ".tugantry"));
      await rmdir(staging.path);
      await syncPath(state);
      const report = await inspectRestoredNavigation(workspace);
      if (report.digest !== expected.digest) fail("workspace_initialization_changed");
      return { inventoryDigest, report: { ...report, attemptId: input.attemptId, activated: false } };
    } catch (error) {
      if (error instanceof RestoreCheckError) throw error;
      // Partial staging/install results are retained for inspection. They must
      // never be deleted to make a later workspace appear empty.
      fail(error.code === "EEXIST" ? "workspace_initialization_exists" : "workspace_initialization_scan_failed");
    } finally { store?.close(); }
  });
}
