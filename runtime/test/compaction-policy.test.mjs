import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

import {
  augmentCompactionContext,
  installCompactionPolicy,
  TUGANTRY_COMPACTION_HISTORY_FOCUS,
  TUGANTRY_COMPACTION_TURN_PREFIX_FOCUS,
} from "../compaction-policy.mjs";
import { createSDKRuntime } from "../sdk-runtime.mjs";
import { successfulResponse } from "./helpers/responses-fixture.mjs";

const SUMMARY_SYSTEM = "You are a context summarization assistant. Your task is to read a conversation between a user and an AI assistant, then produce a structured summary following the exact format specified.";

test("augmentCompactionContext enhances history, incremental and split-turn prompts without mutating inputs", () => {
  const historyContext = {
    systemPrompt: SUMMARY_SYSTEM,
    messages: [{
      role: "user",
      content: [{
        type: "text",
        text: "<conversation>\n[User]: 升房算联游，必须输出四列。\n</conversation>\n\n## Goal\n...\n\n## Constraints & Preferences\n- ...",
      }],
    }],
  };
  const enhanced = augmentCompactionContext(historyContext);
  assert.notEqual(enhanced, historyContext);
  assert.doesNotMatch(historyContext.messages[0].content[0].text, /TuGantry 业务与长期任务保真要求/);
  assert.ok(enhanced.messages[0].content[0].text.includes("\n\nAdditional focus:\n" + TUGANTRY_COMPACTION_HISTORY_FOCUS));
  assert.equal(augmentCompactionContext(enhanced), enhanced, "augmentation must be idempotent");

  const withCustom = {
    systemPrompt: SUMMARY_SYSTEM,
    messages: [{
      role: "user",
      content: [{
        type: "text",
        text: "<conversation>\n[User]: hi\n</conversation>\n\n<previous-summary>\nold\n</previous-summary>\n\n## Constraints & Preferences\n- ...\n\nAdditional focus: keep custom note",
      }],
    }],
  };
  const enhancedCustom = augmentCompactionContext(withCustom);
  const customText = enhancedCustom.messages[0].content[0].text;
  assert.ok(customText.includes("Additional focus: keep custom note"));
  assert.ok(customText.includes(TUGANTRY_COMPACTION_HISTORY_FOCUS));
  assert.equal(customText.match(/Additional focus:/g).length, 1);

  const turnPrefixContext = {
    systemPrompt: SUMMARY_SYSTEM,
    messages: [{
      role: "user",
      content: [{
        type: "text",
        text: "<conversation>\n[User]: run report\n</conversation>\n\n## Context for Suffix\n- ...",
      }],
    }],
  };
  const enhancedPrefix = augmentCompactionContext(turnPrefixContext);
  assert.ok(enhancedPrefix.messages[0].content[0].text.includes(TUGANTRY_COMPACTION_TURN_PREFIX_FOCUS));
});

test("augmentCompactionContext fails open on normal chat or unrecognized prompts", () => {
  const normalChat = {
    systemPrompt: "You are the deepseek-flash Agent Runtime running inside TuGantry.",
    messages: [{ role: "user", content: [{ type: "text", text: "<conversation>\n## Constraints & Preferences\n</conversation>" }] }],
  };
  assert.equal(augmentCompactionContext(normalChat), normalChat);

  const multiMessage = {
    systemPrompt: SUMMARY_SYSTEM,
    messages: [
      { role: "user", content: [{ type: "text", text: "<conversation>\n## Constraints & Preferences\n</conversation>" }] },
      { role: "assistant", content: [{ type: "text", text: "ok" }] },
    ],
  };
  assert.equal(augmentCompactionContext(multiMessage), multiMessage);

  const unrecognizedTemplate = {
    systemPrompt: SUMMARY_SYSTEM,
    messages: [{ role: "user", content: [{ type: "text", text: "<conversation>\nhello\n</conversation>\n\nOther template" }] }],
  };
  assert.equal(augmentCompactionContext(unrecognizedTemplate), unrecognizedTemplate);
});

