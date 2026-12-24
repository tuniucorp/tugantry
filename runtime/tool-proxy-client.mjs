import { parseDeclaredPlugins } from "./plugin-loader.mjs";
import { proxyTimeoutSignal } from "./structured-log.mjs";

const STATIC_PROXY_SPECS = {
  browser: { urlKey: "TUGANTRY_BROWSER_URL", principalKey: "TUGANTRY_BROWSER_PRINCIPAL", tokenKey: "TUGANTRY_BROWSER_TOKEN", minTokenLength: 1, maxBodyBytes: 8 * 1024 * 1024 },
  zhihu: { urlKey: "TUGANTRY_ZHIHU_URL", principalKey: "TUGANTRY_ZHIHU_PRINCIPAL", tokenKey: "TUGANTRY_ZHIHU_TOKEN", minTokenLength: 32, maxBodyBytes: 256 * 1024 },
  gcx: { urlKey: "TUGANTRY_GCX_URL", principalKey: "TUGANTRY_GCX_PRINCIPAL", tokenKey: "TUGANTRY_GCX_TOKEN", minTokenLength: 32, maxBodyBytes: 256 * 1024 },
  qichacha: { urlKey: "TUGANTRY_QICHACHA_URL", principalKey: "TUGANTRY_QICHACHA_PRINCIPAL", tokenKey: "TUGANTRY_QICHACHA_TOKEN", minTokenLength: 32, maxBodyBytes: 256 * 1024 },
  ocr: { urlKey: "TUGANTRY_OCR_URL", principalKey: "TUGANTRY_OCR_PRINCIPAL", tokenKey: "TUGANTRY_OCR_TOKEN", minTokenLength: 1, maxBodyBytes: 12 * 1024 * 1024 },
  media: { urlKey: "TUGANTRY_MEDIA_URL", principalKey: "TUGANTRY_MEDIA_PRINCIPAL", tokenKey: "TUGANTRY_MEDIA_TOKEN", minTokenLength: 1, maxBodyBytes: 34 * 1024 * 1024 },
  markitdown: { urlKey: "TUGANTRY_MARKITDOWN_URL", principalKey: "TUGANTRY_MARKITDOWN_PRINCIPAL", tokenKey: "TUGANTRY_MARKITDOWN_TOKEN", minTokenLength: 1, maxBodyBytes: 105 * 1024 * 1024 },
  chart: { urlKey: "TUGANTRY_CHART_URL", principalKey: "TUGANTRY_CHART_PRINCIPAL", tokenKey: "TUGANTRY_CHART_TOKEN", minTokenLength: 1, maxBodyBytes: 4 * 1024 * 1024 },
  dreamina: { urlKey: "TUGANTRY_DREAMINA_URL", principalKey: "TUGANTRY_DREAMINA_PRINCIPAL", tokenKey: "TUGANTRY_DREAMINA_TOKEN", minTokenLength: 1, maxBodyBytes: 256 * 1024 },
  xiaohongshu: { urlKey: "TUGANTRY_XHS_URL", principalKey: "TUGANTRY_XHS_PRINCIPAL", tokenKey: "TUGANTRY_XHS_TOKEN", minTokenLength: 1, maxBodyBytes: 48 * 1024 * 1024 },
  wecom: { urlKey: "TUGANTRY_WECOM_URL", principalKey: "TUGANTRY_WECOM_PRINCIPAL", tokenKey: "TUGANTRY_WECOM_TOKEN", minTokenLength: 32, maxBodyBytes: 256 * 1024 },
};

const ALLOWED_FORWARD_HEADERS = new Set([
  "content-type",
  "x-trace-id",
  "x-tugantry-trace-id",
  "x-tugantry-task-id",
  "x-tugantry-run-id",
  "x-tugantry-task-id",
  "x-tugantry-run-id",
  "x-tugantry-domain-username",
  "x-tugantry-media-operation",
  "x-tugantry-input-extension",
  "x-tugantry-output-extension",
  "x-tugantry-media-options",
]);

