export function workspaceDiskFullMessage({ shared = false } = {}) {
  if (shared) {
    return "该共享任务所有者的个人存储空间已满，请联系任务所有者清理空间后再试。";
  }
  return "个人存储空间已满，无法继续执行。请先清理不需要的旧文件或已归档项目（不会影响你的 Skills）。";
}

export function normalizeWorkspaceStorageSummary(raw) {
  if (!raw || typeof raw !== "object" || raw.available !== true) return null;
  const totalBytes = Number(raw.totalBytes);
  const usedBytes = Number(raw.usedBytes);
  const availableBytes = Number(raw.availableBytes);
  if (!Number.isFinite(totalBytes) || totalBytes <= 0 || !Number.isFinite(usedBytes) || usedBytes < 0 || !Number.isFinite(availableBytes) || availableBytes < 0) {
    return null;
  }
  const minFreeBytes = Number.isFinite(Number(raw.minFreeBytes)) && Number(raw.minFreeBytes) >= 0 ? Number(raw.minFreeBytes) : 0;
  const usageRatio = Number.isFinite(Number(raw.usageRatio))
    ? Math.min(1, Math.max(0, Number(raw.usageRatio)))
    : Math.min(1, Math.max(0, usedBytes / totalBytes));
  const rawLevel = typeof raw.level === "string" ? raw.level : "";
  const level = ["ok", "warning", "critical", "full"].includes(rawLevel)
    ? rawLevel
    : (availableBytes <= 0 || (minFreeBytes > 0 && availableBytes <= minFreeBytes)
      ? "full"
      : usageRatio >= 0.9
        ? "critical"
        : usageRatio >= 0.8
          ? "warning"
          : "ok");
  return {
    available: true,
    usedBytes,
    availableBytes,
    totalBytes,
    minFreeBytes,
    usageRatio,
    level,
  };
}

export function shouldShowStorageBanner(summary, dismissedLevel = "") {
  if (!summary || !summary.available) return false;
  if (summary.level === "full" || summary.level === "critical") return true;
  if (summary.level === "warning") return dismissedLevel !== "warning";
  return false;
}

export function workspaceStorageBannerText(summary, formatBytes) {
  const fmt = typeof formatBytes === "function" ? formatBytes : (bytes) => `${(bytes / (1024 ** 3)).toFixed(1)} GB`;
  const pct = Math.min(100, Math.max(0, Math.round(summary.usageRatio * 100)));
  if (summary.level === "full") {
    return `个人存储空间已满（剩余 ${fmt(summary.availableBytes)}），请先清理旧文件或已归档项目后再继续（不影响 Skills）。`;
  }
  if (summary.level === "critical") {
    return `个人存储空间即将用尽（已用 ${pct}%，剩余 ${fmt(summary.availableBytes)}），建议尽快清理旧项目或开发缓存（不影响 Skills）。`;
  }
  return `个人存储空间已使用 ${pct}%（剩余 ${fmt(summary.availableBytes)}），建议及时清理不需要的旧项目或缓存。`;
}
