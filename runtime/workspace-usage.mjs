import { opendir, lstat } from "node:fs/promises";
import { join, relative, sep } from "node:path";
import { defaultWorkspaceQuotaBytes, workspaceStorageSummary } from "./workspace-storage.mjs";

export { defaultWorkspaceQuotaBytes };

const projectKeyPattern = /^[a-f0-9]{4}$/u;
const yieldEveryEntries = 256;
const defaultScanBudgetMs = 3000;

function allocatedBytes(stat) {
  return typeof stat.blocks === "bigint" && stat.blocks > 0n
    ? stat.blocks * 512n
    : stat.size;
}

function clampBigInt(value) {
  return Number(value > BigInt(Number.MAX_SAFE_INTEGER) ? BigInt(Number.MAX_SAFE_INTEGER) : value);
}

function projectKeyForPath(root, fullPath) {
  const rel = relative(root, fullPath);
  if (!rel || rel.startsWith("..")) return "";
  const parts = rel.split(sep);
  if (parts[0] === "projects" && parts.length >= 2 && projectKeyPattern.test(parts[1])) {
    return parts[1];
  }
  if (parts[0] === ".tugantry" && parts[1] === "projects" && parts.length >= 3 && projectKeyPattern.test(parts[2])) {
    return parts[2];
  }
  return "";
}

function yieldEventLoop() {
  return new Promise((resolve) => setImmediate(resolve));
}

export async function workspaceUsage(root, totalBytes = defaultWorkspaceQuotaBytes, options = {}) {
  if (!Number.isSafeInteger(totalBytes) || totalBytes <= 0) throw new Error("invalid_workspace_quota");
  const developmentCacheRoots = new Set([
    join(root, ".tugantry", "dev", "go-build"),
    join(root, ".tugantry", "dev", "go", "pkg", "mod"),
  ]);
  const skillsRoot = join(root, ".agents", "skills");
  const pending = [{ path: root, developmentCache: false, personalSkills: false, projectKey: "" }];
  const visited = new Set();
  const projectBytesMap = new Map();
  let scannedUsedBytes = 0n;
  let developmentCacheBytes = 0n;
  let skillsBytes = 0n;
  let entriesVisited = 0;
  let scanTruncated = false;
  const scanBudgetMs = Number.isSafeInteger(options.scanBudgetMs) && options.scanBudgetMs > 0
    ? options.scanBudgetMs
    : defaultScanBudgetMs;
  const deadline = Date.now() + scanBudgetMs;

  while (pending.length > 0) {
    if (Date.now() > deadline) {
      scanTruncated = true;
      break;
    }
    const current = pending.pop();
    let directory;
    try {
      directory = await opendir(current.path);
    } catch (error) {
      if (error?.code === "ENOENT") continue;
      throw error;
    }
    try {
      for await (const entry of directory) {
        entriesVisited++;
        if (entriesVisited % yieldEveryEntries === 0) {
          if (Date.now() > deadline) {
            scanTruncated = true;
            break;
          }
          await yieldEventLoop();
        }
        const path = join(current.path, entry.name);
        let stat;
        try {
          stat = await lstat(path, { bigint: true });
        } catch (error) {
          if (error?.code === "ENOENT") continue;
          throw error;
        }
        const identity = `${stat.dev}:${stat.ino}`;
        if (visited.has(identity)) continue;
        visited.add(identity);
        const bytes = allocatedBytes(stat);
        const developmentCache = current.developmentCache || developmentCacheRoots.has(path);
        const personalSkills = current.personalSkills || path === skillsRoot;
        const projectKey = current.projectKey || projectKeyForPath(root, path);
        scannedUsedBytes += bytes;
        if (developmentCache) developmentCacheBytes += bytes;
        if (personalSkills) skillsBytes += bytes;
        if (projectKey) {
          projectBytesMap.set(projectKey, (projectBytesMap.get(projectKey) || 0n) + bytes);
        }
        if (stat.isDirectory()) {
          pending.push({ path, developmentCache, personalSkills, projectKey });
        }
      }
    } finally {
      if (scanTruncated) {
        await directory.close().catch(() => {});
      }
    }
  }

  const treeUsedBytes = clampBigInt(scannedUsedBytes);
  const devCacheNum = clampBigInt(developmentCacheBytes);
  const skillsNum = clampBigInt(skillsBytes);

  let summary = null;
  try {
    summary = await workspaceStorageSummary(root, {
      totalBytes,
      fallbackUsedBytes: treeUsedBytes,
      statfs: options.statfs,
      authoritativeFs: options.authoritativeFs,
      minFreeBytes: options.minFreeBytes,
      env: options.env,
    });
  } catch {
    summary = null;
  }

  const effectiveTotalBytes = summary ? summary.totalBytes : totalBytes;
  const effectiveUsedBytes = summary && summary.authoritativeFs
    ? Math.max(summary.usedBytes, devCacheNum)
    : treeUsedBytes;
  const effectiveAvailableBytes = summary
    ? summary.availableBytes
    : Math.max(0, effectiveTotalBytes - effectiveUsedBytes);
  const effectiveUsageRatio = summary
    ? summary.usageRatio
    : (effectiveTotalBytes > 0 ? Number(Math.min(1, effectiveUsedBytes / effectiveTotalBytes).toFixed(4)) : 1);
  const effectiveLevel = summary ? summary.level : (effectiveAvailableBytes <= 0 ? "full" : effectiveUsageRatio >= 0.9 ? "critical" : effectiveUsageRatio >= 0.8 ? "warning" : "ok");
  const effectiveMinFreeBytes = summary ? summary.minFreeBytes : 0;

  const projectMetaByKey = new Map();
  if (options.navigation) {
    try {
      for (const item of options.navigation.list?.() || []) {
        if (item?.key) projectMetaByKey.set(item.key, { id: item.id || "", key: item.key, name: item.name || item.key, archived: false });
      }
      for (const item of options.navigation.archivedProjects?.() || []) {
        if (item?.key && !projectMetaByKey.has(item.key)) {
          projectMetaByKey.set(item.key, { id: item.id || "", key: item.key, name: item.name || item.key, archived: true });
        }
      }
    } catch {
      // Navigation lookup is best-effort; keep raw key fallback if unavailable.
    }
  }

  let projectsTotalBytes = 0;
  const projects = [...projectBytesMap.entries()]
    .map(([key, bytesBig]) => {
      const bytes = clampBigInt(bytesBig);
      projectsTotalBytes += bytes;
      const meta = projectMetaByKey.get(key);
      return {
        id: meta?.id || "",
        key,
        name: meta?.name || `项目 ${key}`,
        archived: Boolean(meta?.archived),
        bytes,
      };
    })
    .filter((item) => item.bytes > 0)
    .sort((left, right) => right.bytes - left.bytes || left.name.localeCompare(right.name, "zh-CN"));

  const otherBytes = Math.max(0, effectiveUsedBytes - projectsTotalBytes - devCacheNum - skillsNum);

  return {
    usedBytes: effectiveUsedBytes,
    developmentCacheBytes: devCacheNum,
    totalBytes: effectiveTotalBytes,
    availableBytes: effectiveAvailableBytes,
    minFreeBytes: effectiveMinFreeBytes,
    usageRatio: effectiveUsageRatio,
    level: effectiveLevel,
    skillsBytes: skillsNum,
    otherBytes,
    scanTruncated,
    projects,
  };
}
