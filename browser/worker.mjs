#!/usr/bin/env node
import { spawn } from "node:child_process";
import { randomUUID, timingSafeEqual } from "node:crypto";
import { mkdir, readFile, rm, writeFile } from "node:fs/promises";
import http from "node:http";
import { chromium } from "playwright-core";
import { assertApprovedPDFFonts, parseApprovedFontNames } from "./pdf-font-policy.mjs";

const listen = process.env.LISTEN_ADDR || "0.0.0.0";
const port = Number(process.env.PORT || 8795);
const token = process.env.BROWSER_WORKER_TOKEN || "";
const cli = "/opt/tugantry/browser/node_modules/.bin/playwright-cli";
const config = "/opt/tugantry/browser/cli.config.json";
const maxBody = 6 * 1024 * 1024;
const maxOutput = 1024 * 1024;
const maxArtifact = 32 * 1024 * 1024;
const maxDocument = 4 * 1024 * 1024;
const timeoutMs = 120_000;
const approvedFontsPath = "/opt/tugantry/browser/approved-fonts.txt";
const defaultPrintLayout = "@page { size: A4; margin: 18mm; }";

if (token.length < 32) throw new Error("BROWSER_WORKER_TOKEN must contain at least 32 characters");
await mkdir("/tmp/home", { recursive: true, mode: 0o700 });
const approvedFontNames = parseApprovedFontNames(await readFile(approvedFontsPath, "utf8"));

const allowedCommands = new Set([
  "open", "close", "snapshot", "click", "dblclick", "fill", "type", "press", "hover",
  "select", "check", "uncheck", "screenshot", "pdf", "render-pdf", "goto", "go-back", "go-forward", "reload",
  "tab-list", "tab-new", "tab-select", "tab-close", "dialog-accept", "dialog-dismiss",
  "wait-for", "console", "network",
]);

const server = http.createServer(async (req, res) => {
  if (req.method === "GET" && ["/healthz", "/readyz"].includes(req.url)) return json(res, 200, { ok: true });
  if (req.method !== "POST" || req.url !== "/v1/execute") return json(res, 404, { error: "not_found" });
  if (!authorized(req.headers.authorization)) return json(res, 401, { error: "unauthorized" });
  try {
    const input = JSON.parse(await body(req));
    const session = validateSession(input.session);
    const argv = validateArgv(input.argv);
    const artifact = input.artifact === true;
    if (artifact && !["screenshot", "pdf", "render-pdf"].includes(argv[0])) throw new Error("artifact is only supported for screenshot or pdf");
    if (["pdf", "render-pdf"].includes(argv[0]) && !artifact) throw new Error("pdf requires artifact transfer");
    const document = decodeDocument(input.documentBase64, argv[0]);
    if (argv[0] === "render-pdf") {
      const content = await renderPDF(document);
      if (content.length === 0 || content.length > maxArtifact || !validArtifact(content, "application/pdf")) throw new Error("browser PDF is empty, too large, or invalid");
      await auditPDFFonts(content);
      return json(res, 200, { exitCode: 0, stdout: "", stderr: "", truncated: false, artifactBase64: content.toString("base64"), artifactMediaType: "application/pdf" });
    }
    const commandArgs = [`--session=${session}`];
    if (argv[0] === "open") commandArgs.push("--config", config);
    commandArgs.push(...argv);
    const artifactType = argv[0] === "pdf" ? "application/pdf" : "image/png";
    const artifactFile = `/tmp/tugantry-browser-${session}.${argv[0] === "pdf" ? "pdf" : "png"}`;
    if (artifact) commandArgs.push(`--filename=${artifactFile}`);
    const result = await run(commandArgs);
    let artifactBase64 = "";
    if (artifact && result.exitCode === 0) {
      const content = await readFile(artifactFile);
      if (content.length === 0 || content.length > maxArtifact) throw new Error("artifact is empty or exceeds 32 MiB");
      if (!validArtifact(content, artifactType)) throw new Error("browser artifact has an invalid signature");
      if (artifactType === "application/pdf") await auditPDFFonts(content);
      artifactBase64 = content.toString("base64");
      await rm(artifactFile, { force: true });
    }
    return json(res, 200, { ...result, artifactBase64, artifactMediaType: artifact ? artifactType : "" });
  } catch (error) {
    return json(res, 400, { error: "invalid_browser_request", message: String(error?.message || error).slice(0, 500) });
  }
});

server.listen(port, listen, () => process.stdout.write(`browser worker listening on ${listen}:${port}\n`));

function authorized(header = "") {
  const supplied = Buffer.from(header.startsWith("Bearer ") ? header.slice(7) : "");
  const expected = Buffer.from(token);
  return supplied.length === expected.length && supplied.length > 0 && timingSafeEqual(supplied, expected);
}

async function auditPDFFonts(content) {
  const path = `/tmp/tugantry-pdf-font-audit-${randomUUID()}.pdf`;
  try {
    await writeFile(path, content, { mode: 0o600, flag: "wx" });
    const result = await runProcess("/usr/bin/pdffonts", [path], 64 * 1024);
    if (result.exitCode !== 0 || result.truncated) throw new Error("unable to audit PDF fonts");
    assertApprovedPDFFonts(result.stdout, approvedFontNames);
  } finally {
    await rm(path, { force: true });
  }
}

