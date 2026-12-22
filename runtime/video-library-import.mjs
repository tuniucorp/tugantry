import { constants as fsConstants } from "node:fs";
import { open, realpath } from "node:fs/promises";
import { basename, extname, isAbsolute, relative, resolve, sep } from "node:path";

const maximumPlatformVideoBytes = 20 * 1024 * 1024 * 1024;
const videoTypes = new Map([
  [".mp4", "video/mp4"],
  [".mov", "video/quicktime"],
  [".webm", "video/webm"],
]);

export async function openProjectVideo({ projectRoot, taskCwd, requestedPath }) {
  requestedPath = String(requestedPath || "").trim();
  if (!requestedPath || requestedPath.length > 4096 || requestedPath.includes("\0")) throw new Error("invalid_video_path");

  const roots = [];
  for (const value of [projectRoot, taskCwd]) {
    if (!value) continue;
    const root = await realpath(value).catch(() => "");
    if (root && !roots.includes(root)) roots.push(root);
  }
  if (!roots.length) throw new Error("video_import_unavailable");

  const candidate = isAbsolute(requestedPath) ? resolve(requestedPath) : resolve(taskCwd, requestedPath);
  const target = await realpath(candidate).catch(() => { throw new Error("invalid_video_path"); });
  const root = roots.find((value) => target !== value && target.startsWith(value + sep));
  if (!root) throw new Error("invalid_video_path");

  const handle = await open(target, fsConstants.O_RDONLY | fsConstants.O_NOFOLLOW).catch(() => { throw new Error("invalid_video_path"); });
  try {
    const openedTarget = process.platform === "linux"
      ? await realpath(`/proc/self/fd/${handle.fd}`).catch(() => "")
      : target;
    const openedRoot = roots.find((value) => openedTarget !== value && openedTarget.startsWith(value + sep));
    if (!openedRoot) throw new Error("invalid_video_path");
    const relativePath = relative(openedRoot, openedTarget);
    const components = relativePath.split(sep);
    if (components.some((component) => component === ".git" || component === ".tugantry")) throw new Error("invalid_video_path");
    const mimeType = videoTypes.get(extname(openedTarget).toLowerCase());
    if (!mimeType) throw new Error("unsupported_video");
    const info = await handle.stat();
    if (!info.isFile() || info.size <= 0 || info.size > maximumPlatformVideoBytes) throw new Error("invalid_video_size");
    let filename = relativePath.split(sep).join("/");
    if (Buffer.byteLength(filename) > 240) filename = basename(openedTarget);
    if (!filename || Buffer.byteLength(filename) > 240) throw new Error("invalid_video_path");
    return { handle, filename, mimeType, size: info.size };
  } catch (error) {
    await handle.close().catch(() => {});
    throw error;
  }
}

export async function uploadProjectVideo({ taskAdminURL, taskAdminToken, worker, source }) {
  if (!taskAdminURL || !taskAdminToken || !worker?.principal || !worker?.legacyTaskID || !worker?.active?.runId) throw new Error("video_library_unavailable");
  const url = new URL("/internal/v1/video-library/import", taskAdminURL);
  url.searchParams.set("filename", source.filename);
  const stream = source.handle.createReadStream();
  try {
    const response = await fetch(url, {
      method: "POST",
      headers: {
        authorization: `Bearer ${taskAdminToken}`,
        "content-type": source.mimeType,
        "content-length": String(source.size),
        "x-tugantry-principal": worker.principal,
        "x-tugantry-task-id": worker.legacyTaskID,
        "x-tugantry-run-id": worker.active.runId,
      },
      body: stream,
      duplex: "half",
      signal: AbortSignal.timeout(30 * 60 * 1000),
    });
    const body = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(typeof body.error === "string" ? body.error : "video_upload_failed");
    return body;
  } finally {
    stream.destroy();
    await source.handle.close().catch(() => {});
  }
}
