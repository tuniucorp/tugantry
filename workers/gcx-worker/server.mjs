#!/usr/bin/env node
import { spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { isIP } from "node:net";
import { pathToFileURL } from "node:url";
import {
  createWorkerHttpServer,
  fault,
  installShutdownHandlers,
  readJsonBody,
  sendJson,
  validatePrincipal,
} from "../worker-lib/http-server.mjs";
import { validateGcxArgs } from "../../runtime/gcx-policy.mjs";

const MAX_BODY_BYTES = 1024 * 1024;
const MAX_OUTPUT_BYTES = 8 * 1024 * 1024;
const DEFAULT_PORT = 8797;
const DEFAULT_TIMEOUT_MS = 180_000;
const DEFAULT_MAX_CONCURRENT = 4;

function readStaticDefaultCredentials(env) {
  const out = {};
  const raw = String(env.GRAFANA_DEFAULT_CREDENTIALS || "").trim();
  if (raw) {
    try {
      const parsed = JSON.parse(raw);
      applyCredObject(out, parsed);
    } catch {
      // Ignore malformed env JSON; /v1/status stays false unless valid fields exist.
    }
  }
  applyCredObject(out, {
    GRAFANA_SERVER: env.GRAFANA_SERVER,
    GRAFANA_TOKEN: env.GRAFANA_TOKEN,
    GRAFANA_ORG_ID: env.GRAFANA_ORG_ID,
    GRAFANA_CLOUD_TOKEN: env.GRAFANA_CLOUD_TOKEN,
    GRAFANA_CLOUD_STACK: env.GRAFANA_CLOUD_STACK,
  });
  return out;
}

function applyCredObject(target, src) {
  if (!src || typeof src !== "object" || Array.isArray(src)) return;
  const mapping = [
    ["GRAFANA_SERVER", ["GRAFANA_SERVER", "server"]],
    ["GRAFANA_TOKEN", ["GRAFANA_TOKEN", "token"]],
    ["GRAFANA_ORG_ID", ["GRAFANA_ORG_ID", "orgId"]],
    ["GRAFANA_CLOUD_TOKEN", ["GRAFANA_CLOUD_TOKEN", "cloudToken"]],
    ["GRAFANA_CLOUD_STACK", ["GRAFANA_CLOUD_STACK", "cloudStack"]],
  ];
  for (const [envKey, keys] of mapping) {
    for (const key of keys) {
      const v = typeof src[key] === "string" ? src[key].trim() : "";
      if (v) {
        target[envKey] = envKey === "GRAFANA_SERVER" ? v.replace(/\/+$/u, "") : v;
        break;
      }
    }
  }
}

export function validGrafanaServerURL(raw) {
  if (typeof raw !== "string") return false;
  const trimmed = raw.trim().replace(/\/+$/u, "");
  if (trimmed.length < 8 || trimmed.length > 512 || /[\u0000-\u001f\u007f\s]/u.test(trimmed)) return false;
  let parsed;
  try {
    parsed = new URL(trimmed);
  } catch {
    return false;
  }
  if ((parsed.protocol !== "https:" && parsed.protocol !== "http:") || !parsed.hostname || parsed.username || parsed.password || parsed.search || parsed.hash) {
    return false;
  }
  const host = parsed.hostname.replace(/^\[|\]$/gu, "").toLowerCase();
  if (host === "metadata.google.internal" || host === "169.254.169.254") return false;
  const ipKind = isIP(host);
  if (ipKind === 4 && host.startsWith("169.254.")) return false;
  if (ipKind === 6 && /^fe[89ab][0-9a-f]:/iu.test(host)) return false;
  return true;
}

export function validSecretValue(raw) {
  if (typeof raw !== "string") return false;
  const trimmed = raw.trim();
  return trimmed.length >= 8 && trimmed.length <= 4096 && !/[\u0000-\u001f\u007f\s]/u.test(trimmed);
}

export function createWorkerServer(options = {}) {
  const env = options.env || process.env;
  const token = String(options.token ?? env.GCX_WORKER_TOKEN ?? "").trim();
  if (token.length < 32) {
    throw new Error("GCX_WORKER_TOKEN must contain at least 32 characters");
  }
  const executable = String(options.executable ?? env.GCX_EXECUTABLE ?? "/usr/local/bin/gcx");
  const timeoutMs = Number(options.timeoutMs ?? env.GCX_TIMEOUT_MS ?? DEFAULT_TIMEOUT_MS);
  const maxConcurrent = Number(options.maxConcurrent ?? env.GCX_MAX_CONCURRENT ?? DEFAULT_MAX_CONCURRENT);
  const defaultCreds = options.defaultCredentials ?? readStaticDefaultCredentials(env);

  let active = 0;
  const children = new Set();

  const server = createWorkerHttpServer({
    token,
    requireBearerPrefix: true,
    trimBearerToken: true,
    status: () => Boolean(
      validGrafanaServerURL(defaultCreds.GRAFANA_SERVER) && validSecretValue(defaultCreds.GRAFANA_TOKEN),
    ),
    defaultErrorStatus: 500,
    defaultErrorCode: "execution_failed",
    onRequest: async (req, res, target) => {
      if (req.method !== "POST" || target.pathname !== "/v1/execute") {
        return sendJson(res, 404, { error: "not_found" });
      }
      if (active >= maxConcurrent) {
        return sendJson(res, 429, { error: "worker_busy" });
      }
      active += 1;
      try {
        const input = await readJsonBody(req, {
          maxBytes: MAX_BODY_BYTES,
          tooLargeCode: "payload_too_large",
          requirePlainObject: true,
        });
        validatePrincipal(input.principal, { relaxed: true });
        validateExecuteArgs(input.argv);
        const creds = resolveGrafanaCredentials(req.headers, input.environment, defaultCreds);
        return sendJson(res, 200, await executeGcx(executable, input.argv, creds, timeoutMs, children));
      } finally {
        active -= 1;
      }
    },
  });

  server.on("close", () => {
    for (const child of children) {
      child.kill("SIGTERM");
    }
  });

  return server;
}

function resolveGrafanaCredentials(headers, requestEnv, defaultCreds) {
  const merged = { ...defaultCreds };
  if (requestEnv && typeof requestEnv === "object" && !Array.isArray(requestEnv)) {
    applyCredObject(merged, requestEnv);
  }
  const headerRaw = headers["x-tugantry-plugin-credentials"] ?? headers["x-tugantry-upstream-credential"];
  if (typeof headerRaw === "string" && headerRaw.trim()) {
    try {
      const parsed = JSON.parse(headerRaw.trim());
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
        throw fault(400, "invalid_credential");
      }
      applyCredObject(merged, parsed);
    } catch (error) {
      if (error.code === "invalid_credential") throw error;
      throw fault(400, "invalid_credential");
    }
  }
  if (!validGrafanaServerURL(merged.GRAFANA_SERVER) || !validSecretValue(merged.GRAFANA_TOKEN)) {
    throw fault(403, "grafana_not_authorized");
  }
  if (merged.GRAFANA_ORG_ID !== undefined && merged.GRAFANA_ORG_ID !== "" && !/^[0-9]{1,12}$/u.test(merged.GRAFANA_ORG_ID)) {
    throw fault(400, "invalid_credential");
  }
  return merged;
}

