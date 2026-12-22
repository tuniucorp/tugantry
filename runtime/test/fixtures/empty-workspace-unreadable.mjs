import assert from "node:assert/strict";
import { chmod, mkdir, mkdtemp, readFile, readdir, realpath, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { initializeEmptyWorkspace } from "../../empty-workspace-initialization.mjs";
import { WorkspaceRestoreGate } from "../../restore-check.mjs";

// Load the real modules first, then create all test data as the Runtime user.
// Root must not bypass directory permissions; never change the parent runner.
const rootRunner = process.geteuid() === 0;
const temporaryDirectory = rootRunner ? "/tmp" : tmpdir();
if (rootRunner) {
  process.setgroups([]);
  process.setgid(10001);
  process.setuid(10001);
}
assert.notEqual(process.geteuid(), 0);

const root = await realpath(await mkdtemp(join(temporaryDirectory, "empty-workspace-permissions-")));
const blocked = join(root, "shared-workbenches");
const db = join(root, ".tugantry/state/navigation.db");
const gate = new WorkspaceRestoreGate(root, true);
const run = () => initializeEmptyWorkspace(root, { attemptId: "b".repeat(32), modelId: "deepseek-flash" }, {
  gate, engine: "pi", busy: async () => false,
});
try {
  await mkdir(blocked);
  await chmod(blocked, 0);
  try {
    await assert.rejects(readdir(blocked), { code: "EACCES" });
    await assert.rejects(run(), { code: "workspace_initialization_scan_failed" });
    await assert.rejects(readFile(db), { code: "ENOENT" });
    assert.equal(gate.activated, false);
  } finally {
    await chmod(blocked, 0o700);
  }
  // A positive control proves the rejected operation was caused by permissions,
  // not an unusable fixture, missing module or unwritable workspace root.
  const { report } = await run();
  assert.equal(report.projects, 1);
  assert.equal(report.tasks, 1);
  console.log(JSON.stringify({ uid: process.geteuid(), projects: report.projects, tasks: report.tasks }));
} finally {
  await rm(root, { recursive: true, force: true });
}