async function body(req) {
  const chunks = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > maxBody) throw new Error("request body too large");
    chunks.push(chunk);
  }
  return Buffer.concat(chunks).toString("utf8");
}

function validateArgv(value) {
  if (!Array.isArray(value) || value.length < 1 || value.length > 64) throw new Error("invalid argv");
  const argv = value.map((arg) => {
    if (typeof arg !== "string" || arg.length === 0 || arg.length > 4096 || /[\0\r\n]/.test(arg)) throw new Error("invalid argument");
    return arg;
  });
  if (!allowedCommands.has(argv[0])) throw new Error("unsupported browser command");
  const forbidden = ["--no-sandbox", "--filename", "--config", "--session", "--profile", "--persistent", "--extension", "--connect", "--cdp", "--state", "--storage", "--browser", "--user-data"];
  if (argv.some((arg) => forbidden.some((prefix) => arg.toLowerCase() === prefix || arg.toLowerCase().startsWith(`${prefix}=`)) || arg.toLowerCase().includes("unrestricted-file-access"))) {
    throw new Error("forbidden browser option");
  }
  return argv;
}

function validateSession(value) {
  if (typeof value !== "string" || !/^[a-z0-9][a-z0-9-]{7,63}$/.test(value)) throw new Error("invalid session");
  return value;
}

function decodeDocument(value, command) {
  if (command !== "render-pdf") {
    if (value !== undefined && value !== "") throw new Error("document is only supported for render-pdf");
    return "";
  }
  if (typeof value !== "string" || value.length === 0 || value.length > Math.ceil(maxDocument / 3) * 4 + 4) throw new Error("invalid HTML document");
  const content = Buffer.from(value, "base64");
  if (content.length === 0 || content.length > maxDocument || content.toString("base64") !== value || content.includes(0)) throw new Error("invalid HTML document");
  return content.toString("utf8");
}

async function renderPDF(document) {
  const browser = await chromium.launch({ headless: true });
  try {
    const context = await browser.newContext({ javaScriptEnabled: true });
    await context.route("**/*", (route) => {
      const scheme = new URL(route.request().url()).protocol;
      return ["about:", "data:", "blob:"].includes(scheme) ? route.continue() : route.abort("blockedbyclient");
    });
    const page = await context.newPage();
    await page.setContent(document, { waitUntil: "load", timeout: 30_000 });
    await page.evaluate((css) => {
      const style = document.createElement("style");
      style.dataset.tugantryDefaultPrintLayout = "";
      style.textContent = css;
      (document.head || document.documentElement).prepend(style);
    }, defaultPrintLayout);
    await page.evaluate(async () => { await document.fonts.ready; });
    if (await page.evaluate(() => [...document.fonts].length > 0)) {
      throw new Error("HTML embedded or web fonts are not allowed in PDF exports");
    }
    if (await page.evaluate(() => globalThis.__TUGANTRY_RENDER_READY__ === false)) {
      await page.waitForFunction(() => globalThis.__TUGANTRY_RENDER_READY__ !== false, undefined, { timeout: 15_000 });
    }
    const pdf = await page.pdf({ printBackground: true, preferCSSPageSize: true, tagged: true, timeout: 30_000 });
    await context.close();
    return pdf;
  } finally {
    await browser.close();
  }
}

function validArtifact(content, mediaType) {
  if (mediaType === "application/pdf") return content.subarray(0, 5).toString("ascii") === "%PDF-";
  return content.subarray(0, 8).equals(Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]));
}

function run(args) {
  return runProcess(cli, args, maxOutput, { cwd: "/browser", env: { ...process.env, HOME: "/tmp/home" } });
}

function runProcess(command, args, outputLimit, options = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, { ...options, stdio: ["ignore", "pipe", "pipe"] });
    const stdout = [];
    const stderr = [];
    let stdoutSize = 0;
    let stderrSize = 0;
    const collect = (target, chunk, current) => {
      const remaining = outputLimit - current;
      if (remaining > 0) target.push(chunk.subarray(0, remaining));
      return current + chunk.length;
    };
    child.stdout.on("data", (chunk) => { stdoutSize = collect(stdout, chunk, stdoutSize); });
    child.stderr.on("data", (chunk) => { stderrSize = collect(stderr, chunk, stderrSize); });
    const timer = setTimeout(() => child.kill("SIGKILL"), timeoutMs);
    child.once("error", (error) => { clearTimeout(timer); reject(error); });
    child.once("close", (code, signal) => {
      clearTimeout(timer);
      resolve({
        exitCode: Number.isInteger(code) ? code : 1,
        stdout: Buffer.concat(stdout).toString("utf8"),
        stderr: Buffer.concat(stderr).toString("utf8") + (signal ? `process terminated by ${signal}\n` : ""),
        truncated: stdoutSize > outputLimit || stderrSize > outputLimit,
      });
    });
  });
}

function json(res, status, value) {
  const payload = JSON.stringify(value);
  res.writeHead(status, { "content-type": "application/json", "content-length": Buffer.byteLength(payload) });
  res.end(payload);
}
