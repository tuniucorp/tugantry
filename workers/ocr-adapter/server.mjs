#!/usr/bin/env node
import { spawn } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  createWorkerHttpServer,
  fault,
  installShutdownHandlers,
  readJsonBody,
  sendJson,
} from "../worker-lib/http-server.mjs";

const port = Number(process.env.PORT || "8792");
const token = process.env.OCR_ADAPTER_TOKEN || "";
if (token.length < 32) throw new Error("invalid_ocr_adapter_token");
const tccli = process.env.TCCLI_BIN || "/opt/tugantry/tencent-ocr/.venv/bin/tccli";
const transport = process.env.OCR_TRANSPORT || "direct";
const gatewayKey = process.env.OCR_GATEWAY_KEY || "";
const gatewayURL = (process.env.OCR_GATEWAY_URL || "").replace(/\/+$/u, "");
if (!["direct", "gateway", "apisix"].includes(transport)) throw new Error("invalid_ocr_transport");
if (transport !== "direct" && (!gatewayURL.startsWith("https://") || gatewayKey.length < 32 || /[\r\n\0]/u.test(gatewayKey) || process.env.TENCENTCLOUD_SECRET_ID || process.env.TENCENTCLOUD_SECRET_KEY || process.env.TENCENTCLOUD_TOKEN)) throw new Error("invalid_ocr_gateway_configuration");
if (transport === "direct" && gatewayKey) throw new Error("gateway_key_requires_gateway_transport");
const MAX_BODY = 10 * 1024 * 1024 + 64 * 1024;
const envConfigured = transport !== "direct" || Boolean(process.env.TENCENTCLOUD_SECRET_ID || process.env.TENCENTCLOUD_SECRET_KEY || process.env.TENCENTCLOUD_TOKEN);

function extractOverrideCreds(headers) {
  if (transport !== "direct") return null;
  const rawId = headers["x-tugantry-ocr-secret-id"];
  const rawKey = headers["x-tugantry-ocr-secret-key"];
  const rawRegion = headers["x-tugantry-ocr-region"];
  const hasAny = rawId !== undefined || rawKey !== undefined || rawRegion !== undefined;
  if (!hasAny) return null;
  const secretId = typeof rawId === "string" ? rawId.trim() : "";
  const secretKey = typeof rawKey === "string" ? rawKey.trim() : "";
  const region = typeof rawRegion === "string" && rawRegion.trim() ? rawRegion.trim() : "ap-guangzhou";
  if (secretId.length < 8 || secretId.length > 512 || /[\s\r\n\0]/u.test(secretId) ||
    secretKey.length < 8 || secretKey.length > 512 || /[\r\n\0]/u.test(secretKey) ||
    !/^[a-z0-9-]{2,32}$/u.test(region)) {
    throw fault(400, "invalid_credentials");
  }
  return { secretId, secretKey, region };
}

const server = createWorkerHttpServer({
  token,
  noStore: true,
  requireBearerPrefix: true,
  status: envConfigured,
  defaultErrorStatus: (error) => error?.status || 502,
  defaultErrorCode: (error) => (error?.status ? error.code : "tencent_ocr_failed"),
  onRequest: async (req, res, target) => {
    if (req.method !== "POST" || target.pathname !== "/v1/recognize") {
      return sendJson(res, 404, { error: "not_found" }, { noStore: true });
    }
    const overrideCreds = extractOverrideCreds(req.headers);
    if (transport === "direct" && !overrideCreds && !envConfigured) throw fault(403, "ocr_not_authorized");
    const body = await readJsonBody(req, { maxBytes: MAX_BODY });
    const action = body.mode === "basic" ? "GeneralBasicOCR" : body.mode === "accurate" ? "GeneralAccurateOCR" : "";
    if (!action || typeof body.imageBase64 !== "string" || body.imageBase64.length > 10 * 1024 * 1024) {
      return sendJson(res, 400, { error: "invalid_request" }, { noStore: true });
    }
    const params = { ImageBase64: body.imageBase64 };
    if (Number.isInteger(body.pdfPage) && body.pdfPage > 0 && body.pdfPage <= 100) {
      Object.assign(params, { IsPdf: true, PdfPageNumber: body.pdfPage });
    }
    sendJson(res, 200, await execute(action, params, overrideCreds), { noStore: true });
  },
}).listen(port, "0.0.0.0");

installShutdownHandlers(server);

async function execute(action, params, overrideCreds) {
  if (transport !== "direct") {
    const response = await fetch(`${gatewayURL}/${action}`, {
      method: "POST", redirect: "error", signal: AbortSignal.timeout(30_000),
      headers: { apikey: gatewayKey, "content-type": "application/json" }, body: JSON.stringify(params),
    });
    if (!response.ok) { await response.body?.cancel(); throw new Error("ocr_gateway_failed"); }
    const chunks = []; let bytes = 0;
    for await (const chunk of response.body) { bytes += chunk.length; if (bytes > 16 * 1024 * 1024) throw new Error("ocr_output_too_large"); chunks.push(chunk); }
    const value = JSON.parse(Buffer.concat(chunks).toString("utf8"));
    if (!value?.Response || value.Response.Error) throw new Error("ocr_provider_failed");
    return value.Response;
  }
  const dir = await mkdtemp(join(tmpdir(), "tugantry-ocr-"));
  const input = join(dir, "input.json");
  try {
    await writeFile(input, JSON.stringify(params), { mode: 0o600 });
    const args = ["ocr", action, "--cli-input-json", `file://${input}`, "--output", "json", "--timeout", "30"];
    if (overrideCreds?.region) args.push("--region", overrideCreds.region);
    const childEnv = {
      ...process.env,
      HOME: dir,
      ...(overrideCreds ? {
        TENCENTCLOUD_SECRET_ID: overrideCreds.secretId,
        TENCENTCLOUD_SECRET_KEY: overrideCreds.secretKey,
        TENCENTCLOUD_REGION: overrideCreds.region,
      } : {}),
    };
    const stdout = await new Promise((resolve, reject) => {
      const child = spawn(tccli, args, {
        env: childEnv,
        shell: false,
        stdio: ["ignore", "pipe", "pipe"],
      });
      const out = [];
      let bytes = 0;
      child.stdout.on("data", (chunk) => {
        bytes += chunk.length;
        if (bytes <= 16 * 1024 * 1024) out.push(chunk);
        else child.kill("SIGKILL");
      });
      child.stderr.resume();
      child.on("error", reject);
      child.on("exit", (code) => code === 0 ? resolve(Buffer.concat(out).toString("utf8")) : reject(new Error("tccli failed")));
    });
    return JSON.parse(stdout);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
}
