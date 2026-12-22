export const maxComposerFileBytes: number;
export const composerFileSizeLabel: string;

export function consumeSubmittedAttachments<T extends { id: string }>(
  drafts: Record<string, T[]>,
  taskId: string,
  submittedIds: string[],
): Record<string, T[]>;
export type AttachmentPolicy = { version: number; maxCount: number; documentBytes: number; imageBytes: number; totalBytes: number; imageTotalBytes: number; imagePixels?: number; imageDimension?: number; uploadConcurrency: number };
export const legacyAttachmentPolicy: AttachmentPolicy;
export const defaultAttachmentExtensions: readonly string[];
export const imageModelWarningBytes: number;
export function effectiveAttachmentPolicy(value: unknown): AttachmentPolicy;
export function isComposerImage(file: { name?: string; type?: string; mimeType?: string }): boolean;
export function unsupportedAttachmentExtensionError(file: { name?: string; type?: string; mimeType?: string }, allowedExtensions?: readonly string[]): string;
export function imageModelPayloadWarning(files: { size: number; name?: string; type?: string; mimeType?: string }[]): string;
export function hasDraggedFiles(dataTransfer: { types?: Iterable<string> | ArrayLike<string> } | null | undefined): boolean;
export function attachmentBudgetError(files: { size: number; name?: string; type?: string; mimeType?: string }[], policy: AttachmentPolicy): string;
export function formatAttachmentBytes(bytes: number): string;
export function isAttachmentFailureReason(reason: unknown): boolean;
export function attachmentFailureMessage(reason: string, details?: { width?: number; height?: number; pixels?: number; maxPixels?: number; maxDimension?: number; subReason?: string } | Record<string, unknown> | null): string;
export function createAttachmentUploadQueue(limit?: number): { add(id: string, run: (signal: AbortSignal) => Promise<void>): void; cancel(id: string): void; close(): void };
export type UploadAttachmentResult = { status: number; ok: boolean; body: Record<string, unknown>; policyHeader: string | null };
export function uploadAttachmentWithProgress(options: {
  url: string;
  formData: FormData;
  headers?: Record<string, string>;
  signal?: AbortSignal;
  onProgress?: (percent: number) => void;
  onVerifying?: () => void;
  createXHR?: () => XMLHttpRequest;
}): Promise<UploadAttachmentResult>;
