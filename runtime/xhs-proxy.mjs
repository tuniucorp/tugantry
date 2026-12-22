#!/usr/bin/env node
import { createHash } from "node:crypto";
import { readFile, realpath, stat } from "node:fs/promises";
import { basename, extname, isAbsolute, relative, resolve } from "node:path";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";

const endpoint = process.env.TUGANTRY_XHS_URL || "";
const principal = process.env.TUGANTRY_XHS_PRINCIPAL || "";
const token = process.env.TUGANTRY_XHS_TOKEN || "";
const target = resolveToolProxyTarget({ url: endpoint, principal, token, tool: "xiaohongshu" });
const argv = process.argv.slice(2);
const allowed = new Set([
  "search", "read", "comments", "user", "user-posts", "feed", "hot", "status",
  "whoami", "favorites", "my-notes", "notifications", "unread", "topics",
  "search-user", "sub-comments", "comment", "delete", "delete-comment",
  "favorite", "unfavorite", "follow", "unfollow", "like", "reply", "post",
]);

if (argv.includes("-h") || argv.includes("--help")) usage(0);
if (argv.includes("--version")) {
  process.stdout.write("xhs, version 0.6.4\n");
  process.exit(0);
}
if (!target) fail("TuGantry Xiaohongshu proxy is not configured");
if (!allowed.has(argv[0])) fail("unsupported xhs command");
if (argv.length > 64 || argv.some((arg) => !arg || arg.length > 8192 || /[\u0000-\u001f\u007f]/.test(arg))) fail("invalid xhs arguments");
if (argv.some((arg) => ["--cookie-source", "--verbose", "-v"].includes(arg))) fail("unsupported xhs option");

const attachments = [];
let attachmentBytes = 0;
if (argv[0] === "post") {
  for (let index = 1; index < argv.length; index += 1) {
    if (argv[index] !== "--images") continue;
    const value = argv[++index];
    if (!value || value.startsWith("-")) fail("--images requires a task-local image path");
    const image = await loadImage(value);
    attachmentBytes += image.size;
    if (attachmentBytes > 32 * 1024 * 1024) fail("post images must not exceed 32 MiB in total");
    attachments.push(image.attachment);
    argv[index] = `attachment:${image.attachment.id}`;
  }
}

const response = await fetch(target.endpoint, {
  method: "POST",
  signal: proxyTimeoutSignal(300_000),
  headers: { ...correlationHeaders(), ...target.headers, "content-type": "application/json" },
  body: JSON.stringify({ argv, attachments }),
});
const body = await response.text();
if (response.status === 401) {
  try {
    if (JSON.parse(body).error === "xiaohongshu_not_authorized") fail("小红书尚未授权或登录状态已失效，请在 TuGantry 的 SKILLS 配置中重新授权小红书。");
  } catch {}
}
if (!response.ok) fail(`Xiaohongshu request failed (${response.status}): ${body.slice(0, 500)}`);
let result;
try { result = JSON.parse(body); } catch { fail("Xiaohongshu worker returned invalid JSON"); }
if (result.stdout) process.stdout.write(String(result.stdout));
if (result.stderr) process.stderr.write(String(result.stderr));
process.exit(Number.isInteger(result.exitCode) ? result.exitCode : 1);

async function loadImage(value) {
  const path = await realpath(resolve(process.cwd(), value)).catch(() => "");
  assertInsideTask(path);
  const info = await stat(path).catch(() => null);
  if (!info?.isFile() || info.size <= 0 || info.size > 20 * 1024 * 1024) fail("each image must be a regular file no larger than 20 MiB");
  const extension = extname(path).toLowerCase();
  if (![".jpg", ".jpeg", ".png", ".webp"].includes(extension)) fail("post images must be JPEG, PNG, or WebP");
  const bytes = await readFile(path);
  const id = createHash("sha256").update(bytes).digest("hex").slice(0, 16);
  return { size: bytes.length, attachment: { id, name: basename(path), base64: bytes.toString("base64") } };
}
function assertInsideTask(path) {
  const root = resolve(process.cwd());
  if (!root.startsWith("/workspace/")) fail("current directory must be a task directory under /workspace");
  const rel = relative(root, path);
  if (!path || rel.startsWith("..") || isAbsolute(rel)) fail("images must remain inside the current task directory");
}
function usage(code) {
  process.stdout.write("TuGantry Xiaohongshu worker proxy. Use xhs <command> [options].\n");
  process.exit(code);
}
function fail(message) {
  process.stderr.write(message + "\n");
  process.exit(2);
}
