#!/usr/bin/env node
import { mkdtemp, readFile, realpath, rename, rm, stat, writeFile } from "node:fs/promises";
import { basename, dirname, extname, isAbsolute, join, relative, resolve } from "node:path";
import { tmpdir } from "node:os";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";

const MAX_BYTES = 32 * 1024 * 1024;
const endpoint = process.env.TUGANTRY_MEDIA_URL || "";
const principal = process.env.TUGANTRY_MEDIA_PRINCIPAL || "";
const token = process.env.TUGANTRY_MEDIA_TOKEN || "";
const target = resolveToolProxyTarget({ url: endpoint, principal, token, tool: "media" });
const command = basename(process.argv[1] || "");
const argv = process.argv.slice(2);

if (argv.includes("-h") || argv.includes("--help")) usage(0);
if (!target) fail("TuGantry media proxy is not configured");
if (!["ffmpeg", "ffprobe"].includes(command)) fail("media proxy must be invoked as ffmpeg or ffprobe");
if (command === "ffprobe") await runProbe();
else await runTranscode();

async function runProbe() {
  const flags = new Set(["-v", "-loglevel", "-show_format", "-show_streams", "-of", "-print_format"]);
  let input = "";
  for (let index = 0; index < argv.length; index += 1) {
    const value = argv[index];
    if (!value.startsWith("-")) {
      if (input) fail("ffprobe accepts exactly one input");
      input = value;
      continue;
    }
    if (!flags.has(value)) fail(`unsupported ffprobe option: ${value}`);
    if (["-v", "-loglevel", "-of", "-print_format"].includes(value)) {
      const argument = argv[++index];
      if ((value === "-v" || value === "-loglevel") && argument !== "error") fail("ffprobe log level must be error");
      if ((value === "-of" || value === "-print_format") && argument !== "json") fail("ffprobe output format must be json");
    }
  }
  if (!input) fail("ffprobe input is required");
  const inputPath = await validateInput(input);
  const response = await request("probe", inputPath, "", {});
  process.stdout.write(await response.text());
}

async function runTranscode() {
  let input = "";
  let output = "";
  const options = { overwrite: true };
  for (let index = 0; index < argv.length; index += 1) {
    const value = argv[index];
    if (!value.startsWith("-")) {
      output = value;
      continue;
    }
    if (value === "-i") input = required(argv[++index], "-i");
    else if (value === "-y") options.overwrite = true;
    else if (value === "-n") options.overwrite = false;
    else if (value === "-ss") options.seek = decimal(argv[++index], "-ss");
    else if (value === "-t") options.duration = decimal(argv[++index], "-t");
    else if (value === "-vn") options.disableVideo = true;
    else if (value === "-an") options.disableAudio = true;
    else if (["-c:v", "-codec:v"].includes(value)) options.videoCodec = required(argv[++index], value);
    else if (["-c:a", "-codec:a"].includes(value)) options.audioCodec = required(argv[++index], value);
    else if (value === "-b:v") options.videoBitrate = required(argv[++index], value);
    else if (value === "-b:a") options.audioBitrate = required(argv[++index], value);
    else if (value === "-r") options.frameRate = integer(argv[++index], value);
    else if (value === "-ar") options.sampleRate = integer(argv[++index], value);
    else if (value === "-ac") options.channels = integer(argv[++index], value);
    else if (value === "-vf") options.scale = parseScale(argv[++index]);
    else if (["-frames:v", "-vframes"].includes(value)) options.frames = integer(argv[++index], value);
    else fail(`unsupported ffmpeg option: ${value}`);
  }
  if (!input || !output) fail("ffmpeg requires one -i input and one output");
  const inputPath = await validateInput(input);
  const outputPath = await validateOutput(output, options.overwrite);
  const response = await request("transcode", inputPath, outputPath, options);
  const bytes = Buffer.from(await response.arrayBuffer());
  if (bytes.length === 0 || bytes.length > MAX_BYTES) fail("media worker returned an invalid output");
  const temporary = await mkdtemp(join(dirname(outputPath), ".tugantry-media-"));
  const staged = join(temporary, basename(outputPath));
  try {
    await writeFile(staged, bytes, { mode: 0o600 });
    await rename(staged, outputPath);
  } finally {
    await rm(temporary, { recursive: true, force: true });
  }
}

