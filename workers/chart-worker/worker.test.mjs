import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import test from "node:test";

const token = "0123456789abcdef0123456789abcdef";
const port = 18802;
let child;

test.before(async () => {
  child = spawn(process.execPath, [new URL("./server.mjs", import.meta.url).pathname], { env: { ...process.env, PORT: String(port), CHART_WORKER_TOKEN: token }, stdio: "ignore" });
  for (let attempt = 0; attempt < 50; attempt += 1) {
    if ((await fetch(`http://127.0.0.1:${port}/healthz`).catch(() => null))?.ok) return;
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  throw new Error("chart worker did not start");
});
test.after(async () => { child.kill("SIGTERM"); await once(child, "close"); });

test("renders an ECharts PNG with inline rows", async () => {
  const response = await render({
    format: "png", scale: 1, background: "#ffffff",
    spec: { data: { values: [{ month: "Jan", value: 12 }, { month: "Feb", value: 19 }] }, semantic_types: { month: "string", value: "number" }, chart_spec: { chartType: "Bar Chart", encodings: { x: { field: "month" }, y: { field: "value" } } } },
  });
  assert.equal(response.status, 200);
  const result = await response.json();
  assert.equal(result.mimeType, "image/png");
  assert.deepEqual(Buffer.from(result.data, "base64").subarray(0, 8), Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]));
  assert.equal(result.echartsOption.series[0].type, "bar");
  assert.equal(result.echartsOption.tooltip.renderMode, "richText");
  assert.equal(result.echartsOption.tooltip.enterable, false);
  assert.equal(Object.keys(result.echartsOption).some((key) => key.startsWith("_")), false);
});

test("renders reviewed advanced properties and small multiples", async () => {
  const response = await render({
    format: "svg", scale: 1, background: "#ffffff",
    spec: {
      data: { values: [
        { month: "Jan", channel: "Web", region: "East", value: 12 },
        { month: "Jan", channel: "Store", region: "East", value: 8 },
        { month: "Feb", channel: "Web", region: "West", value: 15 },
        { month: "Feb", channel: "Store", region: "West", value: 10 },
      ] },
      semantic_types: { month: "string", channel: "string", region: "string", value: "number" },
      chart_spec: {
        chartType: "Stacked Bar Chart",
        encodings: { x: { field: "month" }, y: { field: "value" }, color: { field: "channel" }, column: { field: "region" } },
        chartProperties: { stackMode: "normalize" },
      },
    },
  });
  assert.equal(response.status, 200);
  const result = await response.json();
  assert.equal(result.mimeType, "image/svg+xml");
  assert.equal(result.echartsOption, undefined);
  assert.match(Buffer.from(result.data, "base64").toString("utf8"), /<svg/);
});

test("rejects encodings that reference missing fields", async () => {
  const response = await render({ format: "png", scale: 1, background: "#ffffff", spec: { data: { values: [{ x: "A", y: 1 }] }, chart_spec: { chartType: "Bar Chart", encodings: { x: { field: "x" }, y: { field: "missing" } } } } });
  assert.equal(response.status, 422);
});

test("rejects file references and unsupported backends by construction", async () => {
  const response = await render({ format: "png", scale: 1, background: "#ffffff", spec: { data: { url: "/etc/passwd" }, chart_spec: { chartType: "Bar Chart", encodings: { x: "x", y: "y" } } } });
  assert.equal(response.status, 422);
});

test("requires the worker bearer token", async () => {
  const response = await fetch(`http://127.0.0.1:${port}/v1/render`, { method: "POST", body: "{}" });
  assert.equal(response.status, 401);
});

function render(body) {
  return fetch(`http://127.0.0.1:${port}/v1/render`, { method: "POST", headers: { authorization: `Bearer ${token}`, "content-type": "application/json" }, body: JSON.stringify(body) });
}
