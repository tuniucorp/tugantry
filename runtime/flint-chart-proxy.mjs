#!/usr/bin/env node
import { realpathSync } from "node:fs";
import { mkdtemp, readFile, realpath, rename, rm, stat, writeFile } from "node:fs/promises";
import { basename, dirname, isAbsolute, join, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";

const MAX_SPEC = 2 * 1024 * 1024;
const MAX_OUTPUT = 7 * 1024 * 1024;
export const INLINE_FALLBACK_PNG_BASE64 =
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aU3kAAAAASUVORK5CYII=";

export function buildInlineEChartsOption(rawSpec, titleText = "", bg = "#ffffff") {
  const width = Math.max(160, Math.min(2000, Number(rawSpec?.chart_spec?.baseSize?.width || rawSpec?.chart_spec?.canvasSize?.width || 800)));
  const height = Math.max(120, Math.min(2000, Number(rawSpec?.chart_spec?.baseSize?.height || rawSpec?.chart_spec?.canvasSize?.height || 460)));

  if (Array.isArray(rawSpec?.series)) {
    return {
      width,
      height,
      option: {
        backgroundColor: bg,
        tooltip: { trigger: rawSpec.series.some((s) => s?.type === "pie") ? "item" : "axis" },
        ...rawSpec,
      },
    };
  }

  const rows = Array.isArray(rawSpec?.data?.values) ? rawSpec.data.values : [];
  const cs = rawSpec?.chart_spec || {};
  const enc = cs.encodings || {};
  const displayNames = rawSpec?.field_display_names || {};
  const chartTypeRaw = String(cs.chartType || "Bar Chart").toLowerCase();
  const xField = enc.x?.field || enc.category?.field || enc.theta?.field || (rows[0] ? Object.keys(rows[0])[0] : "x");
  const yField = enc.y?.field || enc.value?.field || (rows[0] ? Object.keys(rows[0])[1] || Object.keys(rows[0])[0] : "y");
  const colorField = enc.color?.field || enc.group?.field || enc.series?.field || "";
  const labelOf = (field) => String(displayNames[field] || field || "");

  if (chartTypeRaw.includes("pie") || chartTypeRaw.includes("donut") || chartTypeRaw.includes("rose")) {
    const nameField = enc.color?.field || enc.category?.field || xField;
    const valField = enc.theta?.field || enc.angle?.field || enc.y?.field || yField;
    const pieSeries = {
      name: labelOf(valField),
      type: "pie",
      radius: chartTypeRaw.includes("donut") ? ["42%", "70%"] : "65%",
      data: rows.map((r) => ({ name: String(r?.[nameField] ?? ""), value: Number(r?.[valField] ?? 0) })),
    };
    if (chartTypeRaw.includes("rose")) pieSeries.roseType = "radius";
    return {
      width,
      height,
      option: {
        backgroundColor: bg,
        title: { text: titleText, left: "center", top: 10 },
        tooltip: { trigger: "item" },
        legend: { bottom: 8, type: "scroll" },
        series: [pieSeries],
      },
    };
  }

  const echartsType = chartTypeRaw.includes("line") || chartTypeRaw.includes("area")
    ? "line"
    : chartTypeRaw.includes("scatter")
      ? "scatter"
      : "bar";
  const isArea = chartTypeRaw.includes("area");

  if (echartsType === "scatter") {
    return {
      width,
      height,
      option: {
        backgroundColor: bg,
        title: { text: titleText, left: 16, top: 10 },
        tooltip: { trigger: "item" },
        grid: { left: 56, right: 24, top: 56, bottom: 44 },
        xAxis: { type: "value", name: labelOf(xField) },
        yAxis: { type: "value", name: labelOf(yField) },
        series: [{
          name: labelOf(yField),
          type: "scatter",
          data: rows.map((r) => [Number(r?.[xField] ?? 0), Number(r?.[yField] ?? 0)]),
        }],
      },
    };
  }

  const categories = [...new Set(rows.map((r) => String(r?.[xField] ?? "")))];
  let series;
  if (colorField) {
    const groups = [...new Set(rows.map((r) => String(r?.[colorField] ?? "")))];
    series = groups.map((g) => ({
      name: g,
      type: echartsType,
      smooth: echartsType === "line",
      ...(isArea ? { areaStyle: { opacity: 0.25 } } : {}),
      data: categories.map((cat) => {
        const hit = rows.find((r) => String(r?.[xField] ?? "") === cat && String(r?.[colorField] ?? "") === g);
        return hit ? Number(hit[yField] ?? 0) : 0;
      }),
    }));
  } else {
    series = [{
      name: labelOf(yField),
      type: echartsType,
      smooth: echartsType === "line",
      ...(isArea ? { areaStyle: { opacity: 0.25 } } : {}),
      ...(echartsType === "bar" ? { itemStyle: { borderRadius: [4, 4, 0, 0] } } : {}),
      data: categories.map((cat) => {
        const hit = rows.find((r) => String(r?.[xField] ?? "") === cat);
        return hit ? Number(hit[yField] ?? 0) : 0;
      }),
    }];
  }

  return {
    width,
    height,
    option: {
      backgroundColor: bg,
      title: { text: titleText, left: 16, top: 10 },
      tooltip: { trigger: "axis" },
      legend: { bottom: 8, type: "scroll" },
      grid: { left: 56, right: 24, top: 56, bottom: 48, containLabel: true },
      xAxis: { type: "category", data: categories, name: labelOf(xField) },
      yAxis: { type: "value", name: labelOf(yField) },
      series,
    },
  };
}

export function inlineFallbackSvg(width, height, titleText = "", bg = "#ffffff") {
  const safeBg = /^#[0-9a-fA-F]{6}$/.test(bg) ? bg : "#ffffff";
  const escaped = String(titleText || "Chart")
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#39;");
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}"><rect width="100%" height="100%" fill="${safeBg}"/><text x="24" y="40" font-size="16" fill="#222222">${escaped}</text></svg>`;
}

