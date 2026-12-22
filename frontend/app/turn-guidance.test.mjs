import assert from "node:assert/strict";
import test from "node:test";

import { appendTurnGuidance, removePendingTurnGuidance } from "./turn-guidance.mjs";

test("inserts guidance after the current assistant segment without replacing the original input", () => {
  const messages = [
    { id: "turn:user", role: "user", text: "原始请求", createdAt: "2026-08-08T00:00:00Z", engine: "codex" },
    { id: "turn:assistant", role: "assistant", text: "处理中", process: [{ type: "answer", id: "answer-1", text: "处理中" }], createdAt: "2026-08-08T00:00:00Z", engine: "codex" },
  ];
  const projected = appendTurnGuidance(messages, { id: "a".repeat(32), message: "改为先跑测试", actorUsername: "alice", createdAt: "2026-08-08T00:01:00Z" }, "codex", "turn");
  assert.deepEqual(projected.map((message) => [message.role, message.text, Boolean(message.guidance)]), [
    ["user", "原始请求", false],
    ["assistant", "处理中", false],
    ["user", "改为先跑测试", true],
  ]);
  assert.equal(projected.at(-1).actorUsername, "alice");
});

test("removes an empty assistant placeholder and deduplicates replayed guidance", () => {
  const messages = [
    { id: "turn:user", role: "user", text: "原始请求", createdAt: "2026-08-08T00:00:00Z", engine: "pi" },
    { id: "turn:assistant", role: "assistant", text: "", createdAt: "2026-08-08T00:00:00Z", engine: "pi" },
  ];
  const event = { id: "b".repeat(32), message: "补充条件" };
  const once = appendTurnGuidance(messages, event, "pi", "turn");
  const twice = appendTurnGuidance(once, event, "pi", "turn");
  assert.equal(once.length, 2);
  assert.deepEqual(twice, once);
  assert.equal(once[0].text, "原始请求");
  assert.equal(once[1].text, "补充条件");
});

test("shows pending guidance immediately and confirms it by stable guidance id", () => {
  const messages = [
    { id: "turn:user", role: "user", text: "原始请求", createdAt: "2026-08-08T00:00:00Z", engine: "pi" },
    { id: "turn:assistant", role: "assistant", text: "", process: [{ type: "tool", id: "tool-1", name: "bash", state: "running" }], createdAt: "2026-08-08T00:00:00Z", engine: "pi" },
  ];
  const event = { id: "c".repeat(32), message: "任务 1", createdAt: "2026-08-08T00:01:00Z" };
  const pending = appendTurnGuidance(messages, event, "pi", "optimistic", true);
  assert.equal(pending.at(-1).text, "任务 1");
  assert.equal(pending.at(-1).guidancePending, true);
  assert.equal(pending[1].process[0].state, "running");

  const confirmed = appendTurnGuidance(pending, { ...event, createdAt: "2026-08-08T00:01:01Z" }, "pi", "native-turn");
  assert.equal(confirmed.length, pending.length);
  assert.equal(confirmed.at(-1).guidancePending, false);
  assert.equal(confirmed.at(-1).createdAt, "2026-08-08T00:01:01Z");
});

test("does not deduplicate the same fallback guidance id across different Turns", () => {
  const first = appendTurnGuidance([], { id: "guidance-1", message: "第一次引导" }, "codex", "turn-1");
  const second = appendTurnGuidance(first, { id: "guidance-1", message: "第二次引导" }, "codex", "turn-2");

  assert.deepEqual(second.map((message) => [message.id, message.text]), [
    ["turn-1:guidance:guidance-1", "第一次引导"],
    ["turn-2:guidance:guidance-1", "第二次引导"],
  ]);
});

test("removes only an unconfirmed optimistic guidance message", () => {
  const event = { id: "d".repeat(32), message: "任务 2" };
  const pending = appendTurnGuidance([], event, "codex", "turn", true);
  assert.deepEqual(removePendingTurnGuidance(pending, event.id), []);
  const confirmed = appendTurnGuidance(pending, event, "codex", "turn");
  assert.deepEqual(removePendingTurnGuidance(confirmed, event.id), confirmed);
});

test("a confirmed guidance message receives attachment metadata from a later stream event", () => {
  const message = { id: "guide", message: "继续", createdAt: "2026-10-12T00:00:00Z" };
  let messages = appendTurnGuidance([], message, "pi", "run");
  messages = appendTurnGuidance(messages, { ...message, attachments: [{ id: "a", url: "/api/v1/tasks/task/attachments/a" }] }, "pi", "run");
  assert.equal(messages.length, 1);
  assert.equal(messages[0].attachments[0].id, "a");
});