async function request(operation, inputPath, outputPath, options) {
  const bytes = await readFile(inputPath);
  const response = await fetch(target.endpoint, {
    method: "POST",
    signal: proxyTimeoutSignal(300_000),
    headers: {
      ...correlationHeaders(),
      ...target.headers,
      "content-type": "application/octet-stream",
      "x-tugantry-media-operation": operation,
      "x-tugantry-input-extension": extname(inputPath).toLowerCase(),
      "x-tugantry-output-extension": outputPath ? extname(outputPath).toLowerCase() : "",
      "x-tugantry-media-options": Buffer.from(JSON.stringify(options)).toString("base64url"),
    },
    body: bytes,
  });
  if (!response.ok) {
    const body = (await response.text()).slice(0, 1000);
    fail(`media request failed (${response.status}): ${body}`);
  }
  return response;
}

async function validateInput(value) {
  const path = resolveFromCWD(value);
  const resolved = await realpath(path).catch(() => "");
  assertInsideCWD(resolved);
  const info = await stat(resolved).catch(() => null);
  if (!info?.isFile() || info.size <= 0 || info.size > MAX_BYTES) fail("input must be a regular file between 1 byte and 32 MiB");
  if (!/^\.[a-z0-9]{1,8}$/.test(extname(resolved).toLowerCase())) fail("input requires a simple file extension");
  return resolved;
}

async function validateOutput(value, overwrite) {
  const path = resolveFromCWD(value);
  assertInsideCWD(path);
  const parent = await realpath(dirname(path)).catch(() => "");
  assertInsideCWD(parent);
  if (!/^\.[a-z0-9]{1,8}$/.test(extname(path).toLowerCase())) fail("output requires a simple file extension");
  const current = await stat(path).catch(() => null);
  if (current && !overwrite) fail("output exists; pass -y to overwrite it");
  if (current && !current.isFile()) fail("output must be a regular file");
  return path;
}

function assertInsideCWD(path) {
  const root = resolve(process.cwd());
  if (!root.startsWith("/workspace/")) fail("current directory must be a task directory under /workspace");
  const rel = relative(root, path);
  if (!path || rel.startsWith("..") || isAbsolute(rel)) fail("media files must remain inside the current task directory");
}
function resolveFromCWD(value) {
  return resolve(process.cwd(), required(value, "path"));
}
function required(value, flag) {
  if (!value || value.startsWith("-")) fail(`${flag} requires a value`);
  return value;
}
function decimal(value, flag) {
  const parsed = Number(required(value, flag));
  if (!Number.isFinite(parsed) || parsed < 0) fail(`${flag} requires a non-negative number`);
  return parsed;
}
function integer(value, flag) {
  const parsed = Number(required(value, flag));
  if (!Number.isInteger(parsed) || parsed < 0) fail(`${flag} requires a non-negative integer`);
  return parsed;
}
function parseScale(value) {
  const match = /^scale=(.+)$/.exec(required(value, "-vf"));
  if (!match) fail("only -vf scale=<width>:<height> is supported");
  return match[1];
}
function usage(code) {
  process.stdout.write("TuGantry controlled FFmpeg proxy\nUsage: ffprobe [-v error] [-show_format] [-show_streams] [-of json] INPUT\n       ffmpeg [-y] [-ss SEC] -i INPUT [-t SEC] [-vf scale=W:H] [codec options] OUTPUT\n");
  process.exit(code);
}
function fail(message) {
  process.stderr.write(message + "\n");
  process.exit(2);
}
