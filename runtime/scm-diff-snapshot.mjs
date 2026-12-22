import { createHash, randomBytes } from "node:crypto";
import { constants, createWriteStream } from "node:fs";
import { chmod, lstat, mkdir, open, readdir, rename, rm } from "node:fs/promises";
import { spawn } from "node:child_process";
import { join } from "node:path";
import { pipeline } from "node:stream/promises";
import { StringDecoder } from "node:string_decoder";
import { PullRequestPatchRedactor } from "./scm-patch-redaction.mjs";

export const pullRequestPageBytes = 8 * 1024;
export const pullRequestModelBytes = 256 * 1024;
const pendingName = /^\.pending-[a-f0-9]{32}$/u;

export async function createDiffSnapshot(directory, args, env, signal) {
  if (signal?.aborted) throw new Error("scm_pr_diff_cancelled");
  await mkdir(directory, { recursive: true, mode: 0o700 });
  const directoryInfo = await lstat(directory);
  if (!directoryInfo.isDirectory() || directoryInfo.isSymbolicLink()) throw new Error("scm_pr_diff_read_failed");
  for (const name of await readdir(directory)) {
    if (pendingName.test(name)) await rm(join(directory, name), { force: true });
  }
  const temporary = join(directory, `.pending-${randomBytes(16).toString("hex")}`);
  const path = join(directory, "snapshot.patch");
  // The CLI deadline is 120 seconds. Leave time to return a classified failure.
  const timeout = AbortSignal.timeout(110000);
  const cancellation = signal ? AbortSignal.any([signal, timeout]) : timeout;
  if (signal?.aborted) throw new Error("scm_pr_diff_cancelled");
  const child = spawn("git", args, { env, stdio: ["ignore", "pipe", "pipe"], signal: cancellation, killSignal: "SIGKILL" });
  const exit = new Promise(resolve => {
    let failed = false;
    child.on("error", () => { failed = true; });
    child.on("close", code => resolve(!failed && code === 0));
  });
  child.stderr.resume();
  let rawBytes = 0;
  let bytes = 0;
  const hash = createHash("sha256");
  const decoder = new StringDecoder("utf8");
  const redactor = new PullRequestPatchRedactor();
  async function* redacted(chunks) {
    for await (const chunk of chunks) {
      rawBytes += chunk.length;
      const text = redactor.write(decoder.write(chunk));
      bytes += Buffer.byteLength(text);
      hash.update(text);
      yield text;
    }
    const tail = redactor.write(decoder.end()) + redactor.end();
    bytes += Buffer.byteLength(tail);
    hash.update(tail);
    yield tail;
  }
  try {
    await pipeline(child.stdout, redacted, createWriteStream(temporary, { flags: "wx", mode: 0o600 }), { signal: cancellation });
    if (!await exit || bytes === 0) throw new Error("scm_pr_diff_read_failed");
    cancellation.throwIfAborted();
    await chmod(temporary, 0o400);
    await rename(temporary, path);
    const info = await lstat(path, { bigint: true });
    return { path, bytes, rawBytes, digest: hash.digest("hex"), info, readThrough: 0, lastPage: null, readHash: createHash("sha256") };
  } catch {
    child.kill("SIGKILL");
    await exit;
    await rm(temporary, { force: true });
    if (signal?.aborted) throw new Error("scm_pr_diff_cancelled");
    if (timeout.aborted) throw new Error("scm_pr_diff_timeout");
    throw new Error("scm_pr_diff_read_failed");
  }
}

function sameFile(snapshot, info) {
  return info.isFile() && info.ino === snapshot.info.ino && info.dev === snapshot.info.dev &&
    info.size === snapshot.info.size && info.mtimeNs === snapshot.info.mtimeNs && info.ctimeNs === snapshot.info.ctimeNs;
}

export async function validateDiffSnapshot(snapshot) {
  const info = await lstat(snapshot.path, { bigint: true }).catch(() => null);
  if (!info || !sameFile(snapshot, info)) throw new Error("scm_pr_diff_expired");
}

async function openSnapshot(snapshot) {
  const file = await open(snapshot.path, constants.O_RDONLY | constants.O_NOFOLLOW).catch(() => null);
  if (!file) throw new Error("scm_pr_diff_expired");
  try {
    if (sameFile(snapshot, await file.stat({ bigint: true }))) return file;
  } catch {
    // Treat an unreadable descriptor the same as a replaced snapshot.
  }
  await file.close();
  throw new Error("scm_pr_diff_expired");
}

async function readRange(file, offset, length) {
  const buffer = Buffer.alloc(length);
  let filled = 0;
  while (filled < length) {
    const { bytesRead } = await file.read(buffer, filled, length - filled, offset + filled);
    if (!bytesRead) throw new Error("scm_pr_diff_expired");
    filled += bytesRead;
  }
  return buffer;
}

export async function readDiffPage(snapshot, metadata, offset = 0) {
  if (!Number.isSafeInteger(offset) || offset < 0 || offset > snapshot.bytes) throw new Error("invalid_scm_diff_offset");
  await validateDiffSnapshot(snapshot);
  if (snapshot.lastPage?.offset === offset) return snapshot.lastPage;
  if (offset !== snapshot.readThrough) throw Object.assign(new Error("invalid_scm_diff_offset"), { cursorMismatch: true });
  const file = await openSnapshot(snapshot);
  try {
    const buffer = await readRange(file, offset, Math.min(pullRequestPageBytes, snapshot.bytes - offset));
    const decoder = new StringDecoder("utf8");
    const available = decoder.write(buffer);
    const page = { ...metadata, totalBytes: snapshot.bytes, offset, nextOffset: snapshot.bytes, complete: false, patch: "" };
    const overhead = Buffer.byteLength(JSON.stringify(page, null, 2) + "\n");
    let jsonBytes = overhead;
    let patchBytes = 0;
    for (const char of available) {
      const escapedBytes = Buffer.byteLength(JSON.stringify(char)) - 2;
      if (jsonBytes + escapedBytes > pullRequestPageBytes) break;
      page.patch += char;
      patchBytes += Buffer.byteLength(char);
      jsonBytes += escapedBytes;
    }
    if (!patchBytes && offset < snapshot.bytes) throw new Error("scm_pr_diff_read_failed");
    page.nextOffset = offset + patchBytes;
    page.complete = page.nextOffset === snapshot.bytes;
    if (!sameFile(snapshot, await file.stat({ bigint: true }))) throw new Error("scm_pr_diff_expired");
    if (snapshot.readThrough < snapshot.bytes) {
      snapshot.readHash.update(page.patch);
      if (page.complete && snapshot.readHash.digest("hex") !== snapshot.digest) throw new Error("scm_pr_diff_expired");
    }
    snapshot.readThrough = page.nextOffset;
    snapshot.lastPage = page;
    return page;
  } catch (error) {
    if (error.message === "scm_pr_diff_expired") throw error;
    throw new Error("scm_pr_diff_read_failed");
  } finally { await file.close(); }
}

export async function readModelDiff(snapshot) {
  if (snapshot.bytes > pullRequestModelBytes) throw new Error("scm_pr_diff_requires_reading");
  const file = await openSnapshot(snapshot);
  try {
    const data = await readRange(file, 0, snapshot.bytes);
    if (createHash("sha256").update(data).digest("hex") !== snapshot.digest ||
        !sameFile(snapshot, await file.stat({ bigint: true }))) throw new Error("scm_pr_diff_expired");
    return data.toString("utf8");
  } catch (error) {
    if (error.message === "scm_pr_diff_expired") throw error;
    throw new Error("scm_pr_diff_read_failed");
  } finally { await file.close(); }
}
