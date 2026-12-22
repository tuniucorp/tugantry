export const DEFAULT_IMAGE_MAX_PIXELS: number;
export const DEFAULT_IMAGE_MAX_DIMENSION: number;
export const SAFE_IMAGE_PIXELS_RATIO: number;
export const SAFE_IMAGE_DIMENSION_MARGIN: number;
export const LONG_STRIP_ASPECT_RATIO: number;
export const MODEL_SAFE_LONG_STRIP_MAX_SIDE: number;
export const MODEL_SAFE_LONG_STRIP_MAX_RATIO: number;
export const MODEL_LONG_STRIP_MIN_SIDE: number;
export const MODEL_LONG_STRIP_MIN_SHORT_SIDE: number;
export const SLICE_OVERLAP_PX: number;
export const MAX_AUTO_SLICES: number;
export const MIN_RESIZED_LONG_STRIP_SHORT_SIDE: number;
export const SAFE_EXPORT_BYTES_RATIO: number;

export type ImageDimensionDetails = {
  width?: number;
  height?: number;
  pixels?: number;
  maxPixels?: number;
  maxDimension?: number;
  subReason?: string;
};

export function parseImageDimensionsFromBytes(bytes: Uint8Array): { width: number; height: number; format: "png" | "jpeg" } | null;
export function formatMegapixels(pixels: number): string;
export function buildImageDimensionDetails(width: number, height: number, maxPixels?: number, maxDimension?: number): Required<ImageDimensionDetails>;
export function buildSliceFileName(originalName: string, index: number, total: number, ext: string): string;
export function buildResizedFileName(originalName: string, ext: string): string;

export type ImagePreprocessPlan =
  | { kind: "passthrough"; width: number; height: number }
  | { kind: "slice"; axis: "vertical" | "horizontal"; overlap: number; slices: Array<{ sx: number; sy: number; sw: number; sh: number }>; originalWidth: number; originalHeight: number }
  | { kind: "resize"; targetWidth: number; targetHeight: number; originalWidth: number; originalHeight: number }
  | { kind: "reject"; reason: string; details: Required<ImageDimensionDetails>; requiredSlots: number };

export function planImagePreprocess(input: {
  width: number;
  height: number;
  maxPixels?: number;
  maxDimension?: number;
  availableSlots?: number;
}): ImagePreprocessPlan;

export type ImagePreprocessResult =
  | { outcome: "passthrough"; width?: number; height?: number }
  | { outcome: "processed"; kind: "slice" | "resize"; files: File[]; originalWidth: number; originalHeight: number; notice: string }
  | { outcome: "rejected"; reason: string; details: Required<ImageDimensionDetails>; requiredSlots?: number };

export function preprocessComposerImage(
  file: File,
  options?: { maxPixels?: number; maxDimension?: number; maxImageBytes?: number; availableSlots?: number },
  signal?: AbortSignal,
  deps?: Record<string, unknown>,
): Promise<ImagePreprocessResult>;
