import type { HistoryTurn } from "./page";
import type { ContextUsage } from "./context-usage.mjs";

export class HistoryReadError extends Error {
  constructor(code?: string, status?: number);
  code: string;
  status: number;
}

export function historyInputDigest(message: string): Promise<string>;
export function loadPiHistory(
  taskId: string, fetcher: typeof fetch, signal?: AbortSignal, before?: string, detail?: boolean,
  options?: { now?: () => number; wait?: (milliseconds: number, signal?: AbortSignal) => Promise<void>; timeoutMs?: number; formatVersion?: number; preferV3?: boolean; section?: string; retryInitialSnapshot?: boolean },
): Promise<{ turns: HistoryTurn[]; nextCursor: string; hasMore: boolean; formatVersion: number; snapshot: string; contextUsage?: ContextUsage }>;
export function loadPiConversation(taskId: string, fetcher: typeof fetch, signal?: AbortSignal, before?: string, formatVersion?: number, retryInitialSnapshot?: boolean): ReturnType<typeof loadPiHistory>;
export function loadPiConversationDetail(taskId: string, fetcher: typeof fetch, signal: AbortSignal | undefined, cursor: string, section?: "content" | "process"): ReturnType<typeof loadPiHistory>;
export function appendHistoryDetail(turn: HistoryTurn, pieces: HistoryTurn[]): HistoryTurn;