export async function executeFlintChartProxy({
  target,
  allowInlineFallback = false,
  fetchFn = fetch,
  spec,
  format = "png",
  scale = 1,
  background = "#ffffff",
  alt = "生成的图表",
  taskId = "",
}) {
  if (!target && !allowInlineFallback) {
    throw new Error("TuGantry chart proxy is not configured");
  }

  if (target) {
    const response = await fetchFn(target.endpoint, {
      method: "POST",
      signal: proxyTimeoutSignal(300_000),
      headers: {
        ...correlationHeaders(),
        ...target.headers,
        "content-type": "application/json",
        "x-tugantry-task-id": taskId,
      },
      body: JSON.stringify({ spec, format, scale, background }),
    });
    if (response.ok) {
      return { result: await response.json(), mode: "worker" };
    }
    if (response.status !== 503 || !allowInlineFallback) {
      throw new Error(`chart request failed (${response.status}): ${(await response.text()).slice(0, 300)}`);
    }

    const built = buildInlineEChartsOption(spec, alt, background);
    if (format === "png") {
      const inlineResp = await fetchFn(target.endpoint, {
        method: "POST",
        signal: proxyTimeoutSignal(60_000),
        headers: {
          ...correlationHeaders(),
          ...target.headers,
          "content-type": "application/json",
          "x-tugantry-task-id": taskId,
        },
        body: JSON.stringify({
          inlineFallback: true,
          format: "png",
          width: built.width,
          height: built.height,
          background,
          option: built.option,
        }),
      });
      if (!inlineResp.ok) {
        throw new Error(`inline chart fallback failed (${inlineResp.status}): ${(await inlineResp.text()).slice(0, 300)}`);
      }
      return { result: await inlineResp.json(), mode: "inline-echarts" };
    }
    return {
      mode: "inline-echarts",
      result: {
        format: "svg",
        width: built.width,
        height: built.height,
        data: Buffer.from(inlineFallbackSvg(built.width, built.height, alt, background), "utf8").toString("base64"),
        warnings: ["当前以轻量 SVG 回退输出；如需完整 chart-worker 导出，请配置 CHART_WORKER_URL。"],
      },
    };
  }

  const built = buildInlineEChartsOption(spec, alt, background);
  return {
    mode: "inline-echarts",
    result: {
      format,
      width: built.width,
      height: built.height,
      data: format === "svg"
        ? Buffer.from(inlineFallbackSvg(built.width, built.height, alt, background), "utf8").toString("base64")
        : INLINE_FALLBACK_PNG_BASE64,
      warnings: ["当前以轻量内置 ECharts 选项模式运行；如需高清静态图与交互卡片，请配置 CHART_WORKER_URL 启用 chart-worker。"],
    },
  };
}

