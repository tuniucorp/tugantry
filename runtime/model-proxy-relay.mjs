import { randomBytes, timingSafeEqual } from "node:crypto";
import { createServer } from "node:http";
import { readModelRequest, MAX_MODEL_REQUEST_BYTES } from "./model-request-body.mjs";

const ALLOWED_INFERENCE_PATHS = new Set([
  "/responses",
  "/chat/completions",
  "/completions",
  "/messages",
  "/embeddings",
]);

const DEFAULT_IDLE_TIMEOUT_MS = 300_000;

export function isApprovedModelProxyUpstreamURL(value) {
  try {
    const parsed = new URL(String(value || "").trim());
    return ["http:", "https:"].includes(parsed.protocol)
      && Boolean(parsed.host)
      && !parsed.username
      && !parsed.password
      && !parsed.search
      && !parsed.hash;
  } catch {
    return false;
  }
}

export class ModelProxyRelay {
  constructor({ upstreamBaseURL, runtimeToken, defaultPrincipal = "", fetchFn = fetch, idleTimeoutMs = DEFAULT_IDLE_TIMEOUT_MS } = {}) {
    if (!isApprovedModelProxyUpstreamURL(upstreamBaseURL)) {
      throw new Error("model_proxy_upstream_not_allowed");
    }
    if (typeof runtimeToken !== "string" || runtimeToken.length < 24) {
      throw new Error("model_proxy_runtime_token_required");
    }
    if (!Number.isSafeInteger(idleTimeoutMs) || idleTimeoutMs < 1 || idleTimeoutMs > 2_147_483_647) {
      throw new Error("invalid_upstream_idle_timeout");
    }
    this.upstreamBaseURL = String(upstreamBaseURL).trim().replace(/\/+$/u, "");
    this.runtimeToken = runtimeToken;
    this.defaultPrincipal = String(defaultPrincipal || "").trim();
    this.fetchFn = fetchFn;
    this.idleTimeoutMs = idleTimeoutMs;
    this.clientKey = randomBytes(32).toString("base64url");
    this.activeRequests = new Set();
    this.server = null;
    this.starting = null;
    this.baseURL = "";
  }

  async start() {
    if (this.server) return this.baseURL;
    if (this.starting) return this.starting;
    this.starting = new Promise((resolve, reject) => {
      const server = createServer((req, res) => void this.#handle(req, res));
      server.once("error", reject);
      server.listen(0, "127.0.0.1", () => {
        server.removeListener("error", reject);
        this.server = server;
        this.baseURL = `http://127.0.0.1:${server.address().port}`;
        resolve(this.baseURL);
      });
    });
    try {
      return await this.starting;
    } finally {
      this.starting = null;
    }
  }

  async stop() {
    const server = this.server;
    this.server = null;
    this.baseURL = "";
    for (const controller of this.activeRequests) {
      controller.abort();
    }
    if (server) {
      await new Promise((resolve) => server.close(resolve));
    }
  }

  baseURLFor(principal = "") {
    if (!this.baseURL) {
      throw new Error("model_proxy_relay_not_started");
    }
    const trimmed = String(principal || this.defaultPrincipal || "").trim();
    if (!trimmed) {
      return this.baseURL;
    }
    return `${this.baseURL}/p/${encodeURIComponent(trimmed)}`;
  }

  #authorized(req) {
    const expectedBearer = Buffer.from(`Bearer ${this.clientKey}`);
    const authHeader = Buffer.from(typeof req.headers.authorization === "string" ? req.headers.authorization : "");
    if (authHeader.length === expectedBearer.length && timingSafeEqual(authHeader, expectedBearer)) {
      return true;
    }
    const expectedKey = Buffer.from(this.clientKey);
    const xApiKey = Buffer.from(typeof req.headers["x-api-key"] === "string" ? req.headers["x-api-key"] : "");
    return xApiKey.length === expectedKey.length && timingSafeEqual(xApiKey, expectedKey);
  }

  #resolveTarget(req) {
    let parsedURL;
    try {
      parsedURL = new URL(req.url || "/", "http://127.0.0.1");
    } catch {
      return { status: 400, error: "invalid_model_request_url" };
    }
    let pathname = parsedURL.pathname;
    if (pathname.includes("..") || /[\r\n\0\\]/u.test(pathname)) {
      return { status: 403, error: "model_proxy_path_forbidden" };
    }

