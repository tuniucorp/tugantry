import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, mkdir, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

import {
  buildCompactionEvent,
  buildContextUsage,
  DEFAULT_CODEX_SYSTEM_TOKENS,
  DEFAULT_PI_SYSTEM_TOKENS,
  estimateCodexSystemTokens,
  estimatePiSystemTokens,
  extractMessageContextTokens,
  resolveContextLimits,
  usageFromCodexTokenUsage,
  usageFromPiSession,
} from "../context-usage.mjs";
import { createPiEventMapper } from "../event-map.mjs";
import { CodexEventMapper, codexThreadHistory, reconcileRolloutArtifacts } from "../codex-event-map.mjs";
import { readCodexTaskContextUsage } from "../codex-runtime.mjs";
import { closeHistoryIndexes, readPiHistoryPage } from "../history-index.mjs";
import { parseSessionJSONL, readTaskContextUsage } from "../session-history.mjs";
import { isProcessEventType } from "../turn-runs.mjs";

test("resolveContextLimits reads company catalog and respects reported context window", () => {
  assert.deepEqual(resolveContextLimits("deepseek-flash"), {
    contextWindow: 256000,
    autoCompactLimit: 220000,
  });
  assert.deepEqual(resolveContextLimits("gpt-6.2-astra", 400000), {
    contextWindow: 400000,
    autoCompactLimit: null,
  });
  assert.equal(resolveContextLimits("unknown-model"), null);
});

test("buildContextUsage normalizes active, systemTokens clamping, estimated, and compacted states", () => {
  const active = buildContextUsage({
    usedTokens: 184320,
    contextWindow: 256000,
    autoCompactLimit: 220000,
    systemTokens: 10000,
    state: "active",
    updatedAt: "2026-12-21T08:00:00.000Z",
  });
  assert.deepEqual(active, {
    usedTokens: 184320,
    contextWindow: 256000,
    autoCompactLimit: 220000,
    systemTokens: 10000,
    percent: 72,
    state: "active",
    updatedAt: "2026-12-21T08:00:00.000Z",
  });

  // systemTokens is clamped to usedTokens when total usage is smaller than base estimate.
  const clamped = buildContextUsage({
    usedTokens: 5000,
    contextWindow: 256000,
    systemTokens: 12000,
    estimated: true,
    state: "active",
  });
  assert.equal(clamped.systemTokens, 5000);
  assert.equal(clamped.estimated, true);

  const compacted = buildContextUsage({
    usedTokens: 230000,
    contextWindow: 256000,
    autoCompactLimit: 220000,
    state: "compacted",
    updatedAt: "2026-12-21T08:05:00.000Z",
  });
  assert.deepEqual(compacted, {
    usedTokens: null,
    contextWindow: 256000,
    autoCompactLimit: 220000,
    percent: null,
    state: "compacted",
    updatedAt: "2026-12-21T08:05:00.000Z",
  });
  assert.equal(buildContextUsage({ usedTokens: -1, contextWindow: 256000, state: "active" }), null);
});

test("estimatePiSystemTokens and estimateCodexSystemTokens compute deterministic base tokens", () => {
  const piSession = {
    systemPrompt: "You are TuGantry.\n" + "规则说明".repeat(500),
    agent: {
      state: {
        tools: [
          { name: "bash", description: "Run shell commands", parameters: { type: "object", properties: { command: { type: "string" } } } },
        ],
      },
    },
  };
  const piEstimate = estimatePiSystemTokens(piSession);
  assert.ok(piEstimate >= 1000);
  assert.equal(estimatePiSystemTokens(piSession), piEstimate);
  assert.equal(estimatePiSystemTokens({}), DEFAULT_PI_SYSTEM_TOKENS);

  assert.equal(estimateCodexSystemTokens(""), DEFAULT_CODEX_SYSTEM_TOKENS);
  assert.ok(estimateCodexSystemTokens("You are Codex.") > 6500);
});

test("buildCompactionEvent strips summary and normalizes reason", () => {
  const event = buildCompactionEvent({
    id: "c1",
    reason: "threshold",
    tokensBefore: 225000,
    timestamp: "2026-12-21T08:32:08.954Z",
    summary: "绝不能泄露的摘要",
  });
  assert.deepEqual(event, {
    type: "context_compacted",
    data: {
      id: "c1",
      reason: "auto",
      tokensBefore: 225000,
      timestamp: "2026-12-21T08:32:08.954Z",
    },
  });
  assert.equal(JSON.stringify(event).includes("绝不能泄露"), false);
});