/**
 * Snapshot Backend tool-proxy URLs, principals, and bearer tokens inside bridge.mjs
 * before finalizeRuntimeEnvironment strips *_TOKEN variables from child process envs.
 */
export function captureToolProxyTargets(env = process.env, plugins = parseDeclaredPlugins(env.TUGANTRY_PLUGINS)) {
  const targets = new Map();
  for (const [tool, spec] of Object.entries(STATIC_PROXY_SPECS)) {
    const url = String(env[spec.urlKey] || "").trim();
    const principal = String(env[spec.principalKey] || "").trim();
    const token = String(env[spec.tokenKey] || "").trim();
    if (url && principal && token.length >= spec.minTokenLength) {
      targets.set(tool, { url, principal, token, maxBodyBytes: spec.maxBodyBytes });
    }
  }
  const backendBase = String(env.TUGANTRY_PLUGIN_BACKEND_URL || "").trim().replace(/\/+$/u, "");
  for (const plugin of plugins) {
    const prefix = `TUGANTRY_PLUGIN_${plugin.id.toUpperCase().replace(/-/g, "_")}`;
    const url = String(env[`${prefix}_URL`] || "").trim() || (backendBase ? `${backendBase}/${plugin.id}/execute` : "");
    const principal = String(env[`${prefix}_PRINCIPAL`] || env.TUGANTRY_PLUGIN_PRINCIPAL || "").trim();
    const token = String(env[`${prefix}_TOKEN`] || env.TUGANTRY_PLUGIN_TOKEN || "").trim();
    if (url && principal && token.length >= 32) {
      targets.set(`plugin/${plugin.id}`, { url, principal, token, maxBodyBytes: 256 * 1024 });
    }
  }
  return targets;
}

/**
 * Resolve either a direct Backend target (when tests supply explicit tokens)
 * or the loopback bridge relay (when runtime-environment stripped tokens from bash).
 */
export function resolveToolProxyTarget({ url = "", principal = "", token = "", tool = "", minTokenLength = 1, env = process.env } = {}) {
  const cleanURL = String(url || "").trim();
  const cleanPrincipal = String(principal || "").trim();
  const cleanToken = String(token || "").trim();
  if (cleanURL && cleanPrincipal && cleanToken.length >= minTokenLength) {
    return {
      endpoint: cleanURL,
      headers: {
        authorization: `Bearer ${cleanToken}`,
        "x-tugantry-principal": cleanPrincipal,
      },
      direct: true,
    };
  }
  const allowBridgeResolvedPlugin = tool.startsWith("plugin/");
  if (!allowBridgeResolvedPlugin && (!cleanURL || !cleanPrincipal || !tool)) return null;
  if (!tool) return null;
  const parsedPort = Number(env.BRIDGE_PORT || env.PORT || 8787);
  const port = Number.isInteger(parsedPort) && parsedPort > 0 && parsedPort <= 65535 ? parsedPort : 8787;
  const baseURL = String(env.TUGANTRY_TOOL_PROXY_URL || `http://127.0.0.1:${port}/internal/v1/tool-proxy`).trim().replace(/\/+$/u, "");
  const cwd = typeof process?.cwd === "function" ? process.cwd() : "";
  return {
    endpoint: `${baseURL}/${tool}`,
    headers: cwd ? { "x-tugantry-cwd": cwd } : {},
    direct: false,
  };
}

/**
 * Register or refresh per-principal plugin proxy targets received dynamically from Backend.
 */
export function registerSyncedPluginTargets(targets, { plugins = [], pluginBackendUrl = "", principal = "", tokens = {}, multiPrincipal = false } = {}) {
  const backendBase = String(pluginBackendUrl || "").trim().replace(/\/+$/u, "");
  if (!targets || !backendBase || !principal || !tokens || typeof tokens !== "object") return;
  for (const plugin of plugins) {
    if (!plugin?.id) continue;
    const tok = String(tokens[plugin.id] || "").trim();
    if (tok.length < 32) continue;
    const key = multiPrincipal ? `plugin/${plugin.id}@${principal}` : `plugin/${plugin.id}`;
    targets.set(key, {
      url: `${backendBase}/${plugin.id}/execute`,
      principal,
      token: tok,
      maxBodyBytes: 256 * 1024,
    });
  }
}

