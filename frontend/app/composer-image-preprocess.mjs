export const DEFAULT_IMAGE_MAX_PIXELS = 16_000_000;
export const DEFAULT_IMAGE_MAX_DIMENSION = 16384;
export const SAFE_IMAGE_PIXELS_RATIO = 0.96875; // 16,000,000 -> 15,500,000
export const SAFE_IMAGE_DIMENSION_MARGIN = 384; // 16,384 -> 16,000
export const LONG_STRIP_ASPECT_RATIO = 3;
export const MODEL_SAFE_LONG_STRIP_MAX_SIDE = 8000;
export const MODEL_SAFE_LONG_STRIP_MAX_RATIO = 8;
export const MODEL_LONG_STRIP_MIN_SIDE = 2048;
export const MODEL_LONG_STRIP_MIN_SHORT_SIDE = 240;
export const SLICE_OVERLAP_PX = 120;
export const MAX_AUTO_SLICES = 6;
export const MIN_RESIZED_LONG_STRIP_SHORT_SIDE = 480;
export const SAFE_EXPORT_BYTES_RATIO = 0.8;
const JPEG_QUALITIES = [0.9, 0.82, 0.72];

const JPEG_SOF_MARKERS = new Set([
  0xc0, 0xc1, 0xc2, 0xc3,
  0xc5, 0xc6, 0xc7,
  0xc9, 0xca, 0xcb,
  0xcd, 0xce, 0xcf,
]);

/**
 * Parse width and height directly from PNG IHDR or JPEG SOF headers without
 * full decoding. Used as a zero-memory fallback when an old browser fails to
 * decode an oversized image into an HTMLImageElement.
 *
 * @param {Uint8Array} bytes
 * @returns {{ width: number, height: number, format: "png" | "jpeg" } | null}
 */
export function parseImageDimensionsFromBytes(bytes) {
  if (!(bytes instanceof Uint8Array) || bytes.length < 24) return null;

  // PNG signature + IHDR chunk
  if (
    bytes[0] === 0x89 && bytes[1] === 0x50 && bytes[2] === 0x4e && bytes[3] === 0x47
    && bytes[4] === 0x0d && bytes[5] === 0x0a && bytes[6] === 0x1a && bytes[7] === 0x0a
  ) {
    if (bytes[12] === 0x49 && bytes[13] === 0x48 && bytes[14] === 0x44 && bytes[15] === 0x52) {
      const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
      const width = view.getUint32(16, false);
      const height = view.getUint32(20, false);
      if (width > 0 && height > 0) return { width, height, format: "png" };
    }
    return null;
  }

  // JPEG SOI
  if (bytes[0] === 0xff && bytes[1] === 0xd8) {
    const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
    let offset = 2;
    while (offset + 1 < bytes.length) {
      if (bytes[offset] !== 0xff) {
        offset++;
        continue;
      }
      while (offset < bytes.length && bytes[offset] === 0xff) offset++;
      if (offset >= bytes.length) break;
      const marker = bytes[offset++];
      if (marker === 0xd9 || marker === 0xda) break; // EOI / SOS
      if (marker === 0x00 || marker === 0x01 || (marker >= 0xd0 && marker <= 0xd8)) continue;
      if (offset + 2 > bytes.length) break;
      const segmentLength = view.getUint16(offset, false);
      if (segmentLength < 2 || offset + segmentLength > bytes.length) break;
      if (JPEG_SOF_MARKERS.has(marker) && segmentLength >= 7) {
        const height = view.getUint16(offset + 3, false);
        const width = view.getUint16(offset + 5, false);
        if (width > 0 && height > 0) return { width, height, format: "jpeg" };
        return null;
      }
      offset += segmentLength;
    }
  }

  return null;
}

export function formatMegapixels(pixels) {
  if (!Number.isFinite(pixels) || pixels <= 0) return "";
  const wan = pixels / 10_000;
  if (wan >= 100) return `${Math.round(wan)} 万像素`;
  return `${Number(wan.toFixed(1))} 万像素`;
}

export function buildImageDimensionDetails(width, height, maxPixels = DEFAULT_IMAGE_MAX_PIXELS, maxDimension = DEFAULT_IMAGE_MAX_DIMENSION) {
  const safeMaxPixels = Number.isSafeInteger(maxPixels) && maxPixels > 0 ? maxPixels : DEFAULT_IMAGE_MAX_PIXELS;
  const safeMaxDim = Number.isSafeInteger(maxDimension) && maxDimension > 0 ? maxDimension : DEFAULT_IMAGE_MAX_DIMENSION;
  const pixels = width > 0 && height > 0 ? width * height : 0;
  const subReason = width < 1 || height < 1
    ? "zero_dimensions"
    : (width > safeMaxDim || height > safeMaxDim)
      ? "dimension_exceeded"
      : pixels > safeMaxPixels
        ? "pixels_exceeded"
        : "";
  return {
    width,
    height,
    pixels,
    maxPixels: safeMaxPixels,
    maxDimension: safeMaxDim,
    subReason,
  };
}

