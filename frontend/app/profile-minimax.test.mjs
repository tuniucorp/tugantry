import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const page = readFileSync(new URL("./page.tsx", import.meta.url), "utf8");
const integrationAuth = readFileSync(new URL("./integration-authorization.tsx", import.meta.url), "utf8");

test("MiniMax usage moved from profile to MiniMax skills configuration page with versioned estimates", () => {
  assert.doesNotMatch(page, /MiniMax 使用统计/u);
  assert.doesNotMatch(page, /minimax-usage-card/u);

  assert.match(integrationAuth, /spec\.provider === "minimax"/u);
  assert.match(integrationAuth, /\/api\/v1\/settings\/integrations\/minimax\/usage/u);
  assert.match(integrationAuth, /MiniMax 使用统计/u);
  assert.match(integrationAuth, /图片请求 \/ 计划 \/ 成功/u);
  assert.match(integrationAuth, /视频请求 \/ 计划 \/ 实际输出/u);
  assert.match(integrationAuth, /API 回报 Token（仅观测）/u);
  assert.match(integrationAuth, /刊例价估算 \/ 覆盖（历史）/u);
  assert.match(integrationAuth, /括号内是缺少快照、按当前刊例价回溯估算的历史请求/u);
  assert.doesNotMatch(integrationAuth, /MiniMax[^\n]{0,300}个人实际费用/u);
});