/**
 * Forward a loopback tool-proxy POST request to Backend with the bridge's stored credentials.
 */
export async function forwardToolProxyRequest(targets, toolKey, req, res, workerContext = null) {
  const scopedKey = workerContext?.principal && toolKey.startsWith("plugin/") && targets?.has(`${toolKey}@${workerContext.principal}`)
    ? `${toolKey}@${workerContext.principal}`
    : toolKey;
  const target = targets?.get(scopedKey);
  if (!target) return writeJSONError(res, 503, "tool_proxy_not_configured");
  let rawBody;
  try {
    rawBody = await readRawBody(req, target.maxBodyBytes);
  } catch (error) {
    if (error?.message === "body too large") return writeJSONError(res, 413, "payload_too_large");
    return writeJSONError(res, 400, "invalid_request");
  }
  const outboundHeaders = {
    authorization: `Bearer ${target.token}`,
    "x-tugantry-principal": workerContext?.principal || target.principal,
  };
  for (const headerName of ALLOWED_FORWARD_HEADERS) {
    const rawValue = req.headers[headerName];
    if (typeof rawValue === "string" && rawValue.trim()) {
      outboundHeaders[headerName] = rawValue;
    }
  }
  if (workerContext?.taskId && !outboundHeaders["x-tugantry-task-id"]) {
    outboundHeaders["x-tugantry-task-id"] = workerContext.taskId;
  }
  if (workerContext?.runId && !outboundHeaders["x-tugantry-run-id"]) {
    outboundHeaders["x-tugantry-run-id"] = workerContext.runId;
  }
  try {
    const upstream = await fetch(target.url, {
      method: "POST",
      signal: proxyTimeoutSignal(305_000),
      headers: outboundHeaders,
      body: rawBody,
    });
    const responseHeaders = {};
    const contentType = upstream.headers.get("content-type");
    if (contentType) responseHeaders["content-type"] = contentType;
    const payload = Buffer.from(await upstream.arrayBuffer());
    res.writeHead(upstream.status, responseHeaders);
    res.end(payload);
  } catch {
    if (!res.headersSent) return writeJSONError(res, 502, "tool_proxy_upstream_unavailable");
    res.destroy();
  }
}

function readRawBody(req, maxBytes) {
  return new Promise((resolve, reject) => {
    let size = 0;
    const chunks = [];
    req.on("data", (chunk) => {
      size += chunk.length;
      if (size > maxBytes) {
        reject(new Error("body too large"));
        req.destroy();
      } else {
        chunks.push(chunk);
      }
    });
    req.on("end", () => resolve(Buffer.concat(chunks)));
    req.on("error", reject);
  });
}

function writeJSONError(res, status, errorCode) {
  res.writeHead(status, { "content-type": "application/json" });
  res.end(JSON.stringify({ error: errorCode }));
}

/**
 * Posts JSON to a loopback runtime bridge broker endpoint and returns the parsed JSON body.
 * Throws a descriptive Error when the broker is unreachable or responds with a non-2xx status.
 */
export async function postBridgeBroker(
  url,
  payload,
  {
    timeoutMs = 65_000,
    unavailableMessage = "TuGantry broker is unavailable",
    failedLabel = "broker",
    onErrorResponse = null,
  } = {},
) {
  const response = await fetch(url, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(payload),
    signal: AbortSignal.timeout(timeoutMs),
  }).catch(() => null);
  if (!response) throw new Error(unavailableMessage);
  const body = await response.json().catch(() => ({}));
  if (!response.ok) {
    if (onErrorResponse) throw new Error(onErrorResponse(body, response.status));
    throw new Error(
      typeof body.error === "string" ? body.error : `${failedLabel} request failed (${response.status})`,
    );
  }
  return body;
}
