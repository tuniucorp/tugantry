const validCompactionReasons = new Set(["auto", "overflow", "manual"]);

export function parseContextUsage(value) {
  if (!value || typeof value !== "object") return null;
  const contextWindow = value.contextWindow;
  if (!Number.isSafeInteger(contextWindow) || contextWindow <= 0 || contextWindow > 10_000_000) return null;
  const state = value.state === "compacted" ? "compacted" : value.state === "active" ? "active" : "";
  if (!state) return null;
  const autoCompactLimit = Number.isSafeInteger(value.autoCompactLimit) && value.autoCompactLimit > 0 && value.autoCompactLimit < contextWindow
    ? value.autoCompactLimit
    : null;
  const updatedAt = typeof value.updatedAt === "string" && Number.isFinite(Date.parse(value.updatedAt))
    ? value.updatedAt
    : undefined;
  if (state === "compacted") {
    return {
      usedTokens: null,
      contextWindow,
      ...(autoCompactLimit !== null ? { autoCompactLimit } : {}),
      percent: null,
      state: "compacted",
      ...(updatedAt ? { updatedAt } : {}),
    };
  }
  const usedTokens = value.usedTokens;
  if (!Number.isSafeInteger(usedTokens) || usedTokens < 0 || usedTokens > 40_000_000) return null;
  const percent = Number.isSafeInteger(value.percent) && value.percent >= 0 && value.percent <= 999
    ? value.percent
    : Math.max(0, Math.min(999, Math.round((usedTokens / contextWindow) * 100)));
  const systemTokens = Number.isSafeInteger(value.systemTokens) && value.systemTokens >= 0
    ? Math.min(value.systemTokens, usedTokens)
    : null;
  const estimated = value.estimated === true;
  return {
    usedTokens,
    contextWindow,
    ...(autoCompactLimit !== null ? { autoCompactLimit } : {}),
    ...(systemTokens !== null ? { systemTokens } : {}),
    ...(estimated ? { estimated: true } : {}),
    percent,
    state: "active",
    ...(updatedAt ? { updatedAt } : {}),
  };
}

export function parseCompactionEvent(value) {
  if (!value || typeof value !== "object") return null;
  const id = typeof value.id === "string" && value.id.length > 0 && value.id.length <= 128 ? value.id : "";
  const reason = validCompactionReasons.has(value.reason) ? value.reason : "";
  const timestamp = typeof value.timestamp === "string" && Number.isFinite(Date.parse(value.timestamp)) ? value.timestamp : "";
  if (!id || !reason || !timestamp) return null;
  const tokensBefore = Number.isSafeInteger(value.tokensBefore) && value.tokensBefore >= 0 && value.tokensBefore <= 40_000_000
    ? value.tokensBefore
    : undefined;
  return {
    id,
    reason,
    ...(tokensBefore !== undefined ? { tokensBefore } : {}),
    timestamp,
  };
}

export function contextUsageTone(usage) {
  if (!usage) return "normal";
  if (usage.state === "compacted" || usage.percent === null) return "normal";
  const highByLimit = typeof usage.autoCompactLimit === "number" && usage.usedTokens !== null
    ? usage.usedTokens >= Math.round(usage.autoCompactLimit * 0.9)
    : false;
  if (usage.percent >= 80 || highByLimit) return "high";
  if (usage.percent >= 60) return "warn";
  return "normal";
}

export function formatTokenCount(tokens) {
  if (!Number.isFinite(tokens) || tokens < 0) return "0";
  if (tokens >= 1_000_000) {
    const millions = tokens / 1_000_000;
    return `${millions >= 10 ? Math.round(millions) : Number(millions.toFixed(1))}M`;
  }
  if (tokens >= 10_000) {
    return `${Math.round(tokens / 1000)}K`;
  }
  if (tokens >= 1000) {
    return `${Number((tokens / 1000).toFixed(1))}K`;
  }
  return String(Math.round(tokens));
}

export function remainingTokens(usage) {
  if (!usage || usage.usedTokens === null) return null;
  return Math.max(0, usage.contextWindow - usage.usedTokens);
}

export function usageBreakdown(usage) {
  if (!usage || usage.usedTokens === null || usage.contextWindow <= 0) return null;
  const total = usage.contextWindow;
  const used = usage.usedTokens;
  const remaining = Math.max(0, total - used);
  const systemTokens = typeof usage.systemTokens === "number" ? Math.min(usage.systemTokens, used) : null;
  const conversationTokens = systemTokens !== null ? Math.max(0, used - systemTokens) : null;
  const clampedUsedPct = Math.max(0, Math.min(100, (used / total) * 100));
  const systemPercent = systemTokens !== null ? Math.min(clampedUsedPct, (systemTokens / total) * 100) : 0;
  const conversationPercent = systemTokens !== null ? Math.max(0, clampedUsedPct - systemPercent) : clampedUsedPct;
  return {
    usedTokens: used,
    remainingTokens: remaining,
    systemTokens,
    conversationTokens,
    usedPercent: clampedUsedPct,
    systemPercent,
    conversationPercent,
  };
}

export function compactionDividerDetail(step) {
  const parts = ["历史记录与文件均已保留"];
  if (typeof step?.tokensBefore === "number" && step.tokensBefore > 0) {
    parts.unshift(`整理前约 ${formatTokenCount(step.tokensBefore)}`);
  }
  if (typeof step?.timestamp === "string" && Number.isFinite(Date.parse(step.timestamp))) {
    const time = new Date(step.timestamp).toLocaleTimeString("zh-CN", {
      hour: "2-digit",
      minute: "2-digit",
      hour12: false,
    });
    if (time) parts.push(time);
  }
  return parts.join(" · ");
}
