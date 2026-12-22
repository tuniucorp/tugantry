#!/usr/bin/env node
import { spawn } from "node:child_process";
import { createWriteStream } from "node:fs";
import { mkdtemp, readFile, rm, stat } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { Transform } from "node:stream";
import { pipeline } from "node:stream/promises";
import {
  createWorkerHttpServer,
  fault,
  installShutdownHandlers,
  readJsonBody,
  sendJson,
} from "../worker-lib/http-server.mjs";
import { averageVectors, mergeAdjacent } from "./pipeline.mjs";
import { createVolcArkClient } from "./volc-ark.mjs";

const port = integer("PORT", 8799, 1, 65535);
const token = required("VIDEO_INDEX_WORKER_TOKEN", 32);
const arkTransport = process.env.VIDEO_ARK_TRANSPORT || "direct";
const arkKey = arkTransport === "direct" ? String(process.env.VIDEO_ARK_API_KEY || "").trim() : process.env.VIDEO_ARK_API_KEY;
if (arkTransport === "direct" && arkKey && (arkKey.length < 8 || /[\r\n\0]/u.test(arkKey))) throw new Error("VIDEO_ARK_API_KEY is invalid");
const parsedASRURL = new URL(required("VIDEO_ASR_URL"));
if (!['http:', 'https:'].includes(parsedASRURL.protocol) || parsedASRURL.username || parsedASRURL.password || parsedASRURL.search || parsedASRURL.hash || parsedASRURL.pathname !== '/internal/v1/video/asr') throw new Error("VIDEO_ASR_URL must be the credential-free Backend video ASR endpoint");
const asrURL = parsedASRURL.toString();
const maxBytes = integer("VIDEO_MAX_BYTES", 2 * 1024 ** 3, 1024 ** 2, 20 * 1024 ** 3);
const maxImageBytes = integer("IMAGE_MAX_BYTES", 20 * 1024 ** 2, 1024, 100 * 1024 ** 2);
const maxDurationSeconds = integer("VIDEO_MAX_DURATION_SECONDS", 4 * 3600, 10, 12 * 3600);
const maxScenes = integer("VIDEO_MAX_SCENES", 300, 1, 1000);
const maxConcurrent = integer("VIDEO_MAX_CONCURRENT", 1, 1, 4);
const requestTimeoutMs = integer("VIDEO_AI_TIMEOUT_MS", 180_000, 1000, 30 * 60_000);
const allowPrivateEndpoints = process.env.ALLOW_PRIVATE_INTEGRATION_ENDPOINTS === "true" || process.env.VIDEO_ARK_ALLOW_PRIVATE_ENDPOINTS === "true";
const egressKey = String(process.env.APISIX_EGRESS_KEY || "").trim();
const ark = createVolcArkClient({
  apiKey: arkKey,
  allowUnsetKey: true,
  transport: arkTransport,
  gatewayKey: process.env.VIDEO_ARK_GATEWAY_KEY,
  gatewayURL: process.env.VIDEO_ARK_GATEWAY_URL,
  baseURL: process.env.VIDEO_ARK_BASE_URL,
  egressKey,
  allowPrivateEndpoints,
  timeoutMs: requestTimeoutMs,
});
const envConfigured = arkTransport !== "direct" ? Boolean(process.env.VIDEO_ARK_GATEWAY_KEY || arkKey) : Boolean(arkKey && arkKey.length >= 8);
const asrTimeoutMs = integer("VIDEO_ASR_TIMEOUT_MS", 10 * 60_000, 10_000, 30 * 60_000);
const asrChunkSeconds = integer("VIDEO_ASR_CHUNK_SECONDS", 30 * 60, 60, 2 * 3600 - 5);
const mediaTimeoutMs = integer("VIDEO_MEDIA_TIMEOUT_MS", 30 * 60_000, 10_000, 6 * 60 * 60_000);
const ffmpeg = process.env.FFMPEG_BIN || "/usr/local/bin/ffmpeg";
const ffprobe = process.env.FFPROBE_BIN || "/usr/local/bin/ffprobe";
let active = 0;

function extractArkOptions(req) {
  if (arkTransport !== "direct") return {};
  const raw = req.headers["x-video-ark-api-key"];
  if (raw === undefined) {
    if (!envConfigured) throw fault(403, "ark_not_authorized");
    return {};
  }
  if (typeof raw !== "string") throw fault(400, "invalid_credential");
  const trimmed = raw.trim();
  if (!trimmed) {
    if (!envConfigured) throw fault(403, "ark_not_authorized");
    return {};
  }
  if (trimmed.length < 8 || trimmed.length > 4096 || /[\r\n\0]/u.test(trimmed)) throw fault(400, "invalid_credential");
  return { apiKey: trimmed };
}