export function buildSliceFileName(originalName, index, total, ext) {
  const safeExt = ext === ".png" ? ".png" : ".jpg";
  const raw = String(originalName || "image").trim() || "image";
  const dot = raw.lastIndexOf(".");
  const stem = (dot > 0 ? raw.slice(0, dot) : raw).replace(/[\\/\x00-\x1f\x7f]+/g, "_") || "image";
  const suffix = `_第${index}段共${total}段${safeExt}`;
  const maxStemLen = Math.max(8, 110 - suffix.length);
  const clipped = Array.from(stem).slice(0, maxStemLen).join("");
  return `${clipped}${suffix}`;
}

export function buildResizedFileName(originalName, ext) {
  const safeExt = ext === ".png" ? ".png" : ".jpg";
  const raw = String(originalName || "image").trim() || "image";
  const dot = raw.lastIndexOf(".");
  const stem = (dot > 0 ? raw.slice(0, dot) : raw).replace(/[\\/\x00-\x1f\x7f]+/g, "_") || "image";
  const suffix = safeExt;
  const maxStemLen = Math.max(8, 110 - suffix.length);
  const clipped = Array.from(stem).slice(0, maxStemLen).join("");
  return `${clipped}${suffix}`;
}

/**
 * Pure deterministic planner for oversized composer images.
 *
 * @param {{ width: number, height: number, maxPixels?: number, maxDimension?: number, availableSlots?: number }} input
 */
