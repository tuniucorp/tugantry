import fsPromises from "node:fs/promises";

export const defaultWorkspaceQuotaBytes = 10 * 1024 ** 3;
export const defaultWorkspaceMinFreeBytes = 64 * 1024 ** 2;
export const workspaceWarningUsageRatio = 0.8;
export const workspaceCriticalUsageRatio = 0.9;

const maxSafeBigInt = BigInt(Number.MAX_SAFE_INTEGER);

function clampBigIntToSafeNumber(value) {
  if (typeof value === "bigint") {
    if (value <= 0n) return 0;
    return Number(value > maxSafeBigInt ? maxSafeBigInt : value);
  }
  const number = Number(value);
  if (!Number.isFinite(number) || number <= 0) return 0;
  return Math.min(Number.MAX_SAFE_INTEGER, Math.floor(number));
}

export function configuredWorkspaceMinFreeBytes(env = process.env) {
  const raw = env?.TUGANTRY_WORKSPACE_MIN_FREE_BYTES;
  if (raw === undefined || raw === "") return defaultWorkspaceMinFreeBytes;
  const parsed = Number(raw);
  return Number.isSafeInteger(parsed) && parsed >= 0 ? parsed : defaultWorkspaceMinFreeBytes;
}

export function effectiveWorkspaceMinFreeBytes(totalBytes, configuredMinFreeBytes = configuredWorkspaceMinFreeBytes()) {
  if (!Number.isSafeInteger(configuredMinFreeBytes) || configuredMinFreeBytes <= 0) return 0;
  if (!Number.isSafeInteger(totalBytes) || totalBytes <= 0) return configuredMinFreeBytes;
  if (totalBytes >= 1024 ** 3) return Math.min(configuredMinFreeBytes, Math.floor(totalBytes * 0.25));
  return Math.min(configuredMinFreeBytes, Math.floor(totalBytes * 0.05));
}

export class WorkspaceDiskFullError extends Error {
  constructor({ availableBytes = 0, requiredBytes = 0, totalBytes = 0, systemCode = "ENOSPC" } = {}) {
    super("workspace_disk_full");
    this.name = "WorkspaceDiskFullError";
    this.code = "workspace_disk_full";
    this.status = 507;
    this.availableBytes = clampBigIntToSafeNumber(availableBytes);
    this.requiredBytes = clampBigIntToSafeNumber(requiredBytes);
    this.totalBytes = clampBigIntToSafeNumber(totalBytes);
    this.systemCode = systemCode || "ENOSPC";
  }
}

export function diskFullSystemCode(error, depth = 0) {
  if (!error || depth > 3) return "";
  if (error instanceof WorkspaceDiskFullError) return error.systemCode || "ENOSPC";
  const code = typeof error.code === "string" ? error.code.toUpperCase() : "";
  if (code === "ENOSPC") return "ENOSPC";
  if (code === "EDQUOT") return "EDQUOT";
  if (code === "SQLITE_FULL" || error.errcode === 13) return "SQLITE_FULL";
  const message = typeof error.message === "string" ? error.message : "";
  const errstr = typeof error.errstr === "string" ? error.errstr : "";
  const combined = `${message} ${errstr}`;
  if (/SQLITE_FULL|database or disk is full/iu.test(combined)) return "SQLITE_FULL";
  if (/^git_failed:/u.test(message) && /no space left on device|\benospc\b|disk quota exceeded|unable to write new_config_file/iu.test(message)) {
    return "GIT_DISK_FULL";
  }
  if (/no space left on device|\benospc\b/iu.test(combined)) return "ENOSPC";
  if (/disk quota exceeded|\bedquot\b/iu.test(combined)) return "EDQUOT";
  if (error.cause) return diskFullSystemCode(error.cause, depth + 1);
  return "";
}

export function isDiskFullError(error) {
  if (!error) return false;
  return error instanceof WorkspaceDiskFullError
    || error.code === "workspace_disk_full"
    || error.message === "workspace_disk_full"
    || Boolean(diskFullSystemCode(error));
}

