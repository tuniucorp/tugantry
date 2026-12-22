#!/usr/bin/env node
import { spawn } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { accessSync, constants as fsConstants } from "node:fs";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import {
  createWorkerHttpServer,
  fault,
  installShutdownHandlers,
  readJsonBody,
  sendJson,
  validatePrincipal,
} from "../worker-lib/http-server.mjs";
import { AuthSessions } from "./auth-sessions.mjs";
import { readResources } from "./resources.mjs";
const { XiaohongshuQrAuth } = await import(process.env.XHS_AUTH_MODULE || "./xhs-auth.mjs");

const port = Number(process.env.PORT || 8795);
const token = process.env.XIAOHONGSHU_WORKER_TOKEN || "";
const executable = process.env.XHS_EXECUTABLE || "/opt/tugantry/xiaohongshu/.venv/bin/xhs";
const python = process.env.XHS_PYTHON || "/opt/tugantry/xiaohongshu/.venv/bin/python";
const adapter = process.env.XHS_AUTH_ADAPTER || "/opt/tugantry/xiaohongshu/xhs-auth.py";
const camoufoxExecutable = process.env.CAMOUFOX_EXECUTABLE || "/opt/tugantry/xiaohongshu/camoufox/camoufox-bin";
// Base64 expands the validated 32 MiB attachment budget by roughly one third.
const maxRequest = 48 * 1024 * 1024;
const maxOutput = 4 * 1024 * 1024;
const allowedCommands = new Set([
  "search", "read", "comments", "user", "user-posts", "feed", "hot", "status",
  "whoami", "favorites", "my-notes", "notifications", "unread", "topics",
  "search-user", "sub-comments", "comment", "delete", "delete-comment",
  "favorite", "unfavorite", "follow", "unfollow", "like", "reply", "post",
]);
const auth = new AuthSessions({ browserReady, observeResources: readResources, createAuth: (options) => new XiaohongshuQrAuth({ ...options, python, adapter, camoufoxExecutable, observeVerification: true, allowSmsInput: true }) });
const localBundles = new Map();
let activeExecutions = 0;
const activeChildren = new Set();

if (!Number.isInteger(port) || port < 1 || port > 65535) throw new Error("invalid PORT");
if (token.length < 32) throw new Error("XIAOHONGSHU_WORKER_TOKEN must contain at least 32 characters");

const server = createWorkerHttpServer({
  token,
  noStore: true,
  defaultErrorStatus: 500,
  defaultErrorCode: "worker_failed",
  onRequest: async (req, res, target) => {
    const readJSON = (limit = maxRequest) => readJsonBody(req, { maxBytes: limit });
    if (req.method === "POST" && target.pathname === "/v1/auth/start") {
      return sendJson(res, 200, await startAuth(await readJSON(), { traceID: req.headers["x-trace-id"], username: req.headers["x-tugantry-domain-username"] }), { noStore: true });
    }
    if (req.method === "POST" && target.pathname === "/v1/auth/status") {
      return sendJson(res, 200, statusAuth(await readJSON()), { noStore: true });
    }
    if (req.method === "POST" && target.pathname === "/v1/auth/ack") {
      return sendJson(res, 200, await ackAuth(await readJSON()), { noStore: true });
    }
    if (req.method === "POST" && target.pathname === "/v1/auth/observation") {
      const input = await readJSON(1024);
      if (!input || typeof input !== "object" || Object.keys(input).some(key => !["principal", "authorizationId"].includes(key)) || typeof input.authorizationId !== "string" || !/^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/.test(input.authorizationId)) throw fault(400, "invalid_request");
      return sendJson(res, 200, auth.observation(validatePrincipal(input.principal), input.authorizationId), { noStore: true });
    }
    if (req.method === "POST" && target.pathname === "/v1/auth/sms") {
      const input = await readJSON(1024);
      if (!input || typeof input !== "object" || Array.isArray(input) || Object.keys(input).some(key => !["principal", "authorizationId", "challengeId", "submissionId", "code"].includes(key))) throw fault(400, "invalid_request");
      try { return sendJson(res, 200, auth.submitSMS(validatePrincipal(input.principal), input), { noStore: true }); }
      finally { input.code = ""; }
    }
    if (req.method === "POST" && target.pathname === "/v1/execute") {
      if (activeExecutions >= 2) return sendJson(res, 429, { error: "worker_busy" }, { noStore: true });
      activeExecutions += 1;
      try { return sendJson(res, 200, await execute(await readJSON(), req.headers["x-trace-id"]), { noStore: true }); }
      finally { activeExecutions -= 1; }
    }
    return sendJson(res, 404, { error: "not_found" }, { noStore: true });
  },
});
server.listen(port, "0.0.0.0");
installShutdownHandlers(server, async () => {
  await auth.close();
  for (const child of activeChildren) child.kill("SIGTERM");
});

