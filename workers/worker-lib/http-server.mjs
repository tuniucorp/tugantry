import { createHash, timingSafeEqual } from "node:crypto";
import { createServer } from "node:http";

/**
 * Creates a structured HTTP error carrying HTTP status and machine-readable code.
 */
export function fault(status, code) {
  const err = new Error(code);
  err.status = status;
  err.code = code;
  return err;
}

/**
 * Writes a JSON response with explicit content-length and optional no-store cache control.
 */
export function sendJson(res, status, value, { noStore = false } = {}) {
  if (res.destroyed || res.writableEnded) return;
  const body = Buffer.from(JSON.stringify(value));
  const headers = {
    "content-type": "application/json",
    "content-length": body.length,
  };
  if (noStore) headers["cache-control"] = "no-store";
  res.writeHead(status, headers);
  res.end(body);
}

/**
 * Validates an HTTP Authorization header against an expected bearer token using
 * SHA-256 digests and timingSafeEqual.
 */
export function isBearerAuthorized(header, token, { requirePrefix = false, trimToken = false } = {}) {
  if (!token || typeof header !== "string") return false;
  if (requirePrefix && !header.startsWith("Bearer ")) return false;
  let supplied = header.startsWith("Bearer ") ? header.slice(7) : header;
  if (trimToken) supplied = supplied.trim();
  if (!supplied) return false;
  const digestA = createHash("sha256").update(supplied, "utf8").digest();
  const digestB = createHash("sha256").update(token, "utf8").digest();
  return timingSafeEqual(digestA, digestB);
}

/**
 * Reads an HTTP request body up to maxBytes into a single Buffer.
 */
export async function readBinaryBody(
  req,
  {
    maxBytes,
    tooLargeCode = "input_too_large",
    allowEmpty = true,
    emptyCode = "empty_input",
    checkContentLength = false,
  } = {},
) {
  if (checkContentLength && req.headers["content-length"] !== undefined) {
    const declared = Number(req.headers["content-length"] || 0);
    if (!Number.isSafeInteger(declared) || declared < 0 || declared > maxBytes) {
      throw fault(413, tooLargeCode);
    }
  }
  const chunks = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > maxBytes) throw fault(413, tooLargeCode);
    chunks.push(chunk);
  }
  if (!allowEmpty && size === 0) throw fault(400, emptyCode);
  return Buffer.concat(chunks, size);
}

/**
 * Reads and parses a bounded JSON HTTP request body with optional schema checks and timeout budget.
 */
export async function readJsonBody(
  req,
  {
    maxBytes,
    tooLargeCode = "request_too_large",
    invalidJsonCode = "invalid_json",
    invalidObjectCode = invalidJsonCode,
    requirePlainObject = false,
    allowedKeys = null,
    forbiddenKeys = null,
    budgetMs = undefined,
  } = {},
) {
  const timer =
    budgetMs === undefined
      ? null
      : setTimeout(() => req.destroy(fault(408, "request_timeout")), budgetMs);
  try {
    const chunks = [];
    let size = 0;
    for await (const chunk of req) {
      size += chunk.length;
      if (size > maxBytes) throw fault(413, tooLargeCode);
      chunks.push(chunk);
    }
    let value;
    try {
      value = JSON.parse(Buffer.concat(chunks, size).toString("utf8"));
    } catch {
      throw fault(400, invalidJsonCode);
    }
    if (requirePlainObject && (!value || typeof value !== "object" || Array.isArray(value))) {
      throw fault(400, invalidObjectCode);
    }
    if (allowedKeys) {
      const allowed = allowedKeys instanceof Set ? allowedKeys : new Set(allowedKeys);
      if (Object.keys(value).some((key) => !allowed.has(key))) {
        throw fault(400, invalidObjectCode);
      }
    }
    if (forbiddenKeys) {
      for (const key of forbiddenKeys) {
        if (value[key] != null) throw fault(400, invalidObjectCode);
      }
    }
    return value;
  } finally {
    if (timer) clearTimeout(timer);
  }
}

/**
 * Validates a worker principal identifier.
 */
export function validatePrincipal(value, { relaxed = false } = {}) {
  if (typeof value !== "string") throw fault(400, "invalid_principal");
  const ok = relaxed
    ? Boolean(value.trim()) && value.length <= 256 && !/[\u0000-\u001f\u007f]/u.test(value)
    : /^[A-Za-z0-9._:@/-]{1,256}$/.test(value);
  if (!ok) throw fault(400, "invalid_principal");
  return value;
}

/**
 * Creates a standard authenticated HTTP worker server with /healthz, optional /v1/status,
 * Bearer auth, and unified error/JSON serialization.
 */
export function createWorkerHttpServer({
  token,
  noStore = false,
  requireBearerPrefix = false,
  trimBearerToken = false,
  unauthenticatedRoute = null,
  status = null,
  defaultErrorStatus = 500,
  defaultErrorCode = "worker_failed",
  onRequest,
}) {
  return createServer(async (req, res) => {
    const target = new URL(req.url || "/", "http://worker.local");
    if (unauthenticatedRoute) {
      const handled = await unauthenticatedRoute(req, res, target);
      if (handled) return;
    } else if (req.method === "GET" && target.pathname === "/healthz") {
      return sendJson(res, 200, { ok: true }, { noStore });
    }
    if (
      !isBearerAuthorized(req.headers.authorization, token, {
        requirePrefix: requireBearerPrefix,
        trimToken: trimBearerToken,
      })
    ) {
      return sendJson(res, 401, { error: "unauthorized" }, { noStore });
    }
    if (status !== null && status !== undefined && req.method === "GET" && target.pathname === "/v1/status") {
      const envConfigured =
        typeof status === "function" ? Boolean(await status()) : Boolean(status.envConfigured);
      return sendJson(res, 200, { ok: true, envConfigured }, { noStore });
    }
    try {
      await onRequest(req, res, target);
    } catch (error) {
      if (!res.headersSent) {
        const code =
          typeof defaultErrorCode === "function"
            ? defaultErrorCode(error)
            : error?.code || defaultErrorCode;
        const httpStatus =
          typeof defaultErrorStatus === "function"
            ? defaultErrorStatus(error)
            : error?.status || defaultErrorStatus;
        sendJson(res, httpStatus, { error: code }, { noStore });
      } else {
        res.destroy();
      }
    }
  });
}

/**
 * Registers SIGTERM/SIGINT graceful shutdown handlers and waits for async cleanup
 * before closing the HTTP server and exiting cleanly.
 */
export function installShutdownHandlers(server, onShutdown = null) {
  let shuttingDown = false;
  for (const signal of ["SIGTERM", "SIGINT"]) {
    process.once(signal, () => {
      if (shuttingDown) return;
      shuttingDown = true;
      const cleanup = onShutdown ? onShutdown(signal) : null;
      if (cleanup && typeof cleanup.then === "function") {
        Promise.resolve(cleanup).finally(() => server.close(() => process.exit(0)));
      } else {
        server.close(() => process.exit(0));
      }
    });
  }
}
