export type ModelProgress = { phase: "model_waiting" | "model_retrying" | "model_compacting"; startedAt: string; retryAttempt?: number; retryMax?: number };
export type ModelOutcome = "stopped" | "unconfirmed" | "failed" | "request_too_large" | "scm_incomplete";
export function modelProgress(value: unknown): ModelProgress | null;
export function modelProgressText(progress: ModelProgress | null | undefined, now?: number): string;
export function applyModelProgress<T extends { id: string; role: string; text: string; modelProgress?: ModelProgress; modelOutcome?: ModelOutcome }>(messages: T[], event: { type: string; data?: unknown }): T[];
export function modelOutcomeText(outcome: ModelOutcome | null | undefined): string;
export function finishModelProgress<T extends { id: string; role: string; text: string; modelProgress?: ModelProgress }>(messages: T[]): T[];

export function isModelRequestTooLarge(data: unknown): boolean;