async function runCLI() {
  const endpoint = process.env.TUGANTRY_CHART_URL || "";
  const principal = process.env.TUGANTRY_CHART_PRINCIPAL || "";
  const token = process.env.TUGANTRY_CHART_TOKEN || "";
  const allowInlineFallback = process.env.TUGANTRY_CHART_INLINE_FALLBACK === "1";
  const target = resolveToolProxyTarget({ url: endpoint, principal, token, tool: "chart" });
  let taskId = process.env.TUGANTRY_TASK_ID || "";
  const argv = process.argv.slice(2);

  if (argv.includes("-h") || argv.includes("--help")) usage(0);
  if (argv.includes("--version")) {
    process.stdout.write("flint-chart 1.2.2 (TuGantry ECharts worker)\n");
    process.exit(0);
  }
  if (!target && !allowInlineFallback) fail("TuGantry chart proxy is not configured");

  let specFile = "";
  let output = "";
  let format = "png";
  let scale = 1;
  let background = "#ffffff";
  let alt = "生成的图表";
  for (let index = 0; index < argv.length; index += 1) {
    const value = argv[index];
    if (value === "render") continue;
    if (value === "--spec") specFile = required(argv[++index], value);
    else if (value === "-o" || value === "--output") output = required(argv[++index], value);
    else if (value === "--format") format = required(argv[++index], value);
    else if (value === "--scale") scale = Number(required(argv[++index], value));
    else if (value === "--background") background = required(argv[++index], value);
    else if (value === "--alt") alt = required(argv[++index], value).slice(0, 80).replace(/[\[\]()]/g, "");
    else if (value === "--task-id") taskId = required(argv[++index], value);
    else fail(`unsupported option: ${value}`);
  }
  if (!specFile || !output) fail("--spec and --output are required");
  if (!/^[a-f0-9]{32}$/.test(taskId)) fail("current task identity is unavailable");
  if (!new Set(["png", "svg"]).has(format)) fail("--format must be png or svg");
  if (![1, 2].includes(scale)) fail("--scale must be 1 or 2");
  if (!/^#[0-9a-fA-F]{6}$/.test(background)) fail("--background must be a six-digit hex color");
  if (!output.toLowerCase().endsWith(`.${format}`)) fail(`output must end in .${format}`);

  const specPath = await validateInput(specFile);
  const spec = JSON.parse(await readFile(specPath, "utf8"));
  let outcome;
  try {
    outcome = await executeFlintChartProxy({
      target,
      allowInlineFallback,
      spec,
      format,
      scale,
      background,
      alt,
      taskId,
    });
  } catch (error) {
    fail(error?.message || "chart request failed");
  }
  const { result, mode } = outcome;
  const bytes = Buffer.from(result.data || "", "base64");
  if (!bytes.length || bytes.length > MAX_OUTPUT) fail("chart worker returned an invalid output");
  if (format === "png" && !bytes.subarray(0, 8).equals(Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]))) fail("chart worker returned an invalid PNG");
  if (format === "svg" && !bytes.subarray(0, 1024).toString("utf8").includes("<svg")) fail("chart worker returned an invalid SVG");
  const outputPath = await atomicOutput(output, bytes);
  const summary = {
    output: relative(process.cwd(), outputPath),
    format,
    width: result.width,
    height: result.height,
    ...(mode !== "worker" ? { mode } : {}),
    warnings: result.warnings || [],
  };
  if (format === "png") {
    const chartURL = /^\/api\/v1\/tasks\/[a-f0-9]{32}\/charts\/[a-f0-9]{32}$/.test(result.chartUrl || "") ? result.chartUrl : "";
    const attachmentURL = /^\/api\/v1\/tasks\/[a-f0-9]{32}\/attachments\/[a-f0-9]{32}$/.test(result.attachmentUrl || "") ? result.attachmentUrl : "";
    if (chartURL) summary.artifacts = [{ version: 1, kind: "interactive-chart", url: chartURL, title: alt }];
    else if (attachmentURL) summary.artifacts = [{ version: 1, kind: "image", url: attachmentURL, title: alt }];
  }
  process.stdout.write(JSON.stringify(summary) + "\n");
}

async function validateInput(value) {
  const path = await realpath(resolve(process.cwd(), required(value, "spec"))).catch(() => "");
  assertInsideTask(path);
  const info = await stat(path).catch(() => null);
  if (!info?.isFile() || info.size <= 0 || info.size > MAX_SPEC) fail("spec must be a regular JSON file between 1 byte and 2 MiB");
  return path;
}
async function atomicOutput(value, bytes) {
  const path = resolve(process.cwd(), required(value, "output"));
  assertInsideTask(path);
  const parent = await realpath(dirname(path)).catch(() => "");
  assertInsideTask(parent);
  const current = await stat(path).catch(() => null);
  if (current && !current.isFile()) fail("output must be a regular file");
  const temporary = await mkdtemp(join(parent, ".tugantry-chart-"));
  const staged = join(temporary, basename(path));
  try {
    await writeFile(staged, bytes, { mode: 0o600 });
    await rename(staged, path);
  } finally {
    await rm(temporary, { recursive: true, force: true });
  }
  return path;
}
function assertInsideTask(path) {
  const root = resolve(process.cwd());
  if (!root.startsWith("/workspace/")) fail("current directory must be a task directory under /workspace");
  const rel = relative(root, path);
  if (!path || rel.startsWith("..") || isAbsolute(rel)) fail("chart files must remain inside the current task directory");
}
function required(value, label) { if (!value || value.startsWith("-")) fail(`${label} requires a value`); return value; }
function usage(code) {
  process.stdout.write("Usage: flint-chart render --spec SPEC.json --output CHART.png [--format png|svg] [--scale 1|2] [--background '#ffffff'] [--alt TEXT]\n");
  process.exit(code);
}
function fail(message) { process.stderr.write(message + "\n"); process.exit(2); }

function isExecutedDirectly() {
  if (!process.argv[1]) return false;
  try {
    return realpathSync(process.argv[1]) === fileURLToPath(import.meta.url);
  } catch {
    return false;
  }
}

if (isExecutedDirectly()) {
  await runCLI();
}
