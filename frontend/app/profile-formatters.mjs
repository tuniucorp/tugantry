export function formatCompactNumber(value) {
  if (!Number.isFinite(value)) return "—";
  return new Intl.NumberFormat("zh-CN", { notation: "compact", maximumFractionDigits: 1 }).format(value);
}

export function formatCNYMilli(value) {
  if (!Number.isFinite(value) || value < 0) return "—";
  return new Intl.NumberFormat("zh-CN", { style: "currency", currency: "CNY", minimumFractionDigits: 2, maximumFractionDigits: 3 }).format(value / 1000);
}

export function formatUSDCost(value) {
  if (!Number.isFinite(value)) return "—";
  return new Intl.NumberFormat("zh-CN", {
    style: "currency",
    currency: "USD",
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format(value);
}

export function showQichachaUsage(usage) {
  return usage?.available === true && Number.isSafeInteger(usage.requests) && usage.requests > 0;
}

export function formatQichachaCost(usage) {
  if (!Number.isSafeInteger(usage?.pricedRequests) || usage.pricedRequests <= 0 || !Number.isSafeInteger(usage?.estimatedCostMilliCNY) || usage.estimatedCostMilliCNY < 0) return "—";
  return new Intl.NumberFormat("zh-CN", { style: "currency", currency: "CNY", minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(usage.estimatedCostMilliCNY / 1000);
}

export function formatInputCacheHitRate(cachedTokens, promptTokens) {
  if (!Number.isSafeInteger(cachedTokens) || !Number.isSafeInteger(promptTokens) || promptTokens <= 0 || cachedTokens < 0 || cachedTokens > promptTokens) return "—";
  return new Intl.NumberFormat("zh-CN", { style: "percent", minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(cachedTokens / promptTokens);
}