export function classifyStorageLevel({ usedBytes, availableBytes, totalBytes, minFreeBytes }) {
  const ratio = totalBytes > 0 ? Math.min(1, Math.max(0, usedBytes / totalBytes)) : 1;
  if (availableBytes <= 0 || (minFreeBytes > 0 && availableBytes <= minFreeBytes)) return "full";
  if (ratio >= workspaceCriticalUsageRatio) return "critical";
  if (ratio >= workspaceWarningUsageRatio) return "warning";
  return "ok";
}

export async function workspaceStorageSummary(root, options = {}) {
  const quotaBytes = options.totalBytes ?? defaultWorkspaceQuotaBytes;
  if (!Number.isSafeInteger(quotaBytes) || quotaBytes <= 0) throw new Error("invalid_workspace_quota");
  const statfsFn = options.statfs || ((path) => fsPromises.statfs(path));
  const fsStats = await statfsFn(root);
  const bsize = BigInt(fsStats.bsize);
  const fsTotalBytes = clampBigIntToSafeNumber(BigInt(fsStats.blocks) * bsize);
  const fsFreeBytes = clampBigIntToSafeNumber(BigInt(fsStats.bfree) * bsize);
  const fsAvailableBytes = clampBigIntToSafeNumber(BigInt(fsStats.bavail) * bsize);
  const fsUsedBytes = Math.max(0, fsTotalBytes - fsFreeBytes);
  const fsEffectiveTotal = Math.max(1, fsUsedBytes + fsAvailableBytes);

  const envAuthoritative = (options.env ?? process.env)?.TUGANTRY_WORKSPACE_FS_AUTHORITATIVE === "1";
  const authoritativeFs = options.authoritativeFs === true
    || (options.authoritativeFs !== false && (envAuthoritative || (fsTotalBytes > 0 && fsTotalBytes <= quotaBytes * 1.15)));

  let totalBytes;
  let usedBytes;
  let availableBytes;
  if (authoritativeFs) {
    totalBytes = fsEffectiveTotal;
    usedBytes = fsUsedBytes;
    availableBytes = fsAvailableBytes;
  } else {
    totalBytes = quotaBytes;
    const knownUsed = Number.isSafeInteger(options.fallbackUsedBytes) && options.fallbackUsedBytes >= 0
      ? options.fallbackUsedBytes
      : null;
    if (knownUsed !== null) {
      usedBytes = Math.min(totalBytes, knownUsed);
      availableBytes = Math.min(fsAvailableBytes, Math.max(0, totalBytes - usedBytes));
    } else {
      // On a shared host filesystem (local dev / CI), fsUsedBytes reflects the
      // entire host volume rather than this workspace directory. Bound available
      // headroom by real host free space without falsely attributing host usage.
      availableBytes = Math.min(fsAvailableBytes, totalBytes);
      usedBytes = Math.max(0, totalBytes - availableBytes);
    }
  }

  const configuredMinFree = options.minFreeBytes !== undefined
    ? options.minFreeBytes
    : configuredWorkspaceMinFreeBytes(options.env ?? process.env);
  const minFreeBytes = effectiveWorkspaceMinFreeBytes(totalBytes, configuredMinFree);
  const usageRatio = totalBytes > 0 ? Math.min(1, Math.max(0, usedBytes / totalBytes)) : 1;
  const level = classifyStorageLevel({ usedBytes, availableBytes, totalBytes, minFreeBytes });

  return {
    available: true,
    usedBytes,
    availableBytes,
    totalBytes,
    minFreeBytes,
    usageRatio: Number(usageRatio.toFixed(4)),
    level,
    authoritativeFs,
  };
}

export async function assertWorkspaceWriteHeadroom(root, extraBytes = 0, options = {}) {
  const safeExtra = clampBigIntToSafeNumber(extraBytes);
  let summary;
  try {
    summary = await workspaceStorageSummary(root, options);
  } catch (error) {
    if (isDiskFullError(error)) throw new WorkspaceDiskFullError({ systemCode: diskFullSystemCode(error) || "ENOSPC" });
    return null;
  }
  const requiredBytes = summary.minFreeBytes + safeExtra;
  if (summary.availableBytes === 0 || (requiredBytes > 0 && summary.availableBytes < requiredBytes)) {
    throw new WorkspaceDiskFullError({
      availableBytes: summary.availableBytes,
      requiredBytes,
      totalBytes: summary.totalBytes,
      systemCode: "ENOSPC",
    });
  }
  return summary;
}
