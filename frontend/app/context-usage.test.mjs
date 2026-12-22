import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

import {
  compactionDividerDetail,
  contextUsageTone,
  formatTokenCount,
  parseCompactionEvent,
  parseContextUsage,
  remainingTokens,
  usageBreakdown,
} from "./context-usage.mjs";
import { applyProcessEvent } from "./process-records.mjs";
import { groupProcessTimeline } from "./process-batch.mjs";

test("parseContextUsage validates active, systemTokens clamping, estimated, and compacted payloads", () => {
  const active = parseContextUsage({
    usedTokens: 184320,
    contextWindow: 256000,
    autoCompactLimit: 220000,
    systemTokens: 9800,
    estimated: true,
    percent: 72,
    state: "active",
    updatedAt: "2026-12-21T08:00:00Z",
  });
  assert.deepEqual(active, {
    usedTokens: 184320,
    contextWindow: 256000,
    autoCompactLimit: 220000,
    systemTokens: 9800,
    estimated: true,
    percent: 72,
    state: "active",
    updatedAt: "2026-12-21T08:00:00Z",
  });
  assert.equal(remainingTokens(active), 71680);

  const breakdown = usageBreakdown(active);
  assert.equal(breakdown.systemTokens, 9800);
  assert.equal(breakdown.conversationTokens, 174520);
  assert.equal(breakdown.remainingTokens, 71680);
  assert.ok(Math.abs(breakdown.systemPercent + breakdown.conversationPercent - breakdown.usedPercent) < 0.001);

  // Clamps systemTokens when larger than usedTokens.
  const clamped = parseContextUsage({ usedTokens: 4000, contextWindow: 256000, systemTokens: 9800, state: "active" });
  assert.equal(clamped.systemTokens, 4000);
  assert.equal(usageBreakdown(clamped).conversationTokens, 0);

  const compacted = parseContextUsage({
    usedTokens: null,
    contextWindow: 256000,
    autoCompactLimit: 220000,
    percent: null,
    state: "compacted",
  });
  assert.deepEqual(compacted, {
    usedTokens: null,
    contextWindow: 256000,
    autoCompactLimit: 220000,
    percent: null,
    state: "compacted",
  });
  assert.equal(remainingTokens(compacted), null);
  assert.equal(usageBreakdown(compacted), null);

  assert.equal(parseContextUsage({ usedTokens: -1, contextWindow: 256000, state: "active" }), null);
  assert.equal(parseContextUsage({ usedTokens: 100, contextWindow: 0, state: "active" }), null);
  assert.equal(parseContextUsage({ usedTokens: 100, contextWindow: 256000, state: "weird" }), null);
});

test("contextUsageTone covers normal, warn, and high thresholds", () => {
  const normal = parseContextUsage({ usedTokens: 97000, contextWindow: 256000, autoCompactLimit: 220000, percent: 38, state: "active" });
  const warn = parseContextUsage({ usedTokens: 170000, contextWindow: 256000, autoCompactLimit: 220000, percent: 66, state: "active" });
  const high = parseContextUsage({ usedTokens: 206000, contextWindow: 256000, autoCompactLimit: 220000, percent: 80, state: "active" });
  const compacted = parseContextUsage({ usedTokens: null, contextWindow: 256000, autoCompactLimit: 220000, percent: null, state: "compacted" });

  assert.equal(contextUsageTone(normal), "normal");
  assert.equal(contextUsageTone(warn), "warn");
  assert.equal(contextUsageTone(high), "high");
  assert.equal(contextUsageTone(compacted), "normal");
});

test("formatTokenCount produces readable compact labels", () => {
  assert.equal(formatTokenCount(850), "850");
  assert.equal(formatTokenCount(4200), "4.2K");
  assert.equal(formatTokenCount(9500), "9.5K");
  assert.equal(formatTokenCount(184320), "184K");
  assert.equal(formatTokenCount(256000), "256K");
  assert.equal(formatTokenCount(1_000_000), "1M");
});

test("applyProcessEvent and groupProcessTimeline render context_compacted outside collapsed process batches and deduplicate by id", () => {
  const base = [{ id: "t1:assistant", role: "assistant", text: "", createdAt: "2026-12-21T08:00:00Z" }];
  let messages = applyProcessEvent(base, { type: "tool_start", data: { id: "tool-1", name: "bash", summary: "ls" } });
  messages = applyProcessEvent(messages, {
    type: "context_compacted",
    data: { id: "c1", reason: "auto", tokensBefore: 225000, timestamp: "2026-12-21T08:01:00Z", summary: "ignored" },
  });
  messages = applyProcessEvent(messages, {
    type: "context_compacted",
    data: { id: "c1", reason: "auto", tokensBefore: 225000, timestamp: "2026-12-21T08:01:00Z" },
  });
  messages = applyProcessEvent(messages, { type: "text_delta", data: "整理后继续回答" });

  const timeline = groupProcessTimeline(messages[0].process);
  assert.deepEqual(timeline.map((item) => item.kind), ["process", "compaction", "answer"]);
  assert.equal(timeline[1].step.id, "c1");
  assert.equal(timeline[1].step.tokensBefore, 225000);
  assert.equal("summary" in timeline[1].step, false);
  assert.equal(parseCompactionEvent({ id: "bad", reason: "other", timestamp: "2026-12-21T08:01:00Z" }), null);
  assert.match(compactionDividerDetail(timeline[1].step), /整理前约 225K/);
  assert.match(compactionDividerDetail(timeline[1].step), /历史记录与文件均已保留/);
});

test("ContextUsageIndicator uses scoped dot modifiers without colliding with global .conversation layout", () => {
  const component = readFileSync(new URL("./context-usage-indicator.tsx", import.meta.url), "utf8");
  const styles = readFileSync(new URL("./globals.css", import.meta.url), "utf8");

  assert.doesNotMatch(component, /context-usage-dot\s+(?:system|conversation|free)\b/);
  assert.match(component, /context-usage-dot--system/);
  assert.match(component, /context-usage-dot--conversation/);
  assert.match(component, /context-usage-dot--free/);
  assert.doesNotMatch(styles, /\.context-usage-dot\.(?:system|conversation|free)\b/);
  assert.match(styles, /\.context-usage-dot--conversation\s*\{/);
  assert.match(component, />对话容量</);
  assert.match(component, />说明和工具</);
  assert.match(component, /showLongTaskHint && \(\s*<p className="context-usage-footer-hint">不同工作建议新建任务，响应更快<\/p>/);
});
