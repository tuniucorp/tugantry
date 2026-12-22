export type MiniMaxMetrics = {
  requests: number;
  imageRequests: number;
  requestedImages: number;
  successfulImages: number;
  videoRequests: number;
  videoSeconds: number;
  video2KSeconds: number;
  video768Seconds: number;
  usageReportedVideos: number;
  actualInputVideoSeconds: number;
  actualOutputVideoSeconds: number;
  inputImages: number;
  totalTokens: number;
  promptTokens: number;
  completionTokens: number;
  pricedRequests: number;
  backfilledPricedRequests: number;
  estimatedCostMilliCNY: number;
  succeeded: number;
  inProgress: number;
  failed: number;
  unknown: number;
};

export type MiniMaxUsage = {
  available: boolean;
  periodStart?: string;
  periodEnd?: string;
  pricingVersion?: string;
  total: MiniMaxMetrics;
  daily: Array<MiniMaxMetrics & { date: string }>;
};

export function formatCompactNumber(value: number): string;
export function formatCNYMilli(value: number): string;
export function formatUSDCost(value: number): string;
export function showQichachaUsage(usage?: {available: boolean; requests: number} | null): boolean;
export function formatQichachaCost(usage?: {pricedRequests: number; estimatedCostMilliCNY: number} | null): string;
export function formatInputCacheHitRate(cachedTokens: number | null | undefined, promptTokens: number): string;
