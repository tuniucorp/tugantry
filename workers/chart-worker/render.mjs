import { assembleECharts, ecGetTemplateDef } from "flint-chart/echarts";
import { renderChart } from "flint-chart-mcp/render";

const MAX_ROWS = 10_000;
const MAX_DIMENSION = 2_000;
const MAX_OPTION_BYTES = 1024 * 1024;

let input = "";
for await (const chunk of process.stdin) input += chunk;
const request = JSON.parse(input);
validate(request);

const result = await renderChart(request.spec, "echarts", {
  format: request.format,
  scale: request.scale,
  background: request.background,
  disableFileReference: true,
});
const echartsOption = request.format === "png" ? safeEChartsOption(assembleECharts(request.spec)) : undefined;

process.stdout.write(JSON.stringify({
  format: result.format,
  mimeType: result.mimeType,
  width: result.width,
  height: result.height,
  data: result.format === "png" ? result.buffer.toString("base64") : Buffer.from(result.svg, "utf8").toString("base64"),
  ...(echartsOption ? { echartsOption } : {}),
  warnings: (result.warnings || []).slice(0, 20).map((warning) => String(warning?.message || warning).slice(0, 500)),
}));

function validate(request) {
  if (!request || typeof request !== "object" || Array.isArray(request)) throw new Error("request must be an object");
  validateJSONTree(request);
  if (!new Set(["png", "svg"]).has(request.format)) throw new Error("format must be png or svg");
  if (![1, 2].includes(request.scale)) throw new Error("scale must be 1 or 2");
  if (!/^#[0-9a-fA-F]{6}$/.test(request.background)) throw new Error("background must be a six-digit hex color");
  const spec = request.spec;
  if (!spec || typeof spec !== "object" || Array.isArray(spec)) throw new Error("spec must be an object");
  if (!spec.data || !Array.isArray(spec.data.values) || spec.data.values.length < 1 || spec.data.values.length > MAX_ROWS) {
    throw new Error(`spec.data.values must contain 1-${MAX_ROWS} rows`);
  }
  if ("url" in spec.data) throw new Error("data.url is disabled; use inline data.values");
  if (!spec.chart_spec || typeof spec.chart_spec !== "object") throw new Error("spec.chart_spec is required");
  const chartType = spec.chart_spec.chartType;
  if (typeof chartType !== "string" || !ecGetTemplateDef(chartType)) throw new Error("unsupported ECharts chart type");
  const availableFields = new Set(spec.data.values.flatMap((row) => row && typeof row === "object" && !Array.isArray(row) ? Object.keys(row) : []));
  for (const [channel, encoding] of Object.entries(spec.chart_spec.encodings || {})) {
    const field = typeof encoding === "string" ? encoding : encoding?.field;
    if (field != null && (typeof field !== "string" || !availableFields.has(field))) throw new Error(`encoding ${channel} references an unknown field`);
  }
  for (const field of ["baseSize", "canvasSize"]) {
    const size = spec.chart_spec[field];
    if (!size) continue;
    if (!Number.isFinite(size.width) || !Number.isFinite(size.height) || size.width < 160 || size.height < 120 || size.width > MAX_DIMENSION || size.height > MAX_DIMENSION) {
      throw new Error(`${field} must be between 160x120 and ${MAX_DIMENSION}x${MAX_DIMENSION}`);
    }
  }
}

function validateJSONTree(root) {
  const queue = [{ value: root, depth: 0 }];
  let nodes = 0;
  while (queue.length) {
    const { value, depth } = queue.pop();
    if (++nodes > 200_000 || depth > 20) throw new Error("spec is too deeply nested or complex");
    if (!value || typeof value !== "object") continue;
    for (const [key, child] of Object.entries(value)) {
      if (["__proto__", "prototype", "constructor"].includes(key)) throw new Error("unsafe object key");
      queue.push({ value: child, depth: depth + 1 });
    }
  }
}

function safeEChartsOption(assembled) {
  if (!assembled || typeof assembled !== "object" || Array.isArray(assembled)) throw new Error("Flint returned an invalid ECharts option");
  const state = { nodes: 0 };
  const option = {};
  for (const [key, value] of Object.entries(assembled)) {
    if (key.startsWith("_")) continue;
    const sanitized = cloneEChartsValue(value, key, 0, state);
    if (sanitized !== undefined) option[key] = sanitized;
  }
  if (option.tooltip && typeof option.tooltip === "object" && !Array.isArray(option.tooltip)) {
    option.tooltip = { ...option.tooltip, renderMode: "richText", enterable: false, confine: true };
  }
  const encoded = JSON.stringify(option);
  if (!encoded || Buffer.byteLength(encoded) > MAX_OPTION_BYTES) throw new Error("ECharts option is too large");
  return JSON.parse(encoded);
}

function cloneEChartsValue(value, key, depth, state) {
  if (++state.nodes > 100_000 || depth > 30) throw new Error("ECharts option is too complex");
  if (value == null || typeof value === "boolean" || typeof value === "string") {
    if (typeof value === "string" && /(?:javascript\s*:|<\s*script\b)/i.test(value)) throw new Error("unsafe ECharts string");
    if (typeof value === "string" && ["image", "url", "source"].includes(key) && /^(?:https?:|data:|file:|\/\/)/i.test(value)) throw new Error("external ECharts resource is disabled");
    if (typeof value === "string" && key === "symbol" && /^(?:image|path):\/\//i.test(value)) throw new Error("custom ECharts symbols are disabled");
    return value;
  }
  if (typeof value === "number") {
    if (!Number.isFinite(value)) throw new Error("ECharts option contains a non-finite number");
    return value;
  }
  if (["function", "symbol", "bigint"].includes(typeof value)) return undefined;
  if (Array.isArray(value)) return value.map((item) => cloneEChartsValue(item, key, depth + 1, state)).filter((item) => item !== undefined);
  if (typeof value !== "object" || (Object.getPrototypeOf(value) !== Object.prototype && Object.getPrototypeOf(value) !== null)) {
    throw new Error("ECharts option contains an unsupported value");
  }
  const result = {};
  for (const [childKey, child] of Object.entries(value)) {
    if (["__proto__", "prototype", "constructor"].includes(childKey)) throw new Error("unsafe ECharts object key");
    if (["formatter", "renderItem"].includes(childKey)) continue;
    const sanitized = cloneEChartsValue(child, childKey, depth + 1, state);
    if (sanitized !== undefined) result[childKey] = sanitized;
  }
  return result;
}
