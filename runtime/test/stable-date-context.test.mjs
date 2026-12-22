import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { formatShanghaiDate, installStableDateContext, projectStableDateContext } from "../stable-date-context.mjs";
import { buildRuntimeSystemPrompt, createSDKRuntime } from "../sdk-runtime.mjs";
import { successfulResponse } from "./helpers/responses-fixture.mjs";

const shanghaiTs = (isoWithOffset) => new Date(isoWithOffset).getTime();

test("buildRuntimeSystemPrompt stays byte-identical across calendar days", () => {
  const day1 = buildRuntimeSystemPrompt({
    provider: "litellm",
    modelId: "deepseek-flash",
    now: new Date("2026-12-22T01:00:00Z"),
  });
  const day2 = buildRuntimeSystemPrompt({
    provider: "litellm",
    modelId: "deepseek-flash",
    now: new Date("2026-12-23T01:00:00Z"),
  });
  assert.deepEqual(day1, day2);
  assert.doesNotMatch(day1.join("\n"), /2026-12-22|2026-12-23/);
  assert.match(day1.join("\n"), /\[Current date in Asia\/Shanghai: YYYY-MM-DD\]/);
});

test("projectStableDateContext stamps only monotonic day boundaries and preserves exact prefix & image refs", () => {
  const memo = new WeakMap();
  const imgBlock = { type: "image", mimeType: "image/png", data: "AAAA" };
  const msgDay1A = { role: "user", content: [{ type: "text", text: "第一轮提问" }, imgBlock], timestamp: shanghaiTs("2026-12-22T09:00:00+08:00") };
  const asst1 = { role: "assistant", content: [{ type: "text", text: "第一轮回答" }], timestamp: shanghaiTs("2026-12-22T09:00:05+08:00") };
  const msgDay1B = { role: "user", content: "同一天第二轮", timestamp: shanghaiTs("2026-12-22T15:30:00+08:00") };
  const asst2 = { role: "assistant", content: [{ type: "text", text: "第二轮回答" }], timestamp: shanghaiTs("2026-12-22T15:30:05+08:00") };
  const msgDay2 = { role: "user", content: [{ type: "text", text: "次日续聊" }], timestamp: shanghaiTs("2026-12-23T09:00:00+08:00") };

  const turn1 = projectStableDateContext({ systemPrompt: "static", messages: [msgDay1A] }, { memo });
  assert.equal(turn1.messages[0].content.length, 2);
  assert.equal(turn1.messages[0].content[0].text, "[Current date in Asia/Shanghai: 2026-12-22]\n第一轮提问");
  assert.equal(turn1.messages[0].content[1], imgBlock, "image block object reference must stay intact");
  assert.equal(msgDay1A.content[0].text, "第一轮提问", "original message must never be mutated");

  const turn2 = projectStableDateContext({ systemPrompt: "static", messages: [msgDay1A, asst1, msgDay1B] }, { memo });
  assert.equal(turn2.messages[0], turn1.messages[0], "memoized projected message keeps object identity across retries/steps");
  assert.equal(turn2.messages[2], msgDay1B, "same-day subsequent user message must not duplicate date tag");

  const turn3 = projectStableDateContext({ systemPrompt: "static", messages: [msgDay1A, asst1, msgDay1B, asst2, msgDay2] }, { memo });
  assert.deepEqual(turn3.messages.slice(0, 4), [turn1.messages[0], asst1, msgDay1B, asst2]);
  assert.equal(turn3.messages[4].content[0].text, "[Current date in Asia/Shanghai: 2026-12-23]\n次日续聊");
});

