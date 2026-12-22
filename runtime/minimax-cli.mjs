#!/usr/bin/env node
import { createWriteStream } from "node:fs";
import { mkdir, rename, rm } from "node:fs/promises";
import { basename, join } from "node:path";
import { Transform } from "node:stream";
import { pipeline } from "node:stream/promises";

import { minimaxVideoBrowserPath } from "./minimax-output.mjs";
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const argv = process.argv.slice(2);
if (argv.includes("--version") || argv[0] === "version") {
  process.stdout.write("minimax version 1.0.0 (TuGantry Backend controlled)\n");
  process.exit(0);
}
if (!argv.length || argv.includes("--help") || argv.includes("-h")) {
  process.stdout.write("Usage: minimax image prepare --prompt TEXT [--aspect-ratio RATIO] [--count N] [--prompt-optimizer true|false] | minimax image generate --confirmation-key KEY --confirm | minimax image retrieve --operation-id ID | minimax video prepare --prompt TEXT [--duration 4..15] [--resolution 768P|2K] [--ratio RATIO] | minimax video generate --confirmation-key KEY --confirm | minimax video status --operation-id ID | minimax video retrieve --operation-id ID\n");
  process.exit(0);
}

const kind = argv[0];
const action = argv[1];
if (![["image", "prepare"], ["image", "generate"], ["image", "retrieve"], ["video", "prepare"], ["video", "generate"], ["video", "status"], ["video", "retrieve"]].some(([left, right]) => left === kind && right === action)) fail("unsupported MiniMax operation");
const options = parseOptions(argv.slice(2));
if (action === "prepare" && !options.prompt) fail(`${kind} prepare requires --prompt`);
if (action === "generate" && (!options.confirm || !options.confirmationKey)) fail(`${kind} generate requires --confirmation-key and --confirm after explicit user confirmation`);
if (["status", "retrieve"].includes(action) && !options.operationId) fail(`${kind} ${action} requires --operation-id`);

const body = await postBridgeBroker(
  process.env.TUGANTRY_MINIMAX_BROKER_URL || "http://127.0.0.1:8787/internal/v1/integrations/minimax/agent",
  { cwd: process.cwd(), kind, action, ...options },
  { timeoutMs: 60_000, unavailableMessage: "TuGantry MiniMax broker is unavailable", failedLabel: "MiniMax" },
).catch((err) => fail(err.message));
if (kind === "video" && action === "retrieve" && body?.result?.downloadUrl) {
  const filename = await downloadVideo(body.result.downloadUrl, body.operationId, body.result.filename);
  body.result.file = minimaxVideoBrowserPath(body.projectId, body.operationId, filename);
  delete body.result.downloadUrl;
}
if (kind === "image" && (action === "retrieve" || action === "generate") && Array.isArray(body?.result?.imageUrls) && body.result.imageUrls.length > 0) {
  const filenames = await downloadImages(body.result.imageUrls, body.operationId);
  const files = filenames.map((filename) => minimaxVideoBrowserPath(body.projectId, body.operationId, filename));
  body.result.files = files;
  body.artifacts = files.map((file, index) => ({
    version: 1,
    kind: "image",
    url: file,
    title: files.length > 1 ? `MiniMax 生成图片 ${index + 1}` : "MiniMax 生成图片",
  }));
  delete body.result.imageUrls;
}
process.stdout.write(JSON.stringify(body) + "\n");

async function downloadVideo(rawURL, operationId, suggestedName) {
  return streamDownloadToOutput(
    rawURL,
    operationId,
    () => (/^[A-Za-z0-9._-]{1,128}$/u.test(String(suggestedName || "")) ? basename(suggestedName) : "minimax-video.mp4"),
    512 * 1024 * 1024,
    "MiniMax video download failed",
  );
}

async function downloadImages(urls, operationId) {
  const filenames = [];
  for (let index = 0; index < urls.length; index += 1) {
    const filename = await streamDownloadToOutput(
      urls[index],
      operationId,
      (url, remote) => `minimax-image-${index + 1}${imageExtension(url, remote)}`,
      32 * 1024 * 1024,
      "MiniMax image download failed",
    );
    filenames.push(filename);
  }
  return filenames;
}

