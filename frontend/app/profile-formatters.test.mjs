import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { formatCompactNumber, formatCNYMilli, formatUSDCost, formatInputCacheHitRate, showQichachaUsage, formatQichachaCost } from "./profile-formatters.mjs";

test("Qichacha hides unused accounts and preserves unpriced costs", async () => {
  for (const usage of [undefined, null, {available: true, requests: 0}, {available: false, requests: 1}, {available: true, requests: NaN}]) assert.equal(showQichachaUsage(usage), false);
  assert.equal(showQichachaUsage({available: true, requests: 1}), true);
  assert.equal(formatQichachaCost({pricedRequests: 1, estimatedCostMilliCNY: 300}), "¥0.30");
  assert.equal(formatQichachaCost({pricedRequests: 87, estimatedCostMilliCNY: 26100}), "¥26.10");
  assert.equal(formatQichachaCost({pricedRequests: 0, estimatedCostMilliCNY: 0}), "—");
  assert.equal(formatQichachaCost({pricedRequests: 1, estimatedCostMilliCNY: -1}), "—");
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(page, /showQichachaUsage\(profile.qichacha\)/);
  assert.match(page, /参考费用（人民币）/);
  assert.match(page, /不是实际账单/);
  assert.match(page, /backfilledRequests/);
  assert.match(page, /不是历史实际扣费/);
});

test("input cache ratio uses token-weighted totals and preserves unavailable data", () => {
  assert.equal(formatInputCacheHitRate(125, 200), "62.50%");
  assert.equal(formatInputCacheHitRate(0, 200), "0.00%");
  assert.equal(formatInputCacheHitRate(200, 200), "100.00%");
  for (const [cached, prompt] of [[undefined, 200], [null, 200], [0, 0], [-1, 200], [201, 200], [NaN, 200], [2, Infinity]]) {
    assert.equal(formatInputCacheHitRate(cached, prompt), "—");
  }
});

test("formats profile model spend with exactly two decimal places", () => {
  assert.equal(formatUSDCost(14.0993), "US$14.10");
  assert.equal(formatUSDCost(0.004), "US$0.00");
  assert.equal(formatUSDCost(0), "US$0.00");
  assert.equal(formatUSDCost(Number.NaN), "—");
});

test("formats compact counts and milli-CNY currency values cleanly", () => {
  assert.equal(formatCompactNumber(0), "0");
  assert.equal(formatCompactNumber(Number.NaN), "—");
  assert.equal(formatCNYMilli(25), "¥0.025");
  assert.equal(formatCNYMilli(800), "¥0.80");
  assert.equal(formatCNYMilli(-1), "—");
  assert.equal(formatCNYMilli(Number.NaN), "—");
});

test("profile storage exposes manual development cache cleanup", async () => {
  const source = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(source, /developmentCacheBytes/);
  assert.match(source, /\/api\/v1\/profile\/development-cache\/clear/);
  assert.match(source, /清理开发缓存/);
  assert.match(source, /不会删除已安装工具、项目文件或会话/);
});
