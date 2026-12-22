export const maxComposerFileBytes = 15 * 1024 * 1024;
export const composerFileSizeLabel = "15 MiB";

/**
 * Remove only the attachments consumed by the submitted Turn. Keeping this as
 * an ID-based state transition prevents a delayed React update from deleting a
 * newer draft that may have been created for the same task.
 *
 * @template {{ id: string }} T
 * @param {Record<string, T[]>} drafts
 * @param {string} taskId
 * @param {string[]} submittedIds
 * @returns {Record<string, T[]>}
 */
export function consumeSubmittedAttachments(drafts, taskId, submittedIds) {
  const submitted = new Set(submittedIds);
  if (submitted.size === 0) return drafts;
  const current = Array.isArray(drafts[taskId]) ? drafts[taskId] : [];
  const remaining = current.filter((attachment) => !submitted.has(attachment.id));
  if (remaining.length === current.length) return drafts;
  return { ...drafts, [taskId]: remaining };
}

export const legacyAttachmentPolicy = Object.freeze({ version: 1, maxCount: 4, documentBytes: maxComposerFileBytes, imageBytes: maxComposerFileBytes, totalBytes: 4 * maxComposerFileBytes, imageTotalBytes: 4 * maxComposerFileBytes, imagePixels: 16_000_000, imageDimension: 16384, uploadConcurrency: 2 });
export const defaultAttachmentExtensions = Object.freeze([".png", ".jpg", ".jpeg", ".pdf", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".txt", ".md", ".csv", ".json", ".zip"]);
export const imageModelWarningBytes = 32 * 1024 * 1024;
export function effectiveAttachmentPolicy(value) {
  const policy = value?.policy;
  if (value?.state !== "enhanced" || ![2, 3, 4].includes(policy?.version)) return legacyAttachmentPolicy;
  if (["maxCount", "documentBytes", "imageBytes", "totalBytes", "imageTotalBytes", "uploadConcurrency"].some(key => !Number.isSafeInteger(policy[key]) || policy[key] < 1)) return legacyAttachmentPolicy;
  return policy;
}
export function isComposerImage(file) { return /^image\//i.test(file.mimeType || file.type || "") || /\.(png|jpe?g)$/i.test(file.name || ""); }
export function unsupportedAttachmentExtensionError(file, allowedExtensions = defaultAttachmentExtensions) {
  const mime = String(file?.mimeType || file?.type || "").toLowerCase();
  if (mime === "image/png" || mime === "image/jpeg") return "";
  const name = String(file?.name || "").trim();
  const dot = name.lastIndexOf(".");
  const ext = dot > 0 ? name.slice(dot).toLowerCase() : "";
  const allowed = new Set((Array.isArray(allowedExtensions) && allowedExtensions.length > 0 ? allowedExtensions : defaultAttachmentExtensions).map(item => String(item).toLowerCase()));
  if (ext && allowed.has(ext)) return "";
  return ext ? `暂不支持 ${ext} 格式` : "暂不支持该格式，请选择常用图片或办公文档";
}
export function imageModelPayloadWarning(files) {
  let imageBytes = 0;
  for (const file of files || []) {
    if (isComposerImage(file) && Number.isFinite(file.size) && file.size > 0) imageBytes += file.size;
  }
  if (imageBytes <= imageModelWarningBytes) return "";
  return `当前图片合计 ${formatAttachmentBytes(imageBytes)}，编码后接近模型 48 MiB 请求上限（含历史图片），如发送受限建议分批提交。`;
}
export function hasDraggedFiles(dataTransfer) {
  const types = dataTransfer?.types;
  if (!types) return false;
  return Array.from(types).includes("Files");
}
export function attachmentBudgetError(files, policy) {
  if (files.length > policy.maxCount) return `每条消息最多 ${policy.maxCount} 个附件`;
  let total = 0, images = 0;
  for (const file of files) {
    const image = isComposerImage(file);
    if (!file.size) return "文件为空，请选择有内容的文件";
    if (file.size > (image ? policy.imageBytes : policy.documentBytes)) return `${image ? "图片" : "文件"}不能超过 ${formatAttachmentBytes(image ? policy.imageBytes : policy.documentBytes)}`;
    total += file.size;
    if (image) images += file.size;
  }
  if (total > policy.totalBytes) return `附件合计不能超过 ${formatAttachmentBytes(policy.totalBytes)}`;
  if (images > policy.imageTotalBytes) return `图片合计不能超过 ${formatAttachmentBytes(policy.imageTotalBytes)}`;
  return "";
}
export function formatAttachmentBytes(bytes) { return `${Number((bytes / 1024 / 1024).toFixed(1))} MiB`; }
export function isAttachmentFailureReason(reason) {
  return typeof reason === "string" && (reason.startsWith("attachment_") || ["invalid_attachment", "invalid_attachments", "invalid_attachment_dimensions", "unsupported_attachment_type", "attachments_unavailable", "model_image_input_unsupported", "workspace_disk_full"].includes(reason));
}
function formatDimensionFailureDetails(details) {
  if (!details || typeof details !== "object") return "";
  const width = Number(details.width);
  const height = Number(details.height);
  if (!Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width < 1 || height < 1) return "";
  const maxPixels = Number.isSafeInteger(Number(details.maxPixels)) && Number(details.maxPixels) > 0 ? Number(details.maxPixels) : 16_000_000;
  const maxDimension = Number.isSafeInteger(Number(details.maxDimension)) && Number(details.maxDimension) > 0 ? Number(details.maxDimension) : 16384;
  const pixels = Number.isSafeInteger(Number(details.pixels)) && Number(details.pixels) > 0 ? Number(details.pixels) : width * height;
  const maxWan = Math.round(maxPixels / 10_000);
  const actualWan = pixels >= 1_000_000 ? `${Math.round(pixels / 10_000)}` : `${Number((pixels / 10_000).toFixed(1))}`;
  const dimExceeded = details.subReason === "dimension_exceeded" || width > maxDimension || height > maxDimension;
  const pixelsExceeded = details.subReason === "pixels_exceeded" || pixels > maxPixels;
  if (dimExceeded && pixelsExceeded) {
    return `图片实际为 ${width}×${height}（约 ${actualWan} 万像素），同时超过单边 ${maxDimension} 和 ${maxWan} 万像素上限，请分段裁剪或缩小后重试`;
  }
  if (dimExceeded) {
    return `图片实际为 ${width}×${height}，超过单边 ${maxDimension} 像素上限，请分段裁剪或缩小后重试`;
  }
  if (pixelsExceeded) {
    return `图片实际为 ${width}×${height}（约 ${actualWan} 万像素），超过 ${maxWan} 万像素上限，请分段裁剪或缩小后重试`;
  }
  return "";
}

export function attachmentFailureMessage(reason, details) {
  if (reason === "invalid_attachment_dimensions") {
    const specific = formatDimensionFailureDetails(details);
    if (specific) return specific;
  }
  if (reason === "long_strip_slice_required") {
    const width = Number(details?.width);
    const height = Number(details?.height);
    if (Number.isSafeInteger(width) && Number.isSafeInteger(height) && width > 0 && height > 0) {
      return `长图实际为 ${width}×${height}，单张过长可能被模型拒收，请分段裁剪后上传`;
    }
    return "长图单张过长可能被模型拒收，请分段裁剪后上传";
  }
  return ({
    attachment_empty: "文件为空，请选择有内容的文件",
    attachment_count_exceeded: "附件数量超过当前额度，请移除部分文件",
    attachment_not_found: "附件暂时无法读取，请稍后重试或重新上传",
    attachments_unavailable: "附件服务暂时不可用，请稍后重试",
    model_image_input_unsupported: "当前任务模型不支持图片，请移除图片或使用支持图片的任务",
    attachment_too_large: "文件超过当前额度，请减小文件后重试",
    unsupported_attachment_type: "暂不支持该格式，或内容与扩展名不符",
    attachment_content_mismatch: "内容与文件类型不符或表格结构损坏，请重新导出",
    attachment_encoding_invalid: "无法可靠读取文字编码，请另存为 UTF-8 后重试",
    invalid_attachment_dimensions: "图片最多 1600 万像素，宽高各不超过 16384，请缩小后重试",
    attachment_total_exceeded: "附件合计超过当前容量，请移除部分文件",
    attachment_images_total_exceeded: "图片合计超过当前容量，请移除部分图片",
    attachment_policy_unconfirmed: "新额度暂未确认，原上传可继续；请稍后重新检查额度",
    attachment_busy: "上传服务暂忙，请稍后点击重试",
    workspace_disk_full: "个人存储空间已满，无法上传附件，请先清理旧文件或已归档项目（不会影响 Skills）",
    attachment_integrity_failed: "文件传输不完整，请重试",
    invalid_attachment: "文件内容无效，或图片清洗后超过额度，请重新导出后重试",
    invalid_attachments: "附件列表无效，请检查附件后重新提交",
  })[reason] || "上传失败，请检查连接后点击重试";
}
// A small cancellable scheduler shared by every draft on the page. Reservation
// happens synchronously, so rapid paste/selection cannot exceed concurrency.
export function createAttachmentUploadQueue(limit = 2) {
  let active = 0;
  const pending = [], jobs = new Map();
  function pump() {
    while (active < limit && pending.length) {
      const job = pending.shift();
      if (job.controller.signal.aborted) { if (jobs.get(job.id) === job) jobs.delete(job.id); continue; }
      active++;
      Promise.resolve().then(() => job.run(job.controller.signal)).catch(() => {}).finally(() => { active--; if (jobs.get(job.id) === job) jobs.delete(job.id); pump(); });
    }
  }
  return {
    add(id, run) { const controller = new AbortController(); const job = { id, run, controller }; jobs.set(id, job); pending.push(job); pump(); },
    cancel(id) { jobs.get(id)?.controller.abort(); },
    close() { for (const job of jobs.values()) job.controller.abort(); pending.splice(0); },
  };
}
export function uploadAttachmentWithProgress({ url, formData, headers = {}, signal, onProgress, onVerifying, createXHR = () => new XMLHttpRequest() }) {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) { reject(new DOMException("The operation was aborted.", "AbortError")); return; }
    const xhr = createXHR();
    let settled = false, lastPercent = -1;
    const cleanup = () => { signal?.removeEventListener("abort", handleAbort); };
    const finish = (fn, value) => { if (settled) return; settled = true; cleanup(); fn(value); };
    const handleAbort = () => {
      try { xhr.abort(); } catch {}
      finish(reject, new DOMException("The operation was aborted.", "AbortError"));
    };
    signal?.addEventListener("abort", handleAbort, { once: true });
    xhr.open("POST", url, true);
    xhr.withCredentials = true;
    for (const [key, value] of Object.entries(headers || {})) xhr.setRequestHeader(key, value);
    if (xhr.upload) {
      xhr.upload.onprogress = event => {
        if (!event?.lengthComputable || !(event.total > 0)) return;
        const percent = Math.max(0, Math.min(100, Math.round((event.loaded / event.total) * 100)));
        if (percent !== lastPercent) {
          lastPercent = percent;
          onProgress?.(percent);
        }
      };
      xhr.upload.onload = () => { onVerifying?.(); };
    }
    xhr.onload = () => {
      let body = {};
      try { body = xhr.responseText ? JSON.parse(xhr.responseText) : {}; } catch { body = {}; }
      const status = xhr.status || 0;
      const policyHeader = typeof xhr.getResponseHeader === "function" ? xhr.getResponseHeader("X-TuGantry-Attachment-Policy") : null;
      finish(resolve, { status, ok: status >= 200 && status < 300, body, policyHeader });
    };
    xhr.onerror = () => finish(reject, new Error("上传失败，请检查连接后点击重试"));
    xhr.onabort = () => finish(reject, new DOMException("The operation was aborted.", "AbortError"));
    xhr.send(formData);
  });
}
