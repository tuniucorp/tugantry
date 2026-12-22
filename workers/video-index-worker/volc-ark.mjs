export const ARK_BASE_URL = "https://ark.cn-beijing.volces.com/api/v3";

export const ARK_VISION_MODEL = "doubao-seed-2-0-lite-260215";
export const ARK_EMBEDDING_MODEL = "doubao-embedding-vision-250615";

function parseEndpointURL(raw, allowPrivateEndpoints, errorCode) {
  const normalized = String(raw || "").trim().replace(/\/+$/u, "");
  let parsed;
  try {
    parsed = new URL(normalized);
  } catch {
    throw new Error(errorCode);
  }
  const schemeOK = parsed.protocol === "https:" || (parsed.protocol === "http:" && allowPrivateEndpoints);
  if (!schemeOK || !parsed.hostname || parsed.username || parsed.password || parsed.search || parsed.hash) {
    throw new Error(errorCode);
  }
  return { normalized, parsed };
}

export function createVolcArkClient({
  apiKey,
  allowUnsetKey = false,
  transport = "direct",
  gatewayKey = "",
  gatewayURL = process.env.VIDEO_ARK_GATEWAY_URL || "",
  baseURL = process.env.VIDEO_ARK_BASE_URL || ARK_BASE_URL,
  egressKey = "",
  allowPrivateEndpoints = false,
  timeoutMs = 180_000,
  fetchImpl = fetch,
} = {}) {
  if (!["direct", "gateway", "apisix"].includes(transport)) throw new Error("invalid_ark_transport");
  const gateway = transport !== "direct";
  const normalizedGatewayURL = gateway ? parseEndpointURL(gatewayURL, allowPrivateEndpoints, "invalid_ark_gateway_configuration").normalized : "";
  if (gateway && (apiKey || typeof gatewayKey !== "string" || gatewayKey.length < 32 || /[\r\n\0]/u.test(gatewayKey))) {
    throw new Error("invalid_ark_gateway_configuration");
  }
  if (!gateway && gatewayKey) throw new Error("gateway_key_requires_gateway_transport");
  if (!gateway && !allowUnsetKey && (typeof apiKey !== "string" || apiKey.trim().length < 8)) throw new Error("VIDEO_ARK_API_KEY is required");
  const resolvedBase = gateway ? null : parseEndpointURL(baseURL || ARK_BASE_URL, allowPrivateEndpoints, "invalid_ark_base_url");
  const normalizedEgressKey = typeof egressKey === "string" ? egressKey.trim() : "";
  if (/[\r\n\0]/u.test(normalizedEgressKey)) throw new Error("invalid_ark_egress_key");
  if (!Number.isSafeInteger(timeoutMs) || timeoutMs < 1000 || timeoutMs > 30 * 60_000) throw new Error("VIDEO_AI_TIMEOUT_MS is invalid");

  const defaultArkHost = new URL(ARK_BASE_URL).hostname.toLowerCase();
  const attachEgressKey = !gateway && Boolean(normalizedEgressKey) && resolvedBase.parsed.hostname.toLowerCase() !== defaultArkHost;
  const targetBaseURL = gateway ? normalizedGatewayURL : resolvedBase.normalized;

  async function request(path, body, responseLimit = 8 << 20, requestApiKey = "") {
    const activeKey = typeof requestApiKey === "string" && requestApiKey.trim() ? requestApiKey.trim() : (typeof apiKey === "string" ? apiKey.trim() : "");
    if (!gateway && (activeKey.length < 8 || /[\r\n\0]/u.test(activeKey))) throw fault(403, "ark_not_authorized");
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), timeoutMs);
    try {
      const response = await fetchImpl(targetBaseURL + path, {
        method: "POST", redirect: "error",
        signal: controller.signal,
        headers: {
          ...(gateway ? { apikey: gatewayKey } : { authorization: `Bearer ${activeKey}`, ...(attachEgressKey ? { apikey: normalizedEgressKey } : {}) }),
          "content-type": "application/json",
        },
        body: JSON.stringify(body),
      });
      if (!response.ok) throw fault(response.status === 429 ? 503 : 502, "model_request_failed");
      return await readJSON(response, responseLimit);
    } finally {
      clearTimeout(timer);
    }
  }

  async function describe(messages, options = {}) {
    const system = "你是企业私有媒体索引器。只输出 JSON 对象：title(短标题)、summary(客观摘要)、ocrText(画面文字，没有则空)、labels(最多8个字符串)、semanticGroup(主题组)、confidence(0到1)。不要推测未出现的信息。";
    const output = await request("/chat/completions", {
      model: ARK_VISION_MODEL,
      temperature: 0,
      response_format: { type: "json_object" },
      messages: [{ role: "system", content: system }, ...messages],
    }, 8 << 20, options?.apiKey);
    let value;
    try { value = JSON.parse(output.choices?.[0]?.message?.content || ""); } catch { throw fault(502, "invalid_model_output"); }
    if (typeof value.title !== "string" || typeof value.summary !== "string" || !value.summary.trim() || typeof value.ocrText !== "string" || !Array.isArray(value.labels) || value.labels.length > 8 || value.labels.some((label) => typeof label !== "string") || typeof value.confidence !== "number" || value.confidence < 0 || value.confidence > 1) throw fault(502, "invalid_model_output");
    return {
      title: value.title.trim().slice(0, 200), summary: value.summary.trim().slice(0, 4000),
      ocrText: value.ocrText.trim().slice(0, 4000), labels: value.labels.map((label) => label.trim().slice(0, 80)).filter(Boolean),
      semanticGroup: typeof value.semanticGroup === "string" ? value.semanticGroup.trim().slice(0, 200) : "", confidence: value.confidence,
    };
  }

  async function embedText(text, options = {}) {
    const value = String(text || "").trim().slice(0, 12000);
    if (!value) throw fault(400, "invalid_request");
    return embedding(await request("/embeddings/multimodal", {
      model: ARK_EMBEDDING_MODEL,
      encoding_format: "float",
      input: [{ type: "text", text: value }],
    }, 256 << 10, options?.apiKey));
  }

  async function embedImage(image, mimeType = "image/jpeg", options = {}) {
    if (typeof image !== "string" || !image) throw fault(400, "invalid_request");
    return embedding(await request("/embeddings/multimodal", {
      model: ARK_EMBEDDING_MODEL,
      encoding_format: "float",
      input: [{ type: "image_url", image_url: { url: `data:${mimeType};base64,${image}` } }],
    }, 256 << 10, options?.apiKey));
  }

  return { describe, embedText, embedImage };
}

export function embedding(output) {
  let vector = Array.isArray(output?.data) ? output.data[0]?.embedding : output?.data?.embedding;
  if (Array.isArray(vector) && vector.length === 1 && Array.isArray(vector[0])) vector = vector[0];
  if (!Array.isArray(vector) || vector.length < 8 || vector.length > 4096 || vector.some((value) => typeof value !== "number" || !Number.isFinite(value))) throw fault(502, "invalid_embedding");
  return vector;
}

async function readJSON(response, limit) {
  const reader = response.body.getReader();
  const chunks = []; let size = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.length;
    if (size > limit) { await reader.cancel(); throw fault(502, "model_response_too_large"); }
    chunks.push(value);
  }
  try { return JSON.parse(Buffer.concat(chunks, size).toString("utf8")); } catch { throw fault(502, "invalid_model_output"); }
}

function fault(status, code) { return Object.assign(new Error(code), { status, code }); }