async function startAuth(input, correlation) {
  const principal = validatePrincipal(input.principal);
  return auth.start(principal, correlation);
}
function statusAuth(input) {
  const principal = validatePrincipal(input.principal);
  const state = auth.status(principal);
  if (state) return state;
  if (validBundle(input.bundle || "", false) || localBundles.has(principal)) return { state: "authorized" };
  return { state: "not_authorized" };
}
async function ackAuth(input) {
  const principal = validatePrincipal(input.principal);
  if (typeof input.attemptId !== "string" || !/^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/.test(input.attemptId)) throw fault(400, "invalid_attempt");
  return auth.acknowledge(principal, input.attemptId, input.retainBundle === true ? (bundle) => {
    validBundle(bundle, true);
    localBundles.set(principal, bundle);
  } : undefined);
}
async function execute(input, traceID) {
  const principal = validatePrincipal(input.principal);
  const bundle = input.bundle || localBundles.get(principal) || "";
  const cookies = validBundle(bundle, true);
  const argv = validateArgv(input.argv);
  const root = await mkdtemp(join(tmpdir(), "tugantry-xhs-run-"));
  try {
    const home = join(root, "home");
    const cookieDir = join(home, ".xiaohongshu-cli");
    await mkdir(cookieDir, { recursive: true, mode: 0o700 });
    await writeFile(join(cookieDir, "cookies.json"), JSON.stringify(cookies), { mode: 0o600 });
    const attachments = await materializeAttachments(root, input.attachments, argv);
    return await spawnCLI(attachments.argv, home, principal, traceID);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
}
function validateArgv(value) {
  if (!Array.isArray(value) || value.length < 1 || value.length > 64) throw fault(400, "invalid_argv");
  const argv = value.map((item) => {
    if (typeof item !== "string" || item.length < 1 || item.length > 8192 || /[\u0000-\u001f\u007f]/.test(item)) throw fault(400, "invalid_argv");
    return item;
  });
  if (!allowedCommands.has(argv[0])) throw fault(400, "unsupported_command");
  if (argv.some((arg) => ["--cookie-source", "--verbose", "-v"].includes(arg))) throw fault(400, "unsupported_option");
  if (argv[0] === "post") {
    let images = 0;
    for (let index = 1; index < argv.length; index += 1) {
      if (argv[index] !== "--images") continue;
      const value = argv[++index];
      if (typeof value !== "string" || !value.startsWith("attachment:")) throw fault(400, "invalid_image_reference");
      images += 1;
    }
    if (images === 0) throw fault(400, "missing_image");
  }
  return argv;
}
async function materializeAttachments(root, value, argv) {
  const attachments = Array.isArray(value) ? value : [];
  if (attachments.length > 9) throw fault(400, "invalid_attachments");
  const replacements = new Map();
  let total = 0;
  for (const item of attachments) {
    if (!item || typeof item.id !== "string" || !/^[a-f0-9]{16}$/.test(item.id) || typeof item.name !== "string" || !/^[A-Za-z0-9._-]{1,128}$/.test(item.name)) throw fault(400, "invalid_attachments");
    const body = Buffer.from(String(item.base64 || ""), "base64");
    total += body.length;
    if (!body.length || body.length > 20 * 1024 * 1024 || total > 32 * 1024 * 1024) throw fault(413, "attachments_too_large");
    const path = join(root, `${item.id}-${item.name}`);
    await writeFile(path, body, { mode: 0o600 });
    replacements.set(`attachment:${item.id}`, path);
  }
  const rewritten = argv.map((arg) => replacements.get(arg) || arg);
  if (rewritten.some((arg) => arg.startsWith("attachment:"))) throw fault(400, "missing_attachment");
  if (attachments.length && argv[0] !== "post") throw fault(400, "unexpected_attachments");
  return { argv: rewritten };
}
function spawnCLI(argv, home, principal, traceID) {
  return new Promise((resolve, reject) => {
    const started = performance.now();
    const diagnostic = ["status", "whoami"].includes(argv[0]) ? {
      executionId: randomUUID(), command: argv[0],
      resource_key_hash: createHash("sha256").update(principal).digest("hex").slice(0, 24),
      ...(typeof traceID === "string" && /^[0-9a-f]{32}$/.test(traceID) ? { trace_id: traceID } : {}),
    } : null;
    const record = (event, fields = {}) => {
      if (!diagnostic) return;
      try {
        console.log(JSON.stringify({ event, ...diagnostic, timestampMs: Date.now(),
          activeCLIProcesses: [...activeChildren].filter(child => child.pid !== undefined && child.exitCode === null && child.signalCode === null).length,
          authAdmissionActive: auth.active !== null, authProcessRunning: Boolean(auth.active?.qr?.running),
          samePrincipalAuth: auth.active?.principal === principal, resources: readResources(), ...fields }));
      } catch {}
    };
    const child = spawn(executable, argv, {
      env: {
        PATH: "/usr/local/bin:/usr/bin:/bin", HOME: home, LANG: "C.UTF-8",
        HTTP_PROXY: process.env.HTTP_PROXY || "", HTTPS_PROXY: process.env.HTTPS_PROXY || "",
        NO_PROXY: process.env.NO_PROXY || "", http_proxy: process.env.http_proxy || "",
        https_proxy: process.env.https_proxy || "", no_proxy: process.env.no_proxy || "",
      },
      stdio: ["ignore", "pipe", "pipe"],
    });
    activeChildren.add(child);
    child.once("spawn", () => record("xhs_cli_started"));
    const stdout = []; const stderr = []; let size = 0; let timedOut = false;
    const collect = (target) => (chunk) => {
      size += chunk.length;
      if (size > maxOutput) child.kill("SIGKILL");
      else target.push(chunk);
    };
    child.stdout.on("data", collect(stdout));
    child.stderr.on("data", collect(stderr));
    const timer = setTimeout(() => { timedOut = true; child.kill("SIGKILL"); }, 120_000);
    child.once("error", error => {
      record("xhs_cli_start_failed", { failure: ["ENOENT", "EACCES", "EMFILE", "ENOMEM"].includes(error.code) ? error.code : "unavailable" });
      reject(error);
    });
    child.once("close", (code, signal) => {
      activeChildren.delete(child);
      clearTimeout(timer);
      const output = Buffer.concat(stdout).toString("utf8");
      record("xhs_cli_finished", { elapsedMs: Math.round(performance.now() - started), exitCode: code,
        signal: signal === null ? null : ["SIGKILL", "SIGTERM", "SIGABRT", "SIGSEGV", "SIGBUS", "SIGILL"].includes(signal) ? signal : "other",
        timedOut, outputLimitExceeded: size > maxOutput, ...(diagnostic ? safeCLIOutput(output) : {}) });
      if (timedOut) reject(fault(504, "execution_timeout"));
      else if (size > maxOutput) reject(fault(413, "output_too_large"));
      else resolve({ exitCode: code ?? 1, stdout: output, stderr: Buffer.concat(stderr).toString("utf8") });
    });
  });
}
function safeCLIOutput(stdout) {
  const result = { jsonParsed: false, cliError: "unavailable" };
  if (Buffer.byteLength(stdout) > 64 * 1024) return result;
  try {
    const payload = JSON.parse(stdout);
    result.jsonParsed = true;
    const code = payload?.ok === false ? payload.error?.code : undefined;
    if (["not_authenticated", "verification_required", "ip_blocked", "signature_error", "unsupported_operation", "api_error", "unknown_error"].includes(code)) result.cliError = code;
  } catch {}
  return result;
}
function validBundle(value, required) {
  if (!value) {
    if (required) throw fault(401, "not_authorized");
    return null;
  }
  let parsed;
  try { parsed = JSON.parse(Buffer.from(value, "base64").toString("utf8")); } catch { throw fault(400, "invalid_bundle"); }
  const allowed = new Set(["a1", "webId", "web_session", "web_session_sec", "id_token", "websectiga", "sec_poison_id", "xsecappid", "gid", "abRequestId", "webBuild", "loadts", "saved_at"]);
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed) || !parsed.a1 || !parsed.web_session) throw fault(400, "invalid_bundle");
  for (const [key, item] of Object.entries(parsed)) {
    if (!allowed.has(key) || (key !== "saved_at" && (typeof item !== "string" || !item || item.length > 8192)) || (key === "saved_at" && typeof item !== "number")) throw fault(400, "invalid_bundle");
  }
  return parsed;
}
function browserReady() {
  try {
    accessSync(camoufoxExecutable, fsConstants.R_OK | fsConstants.X_OK);
    return true;
  } catch {
    return false;
  }
}