const server = createWorkerHttpServer({
  token,
  noStore: true,
  status: envConfigured,
  defaultErrorStatus: 502,
  defaultErrorCode: "video_analysis_failed",
  onRequest: async (req, res, target) => {
    if (req.method === "POST" && target.pathname === "/v1/embed") {
      const arkOptions = extractArkOptions(req);
      const input = await readJsonBody(req, { maxBytes: 8192, invalidJsonCode: "invalid_request" });
      if (typeof input.text !== "string" || !input.text.trim() || input.text.length > 4096 || Object.keys(input).some((key) => key !== "text")) throw fault(400, "invalid_request");
      return sendJson(res, 200, { embedding: await ark.embedText(input.text, arkOptions) }, { noStore: true });
    }
    if (req.method !== "POST" || !["/v1/analyze", "/v1/images/analyze"].includes(target.pathname)) {
      return sendJson(res, 404, { error: "not_found" }, { noStore: true });
    }
    const arkOptions = extractArkOptions(req);
    if (active >= maxConcurrent) return sendJson(res, 429, { error: "worker_busy" }, { noStore: true });
    active += 1;
    try {
      return target.pathname === "/v1/images/analyze" ? await analyzeImage(req, res, arkOptions) : await analyze(req, res, arkOptions);
    } finally {
      active -= 1;
    }
  },
}).listen(port, "0.0.0.0");
installShutdownHandlers(server);

