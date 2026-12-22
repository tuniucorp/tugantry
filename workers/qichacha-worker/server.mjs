#!/usr/bin/env node
import { spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import {
  createWorkerHttpServer,
  fault,
  installShutdownHandlers,
  readJsonBody,
  sendJson,
  validatePrincipal,
} from "../worker-lib/http-server.mjs";
import { validateQichachaArgs } from "../../runtime/qichacha-policy.mjs";

const port = Number(process.env.PORT || 8805);
const token = (process.env.QICHACHA_WORKER_TOKEN || "").trim();
const gatewayMode = process.env.QICHACHA_TRANSPORT || "direct";
const gatewayKey = process.env.QICHACHA_GATEWAY_KEY || "";
const gatewayURL = (process.env.QICHACHA_GATEWAY_URL || "").replace(/\/+$/u, "");
if (!["direct", "gateway", "apisix"].includes(gatewayMode)) throw new Error("invalid QICHACHA_TRANSPORT");
if (gatewayMode !== "direct" && (!gatewayURL.startsWith("https://") || gatewayKey.length < 32 || /[\r\n\0 ]/u.test(gatewayKey) || process.env.QICHACHA_API_KEY || process.env.QICHACHA_API_KEY_FILE)) throw new Error("Qichacha gateway requires QICHACHA_GATEWAY_URL, gateway key, and no direct API key");
if (gatewayMode === "direct" && gatewayKey) throw new Error("direct Qichacha cannot load gateway credentials");
const apiKey = gatewayMode !== "direct" ? gatewayKey : loadAPIKey();
const executable = process.env.QICHACHA_EXECUTABLE || "/opt/tugantry/workers/qichacha-worker/node_modules/.bin/qcc";
const home = "/tmp/qichacha-home";
const initializedHomes = new Set();
let active = 0;
const children = new Set();
if (token.length < 32) throw new Error("QICHACHA_WORKER_TOKEN must contain at least 32 characters");
if (gatewayMode !== "direct" && !apiKey) throw new Error("QICHACHA_GATEWAY_KEY is required");
if (apiKey) {
  initializeConfig(home, apiKey);
  initializedHomes.add(home);
}

const server = createWorkerHttpServer({
  token,
  status: () => Boolean(apiKey),
  defaultErrorStatus: 500,
  defaultErrorCode: "execution_failed",
  onRequest: async (req, res, target) => {
    if (req.method !== "POST" || target.pathname !== "/v1/execute") {
      return sendJson(res, 404, { error: "not_found" });
    }
    if (active >= 2) return sendJson(res, 429, { error: "worker_busy" });
    active += 1;
    try {
      const input = await readJsonBody(req, {
        maxBytes: 256 * 1024,
        requirePlainObject: true,
        allowedKeys: ["principal", "argv"],
        invalidObjectCode: "invalid_request",
      });
      validatePrincipal(input.principal);
      const reqKey = gatewayMode === "direct" ? safeHeaderCredential(req.headers["x-tugantry-upstream-credential"]) : "";
      const effectiveKey = gatewayMode !== "direct" ? apiKey : (reqKey || apiKey);
      if (!effectiveKey) throw fault(403, "qichacha_not_authorized");
      return sendJson(res, 200, await execute(input, req, effectiveKey));
    } finally {
      active -= 1;
    }
  },
});
server.listen(port, "0.0.0.0");
installShutdownHandlers(server, () => {
  for (const child of children) child.kill("SIGTERM");
});

function initializeConfig(targetHome, key) {
  mkdirSync(`${targetHome}/.qcc/cache`, { recursive: true, mode: 0o700 });
  writeFileSync(`${targetHome}/.qcc/config.json`, JSON.stringify({
    version: "2.1",
    mcp: { enabled: true, baseUrl: gatewayMode !== "direct" ? gatewayURL : "https://agent.qcc.com/mcp", authorization: `Bearer ${key}`, timeout: 30000 },
  }), { mode: 0o600 });
}

function scopedHomeForKey(effectiveKey) {
  if (apiKey && effectiveKey === apiKey) return home;
  return `/tmp/qichacha-home-${createHash("sha256").update(effectiveKey).digest("hex").slice(0, 16)}`;
}

function safeHeaderCredential(header) {
  if (header === undefined) return "";
  if (typeof header !== "string") throw fault(400, "invalid_credential");
  const trimmed = header.trim();
  if (!trimmed) return "";
  if (trimmed.length < 8 || trimmed.length > 4096 || /[\r\n\0]/u.test(trimmed)) throw fault(400, "invalid_credential");
  return trimmed;
}

function loadAPIKey() {
  const file = process.env.QICHACHA_API_KEY_FILE || "";
  if (file && process.env.QICHACHA_API_KEY) throw new Error("configure only one Qichacha API key source");
  return (file ? readFileSync(file, "utf8") : (process.env.QICHACHA_API_KEY || "")).trim();
}

function execute(input, req, effectiveKey) {
  validatePrincipal(input.principal);
  let policy;
  try { policy = validateQichachaArgs(input.argv); } catch (error) { throw fault(400, error.message.includes("allowlist") ? "tool_not_enabled" : "invalid_argv"); }
  if (policy.kind !== "read") throw fault(400, "unsupported_command");
  const targetHome = scopedHomeForKey(effectiveKey);
  if (!initializedHomes.has(targetHome)) {
    initializeConfig(targetHome, effectiveKey);
    initializedHomes.add(targetHome);
  }
  return new Promise((resolve, reject) => {
    const child = spawn(executable, input.argv, {
      cwd: "/tmp", shell: false, stdio: ["ignore", "pipe", "pipe"],
      env: { PATH: "/usr/local/bin:/usr/bin:/bin", HOME: targetHome, LANG: "C.UTF-8", NO_UPDATE_NOTIFIER: "1" },
    });
    children.add(child);
    const stdout = []; const stderr = []; let bytes = 0; let timedOut = false; let settled = false;
    const collect = (target) => (chunk) => { bytes += chunk.length; if (bytes > 8 * 1024 * 1024) child.kill("SIGKILL"); else target.push(chunk); };
    child.stdout.on("data", collect(stdout)); child.stderr.on("data", collect(stderr));
    const timer = setTimeout(() => { timedOut = true; child.kill("SIGKILL"); }, 120_000);
    const disconnected = () => { if (!settled) child.kill("SIGTERM"); };
    req.once("aborted", disconnected); req.socket.once("close", disconnected);
    child.once("error", reject);
    child.once("close", (code) => {
      settled = true; children.delete(child); clearTimeout(timer);
      req.off("aborted", disconnected); req.socket.off("close", disconnected);
      if (timedOut) reject(fault(504, "execution_timeout"));
      else if (bytes > 8 * 1024 * 1024) reject(fault(413, "output_too_large"));
      else resolve({ exitCode: code ?? 1, stdout: redact(Buffer.concat(stdout).toString("utf8"), effectiveKey), stderr: redact(Buffer.concat(stderr).toString("utf8"), effectiveKey) });
    });
  });
}

function redact(value, key = "") {
  let out = apiKey ? value.replaceAll(apiKey, "[REDACTED]") : value;
  if (key && key !== apiKey) out = out.replaceAll(key, "[REDACTED]");
  return out;
}