    let principal = String(req.headers["x-tugantry-principal"] || this.defaultPrincipal || "").trim();
    if (pathname.startsWith("/p/")) {
      const restIndex = pathname.indexOf("/", 3);
      if (restIndex < 0) {
        return { status: 404, error: "model_proxy_path_not_found" };
      }
      const encodedPrincipal = pathname.slice(3, restIndex);
      pathname = pathname.slice(restIndex);
      try {
        principal = decodeURIComponent(encodedPrincipal).trim();
      } catch {
        return { status: 400, error: "invalid_runtime_principal" };
      }
    }

    if (!principal || principal.length > 256 || /[\r\n\0]/u.test(principal)) {
      return { status: 400, error: "missing_runtime_principal" };
    }
    const normalizedPath = pathname.startsWith("/v1/") ? pathname.slice(3) : pathname;
    if (!ALLOWED_INFERENCE_PATHS.has(normalizedPath)) {
      return { status: 403, error: "model_proxy_path_forbidden" };
    }
    return {
      principal,
      upstreamURL: `${this.upstreamBaseURL}${pathname}${parsedURL.search}`,
    };
  }

  async #handle(req, res) {
    if (req.method !== "POST") {
      return jsonError(res, 405, "method_not_allowed");
    }
    if (!this.#authorized(req)) {
      return jsonError(res, 401, "unauthorized");
    }
    const target = this.#resolveTarget(req);
    if (target.error) {
      return jsonError(res, target.status, target.error);
    }
    if (Number(req.headers["content-length"]) > MAX_MODEL_REQUEST_BYTES) {
      return jsonError(res, 413, "model_request_too_large");
    }

    const controller = new AbortController();
    this.activeRequests.add(controller);
    const abort = () => controller.abort();
    const stopInput = () => { if (!req.complete) req.destroy(); };
    controller.signal.addEventListener("abort", stopInput, { once: true });
    const disconnected = () => { if (!res.writableFinished) abort(); };
    req.once("aborted", abort);
    res.once("close", disconnected);

    let idleTimer;
    const touch = () => {
      clearTimeout(idleTimer);
      idleTimer = setTimeout(abort, this.idleTimeoutMs);
      idleTimer.unref?.();
    };
    req.on("data", touch);
    touch();

    try {
      let bodyText;
      try {
        const request = await readModelRequest(req);
        bodyText = typeof request.rawText === "string" ? request.rawText : JSON.stringify(request.body);
      } catch (error) {
        return jsonError(res, error?.message === "request_too_large" ? 413 : 400, error?.message || "invalid_model_request");
      }

      const headers = {
        "Content-Type": typeof req.headers["content-type"] === "string" ? req.headers["content-type"] : "application/json",
        Accept: typeof req.headers.accept === "string" ? req.headers.accept : "text/event-stream",
        "Accept-Encoding": "identity",
        "X-TuGantry-Runtime-Token": this.runtimeToken,
        "X-TuGantry-Principal": target.principal,
      };
      for (const passthrough of [
        "anthropic-version",
        "anthropic-beta",
        "x-litellm-session-id",
        "x-tugantry-call-source",
        "x-tugantry-model-call-id",
        "x-tugantry-http-attempt-id",
        "traceparent",
      ]) {
        const value = req.headers[passthrough];
        if (typeof value === "string" && value.trim() && !/[\r\n\0]/u.test(value)) {
          headers[passthrough] = value.trim();
        }
      }

      let upstream;
      try {
        upstream = await this.fetchFn(target.upstreamURL, {
          method: "POST",
          headers,
          body: bodyText,
          duplex: "half",
          signal: controller.signal,
        });
      } catch {
        return jsonError(res, 502, "model_proxy_upstream_unavailable");
      }

      touch();
      const contentType = upstream.headers.get("content-type") || "application/json";
      const responseHeaders = { "Content-Type": contentType };
      if (contentType.includes("text/event-stream")) {
        responseHeaders["Cache-Control"] = "no-cache, no-transform";
        responseHeaders.Connection = "keep-alive";
      }
      res.writeHead(upstream.status, responseHeaders);
      if (!upstream.body) {
        return res.end();
      }
      for await (const chunk of upstream.body) {
        touch();
        res.write(chunk);
      }
      return res.end();
    } catch {
      if (!res.headersSent) {
        return jsonError(res, 502, "model_proxy_stream_interrupted");
      }
      return res.end();
    } finally {
      clearTimeout(idleTimer);
      req.removeListener("data", touch);
      req.removeListener("aborted", abort);
      res.removeListener("close", disconnected);
      this.activeRequests.delete(controller);
    }
  }
}

function jsonError(res, status, code) {
  if (res.destroyed || res.headersSent) return;
  res.writeHead(status, { "Content-Type": "application/json", Connection: "close" });
  res.end(JSON.stringify({ error: { message: code, code } }));
}
