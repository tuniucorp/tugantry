import { chmod, opendir, rm } from "node:fs/promises";
import { join } from "node:path";

import { workspaceUsage } from "./workspace-usage.mjs";

async function usageBytes(path) {
  return (await workspaceUsage(path, Number.MAX_SAFE_INTEGER)).usedBytes;
}

async function makeDirectoriesRemovable(root) {
  try { await chmod(root, 0o700); }
  catch (error) { if (error?.code === "ENOENT") return; throw error; }
  const directory = await opendir(root);
  for await (const entry of directory) {
    if (entry.isDirectory() && !entry.isSymbolicLink()) await makeDirectoriesRemovable(join(root, entry.name));
  }
}

export async function developmentCacheUsage(workspace) {
  const root = join(workspace, ".tugantry", "dev");
  const buildRoot = join(root, "go-build");
  const moduleRoot = join(root, "go", "pkg", "mod");
  const [buildBytes, moduleBytes] = await Promise.all([usageBytes(buildRoot), usageBytes(moduleRoot)]);
  return { buildBytes, moduleBytes, totalBytes: buildBytes + moduleBytes };
}

export async function clearDevelopmentCaches(workspace) {
  const before = await developmentCacheUsage(workspace);
  if (before.totalBytes === 0) return { cleared: false, before, after: before };

  const root = join(workspace, ".tugantry", "dev");
  await rm(join(root, "go-build"), { recursive: true, force: true });
  const moduleRoot = join(root, "go", "pkg", "mod");
  await makeDirectoriesRemovable(moduleRoot);
  await rm(moduleRoot, { recursive: true, force: true });
  const after = await developmentCacheUsage(workspace);
  return { cleared: true, before, after };
}
