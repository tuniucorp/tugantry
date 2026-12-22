import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

import {
  buildInlineEChartsOption,
  executeFlintChartProxy,
  inlineFallbackSvg,
} from "../flint-chart-proxy.mjs";
import {
  convertLocally,
  executeMarkItDownProxy,
} from "../markitdown-proxy.mjs";

const execFileAsync = promisify(execFile);
const flintProxyPath = fileURLToPath(new URL("../flint-chart-proxy.mjs", import.meta.url));
const markitdownProxyPath = fileURLToPath(new URL("../markitdown-proxy.mjs", import.meta.url));

test("flint-chart and markitdown CLIs stay fail-closed unless fallback is enabled", async () => {
  await assert.rejects(
    execFileAsync(process.execPath, [flintProxyPath, "render", "--spec", "a.json", "--output", "a.png"], {
      env: { PATH: process.env.PATH },
    }),
    (error) => error.code === 2 && /TuGantry chart proxy is not configured/.test(error.stderr),
  );
  await assert.rejects(
    execFileAsync(process.execPath, [markitdownProxyPath, "a.csv"], {
      env: { PATH: process.env.PATH },
    }),
    (error) => error.code === 2 && /TuGantry MarkItDown proxy is not configured/.test(error.stderr),
  );
});

test("buildInlineEChartsOption produces safe declarative bar, line, pie, and scatter charts", () => {
  const bar = buildInlineEChartsOption({
    data: { values: [{ month: "Jan", rev: 120 }, { month: "Feb", rev: 180 }] },
    field_display_names: { rev: "Revenue" },
    chart_spec: { chartType: "Bar Chart", encodings: { x: { field: "month" }, y: { field: "rev" } } },
  }, "Monthly", "#ffffff");
  assert.equal(bar.option.series[0].type, "bar");
  assert.deepEqual(bar.option.xAxis.data, ["Jan", "Feb"]);
  assert.doesNotMatch(JSON.stringify(bar), /formatter|javascript:/);

  const pie = buildInlineEChartsOption({
    data: { values: [{ cat: "A", val: 30 }, { cat: "B", val: 70 }] },
    chart_spec: { chartType: "Rose Donut Chart", encodings: { color: { field: "cat" }, theta: { field: "val" } } },
  }, "Share", "#ffffff");
  assert.equal(pie.option.series[0].type, "pie");
  assert.equal(pie.option.series[0].roseType, "radius");

  const svg = inlineFallbackSvg(320, 240, 'Q1 <Revenue> & "Ops"', "#ffffff");
  assert.match(svg, /^<svg /);
  assert.match(svg, /Q1 &lt;Revenue&gt; &amp; &quot;Ops&quot;/);
});

test("executeFlintChartProxy falls back cleanly on 503 worker unavailable and offline compose", async () => {
  const calls = [];
  const res = await executeFlintChartProxy({
    target: { endpoint: "http://backend/internal/v1/charts/render", headers: { authorization: "Bearer tok" } },
    allowInlineFallback: true,
    spec: { data: { values: [{ x: "A", y: 5 }] }, chart_spec: { chartType: "Bar Chart", encodings: { x: { field: "x" }, y: { field: "y" } } } },
    format: "png",
    taskId: "a".repeat(32),
    fetchFn: async (_url, init) => {
      const body = JSON.parse(init.body);
      calls.push(body);
      if (!body.inlineFallback) {
        return new Response(JSON.stringify({ error: "chart_unavailable" }), { status: 503 });
      }
      return new Response(JSON.stringify({ chartUrl: `/api/v1/tasks/${"a".repeat(32)}/charts/${"b".repeat(32)}`, data: "AQID" }), { status: 200 });
    },
  });
  assert.equal(calls.length, 2);
  assert.equal(calls[1].inlineFallback, true);
  assert.equal(res.mode, "inline-echarts");
  assert.match(res.result.chartUrl, /^\/api\/v1\/tasks\/a{32}\/charts\/b{32}$/);

  const offline = await executeFlintChartProxy({
    target: null,
    allowInlineFallback: true,
    spec: { data: { values: [{ x: "A", y: 5 }] } },
    format: "svg",
    alt: "Offline Chart",
  });
  assert.equal(offline.mode, "inline-echarts");
  assert.match(Buffer.from(offline.result.data, "base64").toString("utf8"), /<svg /);
});

test("convertLocally and executeMarkItDownProxy convert local CSV/HTML and fall back on 503", async (t) => {
  const dir = await mkdtemp(join(tmpdir(), "tugantry-markitdown-local-"));
  t.after(() => rm(dir, { recursive: true, force: true }));

  const csvPath = join(dir, "sales.csv");
  await writeFile(csvPath, "city,note\nShanghai,\"a|b\"\n");
  const md = (await convertLocally(csvPath)).toString("utf8");
  assert.match(md, /\| city \| note \|/);
  assert.match(md, /\| Shanghai \| a\\\|b \|/);

  const htmlPath = join(dir, "doc.html");
  await writeFile(htmlPath, "<html><script>alert(1)</script><body><h1>Hi &amp; Bye</h1></body></html>");
  assert.equal((await convertLocally(htmlPath)).toString("utf8").trim(), "Hi & Bye");

  const fallbackBytes = await executeMarkItDownProxy({
    target: { endpoint: "http://backend/internal/v1/markitdown/convert", headers: {} },
    allowLocalFallback: true,
    inputPath: csvPath,
    fetchFn: async () => new Response(JSON.stringify({ error: "markitdown_unavailable" }), { status: 503 }),
  });
  assert.match(fallbackBytes.toString("utf8"), /\| Shanghai \|/);

  await assert.rejects(
    executeMarkItDownProxy({
      target: { endpoint: "http://backend/internal/v1/markitdown/convert", headers: {} },
      allowLocalFallback: true,
      inputPath: csvPath,
      fetchFn: async () => new Response("unauthorized", { status: 401 }),
    }),
    /MarkItDown request failed \(401\)/,
  );
});