function validateExecuteArgs(args) {
  let policy;
  try {
    policy = validateGcxArgs(args);
  } catch {
    throw fault(400, "invalid_argv");
  }
  if (policy.kind === "local") {
    throw fault(400, "invalid_argv");
  }
}

function executeGcx(executable, argv, creds, timeoutMs, children) {
  const ephemeralHome = mkdtempSync("/tmp/gcx-home-");
  const childEnv = {
    PATH: "/usr/local/bin:/usr/bin:/bin",
    HOME: ephemeralHome,
    LANG: "C.UTF-8",
    NO_COLOR: "1",
    GRAFANA_SERVER: creds.GRAFANA_SERVER,
    GRAFANA_TOKEN: creds.GRAFANA_TOKEN,
  };
  if (creds.GRAFANA_ORG_ID) childEnv.GRAFANA_ORG_ID = creds.GRAFANA_ORG_ID;
  if (creds.GRAFANA_CLOUD_TOKEN) childEnv.GRAFANA_CLOUD_TOKEN = creds.GRAFANA_CLOUD_TOKEN;
  if (creds.GRAFANA_CLOUD_STACK) childEnv.GRAFANA_CLOUD_STACK = creds.GRAFANA_CLOUD_STACK;

  const secrets = [creds.GRAFANA_TOKEN, creds.GRAFANA_CLOUD_TOKEN].filter(Boolean);

  return new Promise((resolve, reject) => {
    const child = spawn(executable, argv, {
      cwd: "/tmp",
      shell: false,
      stdio: ["ignore", "pipe", "pipe"],
      env: childEnv,
    });
    children.add(child);
    const stdout = [];
    const stderr = [];
    let bytes = 0;
    let timedOut = false;
    let overflowed = false;
    let settled = false;

    const cleanup = () => {
      children.delete(child);
      try {
        rmSync(ephemeralHome, { recursive: true, force: true });
      } catch {}
    };

    const collect = (target) => (chunk) => {
      bytes += chunk.length;
      if (bytes > MAX_OUTPUT_BYTES) {
        overflowed = true;
        child.kill("SIGKILL");
      } else {
        target.push(chunk);
      }
    };
    child.stdout.on("data", collect(stdout));
    child.stderr.on("data", collect(stderr));

    const timer = setTimeout(() => {
      timedOut = true;
      child.kill("SIGKILL");
    }, timeoutMs);

    child.on("error", () => {
      clearTimeout(timer);
      cleanup();
      if (!settled) {
        settled = true;
        reject(fault(502, "gcx_execution_failed"));
      }
    });

    child.on("close", (code, signal) => {
      clearTimeout(timer);
      cleanup();
      if (settled) return;
      settled = true;
      if (timedOut) return reject(fault(504, "gcx_timeout"));
      if (overflowed) return reject(fault(502, "gcx_output_too_large"));
      if (signal && code === null) return reject(fault(502, "gcx_terminated"));
      resolve({
        exitCode: Number.isInteger(code) ? code : 1,
        stdout: redactSecrets(Buffer.concat(stdout).toString("utf8"), secrets),
        stderr: redactSecrets(Buffer.concat(stderr).toString("utf8"), secrets),
      });
    });
  });
}

function redactSecrets(text, secrets) {
  let out = text;
  for (const s of secrets) {
    if (s && s.length >= 4) {
      out = out.replaceAll(s, "[REDACTED]");
    }
  }
  return out;
}

const isMain = Boolean(process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href);
if (isMain) {
  const port = Number(process.env.PORT || DEFAULT_PORT);
  const server = createWorkerServer();
  server.listen(port, "0.0.0.0");
  installShutdownHandlers(server);
}
