import assert from "node:assert/strict";
import { mkdtemp, mkdir, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { legacyTaskSpec, migrateLegacyTaskDirectory, taskSpec } from "../task-directory.mjs";

test("uses four hexadecimal characters for task directories", () => {
  const spec = taskSpec("/workspace", "7a2f");
  assert.equal(spec.cwd, "/workspace/.tugantry/tasks/7a2f/work");
  assert.throws(() => taskSpec("/workspace", "7a2f00"), /invalid_task_key/);
});

test("retains legacy task paths during rolling upgrades", () => {
  const legacy = "0123456789abcdef0123456789abcdef";
  assert.equal(legacyTaskSpec("/workspace", legacy).cwd, `/workspace/.tugantry/tasks/${legacy}/work`);
});

test("atomically migrates a legacy task id directory", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-task-key-"));
  const legacyKey = "0123456789abcdef0123456789abcdef";
  const legacyRoot = join(workspace, ".tugantry", "tasks", legacyKey);
  await mkdir(join(legacyRoot, "pi"), { recursive: true });
  await writeFile(join(legacyRoot, "pi", "session.jsonl"), "history\n");

  const migrated = await migrateLegacyTaskDirectory(workspace, "a12f", legacyKey);
  assert.equal(await readFile(join(migrated.sessionDir, "session.jsonl"), "utf8"), "history\n");
});