test("projectStableDateContext stays monotonic after next-day split-turn compaction and skips summarization", () => {
  const compactionSummaryDay2 = {
    role: "user",
    content: [{ type: "text", text: "The conversation history before this point was compacted into the following summary:\n\n<summary>\nfoo\n</summary>" }],
    timestamp: shanghaiTs("2026-12-23T09:00:00+08:00"),
  };
  const keptUserDay1 = {
    role: "user",
    content: [{ type: "text", text: "昨晚保留的消息" }],
    timestamp: shanghaiTs("2026-12-22T23:50:00+08:00"),
  };
  const newUserDay3 = {
    role: "user",
    content: [{ type: "text", text: "后天新消息" }],
    timestamp: shanghaiTs("2026-12-24T08:00:00+08:00"),
  };

  const result = projectStableDateContext({
    systemPrompt: "static",
    messages: [compactionSummaryDay2, keptUserDay1, newUserDay3],
  });
  assert.ok(result.messages[0].content[0].text.startsWith("[Current date in Asia/Shanghai: 2026-12-23]\n"));
  assert.equal(result.messages[1], keptUserDay1, "older kept message must not downgrade current date back to 12-22");
  assert.equal(result.messages[2].content[0].text, "[Current date in Asia/Shanghai: 2026-12-24]\n后天新消息");

  const summaryCtx = {
    systemPrompt: "You are a context summarization assistant. Produce summary.",
    messages: [keptUserDay1],
  };
  assert.equal(projectStableDateContext(summaryCtx), summaryCtx);

  const imageOnly = { role: "user", content: [{ type: "image", mimeType: "image/png", data: "AAAA" }], timestamp: shanghaiTs("2026-12-22T10:00:00+08:00") };
  const projectedImageOnly = projectStableDateContext({ systemPrompt: "static", messages: [imageOnly] });
  assert.equal(projectedImageOnly.messages[0].content[0].text, "[Current date in Asia/Shanghai: 2026-12-22]");
  assert.equal(projectedImageOnly.messages[0].content[1], imageOnly.content[0]);

  const legacyNoTs = [{ role: "user", content: "old" }, { role: "assistant", content: [] }, { role: "user", content: "latest" }];
  const fallback = projectStableDateContext(
    { systemPrompt: "static", messages: legacyNoTs },
    { now: () => shanghaiTs("2026-12-22T12:00:00+08:00") },
  );
  assert.equal(fallback.messages[0], legacyNoTs[0]);
  assert.equal(fallback.messages[2].content, "[Current date in Asia/Shanghai: 2026-12-22]\nlatest");
});

test("formatShanghaiDate handles Asia/Shanghai midnight rollover cleanly", () => {
  assert.equal(formatShanghaiDate(shanghaiTs("2026-12-22T23:59:59+08:00")), "2026-12-22");
  assert.equal(formatShanghaiDate(shanghaiTs("2026-12-23T00:00:00+08:00")), "2026-12-23");
  assert.equal(formatShanghaiDate(Number.NaN), "");
});

