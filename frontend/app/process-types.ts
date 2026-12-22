export type ToolState = "running" | "completed" | "failed" | "stopped";
export type ThinkingStep = { type: "thinking"; id: string; text: string; active: boolean };
export type ToolStep = { type: "tool"; id: string; name: string; summary?: string; output?: string; state: ToolState; truncated?: boolean };
export type AnswerStep = { type: "answer"; id: string; text: string };
export type ArtifactStep = { type: "artifact"; version: 1; id: string; kind: "interactive-chart" | "image" | "file" | "generated-media"; url: string; title: string; downloadName?: string; toolCallId?: string; artifactIndex?: number };
export type HistoryProcessStep = { type: "history-process"; id: string; names: string[]; preview: string; cursor: string };
export type CompactionStep = { type: "compaction"; id: string; reason: "auto" | "overflow" | "manual"; tokensBefore?: number; timestamp: string };
export type ProcessStep = ThinkingStep | ToolStep | AnswerStep | ArtifactStep | HistoryProcessStep | CompactionStep;