async function analyze(req, res, arkOptions = {}) {
  const contentType = String(req.headers["content-type"] || "").split(";", 1)[0].toLowerCase();
  if (!["video/mp4", "video/quicktime", "video/webm"].includes(contentType)) throw fault(415, "unsupported_video");
  const declared = Number(req.headers["content-length"] || 0);
  if (!Number.isSafeInteger(declared) || declared < 16 || declared > maxBytes) throw fault(413, "invalid_video_size");
  const directory = await mkdtemp(join(tmpdir(), "tugantry-video-index-"));
  const extension = contentType === "video/webm" ? ".webm" : contentType === "video/quicktime" ? ".mov" : ".mp4";
  const inputPath = join(directory, `input${extension}`);
  try {
    await streamToFile(req, inputPath, declared);
    const metadata = await probe(inputPath);
    const boundaries = await detectScenes(inputPath, metadata.duration);
	const transcript = metadata.hasAudio ? await extractAndTranscribe(inputPath, directory, metadata.duration) : { text: "", segments: [] };
    const scenes = await mapLimit(boundaries, 3, (range, index) => describeScene(inputPath, directory, range, index, transcript, arkOptions));
    const merged = mergeAdjacent(scenes);
    const segments = [];
    for (const group of merged) segments.push(await finalizeSegment(group, arkOptions));
    return sendJson(res, 200, { durationMs: Math.round(metadata.duration * 1000), width: metadata.width, height: metadata.height, segments }, { noStore: true });
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
}

async function analyzeImage(req, res, arkOptions = {}) {
  const contentType = String(req.headers["content-type"] || "").split(";", 1)[0].toLowerCase();
  const extensions = new Map([["image/jpeg", ".jpg"], ["image/png", ".png"], ["image/webp", ".webp"]]);
  if (!extensions.has(contentType)) throw fault(415, "unsupported_image");
  const declared = Number(req.headers["content-length"] || 0);
  if (!Number.isSafeInteger(declared) || declared < 8 || declared > maxImageBytes) throw fault(413, "invalid_image_size");
  const directory = await mkdtemp(join(tmpdir(), "tugantry-image-index-"));
  const inputPath = join(directory, `input${extensions.get(contentType)}`);
  try {
    await streamToFile(req, inputPath, declared, maxImageBytes, "invalid_image_size");
    const metadata = await probeImage(inputPath);
    const image = (await readFile(inputPath)).toString("base64");
    const description = await ark.describe([{ role: "user", content: [
      { type: "text", text: "分析这张图片，识别画面主体、场景、动作和文字，并只返回指定 JSON。" },
      { type: "image_url", image_url: { url: `data:${contentType};base64,${image}` } },
    ] }], arkOptions);
    const searchable = [description.title, description.summary, description.ocrText, ...(description.labels || [])].join(" ");
    const [textEmbedding, visualEmbedding] = await Promise.all([ark.embedText(searchable, arkOptions), ark.embedImage(image, contentType, arkOptions)]);
    return sendJson(res, 200, { width: metadata.width, height: metadata.height, ...description, visualEmbedding, textEmbedding }, { noStore: true });
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
}

async function probeImage(path) {
  const output = await run(ffprobe, ["-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height", "-of", "json", "-protocol_whitelist", "file,pipe", path], 1 << 20);
  const parsed = JSON.parse(output.stdout.toString("utf8"));
  const stream = parsed.streams?.[0];
  const width = Number(stream?.width), height = Number(stream?.height);
  if (!Number.isInteger(width) || !Number.isInteger(height) || width < 1 || height < 1 || width > 32768 || height > 32768 || width * height > 100_000_000) throw fault(422, "invalid_image_metadata");
  return { width, height };
}

async function probe(path) {
  const output = await run(ffprobe, ["-v", "error", "-show_format", "-show_streams", "-of", "json", "-protocol_whitelist", "file,pipe", path], 2 << 20);
  const parsed = JSON.parse(output.stdout.toString("utf8"));
  const video = parsed.streams?.find((stream) => stream.codec_type === "video");
  const duration = Number(parsed.format?.duration || video?.duration);
  const width = Number(video?.width), height = Number(video?.height);
  if (!Number.isFinite(duration) || duration <= 0 || duration > maxDurationSeconds || !Number.isInteger(width) || !Number.isInteger(height) || width < 1 || height < 1 || width > 16384 || height > 16384) throw fault(422, "invalid_video_metadata");
  if ((parsed.streams || []).filter((stream) => stream.codec_type === "video").length !== 1 || (parsed.streams || []).length > 16) throw fault(422, "unsupported_video_tracks");
	return { duration, width, height, hasAudio: (parsed.streams || []).some((stream) => stream.codec_type === "audio") };
}

async function extractAndTranscribe(inputPath, directory, duration) {
  const segments = [];
  const texts = [];
  for (let start = 0, index = 0; start < duration; start += asrChunkSeconds, index += 1) {
    const chunkDuration = Math.min(asrChunkSeconds, duration - start);
    const audioPath = join(directory, `audio-${index}.mp3`);
    await run(ffmpeg, ["-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-ss", String(start), "-t", String(chunkDuration), "-protocol_whitelist", "file,pipe", "-i", inputPath, "-vn", "-ac", "1", "-ar", "16000", "-b:a", "48k", audioPath]);
    const output = await transcribe(audioPath);
    if (output.text) texts.push(output.text);
    for (const item of output.segments) segments.push({ start: start + item.start, end: start + item.end, text: item.text });
  }
  return { text: texts.join(" "), segments };
}

async function detectScenes(path, duration) {
  const output = await run(ffmpeg, ["-nostdin", "-hide_banner", "-loglevel", "info", "-protocol_whitelist", "file,pipe", "-i", path, "-vf", "select=gt(scene\\,0.32),showinfo", "-an", "-f", "null", "-"], 1 << 20);
  const points = [0];
  for (const match of output.stderr.matchAll(/pts_time:([0-9]+(?:\.[0-9]+)?)/g)) {
    const value = Number(match[1]);
    if (value > points.at(-1) + 1.5 && value < duration - 1) points.push(value);
  }
  points.push(duration);
  const ranges = [];
  for (let index = 0; index < points.length - 1; index += 1) {
    let start = points[index], end = points[index + 1];
    while (end - start > 120) {
      ranges.push({ start, end: start + 120 });
      start += 120;
    }
    if (end - start < 2 && ranges.length) ranges.at(-1).end = end;
    else ranges.push({ start, end });
  }
  if (ranges.length > maxScenes) throw fault(422, "too_many_scenes");
  return ranges;
}

async function describeScene(inputPath, directory, range, index, transcript, arkOptions = {}) {
  const midpoint = (range.start + range.end) / 2;
  const imagePath = join(directory, `scene-${index}.jpg`);
  await run(ffmpeg, ["-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-ss", String(midpoint), "-protocol_whitelist", "file,pipe", "-i", inputPath, "-frames:v", "1", "-vf", "scale=640:-2", imagePath]);
  const sceneTranscript = transcriptForRange(transcript, range);
  const image = (await readFile(imagePath)).toString("base64");
  const description = await visionJSON(image, sceneTranscript, arkOptions);
  const text = [description.title, description.summary, description.ocrText, sceneTranscript, ...(description.labels || [])].join(" ");
  const [textEmbedding, visualEmbedding] = await Promise.all([ark.embedText(text, arkOptions), ark.embedImage(image, "image/jpeg", arkOptions)]);
  return { ...range, ...description, transcript: sceneTranscript, textEmbedding, visualEmbedding };
}

async function finalizeSegment(group, arkOptions = {}) {
  const source = group.map((scene) => ({ title: scene.title, summary: scene.summary, transcript: scene.transcript, ocrText: scene.ocrText, labels: scene.labels }));
  const description = await textJSON(`请把下列相邻镜头合并为一个连续视频分片的结构化说明：${JSON.stringify(source)}`, arkOptions);
  const transcript = group.map((scene) => scene.transcript).filter(Boolean).join(" ");
  const ocrText = [...new Set(group.map((scene) => scene.ocrText).filter(Boolean))].join(" ");
  const textEmbedding = await ark.embedText([description.title, description.summary, transcript, ocrText, ...(description.labels || [])].join(" "), arkOptions);
  return {
    startMs: Math.round(group[0].start * 1000), endMs: Math.round(group.at(-1).end * 1000),
    title: description.title, summary: description.summary, transcript, ocrText,
    labels: description.labels, visualEmbedding: averageVectors(group.map((scene) => scene.visualEmbedding)), textEmbedding,
    confidence: Math.min(...group.map((scene) => scene.confidence), description.confidence), semanticGroup: description.semanticGroup || "",
  };
}

async function transcribe(path) {
  const data = await readFile(path);
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), asrTimeoutMs);
  try {
    const response = await fetch(asrURL, { method: "POST", signal: controller.signal, headers: { authorization: `Bearer ${token}`, "content-type": "audio/mpeg", "content-length": String(data.length) }, body: data });
    if (!response.ok) throw fault(response.status === 429 || response.status === 503 ? 503 : 502, "asr_request_failed");
    const output = await readAIJSON(response);
    const segments = Array.isArray(output.segments) ? output.segments.map((item) => ({ start: Number(item.startMs) / 1000, end: Number(item.endMs) / 1000, text: String(item.text || "").trim() })).filter((item) => Number.isFinite(item.start) && Number.isFinite(item.end) && item.end > item.start && item.text) : [];
    return { text: String(output.text || "").trim(), segments };
  } finally { clearTimeout(timer); }
}