test("Pi live event mapper emits systemTokens on message_end and drops straight to estimated post-compaction XXK on compaction_end", () => {
  const fakeSession = {
    model: { contextWindow: 256000 },
    systemPrompt: "a".repeat(36000),
    agent: { state: { tools: [{ name: "read", description: "Read file", parameters: { type: "object" } }] } },
    getContextUsage() {
      return { tokens: 128000, contextWindow: 256000, percent: 50 };
    },
  };
  const expectedSystem = estimatePiSystemTokens(fakeSession);
  const map = createPiEventMapper(undefined, {
    getContextUsage: (opts) => usageFromPiSession(fakeSession, "deepseek-flash", opts),
  });

  const msgEvents = map({
    type: "message_end",
    message: {
      role: "assistant",
      stopReason: "stop",
      usage: { input: 2000, cacheRead: 125000, output: 1000, totalTokens: 128000 },
    },
  });
  assert.equal(msgEvents.length, 2);
  assert.equal(msgEvents[0].action, "recover");
  assert.equal(msgEvents[1].event.type, "context_usage");
  assert.equal(msgEvents[1].event.data.usedTokens, 128000);
  assert.equal(msgEvents[1].event.data.systemTokens, expectedSystem);
  assert.equal(msgEvents[1].event.data.percent, 50);
  assert.equal(msgEvents[1].event.data.estimated, undefined);

  const abortedCompaction = map({ type: "compaction_end", aborted: true, result: { tokensBefore: 221000 } });
  assert.deepEqual(abortedCompaction, []);

  const failedCompaction = map({ type: "compaction_end", errorMessage: "upstream timeout" });
  assert.deepEqual(failedCompaction, []);

  const compactEvents = map({
    type: "compaction_end",
    reason: "threshold",
    timestamp: "2026-12-21T09:00:00.000Z",
    result: { id: "comp-1", tokensBefore: 224500, estimatedTokensAfter: 32000, summary: "私有压缩摘要" },
  });
  assert.equal(compactEvents.length, 2);
  assert.deepEqual(compactEvents[0].event, {
    type: "context_compacted",
    data: {
      id: "comp-1",
      reason: "auto",
      tokensBefore: 224500,
      timestamp: "2026-12-21T09:00:00.000Z",
    },
  });
  assert.equal(compactEvents[1].event.type, "context_usage");
  assert.equal(compactEvents[1].event.data.state, "active");
  assert.equal(compactEvents[1].event.data.estimated, true);
  assert.equal(compactEvents[1].event.data.systemTokens, expectedSystem);
  assert.equal(compactEvents[1].event.data.usedTokens, expectedSystem + 32000);
  assert.equal(compactEvents[1].event.data.percent, Math.round(((expectedSystem + 32000) / 256000) * 100));
  assert.equal(JSON.stringify(compactEvents).includes("私有压缩摘要"), false);
});

test("Codex live mapper includes systemTokens, handles compaction drop to estimated XXK, and deduplicates thread/compacted", () => {
  const mapper = new CodexEventMapper({ modelId: "deepseek-flash", systemTokens: 12500 });

  const usageEvents = mapper.map("thread/tokenUsage/updated", {
    tokenUsage: {
      last: { inputTokens: 150000, cachedInputTokens: 140000, outputTokens: 3600, totalTokens: 153600 },
      modelContextWindow: 256000,
    },
  });
  assert.equal(usageEvents.length, 1);
  assert.equal(usageEvents[0].type, "context_usage");
  assert.equal(usageEvents[0].data.usedTokens, 153600);
  assert.equal(usageEvents[0].data.systemTokens, 12500);
  assert.equal(usageEvents[0].data.percent, 60);

  const startEvents = mapper.map("item/started", { item: { id: "cc-1", type: "contextCompaction" } });
  assert.equal(startEvents.length, 1);
  assert.equal(startEvents[0].type, "status");
  assert.equal(startEvents[0].data.phase, "model_compacting");

  const doneEvents = mapper.map("item/completed", { item: { id: "cc-1", type: "contextCompaction" } });
  assert.equal(doneEvents.length, 2);
  assert.equal(doneEvents[0].type, "context_compacted");
  assert.equal(doneEvents[0].data.id, "cc-1");
  assert.equal(doneEvents[1].type, "context_usage");
  assert.equal(doneEvents[1].data.state, "active");
  assert.equal(doneEvents[1].data.estimated, true);
  assert.equal(doneEvents[1].data.systemTokens, 12500);
  assert.ok(doneEvents[1].data.usedTokens > 12500 && doneEvents[1].data.usedTokens < 100000);

  assert.deepEqual(mapper.map("thread/compacted", { threadId: "t1", turnId: "turn-1" }), []);

  const fallback = mapper.map("thread/compacted", { threadId: "t1", turnId: "turn-2" });
  assert.equal(fallback.length, 2);
  assert.equal(fallback[0].type, "context_compacted");
  assert.equal(fallback[1].type, "context_usage");
  assert.equal(fallback[1].data.state, "active");
  assert.equal(fallback[1].data.estimated, true);
});