export function planImagePreprocess({
  width,
  height,
  maxPixels = DEFAULT_IMAGE_MAX_PIXELS,
  maxDimension = DEFAULT_IMAGE_MAX_DIMENSION,
  availableSlots = 1,
}) {
  const safeMaxPixels = Number.isSafeInteger(maxPixels) && maxPixels > 0 ? maxPixels : DEFAULT_IMAGE_MAX_PIXELS;
  const safeMaxDim = Number.isSafeInteger(maxDimension) && maxDimension > 0 ? maxDimension : DEFAULT_IMAGE_MAX_DIMENSION;
  const slots = Number.isSafeInteger(availableSlots) ? Math.max(0, availableSlots) : 0;

  if (!Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width < 1 || height < 1) {
    return {
      kind: "reject",
      reason: "invalid_attachment_dimensions",
      details: buildImageDimensionDetails(0, 0, safeMaxPixels, safeMaxDim),
      requiredSlots: 1,
    };
  }

  const shortSide = Math.min(width, height);
  const longSide = Math.max(width, height);
  const aspectRatio = longSide / shortSide;
  const exceedsUploadLimit = width > safeMaxDim || height > safeMaxDim || width * height > safeMaxPixels;
  const isLongStrip = aspectRatio >= LONG_STRIP_ASPECT_RATIO;
  const exceedsModelLongStripLimit = isLongStrip
    && shortSide >= MODEL_LONG_STRIP_MIN_SHORT_SIDE
    && (longSide > MODEL_SAFE_LONG_STRIP_MAX_SIDE || (longSide > MODEL_LONG_STRIP_MIN_SIDE && aspectRatio > MODEL_SAFE_LONG_STRIP_MAX_RATIO));

  if (!exceedsUploadLimit && !exceedsModelLongStripLimit) {
    return { kind: "passthrough", width, height };
  }

  const details = buildImageDimensionDetails(width, height, safeMaxPixels, safeMaxDim);
  const safePixels = Math.min(safeMaxPixels, Math.max(1, Math.floor(safeMaxPixels * SAFE_IMAGE_PIXELS_RATIO)));
  const safeDim = Math.min(safeMaxDim, Math.max(1, safeMaxDim - SAFE_IMAGE_DIMENSION_MARGIN));

  const isVerticalLong = height / width >= LONG_STRIP_ASPECT_RATIO && width <= safeDim;
  const isHorizontalLong = width / height >= LONG_STRIP_ASPECT_RATIO && height <= safeDim;
  let requiredSlots = 1;

  if (isVerticalLong || isHorizontalLong) {
    const axis = isVerticalLong ? "vertical" : "horizontal";
    const stripShortSide = isVerticalLong ? width : height;
    const stripLongSide = isVerticalLong ? height : width;
    const modelSafeLong = Math.min(
      MODEL_SAFE_LONG_STRIP_MAX_SIDE,
      Math.floor(stripShortSide * MODEL_SAFE_LONG_STRIP_MAX_RATIO),
    );
    const maxSliceLong = Math.min(
      safeDim,
      Math.floor(safePixels / stripShortSide),
      modelSafeLong,
    );
    const overlap = SLICE_OVERLAP_PX;

    if (maxSliceLong >= overlap * 4) {
      const maxStep = maxSliceLong - overlap;
      const count = Math.ceil((stripLongSide - overlap) / maxStep);
      requiredSlots = count;
      if (count >= 2 && count <= MAX_AUTO_SLICES && count <= slots) {
        const baseStep = Math.ceil((stripLongSide - overlap) / count);
        const slices = [];
        let valid = true;
        for (let i = 0; i < count; i++) {
          const start = i * baseStep;
          const end = i === count - 1 ? stripLongSide : Math.min(stripLongSide, start + baseStep + overlap);
          const length = end - start;
          if (length < 1 || length > safeDim || length * stripShortSide > safePixels) {
            valid = false;
            break;
          }
          slices.push(axis === "vertical"
            ? { sx: 0, sy: start, sw: width, sh: length }
            : { sx: start, sy: 0, sw: length, sh: height });
        }
        if (valid && slices.length === count) {
          return {
            kind: "slice",
            axis,
            overlap,
            slices,
            originalWidth: width,
            originalHeight: height,
          };
        }
      }
    }
  }

  // If the image only needs slicing for vision-model compatibility (under the
  // upload pixel/dimension limits) and cannot be sliced due to insufficient
  // slots or extreme length, do NOT resize it (resizing preserves the extreme
  // aspect ratio and still gets HTTP 400 from the vision model).
  if (!exceedsUploadLimit && exceedsModelLongStripLimit) {
    return {
      kind: "reject",
      reason: "long_strip_slice_required",
      details,
      requiredSlots,
    };
  }

  if (slots >= 1) {
    const scaleByPixels = Math.sqrt(safePixels / (width * height));
    const scaleByDim = Math.min(safeDim / width, safeDim / height);
    const scale = Math.min(1, scaleByPixels, scaleByDim);
    const targetWidth = Math.max(1, Math.floor(width * scale));
    const targetHeight = Math.max(1, Math.floor(height * scale));
    const resizedShortSide = Math.min(targetWidth, targetHeight);
    const resizedLongSide = Math.max(targetWidth, targetHeight);
    const stillExceedsModelLongStrip = isLongStrip
      && resizedShortSide >= MODEL_LONG_STRIP_MIN_SHORT_SIDE
      && (resizedLongSide > MODEL_SAFE_LONG_STRIP_MAX_SIDE || resizedLongSide / resizedShortSide > MODEL_SAFE_LONG_STRIP_MAX_RATIO);
    if (
      targetWidth <= safeMaxDim
      && targetHeight <= safeMaxDim
      && targetWidth * targetHeight <= safeMaxPixels
      && (!isLongStrip || (resizedShortSide >= MIN_RESIZED_LONG_STRIP_SHORT_SIDE && !stillExceedsModelLongStrip))
    ) {
      return {
        kind: "resize",
        targetWidth,
        targetHeight,
        originalWidth: width,
        originalHeight: height,
      };
    }
  }

  return {
    kind: "reject",
    reason: "invalid_attachment_dimensions",
    details,
    requiredSlots,
  };
}

function isSupportedImageForPreprocess(file) {
  const mime = String(file?.type || "").toLowerCase();
  if (mime === "image/png" || mime === "image/jpeg") return true;
  const name = String(file?.name || "").toLowerCase();
  return /\.(png|jpe?g)$/.test(name);
}

function defaultDecodeImage(file, signal) {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) { reject(new DOMException("Aborted", "AbortError")); return; }
    if (typeof Image === "undefined" || typeof URL === "undefined" || typeof URL.createObjectURL !== "function") {
      reject(new Error("image_decode_unavailable"));
      return;
    }
    const url = URL.createObjectURL(file);
    const img = new Image();
    let settled = false;
    const cleanup = () => {
      signal?.removeEventListener("abort", onAbort);
      img.onload = null;
      img.onerror = null;
      URL.revokeObjectURL(url);
    };
    const onAbort = () => {
      if (settled) return;
      settled = true;
      cleanup();
      reject(new DOMException("Aborted", "AbortError"));
    };
    signal?.addEventListener("abort", onAbort, { once: true });
    img.onload = () => {
      if (settled) return;
      settled = true;
      cleanup();
      const width = img.naturalWidth || img.width || 0;
      const height = img.naturalHeight || img.height || 0;
      if (width < 1 || height < 1) { reject(new Error("invalid_decoded_dimensions")); return; }
      resolve({ image: img, width, height });
    };
    img.onerror = () => {
      if (settled) return;
      settled = true;
      cleanup();
      reject(new Error("image_decode_failed"));
    };
    img.src = url;
  });
}

