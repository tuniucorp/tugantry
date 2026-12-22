import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import test from "node:test";

async function source(t, path) {
  const url = new URL(path, import.meta.url);
  try { await access(url); } catch (error) {
    if (error?.code === "ENOENT") { t.skip("source packaging check runs before the Runtime build discards source files"); return ""; }
    throw error;
  }
  return readFile(url, "utf8");
}

for (const dockerfile of ["../Dockerfile", "../Dockerfile.local"]) {
  test(`${dockerfile} keeps only dedicated-worker proxies`, async (t) => {
    const body = await source(t, dockerfile);
    if (!body) return;
    assert.doesNotMatch(body, /COPY runtime\/xiaohongshu\//);
    assert.doesNotMatch(body, /xhs-auth\.(?:mjs|py)/);
    assert.doesNotMatch(body, /COPY runtime\/markitdown\//);
    assert.doesNotMatch(body, /xiaohongshu-cli\/\.venv/);
    assert.doesNotMatch(body, /runtime\/markitdown\/\.venv/);
    assert.doesNotMatch(body, /dreamina-cli-linux-|gcx[-_](?:0\.\d+\.\d+[-_])?linux-|tuniu-rag-cli\/\.venv/);
    assert.match(body, /markitdown-proxy\.mjs \/usr\/local\/bin\/markitdown/);
    assert.match(body, /flint-chart-proxy\.mjs \/usr\/local\/bin\/flint-chart/);
    assert.doesNotMatch(body, /flint-chart-mcp|node_modules\/flint-chart/);
    assert.match(body, /xhs-proxy\.mjs \/usr\/local\/bin\/xhs/);
    assert.match(body, /dreamina-proxy\.mjs \/usr\/local\/bin\/dreamina/);
    assert.match(body, /minimax-cli\.mjs \/usr\/local\/bin\/minimax/);
    assert.match(body, /gcx-proxy\.mjs \/usr\/local\/bin\/gcx/);
    assert.doesNotMatch(body, /tuniu-proxy\.mjs|custom-trip-proxy\.mjs|difeng/);
  });
}

test("employee Runtime bridge does not import worker-owned Xiaohongshu authorization", async (t) => {
  const bridge = await source(t, "../bridge.mjs");
  if (!bridge) return;
  assert.doesNotMatch(bridge, /xhs-auth\.mjs|XiaohongshuQrAuth/);
});

test("dedicated Chart Worker owns the pinned Flint renderer", async (t) => {
  const chart = await source(t, "../../workers/chart-worker/Dockerfile");
  if (!chart) return;
  assert.match(chart, /flint-chart-mcp\/package\.json/);
  assert.match(chart, /= \"1\.2\.2\"/);
});

test("dedicated workers own the pinned Python dependencies", async (t) => {
  const markitdown = await source(t, "../../workers/markitdown-worker/Dockerfile");
  const xhs = await source(t, "../../workers/xiaohongshu-worker/Dockerfile");
  if (!markitdown || !xhs) return;
  assert.match(markitdown, /ARG MARKITDOWN_VERSION=0\.1\.6/);
  assert.match(markitdown, /COPY runtime\/markitdown\//);
  assert.match(xhs, /ARG XHS_CLI_VERSION=0\.6\.4/);
  assert.match(xhs, /COPY runtime\/xiaohongshu\//);
  assert.match(xhs, /sed -n 's\/\^xhs, version \/\/p'/);
  assert.doesNotMatch(xhs, /tr -d '\\\\\\\\r'/);
});

test("Runtime bridge does not load the dedicated Xiaohongshu auth adapter", async (t) => {
  const bridge = await source(t, "../bridge.mjs");
  if (!bridge) return;
  assert.doesNotMatch(bridge, /from ["']\.\/xhs-auth\.mjs["']/);
});

test("dedicated integration images own their real providers and credentials", async (t) => {
  const dreamina = await source(t, "../../workers/dreamina-adapter/Dockerfile");
  const gcx = await source(t, "../../workers/gcx-worker/Dockerfile");
  const qichacha = await source(t, "../../workers/qichacha-worker/Dockerfile");
  const qichachaServer = await source(t, "../../workers/qichacha-worker/server.mjs");
  const minimaxBackend = await source(t, "../../backend/internal/integrations/minimax/client.go");
  if (!dreamina || !gcx || !qichacha || !qichachaServer || !minimaxBackend) return;
  assert.match(dreamina, /ARG DREAMINA_CLI_VERSION=1\.4\.11/);
  assert.match(dreamina, /dreamina-cli-\$DREAMINA_CLI_VERSION-linux-amd64\.bin/);
  assert.match(gcx, /ARG GCX_VERSION=0\.4\.4/);
  assert.match(gcx, /https:\/\/github\.com\/grafana\/gcx\/releases\/download/);
  assert.match(gcx, /gcx_\$\{GCX_VERSION\}_linux_\$\{arch\}\.tar\.gz/);
  assert.match(minimaxBackend, /api\.minimaxi\.com/);
  assert.match(qichacha, /workers\/qichacha-worker\/package-lock\.json/);
  assert.match(qichachaServer, /QICHACHA_API_KEY/);
  assert.match(qichachaServer, /https:\/\/agent\.qcc\.com\/mcp/);
});
