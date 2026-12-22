export function safeGeneratedImageSource(value: unknown): string;
export function safeGeneratedChartSource(value: unknown): string;
export function safeGeneratedFileSource(value: unknown): string;
export function generatedDocumentLink(value: unknown, title: string, fileBrowserEnabled?: boolean, sharedAsCollaborator?: boolean, downloadName?: string): { href: string; title: string; hint?: string };
export function withoutRenderedArtifactMarkdown(value: unknown, artifacts?: unknown[]): string;
export function validGeneratedChartArtifact(value: unknown): { version: 1; width: number; height: number; option: Record<string, unknown> } | null;
