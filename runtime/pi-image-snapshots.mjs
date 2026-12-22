import { createHash, randomUUID } from "node:crypto";
import { constants } from "node:fs";
import { lstat, mkdir, open, rename, unlink } from "node:fs/promises";
import { join } from "node:path";
import { taskAttachment } from "./task-attachments.mjs";

const noFollow = constants.O_RDONLY | constants.O_NOFOLLOW;
const hash = (data, encoding) => createHash("sha256").update(data, encoding).digest("hex");
const imageTypes = new Set(["image/png", "image/jpeg", "image/webp", "image/gif"]);

export function nativeImage(block) {
  if (block?.type !== "image") return;
  const image = block.source?.type === "base64" ? { type: "image", data: block.source.data, mimeType: block.source.mediaType } : block;
  if (imageTypes.has(image.mimeType) && typeof image.data === "string" && image.data.length) return image;
}

// The branch supplies the lookup table. The caller never supplies a filesystem path.
// Only compute the pixel digest when this native block is actually referenced.
export function imageVersion(task, entryId, slot, block) {
  const image = nativeImage(block);
  if (!image || !/^[a-zA-Z0-9-]{1,64}$/.test(entryId)) return;
  const { mimeType, data } = image;
  const digest = hash(data, "base64");
  const tag = hash(JSON.stringify([task, entryId, slot, mimeType, digest])).slice(0, 24);
  return { ref: "img_" + entryId + "_" + slot + "_" + tag, digest, mimeType, size: Buffer.byteLength(data, "base64"), data,
    attachmentId: block.tugantryAttachmentId };
}

function matches(stat, version) {
  return stat.isFile() && stat.nlink === 1n && stat.size === BigInt(version.size);
}
const stamp = s => [s.dev, s.ino, s.size, s.mtimeNs, s.ctimeNs].join("/");

export function createImageSnapshots(sessionDir, uploadsDir) {
  const dir = join(sessionDir, ".tugantry-image-snapshots-v1");
  const verified = new WeakMap();
  const repairs = new Map();

  // Cache only a verified file identity. Tool reads always rehash the bytes.
  async function check(path, version, read) {
    const stat = await lstat(path, { bigint: true });
    if (!matches(stat, version)) throw new Error("image_snapshot_changed");
    const previous = verified.get(version);
    if (!read && previous?.path === path && previous.stamp === stamp(stat)) return;
    const file = await open(path, noFollow);
    try {
      const before = await file.stat({ bigint: true });
      if (stamp(before) !== stamp(stat)) throw new Error("image_snapshot_changed");
      const data = await file.readFile();
      const after = await file.stat({ bigint: true });
      if (stamp(before) !== stamp(after) || hash(data) !== version.digest) throw new Error("image_snapshot_changed");
      verified.set(version, { path, stamp: stamp(after) });
      if (read === "bytes") return data;
      return read ? { type: "image", mimeType: version.mimeType, data: data.toString("base64") } : undefined;
    } finally { await file.close(); }
  }

  return async function materialize(version, read = false) {
    if (uploadsDir && /^[a-f0-9]{32}$/.test(version.attachmentId)) {
      try {
        const attachment = await taskAttachment(uploadsDir, version.attachmentId);
        if (attachment.mimeType === version.mimeType) return await check(attachment.path, version, read);
      } catch { /* The native entry can still recover the exact uploaded version. */ }
    }
    const parent = await lstat(sessionDir);
    if (!parent.isDirectory()) throw new Error("image_snapshot_unavailable");
    await mkdir(dir, { recursive: true, mode: 0o700 });
    if (!(await lstat(dir)).isDirectory()) throw new Error("image_snapshot_unavailable");
    const file = join(dir, version.digest);
    try { return await check(file, version, read); }
    catch (error) { if (error.code !== "ENOENT" && error.message !== "image_snapshot_changed") throw error; }

    let repair = repairs.get(file);
    if (!repair) {
      repair = publish(file, version).finally(() => repairs.delete(file));
      repairs.set(file, repair);
    }
    await repair;
    return check(file, version, read);
  };

  async function publish(file, version) {
    const data = Buffer.from(version.data, "base64");
    if (!data.length || data.toString("base64") !== version.data || hash(data) !== version.digest) throw new Error("invalid_native_image");
    const temp = join(dir, randomUUID() + ".tmp");
    const handle = await open(temp, "wx", 0o600);
    try {
      try { await handle.writeFile(data); await handle.sync(); } finally { await handle.close(); }
      await rename(temp, file);
    } finally { await unlink(temp).catch(error => { if (error.code !== "ENOENT") throw error; }); }
  }
}
