#!/usr/bin/env node
import { spawn } from "node:child_process";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import {
  createWorkerHttpServer,
  fault,
  installShutdownHandlers,
  readBinaryBody,
  sendJson,
} from "../worker-lib/http-server.mjs";

const port = Number(process.env.PORT || 8793);
const token = process.env.MEDIA_WORKER_TOKEN || "";
const ffmpeg = process.env.FFMPEG_BIN || "/usr/local/bin/ffmpeg";
const ffprobe = process.env.FFPROBE_BIN || "/usr/local/bin/ffprobe";
const maxBytes = Number(process.env.MEDIA_MAX_BYTES || 32 * 1024 * 1024);
const timeoutMs = Number(process.env.MEDIA_TIMEOUT_MS || 120_000);
const maxConcurrent = Number(process.env.MEDIA_MAX_CONCURRENT || 2);
let active = 0;
const children = new Set();

if (token.length < 32) throw new Error("MEDIA_WORKER_TOKEN must contain at least 32 characters");
if (!Number.isInteger(port) || port < 1 || port > 65535) throw new Error("PORT is invalid");
if (!Number.isInteger(maxBytes) || maxBytes < 1024 || maxBytes > 64 * 1024 * 1024) throw new Error("MEDIA_MAX_BYTES is invalid");
if (!Number.isInteger(timeoutMs) || timeoutMs < 1000 || timeoutMs > 10 * 60_000) throw new Error("MEDIA_TIMEOUT_MS is invalid");
if (!Number.isInteger(maxConcurrent) || maxConcurrent < 1 || maxConcurrent > 8) throw new Error("MEDIA_MAX_CONCURRENT is invalid");

const server = createWorkerHttpServer({
  token,
  defaultErrorStatus: 500,
  defaultErrorCode: "media_failed",
  onRequest: async (req, res, target) => {
    if (req.method !== "POST" || target.pathname !== "/v1/process") {
      return sendJson(res, 404, { error: "not_found" });
    }
    if (active >= maxConcurrent) return sendJson(res, 429, { error: "worker_busy" });
    active += 1;
    try {
      await processMedia(req, res);
    } finally {
      active -= 1;
    }
  },
});

server.listen(port, "0.0.0.0");
installShutdownHandlers(server, () => {
  for (const child of children) child.kill("SIGTERM");
});