async function defaultReadFileHead(file, maxBytes = 512 * 1024) {
  const slice = typeof file?.slice === "function" ? file.slice(0, maxBytes) : file;
  if (typeof slice?.arrayBuffer === "function") {
    return new Uint8Array(await slice.arrayBuffer());
  }
  return new Uint8Array(0);
}

function canvasToBlob(canvas, mimeType, quality) {
  return new Promise((resolve, reject) => {
    if (typeof canvas.toBlob !== "function") {
      reject(new Error("canvas_to_blob_unavailable"));
      return;
    }
    canvas.toBlob(blob => {
      if (!blob || blob.size === 0) { reject(new Error("canvas_empty_blob")); return; }
      resolve(blob);
    }, mimeType, quality);
  });
}

async function defaultRenderRegion({ image, sx, sy, sw, sh, dw, dh, preferredMime, maxOutputBytes }) {
  if (typeof document === "undefined" || typeof document.createElement !== "function") {
    throw new Error("canvas_unavailable");
  }
  const canvas = document.createElement("canvas");
  canvas.width = dw;
  canvas.height = dh;
  const ctx = canvas.getContext("2d");
  if (!ctx) {
    canvas.width = 0;
    canvas.height = 0;
    throw new Error("canvas_context_unavailable");
  }
  try {
    ctx.imageSmoothingEnabled = true;
    ctx.imageSmoothingQuality = "high";
    if (preferredMime === "image/jpeg") {
      ctx.fillStyle = "#ffffff";
      ctx.fillRect(0, 0, dw, dh);
    }
    ctx.drawImage(image, sx, sy, sw, sh, 0, 0, dw, dh);

    if (preferredMime === "image/png") {
      const pngBlob = await canvasToBlob(canvas, "image/png");
      if (pngBlob.size <= maxOutputBytes) {
        return { blob: pngBlob, mimeType: "image/png" };
      }
      // Re-composite onto white background before falling back to JPEG so
      // transparent pixels do not turn black.
      ctx.globalCompositeOperation = "destination-over";
      ctx.fillStyle = "#ffffff";
      ctx.fillRect(0, 0, dw, dh);
      ctx.globalCompositeOperation = "source-over";
    }

    let lastBlob = null;
    for (const quality of JPEG_QUALITIES) {
      const jpgBlob = await canvasToBlob(canvas, "image/jpeg", quality);
      lastBlob = jpgBlob;
      if (jpgBlob.size <= maxOutputBytes) {
        return { blob: jpgBlob, mimeType: "image/jpeg" };
      }
    }
    if (lastBlob && lastBlob.size <= Math.floor(maxOutputBytes / SAFE_EXPORT_BYTES_RATIO)) {
      return { blob: lastBlob, mimeType: "image/jpeg" };
    }
    throw new Error("exported_image_too_large");
  } finally {
    canvas.width = 0;
    canvas.height = 0;
  }
}

function defaultCreateFile(blob, name, mimeType) {
  if (typeof File === "function") {
    return new File([blob], name, { type: mimeType, lastModified: Date.now() });
  }
  return Object.assign(blob, { name, type: mimeType });
}

/**
 * Inspect an image file and, when it exceeds pixel/dimension limits, slice a
 * long screenshot or proportionally resize a high-resolution photo before upload.
 */
