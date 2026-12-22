import { createHash, randomBytes } from "node:crypto";
import { constants } from "node:fs";
import { link, lstat, mkdir, open, realpath, rm, writeFile } from "node:fs/promises";
import { basename, dirname, extname, join, relative, resolve, sep } from "node:path";
import { isSafeDownloadName } from "./artifact-event.mjs";

const maxBytes = 32 * 1024 * 1024;
export const publicationErrors = new Set([
  "project file publishing is unavailable", "file must belong to the current task or project",
  "file must be a non-empty regular file no larger than 32 MiB", "hidden files cannot be published",
  "file changed during publication", "artifact destination conflict", "未找到要发布的文件", "无法读取或保存发布文件",
]);
export class PublishFileError extends Error {}

export function publicationTitle(value) {
  return String(value || "").replace(/[\u0000-\u001f\u007f]/gu, " ").replace(/\s+/gu, " ").trim().slice(0, 80) || "生成的文件";
}

function safeFilename(value) {
  const originalExtension = extname(value);
  const extension = originalExtension.toLowerCase().replace(/[^.a-z0-9]/gu, "").slice(0, 12);
  const stem = value.slice(0, extension ? -originalExtension.length : undefined).normalize("NFKD")
    .replace(/[^A-Za-z0-9_-]+/gu, "-").replace(/^[-_]+|[-_]+$/gu, "").slice(0, 96);
  const safeStem = stem || "artifact";
  if (safeStem + extension === value && !safeStem.includes("--n-")) return value;
  // Different display names can have the same ASCII stem and identical contents.
  // Reserve the marker so an ordinary filename cannot alias an encoded name.
  return safeStem + "--n-" + sha256(value.normalize("NFC")).slice(0, 16) + extension;
}

function versionedFilename(sourceName, digest) {
  const name = safeFilename(sourceName);
  const extension = extname(name);
  return basename(name, extension) + "-" + digest.slice(0, 16) + extension;
}

function inside(path, root) {
  return path === root || path.startsWith(root + sep);
}

async function regularFileBytes(path) {
  const handle = await open(path, constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK);
  try {
    const metadata = await handle.stat();
    if (!metadata.isFile() || metadata.size < 1 || metadata.size > maxBytes)
      throw new PublishFileError("file must be a non-empty regular file no larger than 32 MiB");
    const bytes = Buffer.alloc(metadata.size);
    let offset = 0;
    while (offset < bytes.length) {
      const { bytesRead } = await handle.read(bytes, offset, bytes.length - offset, offset);
      if (!bytesRead) throw new PublishFileError("file changed during publication");
      offset += bytesRead;
    }
    const after = await handle.stat();
    if (after.size !== metadata.size || after.mtimeMs !== metadata.mtimeMs || after.ctimeMs !== metadata.ctimeMs)
      throw new PublishFileError("file changed during publication");
    return bytes;
  } finally { await handle.close(); }
}

function sha256(data) {
  return createHash("sha256").update(data).digest("hex");
}

function fileReceipt(projectID, projectPath, digest, size, title, downloadName) {
  const artifact = { version: 1, kind: "file", url: `/api/v1/files/files/${projectID}/${projectPath}`, title: publicationTitle(title) };
  if (isSafeDownloadName(downloadName) && versionedFilename(downloadName, digest) === basename(projectPath)) {
    artifact.downloadName = downloadName;
  }
  return { operation: "publish", projectPath, sha256: digest, size, artifacts: [artifact] };
}

// The broker only verifies a canonical output already saved by the caller under its own permissions.
export async function verifyPublishedFile({ projectRoot, projectID, legacyTaskID }, input) {
  const { projectPath, sha256: digest, size, title } = input;
  const name = typeof projectPath === "string" ? basename(projectPath) : "";
  if (projectPath !== `generated/artifacts/${legacyTaskID}/${name}` ||
      !/^[a-zA-Z0-9_-][a-zA-Z0-9._-]{0,149}$/u.test(name) || typeof digest !== "string" || !/^[a-f0-9]{64}$/u.test(digest) ||
      !basename(name, extname(name)).endsWith("-" + digest.slice(0, 16)) ||
      !Number.isSafeInteger(size) || size < 1 || size > maxBytes) throw new Error("invalid_publication_receipt");
  const root = await realpath(projectRoot);
  const path = join(root, projectPath);
  if (await realpath(path) !== path) throw new Error("invalid_publication_receipt");
  const bytes = await regularFileBytes(path);
  if (bytes.length !== size || sha256(bytes) !== digest) throw new Error("invalid_publication_receipt");
  return fileReceipt(projectID, projectPath, digest, size, title, input.downloadName);
}

export async function publishProjectFile({ projectRoot, taskRoot, projectID, taskID }, { cwd, file, title }) {
  if (!/^[a-f0-9]{32}$/u.test(projectID) || !/^[a-f0-9]{32}$/u.test(taskID) || !projectRoot || !taskRoot)
    throw new PublishFileError("project file publishing is unavailable");
  const [project, task, working] = await Promise.all([projectRoot, taskRoot, cwd].map(path => realpath(path).catch(() => "")));
  if (!project || !task || !working || (!inside(working, task) && !inside(working, project)))
    throw new PublishFileError("file must belong to the current task or project");
  const requested = resolve(working, file);
  const source = await realpath(requested).catch(error => {
    if (error.code === "ENOENT" && (inside(requested, task) || inside(requested, project))) throw new PublishFileError("未找到要发布的文件");
    return "";
  });
  if (!source || !inside(source, task) && !inside(source, project))
    throw new PublishFileError("file must belong to the current task or project");
  if ((await lstat(requested)).isSymbolicLink())
    throw new PublishFileError("file must be a non-empty regular file no larger than 32 MiB");
  if (relative(inside(source, task) ? task : project, source).split(sep).some(component => component.startsWith(".")))
    throw new PublishFileError("hidden files cannot be published");
  const bytes = await regularFileBytes(source);
  const digest = sha256(bytes);
  const originalName = basename(source);
  const projectPath = `generated/artifacts/${taskID}/${versionedFilename(originalName, digest)}`;
  const target = join(project, projectPath);
  let directory = project;
  for (const part of ["generated", "artifacts", taskID]) {
    directory = join(directory, part);
    try { await mkdir(directory, { mode: 0o700 }); } catch (error) { if (error.code !== "EEXIST") throw error; }
    if (!(await lstat(directory)).isDirectory()) throw new PublishFileError("artifact destination conflict");
  }
  const checkExisting = async () => {
    try {
      if (sha256(await regularFileBytes(target)) === digest) return true;
    } catch (error) { if (error.code === "ENOENT") return false; }
    throw new PublishFileError("artifact destination conflict");
  };
  if (!await checkExisting()) {
    const temporary = join(dirname(target), ".publish-" + randomBytes(12).toString("hex"));
    try {
      await writeFile(temporary, bytes, { mode: 0o600, flag: "wx", flush: true });
      // An overlapping publish may win. Never replace a previously verified version.
      try { await link(temporary, target); }
      catch (error) { if (error.code !== "EEXIST" || !await checkExisting()) throw error; }
    } finally { await rm(temporary, { force: true }); }
  }
  return fileReceipt(projectID, projectPath, digest, bytes.length, title || originalName, originalName);
}
