export const MERMAID_MAX_SOURCE_LENGTH: number;
export type MermaidSourceValidation = { ok: boolean; source: string; error: string | null };
export function validateMermaidSource(value: unknown): MermaidSourceValidation;
export function mermaidRenderConfig(): Record<string, unknown>;
export function safeMermaidSVG(value: unknown): boolean;
