import { createHash, randomBytes } from "node:crypto";
import { constants } from "node:fs";
import { open, rename, writeFile, readdir, mkdir, rm } from "node:fs/promises";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { attachmentPolicy } from "./attachment-policy.mjs";
const execFileAsync = promisify(execFile);
const textTypes = new Set(["text/plain", "text/markdown", "text/csv", "application/json"]);
const pendingPattern = /^\.pending-[a-f0-9]{48}$/;
const cleanupStarted = new Map();
// Each Runtime process cleans only its private unpublished names once, before
// accepting the first write to that directory. Published files are untouched.
async function cleanPending(directory) {
  if (!cleanupStarted.has(directory)) cleanupStarted.set(directory, (async () => {
    for (const name of await readdir(directory)) if (pendingPattern.test(name)) await rm(join(directory, name), { recursive: true, force: true });
  })());
  return cleanupStarted.get(directory);
}
export async function validateAttachmentFile(path, meta) {
  const file = await open(path, constants.O_RDONLY | (constants.O_NOFOLLOW || 0));
  try {
    const stat = await file.stat();
    if (!stat.isFile() || stat.size !== meta.size || stat.size <= 0) throw new Error("invalid_attachment_file");
    const hash = createHash("sha256");
    const text = textTypes.has(meta.mimeType) || ["html-table", "spreadsheetml"].includes(meta.actualFormat);
    const enc = meta.textEncoding || "utf-8";
    if (text && !["utf-8", "utf-16le", "utf-16be", "gb18030", "gbk"].includes(enc)) throw new Error("attachment_encoding_invalid");
    const decoder = text ? new TextDecoder(enc, { fatal: true }) : null;
    let prefix = Buffer.alloc(0), tail = Buffer.alloc(0), total = 0;
    const buffer = Buffer.allocUnsafe(64 * 1024);
    while (true) {
      const { bytesRead } = await file.read(buffer, 0, buffer.length, null);
      if (!bytesRead) break;
      const chunk = buffer.subarray(0, bytesRead);
      total += bytesRead;
      if (total > meta.size) throw new Error("invalid_attachment_file");
      hash.update(chunk);
      if (!prefix.length) prefix = Buffer.from(chunk.subarray(0, 16));
      // The two JPEG end-marker bytes may straddle the final read boundary.
      tail = Buffer.concat([tail, chunk.subarray(-2)]).subarray(-2);
      if (decoder && decoder.decode(chunk, { stream: true }).includes("\0")) throw new Error("attachment_encoding_invalid");
    }
    if (decoder && decoder.decode().includes("\0")) throw new Error("attachment_encoding_invalid");
    const digest = hash.digest("hex");
    if (total !== meta.size || (meta.sha256 && digest !== meta.sha256)) throw new Error("attachment_integrity_failed");
    let valid = text;
    const hex = prefix.toString("hex");
    if (meta.mimeType === "image/png") valid = hex.startsWith("89504e470d0a1a0a");
    else if (meta.mimeType === "image/jpeg") valid = hex.startsWith("ffd8") && tail.toString("hex") === "ffd9";
    else if (meta.mimeType === "application/pdf") valid = prefix.subarray(0, 5).toString() === "%PDF-";
    else if (meta.mimeType === "application/zip" || meta.mimeType.includes("openxmlformats")) valid = hex.startsWith("504b0304") || hex.startsWith("504b0506");
    else if (["application/msword", "application/vnd.ms-powerpoint"].includes(meta.mimeType) || (meta.mimeType === "application/vnd.ms-excel" && !text)) valid = hex.startsWith("d0cf11e0a1b11ae1");
    else if (meta.mimeType === "application/vnd.tugantry.echarts+json") valid = true; // Full chart validation stays in the existing chart reader.
    if (!valid) throw new Error("attachment_content_mismatch");
    if (["html-table", "spreadsheetml"].includes(meta.actualFormat)) {
      await execFileAsync("python3", [fileURLToPath(new URL("./attachment-document.py", import.meta.url)), "validate", path, meta.actualFormat, enc], { timeout: 45000, maxBuffer: 4096 });
    }
    return digest;
  } finally { await file.close(); }
}
export async function storeAttachmentStream(directory, input, source, types, policy = attachmentPolicy()) {
  const type = types.get(input?.mimeType);
  const image = ["image/png", "image/jpeg"].includes(input?.mimeType);
  if (policy.version < 2) throw new Error("attachment_policy_unconfirmed");
  if (!type || input.mimeType === "application/vnd.tugantry.echarts+json") throw new Error("unsupported_attachment_type");
  if (!Number.isSafeInteger(input.size) || input.size <= 0 || input.size > (image ? policy.imageBytes : policy.documentBytes)) throw new Error("attachment_too_large");
  if (!/^[a-f0-9]{64}$/.test(input.sha256 || "")) throw new Error("attachment_integrity_failed");
  if (!Number.isInteger(input.width) || !Number.isInteger(input.height) || input.width < (image ? 1 : 0) || input.height < (image ? 1 : 0) || input.width > policy.imageDimension || input.height > policy.imageDimension || (image && input.width * input.height > policy.imagePixels)) throw new Error("invalid_attachment_dimensions");
  await cleanPending(directory);
  const temporary = join(directory, `.pending-${randomBytes(24).toString("hex")}`);
  const id = randomBytes(16).toString("hex");
  const destination = join(directory, `${id}.attachment`);
  await mkdir(temporary, { mode: 0o700 });
  const pendingData = join(temporary, `${id}${type.suffix}`);
  const metadataPath = join(temporary, `${id}.json`);
  const metadata = {
    id, name: Array.from(String(input.name || "attachment").replace(/[\\/\u0000-\u001f\u007f]/g, "_")).slice(0, 120).join(""),
    mimeType: input.mimeType, width: input.width, height: input.height, size: input.size,
    file: `${id}${type.suffix}`, sha256: input.sha256,
    ...(input.actualFormat ? { actualFormat: input.actualFormat } : {}),
    ...(input.textEncoding ? { textEncoding: input.textEncoding } : {}),
    ...(input.formatVersion === 2 ? { formatVersion: 2 } : {}),
  };
  const handle = await open(pendingData, "wx", 0o600);
  try {
    let size = 0;
    for await (const chunk of source) {
      size += chunk.length;
      if (size > input.size) throw new Error("attachment_too_large");
      await handle.writeFile(chunk);
    }
    if (size !== input.size) throw new Error("attachment_integrity_failed");
    await handle.sync();
    await handle.close();
    await validateAttachmentFile(pendingData, metadata);
    await writeFile(metadataPath, JSON.stringify(metadata), { flag: "wx", mode: 0o600 });
    // One directory rename publishes body and metadata together. A crash at
    // any earlier point leaves only a private pending directory to clean.
    await rename(temporary, destination);
    return metadata;
  } finally {
    await handle.close().catch(() => {});
    await rm(temporary, { recursive: true, force: true }).catch(() => {});
  }
}