function imageExtension(url, remote) {
  const contentType = String(remote.headers.get("content-type") || "").toLowerCase().split(";")[0].trim();
  const byType = {
    "image/png": ".png",
    "image/jpeg": ".jpg",
    "image/jpg": ".jpg",
    "image/webp": ".webp",
  };
  if (contentType && contentType.startsWith("image/") && byType[contentType]) {
    return byType[contentType];
  }
  if (contentType && !contentType.startsWith("image/") && contentType !== "application/octet-stream") {
    fail("MiniMax returned a non-image download");
  }
  const lowerPath = url.pathname.toLowerCase();
  for (const ext of [".png", ".webp", ".jpeg", ".jpg"]) {
    if (lowerPath.endsWith(ext)) return ext === ".jpeg" ? ".jpg" : ext;
  }
  return ".png";
}

async function streamDownloadToOutput(rawURL, operationId, resolveName, maxBytes, failMessage) {
  const outputRoot = process.env.TUGANTRY_MINIMAX_OUTPUT_ROOT || "";
  if (!outputRoot || !/^[a-f0-9]{32}$/u.test(String(operationId || ""))) fail("MiniMax output directory is unavailable");
  let url;
  try { url = new URL(rawURL); } catch { fail("MiniMax returned an invalid download URL"); }
  if (url.protocol !== "https:" || url.username || url.password || blockedHost(url.hostname)) fail("MiniMax returned an unsafe download URL");
  const directory = join(outputRoot, operationId);
  await mkdir(directory, { recursive: true, mode: 0o700 });
  const remote = await fetchSafeDownload(url);
  if (!remote?.ok || !remote.body) fail(failMessage);
  const safeName = resolveName(url, remote);
  if (!/^[A-Za-z0-9._-]{1,128}$/u.test(safeName)) fail("MiniMax returned an unsafe filename");
  const target = join(directory, safeName);
  const temporary = `${target}.partial`;
  let size = 0;
  const limiter = new Transform({ transform(chunk, _encoding, callback) { size += chunk.length; callback(size <= maxBytes ? null : new Error("download_too_large"), chunk); } });
  try {
    await pipeline(remote.body, limiter, createWriteStream(temporary, { mode: 0o600 }));
    await rename(temporary, target);
  } catch {
    await rm(temporary, { force: true });
    fail(failMessage);
  }
  return safeName;
}

async function fetchSafeDownload(initialURL) {
  let current = initialURL;
  for (let redirects = 0; redirects <= 5; redirects += 1) {
    const response = await fetch(current, { redirect: "manual", signal: AbortSignal.timeout(180_000) }).catch(() => null);
    if (!response) return null;
    if (![301, 302, 303, 307, 308].includes(response.status)) return response;
    const location = response.headers.get("location");
    if (!location) return null;
    try { current = new URL(location, current); } catch { return null; }
    if (current.protocol !== "https:" || current.username || current.password || blockedHost(current.hostname)) return null;
  }
  return null;
}

function blockedHost(hostname) {
  const host = hostname.toLowerCase().replace(/^\[|\]$/gu, "");
  if (host === "localhost" || host.endsWith(".local") || host.endsWith(".internal")) return true;
  if (/^(?:127\.|10\.|0\.|169\.254\.|192\.168\.|172\.(?:1[6-9]|2[0-9]|3[01])\.)/u.test(host)) return true;
  return host === "::1" || host.startsWith("fe80:") || host.startsWith("fc") || host.startsWith("fd");
}

function parseOptions(values) {
  const result = { promptOptimizer: false };
  for (let index = 0; index < values.length; index += 1) {
    const value = values[index];
    if (value === "--confirm") { result.confirm = true; continue; }
    const key = { "--prompt": "prompt", "--aspect-ratio": "aspectRatio", "--count": "count", "--prompt-optimizer": "promptOptimizer", "--duration": "duration", "--resolution": "resolution", "--ratio": "ratio", "--confirmation-key": "confirmationKey", "--operation-id": "operationId" }[value];
    if (!key || index + 1 >= values.length) fail("invalid MiniMax option");
    const next = values[++index];
    if (["count", "duration"].includes(key)) result[key] = Number(next);
    else if (key === "promptOptimizer") {
      if (!["true", "false"].includes(next)) fail("--prompt-optimizer must be true or false");
      result[key] = next === "true";
    } else result[key] = next;
  }
  return result;
}

function fail(message) { process.stderr.write(message + "\n"); process.exit(2); }
