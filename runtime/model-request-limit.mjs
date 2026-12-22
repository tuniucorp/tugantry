import { randomBytes } from "node:crypto";
import { requestSizeDetails } from "./session-history.mjs";
import { requestBodyBytes } from "./model-input-bytes.mjs";
import { log } from "./structured-log.mjs";

// Only this reviewed route has a verified whole-request byte limit.
export function modelRequestLimit(model) {
  if (model.provider === "litellm" && model.id === "deepseek-flash") return 48 * 1024 * 1024;
}

// Letters-only 128-bit marker ([A-P]{32}) so the opaque nonce can never
// accidentally contain HTTP status digits (429/500/502/503/504/524) that
// pi-ai's isRetryableAssistantError regex classifies as retryable.
export function modelRequestTooLargeMarker() {
  const bytes = randomBytes(16);
  let suffix = "";
  for (let i = 0; i < bytes.length; i++) {
    suffix += String.fromCharCode(65 + (bytes[i] >> 4), 65 + (bytes[i] & 0x0f));
  }
  return "TUGANTRY_MODEL_REQUEST_TOO_LARGE_" + suffix;
}

// Wrap inside the diagnostics fetch so only real outbound requests count as HTTP attempts.
// A 413 with an explicit retry decision is understood by both the HTTP client and Pi.
export function installModelRequestLimit(session, getContext) {
  const original = session.agent.streamFunction;
  let latest;
  session.agent.streamFunction = function(model, context, options = {}) {
    const ids = getContext();
    const call = { runId: ids.runId };
    latest = call;
    if (model.provider !== "litellm") return original.call(this, model, context, options);
    const limitBytes = modelRequestLimit(model);
    const fetch = options.fetch ?? globalThis.fetch;
    const guardedFetch = async (input, init) => {
      let requestBytes = requestBodyBytes(init?.body);
      if (requestBytes === undefined && limitBytes !== undefined) {
        // The pinned SDK sends a string. Normalize other Fetch body types once so
        // the exact body measured here is also the one the transport receives.
        const request = new Request(input, init);
        requestBytes = (await request.clone().arrayBuffer()).byteLength;
        input = request;
        init = undefined;
      }
      let source = "local";
      if (limitBytes === undefined || requestBytes <= limitBytes) {
        const response = await fetch(input, init);
        if (response.status !== 413) return response;
        void response.body?.cancel().catch(() => {});
        source = "upstream";
      }
      call.marker = modelRequestTooLargeMarker();
      call.details = requestSizeDetails({ code: "pi_rejected", reason: "model_request_too_large", source, retryable: false, requestBytes, limitBytes });
      try { log("warn", "model_request_rejected", { source, reason: call.details.reason, request_body_bytes: requestBytes, limit_bytes: limitBytes }, ids); } catch {}
      return Response.json({ error: { message: call.marker } }, { status: 413, headers: { "x-should-retry": "false" } });
    };
    return original.call(this, model, context, { ...options, fetch: guardedFetch });
  };
  return message => latest?.marker && latest.runId === getContext().runId && typeof message === "string" && message.includes(latest.marker)
    ? latest.details : undefined;
}
