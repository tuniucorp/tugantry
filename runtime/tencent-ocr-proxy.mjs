#!/usr/bin/env node
import { readFile, realpath, stat } from "node:fs/promises";
import { extname, isAbsolute, resolve } from "node:path";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";

const MAX_INPUT_BYTES = 7 * 1024 * 1024;
const endpoint = process.env.TUGANTRY_OCR_URL || "";
const principal = process.env.TUGANTRY_OCR_PRINCIPAL || "";
const token = process.env.TUGANTRY_OCR_TOKEN || "";
const target = resolveToolProxyTarget({ url: endpoint, principal, token, tool: "ocr" });
const argv = process.argv.slice(2);

if (argv.length === 0 || argv.includes("-h") || argv.includes("--help")) {
  process.stdout.write("Usage:\n  tencent-ocr recognize <absolute-workspace-file> [--mode accurate|basic] [--pdf-page <1-100>] [--format json|text]\n");
  process.exit(0);
}
if (!target) fail("Tencent OCR proxy is not configured");
if (argv[0] !== "recognize" || !argv[1]) fail("recognize and an input file are required");

const input = await validateInput(argv[1]);
const mode = flag("mode") || "accurate";
const format = flag("format") || "json";
const pdfPage = flag("pdf-page");
if (!["accurate", "basic"].includes(mode)) fail("--mode must be accurate or basic");
if (!["json", "text"].includes(format)) fail("--format must be json or text");
if (pdfPage && (!/^[1-9]\d{0,2}$/.test(pdfPage) || Number(pdfPage) > 100)) fail("--pdf-page must be between 1 and 100");

const image = await readFile(input);
const response = await fetch(target.endpoint, {
  method: "POST",
  signal: proxyTimeoutSignal(300_000),
  headers: { ...correlationHeaders(), ...target.headers, "content-type": "application/json" },
  body: JSON.stringify({ principal, mode, format, pdfPage: pdfPage ? Number(pdfPage) : 0, imageBase64: image.toString("base64") }),
});
const text = await response.text();
if (!response.ok) {
  let parsedError = "";
  try { parsedError = JSON.parse(text)?.error || ""; } catch {}
  if (parsedError === "tencent_ocr_not_authorized") {
    process.stderr.write("tencent_ocr_not_authorized: 腾讯云 OCR 尚未配置 SecretId/SecretKey，请前往 Skills → 腾讯云 OCR 授权配置中添加管理员默认凭证或个人凭证。\n");
    process.exit(1);
  }
  process.stderr.write(text + (text.endsWith("\n") ? "" : "\n"));
  process.exit(1);
}
process.stdout.write(text + (text.endsWith("\n") ? "" : "\n"));

function flag(name) {
  const index = argv.indexOf(`--${name}`);
  return index >= 0 ? argv[index + 1] || "" : "";
}

async function validateInput(value) {
  if (!isAbsolute(value)) fail("input must be an absolute path under /workspace");
  const resolved = await realpath(resolve(value)).catch(() => "");
  if (!resolved.startsWith("/workspace/")) fail("input must resolve under /workspace");
  const info = await stat(resolved).catch(() => null);
  if (!info?.isFile()) fail("input must be a regular file");
  if (info.size <= 0 || info.size > MAX_INPUT_BYTES) fail("input must be between 1 byte and 7 MiB");
  if (![".png", ".jpg", ".jpeg", ".bmp", ".pdf"].includes(extname(resolved).toLowerCase())) fail("input must be PNG, JPG, JPEG, BMP, or PDF");
  return resolved;
}

function fail(message) {
  process.stderr.write(message + "\n");
  process.exit(2);
}
