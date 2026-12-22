type ProcessBatchStep =
  | { type: "history-process"; id: string; names: string[]; preview: string; cursor: string }
  | { type: "thinking"; id: string; text: string; active: boolean }
  | { type: "tool"; id: string; name: string; summary?: string; output?: string; state: "running" | "completed" | "failed" | "stopped"; truncated?: boolean }
  | { type: "answer"; id: string; text: string }
  | { type: "artifact"; version: 1; id: string; kind: "interactive-chart" | "image" | "file" | "generated-media"; url: string; title: string }
  | { type: "compaction"; id: string; reason: "auto" | "overflow" | "manual"; tokensBefore?: number; timestamp: string };

export function processBatchSummary(
  steps: ProcessBatchStep[],
  running: boolean,
): { label: string; preview: string };

export function processStepPreview(
  step: Extract<ProcessBatchStep, { type: "thinking" | "tool" }> | undefined,
  maxLength?: number,
): string;

export function groupProcessTimeline(steps: ProcessBatchStep[]): Array<
  | { kind: "history-process"; id: string; step: Extract<ProcessBatchStep, { type: "history-process" }> }
  | { kind: "process"; id: string; steps: Array<Extract<ProcessBatchStep, { type: "thinking" | "tool" }>> }
  | { kind: "answer"; id: string; step: Extract<ProcessBatchStep, { type: "answer" }> }
  | { kind: "artifact"; id: string; step: Extract<ProcessBatchStep, { type: "artifact" }> }
  | { kind: "compaction"; id: string; step: Extract<ProcessBatchStep, { type: "compaction" }> }
>;
