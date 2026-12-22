import { randomBytes } from "node:crypto";

import {
  context,
  propagation,
  ROOT_CONTEXT,
  SpanStatusCode,
  trace,
  TraceFlags,
} from "@opentelemetry/api";
import { OTLPTraceExporter } from "@opentelemetry/exporter-trace-otlp-http";
import { resourceFromAttributes } from "@opentelemetry/resources";
import {
  BatchSpanProcessor,
  NodeTracerProvider,
  ParentBasedSampler,
  AlwaysOnSampler,
} from "@opentelemetry/sdk-trace-node";

import { validTraceId } from "./structured-log.mjs";

const SUPPORTED_HTTP_PROTOCOLS = new Set(["http:", "https:"]);
const SUPPORTED_OTLP_HTTP_FORMATS = new Set(["", "http/protobuf", "http/json"]);

export function shouldEnableTracing(env = process.env) {
  if (["1", "true", "yes"].includes(String(env.OTEL_SDK_DISABLED || "").toLowerCase())) {
    return false;
  }
  const endpoint = String(env.OTEL_EXPORTER_OTLP_TRACES_ENDPOINT || env.OTEL_EXPORTER_OTLP_ENDPOINT || "").trim();
  if (!endpoint) {
    return false;
  }
  const format = String(env.OTEL_EXPORTER_OTLP_TRACES_PROTOCOL || env.OTEL_EXPORTER_OTLP_PROTOCOL || "").trim().toLowerCase();
  if (!SUPPORTED_OTLP_HTTP_FORMATS.has(format)) {
    return false;
  }
  try {
    return SUPPORTED_HTTP_PROTOCOLS.has(new URL(endpoint).protocol);
  } catch {
    return false;
  }
}

const serviceName = process.env.OTEL_SERVICE_NAME || "tugantry-runtime";
const enabled = shouldEnableTracing(process.env);

let provider = null;
if (enabled) {
  provider = new NodeTracerProvider({
    resource: resourceFromAttributes({
      "service.name": serviceName,
      "service.namespace": "tugantry",
    }),
    sampler: new ParentBasedSampler({ root: new AlwaysOnSampler() }),
    spanProcessors: [
      new BatchSpanProcessor(new OTLPTraceExporter(), {
        maxQueueSize: 2048,
        maxExportBatchSize: 512,
        scheduledDelayMillis: 5000,
        exportTimeoutMillis: 10000,
      }),
    ],
  });
  provider.register();
}

const tracer = trace.getTracer("tugantry/runtime");

export function startAgentTurn(headers, ids, { engine, modelId }) {
  let parent = propagation.extract(ROOT_CONTEXT, headers || {}, nodeHeaderGetter);
  if (!trace.getSpanContext(parent)?.isRemote && !trace.getSpanContext(parent)?.traceId) {
    parent = fallbackParent(ids?.traceId);
  }
  const attributes = {
    "gen_ai.agent.name": engine,
    "gen_ai.request.model": modelId,
  };
  if (safeID(ids?.taskId)) attributes["tugantry.task_id"] = ids.taskId;
  if (safeID(ids?.runId)) attributes["tugantry.run_id"] = ids.runId;
  const span = tracer.startSpan("agent.execute", { attributes }, parent);
  return new AgentTurnTelemetry(span, trace.setSpan(parent, span));
}

export async function shutdownTracing() {
  if (provider) await provider.shutdown();
}

class AgentTurnTelemetry {
  constructor(span, spanContext) {
    this.span = span;
    this.context = spanContext;
    this.tools = new Map();
    this.ended = false;
  }

  toolEvent(event) {
    if (this.ended || !event?.data || typeof event.data.id !== "string") return;
    const id = event.data.id;
    if (event.type === "tool_start") {
      if (this.tools.has(id)) return;
      const name = safeName(event.data.name, "tool");
      const span = tracer.startSpan("tool.execute", {
        attributes: {
          "gen_ai.tool.name": name,
          "tugantry.tool_call_id": id.slice(0, 128),
        },
      }, this.context);
      this.tools.set(id, span);
      return;
    }
    if (event.type !== "tool_end") return;
    const span = this.tools.get(id);
    if (!span) return;
    this.tools.delete(id);
    const failed = event.data.state === "failed";
    span.setAttribute("tugantry.tool.state", failed ? "failed" : "completed");
    span.setAttribute("tugantry.output_truncated", Boolean(event.data.truncated));
    span.setStatus({ code: failed ? SpanStatusCode.ERROR : SpanStatusCode.OK });
    span.end();
  }

  end(state = "done", error = null) {
    if (this.ended) return;
    this.ended = true;
    for (const span of this.tools.values()) {
      span.setAttribute("tugantry.tool.state", "incomplete");
      span.setStatus({ code: SpanStatusCode.ERROR, message: "turn ended before tool completion" });
      span.end();
    }
    this.tools.clear();
    const failed = state !== "done";
    this.span.setAttribute("tugantry.turn.state", failed ? "error" : "done");
    if (error) this.span.setAttribute("error.type", safeName(error?.name, "Error"));
    this.span.setStatus({ code: failed ? SpanStatusCode.ERROR : SpanStatusCode.OK });
    this.span.end();
  }
}

function fallbackParent(traceId) {
  if (!validTraceId(traceId)) return ROOT_CONTEXT;
  return trace.setSpanContext(ROOT_CONTEXT, {
    traceId,
    spanId: randomBytes(8).toString("hex"),
    traceFlags: TraceFlags.SAMPLED,
    isRemote: true,
  });
}

function safeID(value) {
  return typeof value === "string" && value.length > 0 && value.length <= 128 && !/[\u0000-\u001f\u007f]/.test(value);
}

function safeName(value, fallback) {
  return typeof value === "string" && /^[A-Za-z0-9._:/-]{1,128}$/.test(value) ? value : fallback;
}

const nodeHeaderGetter = {
  get(carrier, key) {
    const value = carrier?.[key.toLowerCase()];
    return Array.isArray(value) ? value : value == null ? undefined : String(value);
  },
  keys(carrier) {
    return Object.keys(carrier || {});
  },
};

// Keep the explicit import referenced so bundlers and static checks retain the
// AsyncLocalStorage-backed context implementation registered by the provider.
void context;