test("installCompactionPolicy activates only between compaction_start and compaction_end", async () => {
  const seen = [];
  const listeners = new Set();
  const session = {
    agent: {
      streamFunction: async (_model, context) => {
        seen.push(context.messages[0].content[0].text);
        return { ok: true };
      },
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
  const original = session.agent.streamFunction;
  const policy = installCompactionPolicy(session);
  const summaryContext = {
    systemPrompt: SUMMARY_SYSTEM,
    messages: [{ role: "user", content: [{ type: "text", text: "<conversation>\n[User]: test\n</conversation>\n\n## Constraints & Preferences" }] }],
  };

  await session.agent.streamFunction({}, summaryContext, {});
  assert.doesNotMatch(seen[0], /TuGantry 业务与长期任务保真要求/);

  for (const l of listeners) l({ type: "compaction_start" });
  await session.agent.streamFunction({}, summaryContext, {});
  assert.ok(seen[1].includes(TUGANTRY_COMPACTION_HISTORY_FOCUS));

  for (const l of listeners) l({ type: "compaction_end" });
  await session.agent.streamFunction({}, summaryContext, {});
  assert.doesNotMatch(seen[2], /TuGantry 业务与长期任务保真要求/);

  policy.dispose();
  assert.equal(session.agent.streamFunction, original);
});

test("real Pi SDK compaction keeps fromHook=false, appends business fidelity focus, and isolates LiteLLM routing headers", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-compaction-policy-"));
  const originalFetch = globalThis.fetch;
  const captured = [];
  globalThis.fetch = async (_url, init = {}) => {
    const headers = new Headers(init.headers);
    const body = typeof init.body === "string" ? JSON.parse(init.body) : {};
    captured.push({
      sessionId: headers.get("x-litellm-session-id"),
      callSource: headers.get("x-tugantry-call-source"),
      modelCallId: headers.get("x-tugantry-model-call-id"),
      bodyText: JSON.stringify(body),
    });
    return successfulResponse("fixture structured summary");
  };
  const taskId = "f3cc6f555f42966708839cb620be4a08";
  const runtime = await createSDKRuntime({
    cwd: join(root, "work"),
    sessionDir: join(root, "sessions"),
    uploadsDir: join(root, "uploads"),
    agentDir: join(root, "agent"),
    personalWorkspace: root,
    taskID: taskId,
    provider: "litellm",
    modelId: "deepseek-flash",
    modelAPIKey: "fixture-model-key",
    liteLLMBaseURL: "https://litellm.example/v1",
    liteLLMModels: ["deepseek-flash"],
  });
  t.after(async () => {
    runtime.dispose();
    globalThis.fetch = originalFetch;
    await rm(root, { recursive: true, force: true });
  });

  runtime.setRequestContext({
    traceId: "1".repeat(32),
    taskId,
    runId: "2".repeat(32),
    username: "fixture",
  });
  await runtime.session.prompt("升房算联游，请保留四列表格输出格式。" + "历史明细记录样本 ".repeat(15000));
  await runtime.session.prompt("最新一轮查询数据。" + "最近上下文记录样本 ".repeat(15000));
  assert.equal(captured.length, 2);
  assert.equal(captured[0].callSource, "agent");
  assert.equal(captured[0].sessionId, taskId);
  assert.doesNotMatch(captured[0].bodyText, /TuGantry 业务与长期任务保真要求/);
  assert.equal(captured[1].callSource, "agent");
  assert.equal(captured[1].sessionId, taskId);

  const compacted = await runtime.session.compact("保留测试自定义聚焦点");
  assert.equal(compacted.summary, "fixture structured summary");
  assert.equal(captured.length, 3);
  assert.equal(captured[2].callSource, "compaction");
  assert.equal(captured[2].sessionId, `compact-${captured[2].modelCallId}`);
  assert.notEqual(captured[2].sessionId, taskId);
  assert.ok(captured[2].bodyText.includes("保留测试自定义聚焦点"));
  assert.ok(captured[2].bodyText.includes("TuGantry 业务与长期任务保真要求"));

  const compactionEntry = runtime.session.sessionManager.getBranch().find(entry => entry.type === "compaction");
  assert.ok(compactionEntry);
  assert.equal(Boolean(compactionEntry.fromHook), false);
});
