import { lstat, mkdir, rename } from "node:fs/promises";
import { join } from "node:path";

const taskKeyPattern = /^[a-f0-9]{4}$/;
const legacyTaskIDPattern = /^[a-f0-9]{32}$/;

export function taskSpec(workspace, taskKey) {
  if (!taskKeyPattern.test(taskKey)) throw new Error("invalid_task_key");
  const root = join(workspace, ".tugantry", "tasks", taskKey);
  return { root, taskRoot: root, cwd: join(root, "work"), sessionDir: join(root, "pi"), codexDir: join(root, "codex") };
}

export function legacyTaskSpec(workspace, taskID) {
  if (!legacyTaskIDPattern.test(taskID)) throw new Error("invalid_legacy_task_id");
  const root = join(workspace, ".tugantry", "tasks", taskID);
  return { root, taskRoot: root, cwd: join(root, "work"), sessionDir: join(root, "pi"), codexDir: join(root, "codex") };
}

export async function resolveTaskHistorySpec(workspace, taskKey, legacyTaskID) {
  const target = taskSpec(workspace, taskKey);
  if (!legacyTaskID) return target;
  const legacy = legacyTaskSpec(workspace, legacyTaskID);
  const [hasTarget, hasLegacy] = await Promise.all([exists(target.root), exists(legacy.root)]);
  if (hasTarget && hasLegacy) throw new Error("task_directory_conflict");
  return hasLegacy ? legacy : target;
}

export async function migrateLegacyTaskDirectory(workspace, taskKey, legacyTaskID) {
  const target = taskSpec(workspace, taskKey);
  if (!legacyTaskID) return target;
  if (!legacyTaskIDPattern.test(legacyTaskID)) throw new Error("invalid_legacy_task_id");
  const legacyRoot = join(workspace, ".tugantry", "tasks", legacyTaskID);
  if (await exists(target.root)) {
    if (await exists(legacyRoot)) throw new Error("task_directory_conflict");
    return target;
  }
  await mkdir(join(workspace, ".tugantry", "tasks"), { recursive: true });
  if (await exists(legacyRoot)) await rename(legacyRoot, target.root);
  else await mkdir(target.root, { recursive: true });
  return target;
}

async function exists(path) {
  try {
    return (await lstat(path)).isDirectory();
  } catch (error) {
    if (error?.code === "ENOENT") return false;
    throw error;
  }
}
