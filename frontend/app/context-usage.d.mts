export type ContextUsageState = "active" | "compacted";
export type ContextUsageTone = "normal" | "warn" | "high";
export type CompactionReason = "auto" | "overflow" | "manual";

export type ContextUsage = {
  usedTokens: number | null;
  contextWindow: number;
  autoCompactLimit?: number;
  systemTokens?: number;
  estimated?: boolean;
  percent: number | null;
  state: ContextUsageState;
  updatedAt?: string;
};

export type ContextUsageBreakdown = {
  usedTokens: number;
  remainingTokens: number;
  systemTokens: number | null;
  conversationTokens: number | null;
  usedPercent: number;
  systemPercent: number;
  conversationPercent: number;
};

export type CompactionEventData = {
  id: string;
  reason: CompactionReason;
  tokensBefore?: number;
  timestamp: string;
};

export function parseContextUsage(value: unknown): ContextUsage | null;
export function parseCompactionEvent(value: unknown): CompactionEventData | null;
export function contextUsageTone(usage: ContextUsage | null | undefined): ContextUsageTone;
export function formatTokenCount(tokens: number): string;
export function remainingTokens(usage: ContextUsage | null | undefined): number | null;
export function usageBreakdown(usage: ContextUsage | null | undefined): ContextUsageBreakdown | null;
export function compactionDividerDetail(step: { tokensBefore?: number; timestamp?: string } | null | undefined): string;
