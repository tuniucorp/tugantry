#!/usr/bin/env node
import { createHash } from "node:crypto";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { dirname, isAbsolute, relative, resolve } from "node:path";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { publishBrowserArtifacts } from "./browser-artifacts.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";

const version = "0.1.17";
const argv = process.argv.slice(2);
if (argv.length === 1 && argv[0] === "--version") {
  process.stdout.write(version + "\n");
  process.exit(0);
}
if (argv.length === 0 || argv.includes("-h") || argv.includes("--help")) {
  process.stdout.write(`TuGantry remote Playwright CLI ${version}\nUse: playwright-cli <open|snapshot|click|fill|type|press|hover|select|check|uncheck|screenshot|pdf|render-pdf|close> ...\nHTML export: playwright-cli render-pdf INPUT.html --filename=OUTPUT.pdf [--pdf-only]\n`);
  process.exit(0);
}

const endpoint = process.env.TUGANTRY_BROWSER_URL || "";
const principal = process.env.TUGANTRY_BROWSER_PRINCIPAL || "";
const token = process.env.TUGANTRY_BROWSER_TOKEN || "";
const target = resolveToolProxyTarget({ url: endpoint, principal, token, tool: "browser" });
if (!target) fail("TuGantry Browser Session is not configured");

const session = "browser-" + createHash("sha256").update(process.cwd()).digest("hex").slice(0, 16);
const remoteArgv = [...argv];
// Source HTML is an intermediate when the user asks only for a PDF. This flag
// changes artifact publication only; the existing render request and all upload
// limits remain unchanged, and callers without the flag keep their old behavior.
const pdfOnly = remoteArgv[0] === "render-pdf" && remoteArgv.includes("--pdf-only");
if (pdfOnly) {
  if (remoteArgv[0] !== "render-pdf" || remoteArgv.filter(arg => arg === "--pdf-only").length !== 1) fail("--pdf-only is only supported once for render-pdf");
  remoteArgv.splice(remoteArgv.indexOf("--pdf-only"), 1);
}
const artifactCommand = ["screenshot", "pdf", "render-pdf"].includes(remoteArgv[0]);
let output = "";
for (let index = 0; index < remoteArgv.length; index++) {
  const arg = remoteArgv[index];
  if (arg === "--filename") {
    if (!remoteArgv[index + 1]) fail("--filename requires a path");
    output = validateOutput(remoteArgv[index + 1]);
    remoteArgv.splice(index, 2);
    break;
  }
  if (arg.startsWith("--filename=")) {
    output = validateOutput(arg.slice("--filename=".length));
    remoteArgv.splice(index, 1);
    break;
  }
}
if (output && !artifactCommand) fail("--filename is only supported for screenshot or pdf");
if (["pdf", "render-pdf"].includes(remoteArgv[0]) && !output) fail("pdf requires --filename under the current task");
if (output && ["pdf", "render-pdf"].includes(remoteArgv[0]) && !output.toLowerCase().endsWith(".pdf")) fail("pdf output must use a .pdf filename");
if (output && remoteArgv[0] === "screenshot" && !output.toLowerCase().endsWith(".png")) fail("screenshot output must use a .png filename");

let documentBase64 = "";
let input = "";
if (remoteArgv[0] === "render-pdf") {
  if (remoteArgv.length !== 2) fail("render-pdf requires exactly one task-local .html input");
  input = validateInput(remoteArgv[1]);
  const document = await readFile(input);
  if (document.length === 0 || document.length > 4 * 1024 * 1024 || document.includes(0)) fail("HTML input is empty, binary, or exceeds 4 MiB");
  documentBase64 = document.toString("base64");
  remoteArgv.splice(1, 1);
}

const response = await fetch(target.endpoint, {
  method: "POST",
  signal: proxyTimeoutSignal(300_000),
  headers: { ...correlationHeaders(), ...target.headers, "content-type": "application/json" },
  body: JSON.stringify({ principal, session, argv: remoteArgv, artifact: Boolean(output), documentBase64 }),
});
const text = await response.text();
if (!response.ok) {
  process.stderr.write(text + (text.endsWith("\n") ? "" : "\n"));
  process.exit(1);
}
const result = JSON.parse(text);
if (result.stdout) process.stdout.write(result.stdout);
if (result.stderr) process.stderr.write(result.stderr);
if (output && result.exitCode === 0) {
  const content = Buffer.from(result.artifactBase64 || "", "base64");
  if (content.length === 0 || content.length > 32 * 1024 * 1024) fail("Browser artifact is empty or too large");
  const mediaType = String(result.artifactMediaType || "");
  if (["pdf", "render-pdf"].includes(remoteArgv[0]) && (mediaType !== "application/pdf" || content.subarray(0, 5).toString("ascii") !== "%PDF-")) fail("Browser PDF is invalid");
  if (remoteArgv[0] === "screenshot" && (mediaType !== "image/png" || !content.subarray(0, 8).equals(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])))) fail("Browser screenshot is invalid");
  await mkdir(dirname(output), { recursive: true });
  await writeFile(output, content, { flag: "wx", mode: 0o600 });
  const artifacts = await publishBrowserArtifacts(input && !pdfOnly ? [input, output] : [output]);
  process.stdout.write(JSON.stringify({ bytes: content.length, mediaType, artifacts }) + "\n");
}
process.exit(Number.isInteger(result.exitCode) ? result.exitCode : 1);

function validateOutput(value) {
  const output = resolve(value);
  const workspace = "/workspace/";
  if (!output.startsWith(workspace)) fail("--filename must resolve under /workspace");
  const cwd = resolve(process.cwd());
  const fromTask = relative(cwd, output);
  if (fromTask.startsWith("..") || isAbsolute(fromTask)) fail("--filename must remain inside the current task directory");
  return output;
}

function validateInput(value) {
  const input = resolve(value);
  const cwd = resolve(process.cwd());
  const fromTask = relative(cwd, input);
  if (fromTask.startsWith("..") || isAbsolute(fromTask)) fail("HTML input must remain inside the current task directory");
  if (!input.toLowerCase().endsWith(".html")) fail("render-pdf input must use a .html filename");
  return input;
}

function fail(message) {
  process.stderr.write(message + "\n");
  process.exit(2);
}
