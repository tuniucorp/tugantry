export type VideoEstimateModel = {
  base_seconds: number;
  ref_seconds: number;
  ref_pixels: number;
  ref_latent_frames: number;
  exponent: number;
};

export type FluxJobProgress = {
  phase: string;
  phase_label?: string;
  percent?: number | null;
  queue_ahead?: number;
  step?: number | null;
  total_steps?: number | null;
  item?: number | null;
  total_items?: number | null;
  started_at?: number | null;
  estimated_total_seconds?: number | null;
  estimated_ready_at?: number | null;
  estimated_start_at?: number | null;
  estimate_source?: "live_pace" | "history" | "baseline" | null;
  updated_at?: number;
};

export type ProgressSummary = {
  barPercent: number | null;
  indeterminate: boolean;
  primaryText: string;
  clockText: string;
  tone: "active" | "warning";
};

export declare const DEFAULT_VIDEO_ESTIMATE_MODEL: VideoEstimateModel;
export declare function parseServerClockOffset(headers?: Pick<Headers, "get"> | null, nowMs?: number): number;
export declare function formatElapsedZh(seconds: number): string;
export declare function formatApproxZh(seconds: number): string;
export declare function estimateVideoSeconds(format: { width: number; height: number } | undefined, durationSeconds: number, model?: VideoEstimateModel): number | null;
export declare function estimateVideoHint(format: { width: number; height: number } | undefined, durationSeconds: number, model?: VideoEstimateModel): string;
export declare function describeJobProgress(job: { state: string; progress?: FluxJobProgress }, nowSec?: number): ProgressSummary;
