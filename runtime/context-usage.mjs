import { companyModel } from "./company-model-catalog.mjs";

const maxContextWindow = 10_000_000;
const validIDPattern = /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/;

export const DEFAULT_PI_SYSTEM_TOKENS = 9500;
export const DEFAULT_PI_COMPACTED_RECENT_TOKENS = 22000;
export const DEFAULT_CODEX_BUILTIN_TOOL_TOKENS = 6500;
export const DEFAULT_CODEX_SYSTEM_TOKENS = 12000;
export const DEFAULT_CODEX_COMPACTED_RECENT_TOKENS = 18000;

const piSystemTokenCache = new WeakMap();

function nonNegInt(value) {
  return Number.isSafeInteger(value) && value >= 0 ? value : null;
}

function posInt(value, max = maxContextWindow) {
  return Number.isSafeInteger(value) && value > 0 && value <= max ? value : null;
}

export function estimateTextTokens(text) {
  if (typeof text !== "string" || !text) return 0;
  let weighted = 0;
  for (let index = 0; index < text.length; index += 1) {
    weighted += text.charCodeAt(index) > 0x7f ? 2 : 1;
  }
  return Math.ceil(weighted / 4);
}

export function estimatePiSystemTokens(session) {
  if (!session || typeof session !== "object") return DEFAULT_PI_SYSTEM_TOKENS;
  const prompt = typeof session.systemPrompt === "string"
    ? session.systemPrompt
    : typeof session.agent?.state?.systemPrompt === "string"
      ? session.agent.state.systemPrompt
      : "";
  const tools = Array.isArray(session.agent?.state?.tools) ? session.agent.state.tools : [];
  if (!prompt && tools.length === 0) return DEFAULT_PI_SYSTEM_TOKENS;
  const signature = `${prompt.length}:${tools.map((tool) => tool?.name || "").join(",")}`;
  const cached = piSystemTokenCache.get(session);
  if (cached && cached.signature === signature) return cached.tokens;
  let tokens = estimateTextTokens(prompt);
  for (const tool of tools) {
    if (!tool || typeof tool !== "object") continue;
    tokens += estimateTextTokens(typeof tool.name === "string" ? tool.name : "");
    tokens += estimateTextTokens(typeof tool.description === "string" ? tool.description : "");
    if (tool.parameters) {
      try { tokens += estimateTextTokens(JSON.stringify(tool.parameters)); } catch {}
    }
  }
  const value = Math.max(1000, tokens);
  piSystemTokenCache.set(session, { signature, tokens: value });
  return value;
}

export function estimateCodexSystemTokens(instructionsText) {
  if (typeof instructionsText === "string" && instructionsText.length > 0) {
    return estimateTextTokens(instructionsText) + DEFAULT_CODEX_BUILTIN_TOOL_TOKENS;
  }
  return DEFAULT_CODEX_SYSTEM_TOKENS;
}

export function normalizeCompactionReason(raw) {
  if (raw === "overflow") return "overflow";
  if (raw === "manual") return "manual";
  return "auto";
}

export function resolveContextLimits(modelId, reportedContextWindow) {
  const catalog = typeof modelId === "string" && modelId ? companyModel(modelId) : null;
  const contextWindow = posInt(reportedContextWindow) ?? posInt(catalog?.contextWindow);
  if (!contextWindow) return null;
  const autoCompactLimit = posInt(catalog?.autoCompactTokenLimit, contextWindow - 1);
  return { contextWindow, autoCompactLimit };
}

export function extractMessageContextTokens(usage) {
  if (!usage || typeof usage !== "object") return null;
  const total = nonNegInt(usage.totalTokens ?? usage.total_tokens);
  if (total !== null && total > 0) return total;
  const parts = [
    usage.input ?? usage.inputTokens ?? usage.input_tokens,
    usage.output ?? usage.outputTokens ?? usage.output_tokens,
    usage.cacheRead ?? usage.cacheReadTokens ?? usage.cache_read_tokens,
    usage.cacheWrite ?? usage.cacheWriteTokens ?? usage.cache_write_tokens,
  ];
  let sum = 0;
  let seen = false;
  for (const part of parts) {
    const value = nonNegInt(part);
    if (value !== null) {
      sum += value;
      seen = true;
    }
  }
  return seen && sum > 0 ? sum : null;
}

export function buildContextUsage({
  usedTokens = null,
  contextWindow,
  autoCompactLimit = null,
  systemTokens = null,
  estimated = false,
  state = "active",
  updatedAt,
} = {}) {
  const window = posInt(contextWindow);
  if (!window) return null;
  const compactLimit = posInt(autoCompactLimit, window - 1);
  const normalizedState = state === "compacted" ? "compacted" : "active";
  const used = normalizedState === "compacted" ? null : nonNegInt(usedTokens);
  if (normalizedState === "active" && used === null) return null;
  const percent = used === null ? null : Math.max(0, Math.round((used / window) * 100));
  const rawSys = normalizedState === "active" ? nonNegInt(systemTokens) : null;
  const sys = rawSys !== null && used !== null ? Math.min(rawSys, used) : null;
  const timestamp = typeof updatedAt === "string" && Number.isFinite(Date.parse(updatedAt)) ? updatedAt : undefined;
  return {
    usedTokens: used,
    contextWindow: window,
    ...(compactLimit !== null ? { autoCompactLimit: compactLimit } : {}),
    ...(sys !== null ? { systemTokens: sys } : {}),
    ...(normalizedState === "active" && estimated === true ? { estimated: true } : {}),
    percent,
    state: normalizedState,
    ...(timestamp ? { updatedAt: timestamp } : {}),
  };
}