function transcriptForRange(transcript, range) {
  if (!transcript.segments.length) return transcript.text;
  return transcript.segments.filter((item) => item.end > range.start && item.start < range.end).map((item) => item.text).join(" ").trim();
}

async function visionJSON(image, transcript, arkOptions = {}) {
  return ark.describe([{ role: "user", content: [
    { type: "text", text: `分析这个视频镜头。同期语音：${transcript || "无"}。识别画面文字并只返回指定 JSON。` },
    { type: "image_url", image_url: { url: `data:image/jpeg;base64,${image}` } },
  ] }], arkOptions);
}

async function textJSON(prompt, arkOptions = {}) { return ark.describe([{ role: "user", content: prompt }], arkOptions); }

async function readAIJSON(response, limit = 8 << 20) {
  const reader = response.body.getReader();
  const chunks = []; let size = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.length;
    if (size > limit) { await reader.cancel(); throw fault(502, "model_response_too_large"); }
    chunks.push(value);
  }
  try { return JSON.parse(Buffer.concat(chunks, size).toString("utf8")); } catch { throw fault(502, "invalid_model_output"); }
}

async function streamToFile(req, path, expected, limit = maxBytes, errorCode = "invalid_video_size") {
  const output = createWriteStream(path, { mode: 0o600, flags: "wx" });
  let size = 0;
  const limiter = new Transform({ transform(chunk, _encoding, callback) { size += chunk.length; callback(size > limit || size > expected ? fault(413, errorCode) : null, chunk); } });
  await pipeline(req, limiter, output);
  if (size !== expected || (await stat(path)).size !== expected) throw fault(400, errorCode);
}

function run(binary, args, maxOutput = 4 << 20) {
  return new Promise((resolve, reject) => {
    const child = spawn(binary, args, { stdio: ["ignore", "pipe", "pipe"], env: { PATH: "/usr/local/bin:/usr/bin:/bin", HOME: "/tmp" } });
    const stdout = [], stderr = []; let stdoutSize = 0, stderrSize = 0;
	const timer = setTimeout(() => child.kill("SIGKILL"), mediaTimeoutMs);
    child.stdout.on("data", (chunk) => { stdoutSize += chunk.length; if (stdoutSize <= maxOutput) stdout.push(chunk); else child.kill("SIGKILL"); });
    child.stderr.on("data", (chunk) => { stderrSize += chunk.length; if (stderrSize <= maxOutput) stderr.push(chunk); else child.kill("SIGKILL"); });
    child.on("error", reject);
	child.on("close", (code) => { clearTimeout(timer); code === 0 ? resolve({ stdout: Buffer.concat(stdout), stderr: Buffer.concat(stderr).toString("utf8") }) : reject(fault(422, "media_command_failed")); });
  });
}

async function mapLimit(items, limit, fn) {
  const result = Array(items.length); let cursor = 0;
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, async () => { while (cursor < items.length) { const index = cursor++; result[index] = await fn(items[index], index); } }));
  return result;
}

function required(name, min = 1) { const value = String(process.env[name] || "").trim(); if (value.length < min) throw new Error(`${name} is required`); return value; }
function integer(name, fallback, min, max) { const value = Number(process.env[name] || fallback); if (!Number.isSafeInteger(value) || value < min || value > max) throw new Error(`${name} is invalid`); return value; }