async function processMedia(req, res) {
  const operation = String(req.headers["x-tugantry-media-operation"] || "");
  const inputExt = safeExtension(req.headers["x-tugantry-input-extension"]);
  const outputExt = safeExtension(req.headers["x-tugantry-output-extension"], operation === "probe");
  const options = decodeOptions(req.headers["x-tugantry-media-options"]);
  if (!["probe", "transcode"].includes(operation) || !inputExt || (!outputExt && operation !== "probe")) {
    throw fault(400, "invalid_request");
  }
  const input = await readBinaryBody(req, {
    maxBytes,
    allowEmpty: false,
    emptyCode: "empty_input",
    checkContentLength: true,
  });

  const dir = await mkdtemp(join(tmpdir(), "tugantry-media-"));
  const inputPath = join(dir, `input${inputExt}`);
  const outputPath = operation === "transcode" ? join(dir, `output${outputExt}`) : "";
  try {
    await writeFile(inputPath, input, { mode: 0o600 });
    if (operation === "probe") {
      const stdout = await execute(ffprobe, [
        "-v", "error", "-show_format", "-show_streams", "-of", "json",
        "-protocol_whitelist", "file,pipe", inputPath,
      ]);
      if (!isJSON(stdout)) throw fault(502, "invalid_probe_result");
      res.writeHead(200, { "content-type": "application/json", "content-length": stdout.length });
      res.end(stdout);
      return;
    }

    const args = buildTranscodeArgs(inputPath, outputPath, options);
    await execute(ffmpeg, args);
    const output = await readFile(outputPath);
    if (output.length === 0 || output.length > maxBytes) throw fault(413, "output_too_large");
    res.writeHead(200, { "content-type": "application/octet-stream", "content-length": output.length });
    res.end(output);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
}

function buildTranscodeArgs(inputPath, outputPath, options) {
  if (!options || typeof options !== "object" || Array.isArray(options)) throw fault(400, "invalid_options");
  const allowed = new Set(["overwrite", "seek", "duration", "videoCodec", "audioCodec", "videoBitrate", "audioBitrate", "frameRate", "sampleRate", "channels", "scale", "frames", "disableVideo", "disableAudio"]);
  for (const key of Object.keys(options)) if (!allowed.has(key)) throw fault(400, "invalid_options");
  const args = ["-nostdin", "-hide_banner", "-loglevel", "error"];
  if (options.overwrite !== undefined && typeof options.overwrite !== "boolean") throw fault(400, "invalid_options");
  if (options.disableVideo !== undefined && typeof options.disableVideo !== "boolean") throw fault(400, "invalid_options");
  if (options.disableAudio !== undefined && typeof options.disableAudio !== "boolean") throw fault(400, "invalid_options");
  if (options.overwrite !== false) args.push("-y");
  if (options.seek !== undefined) {
    if (!decimal(options.seek, 0, 86_400)) throw fault(400, "invalid_options");
    args.push("-ss", String(options.seek));
  }
  args.push("-protocol_whitelist", "file,pipe", "-i", inputPath);
  if (options.duration !== undefined) {
    if (!decimal(options.duration, 0.01, 600)) throw fault(400, "invalid_options");
    args.push("-t", String(options.duration));
  }
  if (options.disableVideo === true) args.push("-vn");
  if (options.disableAudio === true) args.push("-an");
  pushEnum(args, "-c:v", options.videoCodec, ["libx264", "libx265", "libvpx-vp9", "libaom-av1", "mjpeg", "png", "copy"]);
  pushEnum(args, "-c:a", options.audioCodec, ["aac", "libopus", "mp3", "flac", "pcm_s16le", "copy"]);
  pushPattern(args, "-b:v", options.videoBitrate, /^\d{1,6}[kKmM]?$/);
  pushPattern(args, "-b:a", options.audioBitrate, /^\d{1,6}[kKmM]?$/);
  pushInteger(args, "-r", options.frameRate, 1, 120);
  pushInteger(args, "-ar", options.sampleRate, 8_000, 192_000);
  pushInteger(args, "-ac", options.channels, 1, 8);
  if (options.scale !== undefined) {
    if (typeof options.scale !== "string" || !/^(?:-1|\d{1,5}):(?:-1|\d{1,5})$/.test(options.scale)) throw fault(400, "invalid_options");
    args.push("-vf", `scale=${options.scale}`);
  }
  pushInteger(args, "-frames:v", options.frames, 1, 10_000);
  args.push(outputPath);
  return args;
}

function decodeOptions(value) {
  if (!value || String(value).length > 4096) throw fault(400, "invalid_options");
  try {
    return JSON.parse(Buffer.from(String(value), "base64url").toString("utf8"));
  } catch {
    throw fault(400, "invalid_options");
  }
}

function safeExtension(value, optional = false) {
  if (optional && !value) return "";
  const normalized = String(value || "").toLowerCase();
  return /^\.[a-z0-9]{1,8}$/.test(normalized) ? normalized : "";
}

function execute(binary, args) {
  return new Promise((resolve, reject) => {
    const child = spawn(binary, args, { stdio: ["ignore", "pipe", "pipe"], env: { PATH: "/usr/local/bin:/usr/bin:/bin", HOME: "/tmp" } });
    children.add(child);
    const stdout = [];
    let stdoutSize = 0;
    let stderr = "";
    let timedOut = false;
    const timer = setTimeout(() => {
      timedOut = true;
      child.kill("SIGKILL");
    }, timeoutMs);
    child.stdout.on("data", (chunk) => {
      stdoutSize += chunk.length;
      if (stdoutSize > maxBytes) child.kill("SIGKILL");
      else stdout.push(chunk);
    });
    child.stderr.setEncoding("utf8");
    child.stderr.on("data", (chunk) => { stderr = (stderr + chunk).slice(-4096); });
    child.on("error", reject);
    child.on("close", (code) => {
      children.delete(child);
      clearTimeout(timer);
      if (timedOut) reject(fault(504, "media_timeout"));
      else if (stdoutSize > maxBytes) reject(fault(413, "output_too_large"));
      else if (code !== 0) reject(fault(422, "media_command_failed"));
      else resolve(Buffer.concat(stdout, stdoutSize));
    });
  });
}

function decimal(value, min, max) {
  return typeof value === "number" && Number.isFinite(value) && value >= min && value <= max;
}
function pushEnum(args, flag, value, values) {
  if (value === undefined) return;
  if (!values.includes(value)) throw fault(400, "invalid_options");
  args.push(flag, value);
}
function pushPattern(args, flag, value, pattern) {
  if (value === undefined) return;
  if (typeof value !== "string" || !pattern.test(value)) throw fault(400, "invalid_options");
  args.push(flag, value);
}
function pushInteger(args, flag, value, min, max) {
  if (value === undefined) return;
  if (!Number.isInteger(value) || value < min || value > max) throw fault(400, "invalid_options");
  args.push(flag, String(value));
}
function isJSON(value) {
  try { JSON.parse(value.toString("utf8")); return true; } catch { return false; }
}