test("Codex history and rollout preserve contextCompaction and read systemTokens + post-compaction estimate", async (t) => {
  const turns = codexThreadHistory({
    createdAt: 1766304000,
    turns: [{
      id: "turn-1",
      status: "completed",
      items: [
        { type: "userMessage", content: [{ text: "继续分析" }] },
        { type: "contextCompaction", id: "cc-hist-1" },
        { type: "agentMessage", text: "好的" },
      ],
    }],
  });
  assert.equal(turns.length, 1);
  assert.ok(turns[0].events.some((event) => event.type === "context_compacted" && event.data.id === "cc-hist-1"));

  const reconciled = reconcileRolloutArtifacts(
    [{ type: "text_delta", data: "好的" }],
    turns[0].events,
  );
  assert.ok(reconciled.some((event) => event.type === "context_compacted" && event.data.id === "cc-hist-1"));

  const root = await mkdtemp(join(tmpdir(), "tugantry-codex-usage-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const threadId = "12345678-1234-1234-1234-1234567890ab";
  const sessionsDir = join(root, "state", "sessions", "2026", "12");
  const taskDir = join(root, "task");
  await mkdir(sessionsDir, { recursive: true });
  await mkdir(taskDir, { recursive: true });
  await writeFile(join(taskDir, "codex-thread-id"), `${threadId}\n`);
  await writeFile(join(sessionsDir, `rollout-${threadId}.jsonl`), [
    JSON.stringify({
      type: "event_msg",
      timestamp: "2026-12-21T08:10:00.000Z",
      payload: {
        type: "token_count",
        info: {
          model_context_window: 256000,
          last_token_usage: { input_tokens: 100000, output_tokens: 2400, total_tokens: 102400 },
        },
      },
    }),
  ].join("\n") + "\n");

  const activeUsage = await readCodexTaskContextUsage(join(root, "state"), taskDir, "deepseek-flash");
  assert.equal(activeUsage?.state, "active");
  assert.equal(activeUsage?.usedTokens, 102400);
  assert.equal(activeUsage?.systemTokens, DEFAULT_CODEX_SYSTEM_TOKENS);
  assert.equal(activeUsage?.percent, 40);

  await writeFile(join(sessionsDir, `rollout-${threadId}.jsonl`), [
    JSON.stringify({
      type: "event_msg",
      timestamp: "2026-12-21T08:10:00.000Z",
      payload: {
        type: "token_count",
        info: {
          model_context_window: 256000,
          last_token_usage: { input_tokens: 220000, output_tokens: 2400, total_tokens: 222400 },
        },
      },
    }),
    JSON.stringify({
      type: "compacted",
      timestamp: "2026-12-21T08:11:00.000Z",
      payload: { message: "private summary" },
    }),
  ].join("\n") + "\n");
  const compactedUsage = await readCodexTaskContextUsage(join(root, "state"), taskDir, "deepseek-flash");
  assert.equal(compactedUsage?.state, "active");
  assert.equal(compactedUsage?.estimated, true);
  assert.equal(compactedUsage?.systemTokens, DEFAULT_CODEX_SYSTEM_TOKENS);
  assert.ok(compactedUsage?.usedTokens > DEFAULT_CODEX_SYSTEM_TOKENS);
});

test("Pi history-index (v2/v3) and session-history restore persisted compactedTokens and systemTokens from turn_terminal without summary", async (t) => {
  const dir = await mkdtemp(join(tmpdir(), "tugantry-pi-context-"));
  t.after(async () => {
    await closeHistoryIndexes();
    await rm(dir, { recursive: true, force: true });
  });

  const records = [];
  for (let i = 0; i < 7; i += 1) {
    records.push({
      type: "message",
      id: `u${i}`,
      parentId: i ? `a${i - 1}` : null,
      timestamp: `2026-12-21T08:0${i}:00.000Z`,
      message: { role: "user", content: [{ type: "text", text: `问题 ${i}` }] },
    });
    records.push({
      type: "message",
      id: `a${i}`,
      parentId: `u${i}`,
      timestamp: `2026-12-21T08:0${i}:30.000Z`,
      message: {
        role: "assistant",
        stopReason: "stop",
        content: [{ type: "text", text: `回答 ${i}` }],
        usage: { input: 1000, cacheRead: 25000 * (i + 1), output: 500, totalTokens: 25000 * (i + 1) + 1500 },
      },
    });
  }
  records.push({
    type: "compaction",
    id: "c-last",
    parentId: "a6",
    timestamp: "2026-12-21T08:07:00.000Z",
    tokensBefore: 223000,
    summary: "严禁暴露的压缩摘要正文",
  });
  records.push({
    type: "custom",
    id: "term-6",
    parentId: "c-last",
    timestamp: "2026-12-21T08:07:01.000Z",
    customType: "tugantry.turn_terminal",
    data: {
      runId: "a".repeat(32),
      turnId: "u6",
      type: "done",
      systemTokens: 9800,
      compactedTokens: 43200,
    },
  });
  const sessionPath = join(dir, "session.jsonl");
  await writeFile(sessionPath, records.map((item) => JSON.stringify(item)).join("\n") + "\n");

  const v3Page = await readPiHistoryPage(dir, { format: 3, modelId: "deepseek-flash" });
  assert.equal(v3Page.state, "ready");
  assert.equal(v3Page.contextUsage?.state, "active");
  assert.equal(v3Page.contextUsage?.estimated, true);
  assert.equal(v3Page.contextUsage?.usedTokens, 43200);
  assert.equal(v3Page.contextUsage?.systemTokens, 9800);
  assert.equal(v3Page.contextUsage?.percent, 17);
  const lastTurn = v3Page.turns.at(-1);
  assert.ok(lastTurn.events.some((event) => event.type === "context_compacted" && event.data.id === "c-last" && event.data.tokensBefore === 223000));
  assert.equal(JSON.stringify(v3Page).includes("严禁暴露"), false);

  assert.equal(v3Page.hasMore, true);
  const olderPage = await readPiHistoryPage(dir, { format: 3, before: v3Page.nextCursor, modelId: "deepseek-flash" });
  assert.equal(olderPage.contextUsage, undefined);

  const raw = records.map((item) => JSON.stringify(item)).join("\n") + "\n";
  const parsed = parseSessionJSONL(raw);
  assert.ok(parsed.at(-1).events.some((event) => event.type === "context_compacted" && event.data.id === "c-last"));
  assert.equal(JSON.stringify(parsed).includes("严禁暴露"), false);
  const legacyUsage = await readTaskContextUsage(dir, { modelId: "deepseek-flash" });
  assert.equal(legacyUsage?.state, "active");
  assert.equal(legacyUsage?.estimated, true);
  assert.equal(legacyUsage?.usedTokens, 43200);
  assert.equal(legacyUsage?.systemTokens, 9800);

  // After a new post-compaction assistant reply, exact model usage supersedes compacted estimate.
  records.push(
    {
      type: "message",
      id: "u7",
      parentId: "term-6",
      timestamp: "2026-12-21T08:08:00.000Z",
      message: { role: "user", content: [{ type: "text", text: "压缩后新提问" }] },
    },
    {
      type: "message",
      id: "a7",
      parentId: "u7",
      timestamp: "2026-12-21T08:08:20.000Z",
      message: {
        role: "assistant",
        stopReason: "stop",
        content: [{ type: "text", text: "压缩后新回答" }],
        usage: { input: 4000, cacheRead: 46000, output: 1200, totalTokens: 51200 },
      },
    },
  );
  await writeFile(sessionPath, records.map((item) => JSON.stringify(item)).join("\n") + "\n");
  const updated = await readPiHistoryPage(dir, { format: 3, modelId: "deepseek-flash" });
  assert.equal(updated.contextUsage?.state, "active");
  assert.equal(updated.contextUsage?.estimated, undefined);
  assert.equal(updated.contextUsage?.usedTokens, 51200);
  assert.equal(updated.contextUsage?.percent, 20);
});

test("turn-runs treats context_usage as process event and context_compacted as essential event", () => {
  assert.equal(isProcessEventType("context_usage"), true);
  assert.equal(isProcessEventType("context_compacted"), false);
});

test("extractMessageContextTokens supports totalTokens and component sum", () => {
  assert.equal(extractMessageContextTokens({ totalTokens: 42000 }), 42000);
  assert.equal(extractMessageContextTokens({ input: 1000, cacheRead: 20000, output: 500 }), 21500);
  assert.equal(extractMessageContextTokens({}), null);
  assert.equal(usageFromCodexTokenUsage({ last: { inputTokens: 80000, outputTokens: 2000 }, modelContextWindow: 256000 }, "deepseek-flash")?.usedTokens, 82000);
});