test("installStableDateContext skips compaction window and restores streamFunction on dispose", async () => {
  const seen = [];
  const listeners = new Set();
  const session = {
    agent: {
      streamFunction: async (_model, context) => {
        seen.push(context.messages[0].content);
        return { ok: true };
      },
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
  const original = session.agent.streamFunction;
  const installed = installStableDateContext(session);
  const ctx = { systemPrompt: "static", messages: [{ role: "user", content: "hello", timestamp: shanghaiTs("2026-12-22T10:00:00+08:00") }] };

  await session.agent.streamFunction({}, ctx, {});
  assert.equal(seen[0], "[Current date in Asia/Shanghai: 2026-12-22]\nhello");

  for (const l of listeners) l({ type: "compaction_start" });
  await session.agent.streamFunction({}, ctx, {});
  assert.equal(seen[1], "hello");

  for (const l of listeners) l({ type: "compaction_end" });
  installed.dispose();
  assert.equal(session.agent.streamFunction, original);
});

test("real Pi SDK cold restart across midnight keeps instructions and day-1 input prefix byte-identical", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-stable-date-"));
  const originalFetch = globalThis.fetch;
  const payloads = [];
  globalThis.fetch = async (_url, init = {}) => {
    payloads.push(JSON.parse(init.body));
    return successfulResponse("已收到并记住");
  };
  t.mock.timers.enable({ apis: ["Date"], now: shanghaiTs("2026-12-22T17:00:00+08:00") });
  const runtimeOptions = {
    cwd: join(root, "work"),
    sessionDir: join(root, "sessions"),
    uploadsDir: join(root, "uploads"),
    agentDir: join(root, "agent"),
    personalWorkspace: root,
    taskID: "a1b2c3d4e5f60718293a4b5c6d7e8f90",
    provider: "litellm",
    modelId: "deepseek-flash",
    modelAPIKey: "fixture-model-key",
    liteLLMBaseURL: "https://litellm.example/v1",
    liteLLMModels: ["deepseek-flash"],
  };
  let runtime1;
  let runtime2;
  t.after(async () => {
    runtime2?.dispose();
    runtime1?.dispose();
    globalThis.fetch = originalFetch;
    await rm(root, { recursive: true, force: true });
  });

  runtime1 = await createSDKRuntime(runtimeOptions);
  runtime1.setRequestContext({ traceId: "1".repeat(32), taskId: runtimeOptions.taskID, runId: "2".repeat(32), username: "fixture" });
  await runtime1.session.prompt("帮我记一下今天的数据");
  await runtime1.session.prompt("同一天再补充一条");
  runtime1.dispose();
  runtime1 = null;

  // Cold restart on the next day in Asia/Shanghai.
  t.mock.timers.setTime(shanghaiTs("2026-12-23T09:00:00+08:00"));
  runtime2 = await createSDKRuntime(runtimeOptions);
  runtime2.setRequestContext({ traceId: "3".repeat(32), taskId: runtimeOptions.taskID, runId: "4".repeat(32), username: "fixture" });
  await runtime2.session.prompt("今天是几号？对比昨天的数据");

  assert.equal(payloads.length, 3);
  const extractSystemPrompt = (payload) => {
    if (typeof payload.instructions === "string") return payload.instructions;
    const sys = (payload.input || []).find((item) => item?.role === "developer" || item?.role === "system");
    return typeof sys?.content === "string" ? sys.content : JSON.stringify(sys?.content ?? "");
  };
  const sys0 = extractSystemPrompt(payloads[0]);
  const sys1 = extractSystemPrompt(payloads[1]);
  const sys2 = extractSystemPrompt(payloads[2]);
  assert.ok(sys0.includes("Always resolve relative dates"), "system prompt must contain static date-tag instruction");
  assert.equal(sys0, sys1);
  assert.equal(sys1, sys2, "system prompt must stay byte-identical across midnight cold restart");
  assert.doesNotMatch(sys2, /2026-12-22|2026-12-23/);

  // Prefix of Day 2 request must be byte-identical to Day 1 Turn 2's full input prefix.
  const day1Turn2Input = payloads[1].input;
  const day2InputPrefix = payloads[2].input.slice(0, day1Turn2Input.length);
  assert.deepEqual(day2InputPrefix, day1Turn2Input, "system prompt and all day-1 messages must remain byte-identical across midnight");

  const day1Text = JSON.stringify(payloads[0].input);
  const day2TailText = JSON.stringify(payloads[2].input.slice(day1Turn2Input.length));
  assert.ok(day1Text.includes("[Current date in Asia/Shanghai: 2026-12-22]"));
  assert.ok(!JSON.stringify(payloads[1].input.at(-1)).includes("[Current date in Asia/Shanghai:"));
  assert.ok(day2TailText.includes("[Current date in Asia/Shanghai: 2026-12-23]"));

  // Persisted JSONL session entries must NEVER contain the synthetic date tag.
  const persistedUsers = runtime2.session.sessionManager.getBranch()
    .filter(e => e.type === "message" && e.message?.role === "user");
  assert.equal(persistedUsers.length, 3);
  for (const entry of persistedUsers) {
    assert.doesNotMatch(JSON.stringify(entry.message.content), /\[Current date in Asia\/Shanghai:/);
  }
});