export async function preprocessComposerImage(file, options = {}, signal, deps = {}) {
  if (signal?.aborted) throw new DOMException("Aborted", "AbortError");
  const maxPixels = Number.isSafeInteger(options.maxPixels) && options.maxPixels > 0 ? options.maxPixels : DEFAULT_IMAGE_MAX_PIXELS;
  const maxDimension = Number.isSafeInteger(options.maxDimension) && options.maxDimension > 0 ? options.maxDimension : DEFAULT_IMAGE_MAX_DIMENSION;
  const maxImageBytes = Number.isSafeInteger(options.maxImageBytes) && options.maxImageBytes > 0 ? options.maxImageBytes : 15 * 1024 * 1024;
  const availableSlots = Number.isSafeInteger(options.availableSlots) ? options.availableSlots : 1;

  if (!isSupportedImageForPreprocess(file) || !file.size || file.size > maxImageBytes) {
    return { outcome: "passthrough" };
  }

  const decodeImage = deps.decodeImage || defaultDecodeImage;
  const readFileHead = deps.readFileHead || defaultReadFileHead;
  const renderRegion = deps.renderRegion || defaultRenderRegion;
  const createFile = deps.createFile || defaultCreateFile;

  let decoded = null;
  try {
    decoded = await decodeImage(file, signal);
  } catch (err) {
    if (signal?.aborted || err?.name === "AbortError") throw err;
    try {
      const head = await readFileHead(file);
      const parsed = parseImageDimensionsFromBytes(head);
      if (parsed) {
        const details = buildImageDimensionDetails(parsed.width, parsed.height, maxPixels, maxDimension);
        if (details.subReason) {
          return { outcome: "rejected", reason: "invalid_attachment_dimensions", details };
        }
      }
    } catch {}
    return { outcome: "passthrough" };
  }

  if (signal?.aborted) throw new DOMException("Aborted", "AbortError");
  const plan = planImagePreprocess({
    width: decoded.width,
    height: decoded.height,
    maxPixels,
    maxDimension,
    availableSlots,
  });

  if (plan.kind === "passthrough") {
    return { outcome: "passthrough", width: decoded.width, height: decoded.height };
  }
  if (plan.kind === "reject") {
    return {
      outcome: "rejected",
      reason: plan.reason,
      details: plan.details,
      requiredSlots: plan.requiredSlots,
    };
  }

  const preferredMime = String(file.type || "").toLowerCase() === "image/png" || /\.png$/i.test(file.name || "")
    ? "image/png"
    : "image/jpeg";
  const maxOutputBytes = Math.max(256 * 1024, Math.floor(maxImageBytes * SAFE_EXPORT_BYTES_RATIO));
  const fallbackDetails = buildImageDimensionDetails(decoded.width, decoded.height, maxPixels, maxDimension);

  try {
    if (plan.kind === "slice") {
      const files = [];
      for (let i = 0; i < plan.slices.length; i++) {
        if (signal?.aborted) throw new DOMException("Aborted", "AbortError");
        const slice = plan.slices[i];
        const rendered = await renderRegion({
          image: decoded.image,
          sx: slice.sx,
          sy: slice.sy,
          sw: slice.sw,
          sh: slice.sh,
          dw: slice.sw,
          dh: slice.sh,
          preferredMime,
          maxOutputBytes,
        });
        if (rendered.blob.size > maxImageBytes) throw new Error("slice_too_large");
        const ext = rendered.mimeType === "image/png" ? ".png" : ".jpg";
        const sliceName = buildSliceFileName(file.name, i + 1, plan.slices.length, ext);
        files.push(createFile(rendered.blob, sliceName, rendered.mimeType));
      }
      const label = `${decoded.width}×${decoded.height}，约 ${formatMegapixels(decoded.width * decoded.height)}`;
      return {
        outcome: "processed",
        kind: "slice",
        files,
        originalWidth: decoded.width,
        originalHeight: decoded.height,
        notice: `已将长图 ${file.name || "图片"}（${label}）自动分为 ${files.length} 段上传以保留文字清晰度。`,
      };
    }

    if (signal?.aborted) throw new DOMException("Aborted", "AbortError");
    const rendered = await renderRegion({
      image: decoded.image,
      sx: 0,
      sy: 0,
      sw: decoded.width,
      sh: decoded.height,
      dw: plan.targetWidth,
      dh: plan.targetHeight,
      preferredMime,
      maxOutputBytes,
    });
    if (rendered.blob.size > maxImageBytes) throw new Error("resized_too_large");
    const ext = rendered.mimeType === "image/png" ? ".png" : ".jpg";
    const resizedName = buildResizedFileName(file.name, ext);
    const outFile = createFile(rendered.blob, resizedName, rendered.mimeType);
    return {
      outcome: "processed",
      kind: "resize",
      files: [outFile],
      originalWidth: decoded.width,
      originalHeight: decoded.height,
      notice: `已将大图 ${file.name || "图片"} 从 ${decoded.width}×${decoded.height} 等比缩小为 ${plan.targetWidth}×${plan.targetHeight} 后上传。`,
    };
  } catch (err) {
    if (signal?.aborted || err?.name === "AbortError") throw err;
    // If the image itself is within upload pixel/dimension limits and only
    // triggered model-compatibility slicing, do not hard-block when Canvas fails.
    if (!fallbackDetails.subReason) {
      return { outcome: "passthrough", width: decoded.width, height: decoded.height };
    }
    return {
      outcome: "rejected",
      reason: "invalid_attachment_dimensions",
      details: fallbackDetails,
    };
  }
}