export function buildCompactionEvent({ id, reason = "auto", tokensBefore, timestamp } = {}) {
  const safeId = typeof id === "string" && validIDPattern.test(id) ? id : `compact-${Date.now().toString(36)}`;
  const before = nonNegInt(tokensBefore);
  const ts = typeof timestamp === "string" && Number.isFinite(Date.parse(timestamp))
    ? timestamp
    : new Date().toISOString();
  return {
    type: "context_compacted",
    data: {
      id: safeId,
      reason: normalizeCompactionReason(reason),
      ...(before !== null ? { tokensBefore: before } : {}),
      timestamp: ts,
    },
  };
}

export function compactedContextUsage(modelId, {
  reportedContextWindow = null,
  engine = "pi",
  systemTokens = null,
  compactedTokens = null,
  updatedAt,
} = {}) {
  const limits = resolveContextLimits(modelId, reportedContextWindow);
  if (!limits) return null;
  const sys = nonNegInt(systemTokens) ?? (engine === "codex" ? DEFAULT_CODEX_SYSTEM_TOKENS : DEFAULT_PI_SYSTEM_TOKENS);
  const fallbackRecent = engine === "codex" ? DEFAULT_CODEX_COMPACTED_RECENT_TOKENS : DEFAULT_PI_COMPACTED_RECENT_TOKENS;
  const used = nonNegInt(compactedTokens) ?? Math.min(limits.contextWindow, sys + fallbackRecent);
  return buildContextUsage({
    usedTokens: Math.min(limits.contextWindow, used),
    ...limits,
    systemTokens: sys,
    estimated: true,
    state: "active",
    updatedAt: updatedAt || new Date().toISOString(),
  });
}

export function usageFromPiSession(session, modelId, {
  messageUsage = null,
  estimatedTokensAfter = null,
  state = "active",
  updatedAt,
} = {}) {
  let reportedWindow = null;
  let sessionTokens = null;
  try {
    const current = session?.getContextUsage?.();
    if (current && typeof current === "object") {
      reportedWindow = current.contextWindow;
      if (current.tokens !== undefined) sessionTokens = current.tokens;
    }
  } catch {}
  if (!posInt(reportedWindow)) {
    reportedWindow = session?.model?.contextWindow ?? null;
  }
  const limits = resolveContextLimits(modelId, reportedWindow);
  if (!limits) return null;
  const ts = updatedAt || new Date().toISOString();
  const systemTokens = estimatePiSystemTokens(session);
  if (state === "compacted") {
    const after = nonNegInt(estimatedTokensAfter);
    const used = after !== null
      ? Math.min(limits.contextWindow, systemTokens + after)
      : Math.min(limits.contextWindow, systemTokens + DEFAULT_PI_COMPACTED_RECENT_TOKENS);
    return buildContextUsage({
      usedTokens: used,
      ...limits,
      systemTokens,
      estimated: true,
      state: "active",
      updatedAt: ts,
    });
  }
  const used = extractMessageContextTokens(messageUsage) ?? nonNegInt(sessionTokens);
  if (used === null) {
    return sessionTokens === null
      ? buildContextUsage({
          usedTokens: Math.min(limits.contextWindow, systemTokens + DEFAULT_PI_COMPACTED_RECENT_TOKENS),
          ...limits,
          systemTokens,
          estimated: true,
          state: "active",
          updatedAt: ts,
        })
      : null;
  }
  return buildContextUsage({
    usedTokens: used,
    ...limits,
    systemTokens,
    state: "active",
    updatedAt: ts,
  });
}

export function usageFromCodexTokenUsage(tokenUsage, modelId, updatedAt, { systemTokens = null } = {}) {
  if (!tokenUsage || typeof tokenUsage !== "object") return null;
  const last = tokenUsage.last || tokenUsage.last_token_usage || null;
  if (!last || typeof last !== "object") return null;
  let used = nonNegInt(last.totalTokens ?? last.total_tokens);
  if (used === null || used === 0) {
    const input = nonNegInt(last.inputTokens ?? last.input_tokens);
    const output = nonNegInt(last.outputTokens ?? last.output_tokens) ?? 0;
    if (input !== null && input + output > 0) used = input + output;
  }
  if (used === null || used === 0) return null;
  const reportedWindow = tokenUsage.modelContextWindow ?? tokenUsage.model_context_window ?? null;
  const limits = resolveContextLimits(modelId, reportedWindow);
  if (!limits) return null;
  const sys = nonNegInt(systemTokens) ?? estimateCodexSystemTokens();
  return buildContextUsage({
    usedTokens: used,
    ...limits,
    systemTokens: sys,
    state: "active",
    updatedAt: updatedAt || new Date().toISOString(),
  });
}
