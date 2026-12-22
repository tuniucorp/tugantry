import { existsSync, readFileSync } from "node:fs";
import { randomBytes } from "node:crypto";
const installed = new URL("./attachment-policy.json", import.meta.url);
const source = new URL("../backend/internal/attachmentpolicy/policy.json", import.meta.url);
const catalog = JSON.parse(readFileSync(existsSync(installed) ? installed : source, "utf8"));
const releaseVersion = Number(process.env.TUGANTRY_ATTACHMENT_POLICY_VERSION || catalog.releaseVersion);
export const attachmentInstance = randomBytes(24).toString("hex");
const inputFailureCodes = new Set(["attachment_count_exceeded", "attachment_empty", "attachment_too_large", "attachment_total_exceeded", "attachment_images_total_exceeded", "attachment_policy_unconfirmed", "attachment_integrity_failed", "attachment_encoding_invalid", "attachment_content_mismatch", "model_image_input_unsupported"]);
export function attachmentInputFailure(error) {
  const code = inputFailureCodes.has(error?.message) ? error.message : error?.code === "ENOENT" ? "attachment_not_found" : "invalid_attachment";
  return Object.assign(new Error(code), { attachmentInputRejected: true });
}
export function attachmentPolicy(version = releaseVersion) {
  const policy = catalog.versions.find(p => p.version === version);
  if (!policy) throw new Error("attachment_policy_unsupported");
  return Object.freeze(policy);
}
export function maxAttachmentDocumentBytes() {
  return catalog.versions.reduce((max, policy) => Math.max(max, policy.documentBytes), 0);
}
export function validateAttachmentSet(attachments, policy = attachmentPolicy()) {
  if (attachments.length > policy.maxCount) throw new Error("attachment_count_exceeded");
  let total = 0, images = 0;
  for (const file of attachments) {
    const image = ["image/png", "image/jpeg"].includes(file.mimeType);
    if (!Number.isSafeInteger(file.size) || file.size <= 0) throw new Error("attachment_empty");
    if (file.size > (image ? policy.imageBytes : policy.documentBytes)) throw new Error("attachment_too_large");
    if (file.formatVersion >= 2 && policy.version < 2) throw new Error("attachment_policy_unconfirmed");
    total += file.size;
    if (image) images += file.size;
  }
  if (total > policy.totalBytes) throw new Error("attachment_total_exceeded");
  if (images > policy.imageTotalBytes) throw new Error("attachment_images_total_exceeded");
}
export function attachmentCapabilities(engine) {
  return { version: attachmentPolicy().version, instance: attachmentInstance, engine, extensions: catalog.extensions };
}
