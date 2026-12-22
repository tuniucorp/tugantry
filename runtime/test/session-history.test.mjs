import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { parseSessionJSONL, piTurnCompletedAfter, piTurnCompletedAfterJSONL, readTaskHistory } from "../session-history.mjs";

test("history recovery changes only the projection and preserves original failed attempts", async t => {
  const directory = await mkdtemp(join(tmpdir(), "tugantry-history-recovery-"));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const path = join(directory, "fixture.jsonl");
  const messages = [
    { role: "user", content: [{ type: "text", text: "fixture request" }] },
    { role: "assistant", content: [], stopReason: "error", errorMessage: "fixture private error" },
    { role: "assistant", content: [], stopReason: "stop" },
  ];
  const source = messages.map((message, index) => JSON.stringify({ type: "message", id: `entry-${index}`, parentId: index ? `entry-${index - 1}` : null, timestamp: "2026-10-23T02:00:00Z", message })).join("\n");
  await writeFile(path, source);
  const [turn] = await readTaskHistory(directory);
  assert.deepEqual(turn.events, []);
  assert.equal(await readFile(path, "utf8"), source);
  assert.equal(JSON.parse((await readFile(path, "utf8")).split("\n")[1]).message.stopReason, "error");
});

test("rebuilds the active Pi session branch into task turns", () => {
  const lines = [
    { type: "session", id: "session" },
    { type: "message", id: "u1", parentId: null, timestamp: "2026-07-11T00:00:00Z", message: { role: "user", content: [{ type: "text", text: "检查目录" }] } },
    { type: "message", id: "a1", parentId: "u1", message: { role: "assistant", content: [{ type: "thinking", thinking: "先查看。" }, { type: "text", text: "\n\n" }, { type: "toolCall", id: "call-1", name: "bash", arguments: { command: "pwd" } }], stopReason: "toolUse" } },
    { type: "message", id: "r1", parentId: "a1", message: { role: "toolResult", toolCallId: "call-1", toolName: "bash", content: [{ type: "text", text: "/workspace" }], isError: false } },
    { type: "message", id: "a2", parentId: "r1", message: { role: "assistant", content: [{ type: "text", text: "完成。" }], stopReason: "stop" } },
    { type: "message", id: "old", parentId: "u1", message: { role: "assistant", content: [{ type: "text", text: "旧分支" }] } },
  ];
  const turns = parseSessionJSONL(lines.map((line) => JSON.stringify(line)).join("\n"));
  assert.equal(turns.length, 1);
  assert.equal(turns[0].message, "检查目录");
  assert.deepEqual(turns[0].events.map((event) => event.type), ["text_delta"]);
  assert.equal(turns[0].events[0].data, "旧分支");

  lines.pop();
  const active = parseSessionJSONL(lines.map((line) => JSON.stringify(line)).join("\n"));
  assert.deepEqual(active[0].events.map((event) => event.type), ["thinking_start", "thinking_delta", "thinking_end", "tool_start", "tool_end", "text_delta"]);
  assert.equal(active[0].events[4].data.output, "/workspace");
});

test("projects trusted turn actor metadata without adding it to the prompt", () => {
  const lines = [
    { type: "session", id: "session" },
    { type: "custom", id: "actor-1", parentId: null, customType: "tugantry.turn_actor", data: { username: "alice" } },
    { type: "message", id: "u1", parentId: "actor-1", timestamp: "2026-07-19T00:00:00Z", message: { role: "user", content: [{ type: "text", text: "检查目录" }] } },
    { type: "message", id: "a1", parentId: "u1", message: { role: "assistant", content: [{ type: "text", text: "完成。" }] } },
    { type: "custom", id: "actor-2", parentId: "a1", customType: "tugantry.turn_actor", data: { username: "bob" } },
    { type: "message", id: "u2", parentId: "actor-2", timestamp: "2026-07-19T00:01:00Z", message: { role: "user", content: [{ type: "text", text: "继续修改" }] } },
  ];

  const turns = parseSessionJSONL(lines.map((line) => JSON.stringify(line)).join("\n"));
  assert.deepEqual(turns.map((turn) => ({ message: turn.message, actorUsername: turn.actorUsername })), [
    { message: "检查目录", actorUsername: "alice" },
    { message: "继续修改", actorUsername: "bob" },
  ]);
});

test("keeps Pi steering input inside the active Turn without replacing its original message", () => {
  const lines = [
    { type: "session", id: "session" },
    { type: "message", id: "u1", parentId: null, timestamp: "2026-08-08T00:00:00Z", message: { role: "user", content: [{ type: "text", text: "原始请求" }] } },
    { type: "message", id: "a1", parentId: "u1", message: { role: "assistant", content: [{ type: "text", text: "先检查" }], stopReason: "toolUse" } },
    { type: "custom", id: "actor-guide", parentId: "a1", customType: "tugantry.turn_actor", data: { username: "alice" } },
    { type: "message", id: "u-guide", parentId: "actor-guide", timestamp: "2026-08-08T00:01:00Z", message: { role: "user", content: [{ type: "text", text: "改为先跑测试" }] } },
    { type: "message", id: "a2", parentId: "u-guide", message: { role: "assistant", content: [{ type: "text", text: "已完成" }], stopReason: "stop" } },
    { type: "message", id: "u2", parentId: "a2", timestamp: "2026-08-08T00:02:00Z", message: { role: "user", content: [{ type: "text", text: "下一轮" }] } },
  ];
  const turns = parseSessionJSONL(lines.map(JSON.stringify).join("\n"));
  assert.deepEqual(turns.map((turn) => turn.message), ["原始请求", "下一轮"]);
  assert.deepEqual(turns[0].events.map((event) => event.type), ["text_delta", "user_guidance", "text_delta"]);
  assert.deepEqual(turns[0].events[1].data, {
    id: "u-guide",
    message: "改为先跑测试",
    createdAt: "2026-08-08T00:01:00Z",
    actorUsername: "alice",
  });
});

test("uses the persisted Pi guidance marker even after an assistant stop boundary", () => {
  const lines = [
    { type: "session", id: "session" },
    { type: "message", id: "u1", parentId: null, timestamp: "2026-08-08T00:00:00Z", message: { role: "user", content: [{ type: "text", text: "原始请求" }] } },
    { type: "message", id: "a1", parentId: "u1", message: { role: "assistant", content: [{ type: "text", text: "阶段输出" }], stopReason: "stop" } },
    { type: "custom", id: "guide-marker", parentId: "a1", customType: "tugantry.turn_guidance", data: { id: "guidance-1", createdAt: "2026-08-08T00:01:00Z" } },
    { type: "message", id: "u-guide", parentId: "guide-marker", timestamp: "2026-08-08T00:01:01Z", message: { role: "user", content: [{ type: "text", text: "继续检查测试" }] } },
    { type: "message", id: "a2", parentId: "u-guide", message: { role: "assistant", content: [{ type: "text", text: "最终输出" }], stopReason: "stop" } },
  ];
  const turns = parseSessionJSONL(lines.map(JSON.stringify).join("\n"));
  assert.equal(turns.length, 1);
  assert.equal(turns[0].message, "原始请求");
  assert.deepEqual(turns[0].events[1], {
    type: "user_guidance",
    data: { id: "guidance-1", message: "继续检查测试", createdAt: "2026-08-08T00:01:00Z" },
  });
});

test("combines task history across session schema migrations", async () => {
  const dir = await mkdtemp(join(tmpdir(), "tugantry-history-"));
  try {
    const session = (id, text) => [
      JSON.stringify({ type:"message", id:`u-${id}`, parentId:null, timestamp:`2026-07-${id}T00:00:00Z`, message:{ role:"user", content:[{ type:"text", text }] } }),
      JSON.stringify({ type:"message", id:`a-${id}`, parentId:`u-${id}`, message:{ role:"assistant", content:[{ type:"text", text:`回答-${id}` }] } }),
    ].join("\n");
    await writeFile(join(dir, "2026-07-11T00-00-00-000Z_old.jsonl"), session("11", "旧请求"));
    await writeFile(join(dir, "2026-07-12T00-00-00-000Z_new.jsonl"), session("12", "新请求"));
    const turns = await readTaskHistory(dir);
    assert.deepEqual(turns.map((turn) => turn.message), ["旧请求", "新请求"]);
  } finally { await rm(dir, { recursive:true, force:true }); }
});

test("reads persisted history while the active session has an incomplete final record", async () => {
  const dir = await mkdtemp(join(tmpdir(), "tugantry-live-history-"));
  try {
    const complete = [
      JSON.stringify({ type:"message", id:"u-1", parentId:null, timestamp:"2026-07-23T00:00:00Z", message:{ role:"user", content:[{ type:"text", text:"已有请求" }] } }),
      JSON.stringify({ type:"message", id:"a-1", parentId:"u-1", message:{ role:"assistant", content:[{ type:"text", text:"已有回答" }] } }),
    ].join("\n");
    await writeFile(join(dir, "2026-07-23T00-00-00-000Z_live.jsonl"), `${complete}\n{"type":"message","id":"u-2"`);

    const turns = await readTaskHistory(dir);

    assert.deepEqual(turns.map((turn) => turn.message), ["已有请求"]);
    assert.equal(turns[0].events[0].data, "已有回答");
  } finally { await rm(dir, { recursive:true, force:true }); }
});

test("recognizes a persisted successful Pi answer after automatic compaction", async () => {
  const startedAt = Date.parse("2026-08-05T03:46:20.900Z");
  const lines = [
    { type: "message", id: "u1", parentId: null, timestamp: "2026-08-05T03:46:21.506Z", message: { role: "user", content: [{ type: "text", text: "排查订单" }] } },
    { type: "message", id: "a1", parentId: "u1", timestamp: "2026-08-05T03:47:00.000Z", message: { role: "assistant", content: [{ type: "text", text: "处理中" }], stopReason: "toolUse" } },
    { type: "message", id: "a2", parentId: "a1", timestamp: "2026-08-05T03:59:31.892Z", message: { role: "assistant", content: [{ type: "text", text: "排查完成" }], stopReason: "stop" } },
    { type: "compaction", id: "c1", parentId: "a2", timestamp: "2026-08-05T04:00:46.651Z", summary: "summary" },
  ];
  const source = lines.map(JSON.stringify).join("\n");
  assert.equal(piTurnCompletedAfterJSONL(source, "排查订单", startedAt), true);

  const dir = await mkdtemp(join(tmpdir(), "tugantry-compaction-complete-"));
  try {
    await writeFile(join(dir, "2026-08-05T03-46-21-506Z_live.jsonl"), source);
    assert.equal(await piTurnCompletedAfter(dir, "排查订单", startedAt), true);
  } finally { await rm(dir, { recursive: true, force: true }); }
});

test("does not treat partial, failed, stale, or different Pi turns as completed", () => {
  const startedAt = Date.parse("2026-08-05T03:46:20.900Z");
  const source = [
    { type: "message", id: "u1", parentId: null, timestamp: "2026-08-05T03:46:21.506Z", message: { role: "user", content: [{ type: "text", text: "排查订单" }] } },
    { type: "message", id: "a1", parentId: "u1", timestamp: "2026-08-05T03:47:00.000Z", message: { role: "assistant", content: [{ type: "text", text: "部分结果" }], stopReason: "error", errorMessage: "upstream failed" } },
  ].map(JSON.stringify).join("\n");
  assert.equal(piTurnCompletedAfterJSONL(source, "排查订单", startedAt), false);
  assert.equal(piTurnCompletedAfterJSONL(source, "其他请求", startedAt), false);
  assert.equal(piTurnCompletedAfterJSONL(source, "排查订单", startedAt + 60_000), false);
});

test("replays structured artifacts from persisted Pi tool results", () => {
  const task = "a".repeat(32); const chart = "b".repeat(32);
  const output = JSON.stringify({ artifacts: [{ version: 1, kind: "interactive-chart", url: `/api/v1/tasks/${task}/charts/${chart}`, title: "趋势" }] });
  const lines = [
    { type: "message", id: "u1", parentId: null, timestamp: "2026-08-01T00:00:00Z", message: { role: "user", content: [{ type: "text", text: "画图" }] } },
    { type: "message", id: "a1", parentId: "u1", message: { role: "assistant", content: [{ type: "toolCall", id: "call-1", name: "bash", arguments: { command: "flint-chart render" } }] } },
    { type: "message", id: "r1", parentId: "a1", message: { role: "toolResult", toolCallId: "call-1", toolName: "bash", content: [{ type: "text", text: output }], isError: false } },
    { type: "message", id: "a2", parentId: "r1", message: { role: "assistant", content: [{ type: "text", text: "完成" }] } },
  ];
  assert.deepEqual(parseSessionJSONL(lines.map(JSON.stringify).join("\n"))[0].events.map((event) => event.type), ["tool_start", "tool_end", "artifact", "text_delta"]);
});

const historyUser = text => ({ role: "user", content: [{ type: "text", text }] });
const historyError = { role: "assistant", content: [], stopReason: "error", errorMessage: "fixture private error" };
const finalEntry = (turnId, code, runId = "a".repeat(32)) => ({ type: "custom", customType: "tugantry.turn_terminal", data: { turnId, runId, type: "error", code } });
function nativeHistory(entries) {
  return entries.map((entry, index) => JSON.stringify({ id: `entry-${index}`, parentId: index ? `entry-${index - 1}` : null, timestamp: "2026-10-23T02:00:00Z", ...entry })).join("\n");
}

test("a persisted terminal closes a tool-only cancellation before the next input", () => {
  const source = nativeHistory([
    { type: "message", message: historyUser("cancel") },
    { type: "message", message: { role: "assistant", content: [{ type: "toolCall", id: "tool-1", name: "bash", arguments: {} }], stopReason: "toolUse" } },
    finalEntry("entry-0", "aborted"),
    { type: "message", message: historyUser("next") },
    { type: "message", message: historyError },
    finalEntry("entry-3", "pi_rejected", "b".repeat(32)),
  ]);
  const turns = parseSessionJSONL(source);
  assert.deepEqual(turns.map(turn => turn.message), ["cancel", "next"]);
  assert.equal(turns[0].events.at(-1).data.code, "aborted");
  assert.deepEqual(turns[1].events.at(-1), { type: "error", data: { code: "pi_rejected" } });
});

test("a bound new Run is not misclassified as guidance after a legacy tool-only tail", () => {
  const turns = parseSessionJSONL(nativeHistory([
    { type: "message", message: historyUser("legacy") },
    { type: "message", message: { role: "assistant", content: [], stopReason: "toolUse" } },
    { type: "message", message: historyUser("new run") },
    { type: "message", message: historyError },
    finalEntry("entry-2", "aborted"),
  ]));
  assert.deepEqual(turns.map(turn => turn.message), ["legacy", "new run"]);
  assert.deepEqual(turns[0].events, []);
  assert.equal(turns[1].events.at(-1).data.code, "aborted");
});

test("settled cancellation keeps guidance, partial answers and failed tool evidence", () => {
  const turns = parseSessionJSONL(nativeHistory([
    { type: "message", message: historyUser("request") },
    { type: "message", message: { role: "assistant", content: [{ type: "text", text: "partial" }, { type: "toolCall", id: "tool-1", name: "bash", arguments: {} }], stopReason: "toolUse" } },
    { type: "message", message: historyUser("guidance") },
    { type: "message", message: { role: "toolResult", toolCallId: "tool-1", toolName: "bash", content: [{ type: "text", text: "tool interrupted" }], isError: true } },
    { type: "message", message: historyError },
    finalEntry("entry-0", "aborted"),
  ]));
  assert.equal(turns.length, 1);
  assert.equal(turns[0].events.find(event => event.type === "user_guidance").data.message, "guidance");
  assert.equal(turns[0].events.find(event => event.type === "text_delta").data, "partial");
  assert.equal(turns[0].events.find(event => event.type === "tool_end").data.state, "failed");
  assert.deepEqual(turns[0].events.at(-1), { type: "error", data: { code: "aborted" } });
});

test("late native errors and duplicate metadata cannot overwrite the settled terminal", () => {
  const turns = parseSessionJSONL(nativeHistory([
    { type: "message", message: historyUser("request") },
    { type: "message", message: historyError },
    finalEntry("entry-0", "aborted"),
    { type: "message", message: historyError },
    finalEntry("entry-0", "pi_rejected"),
    { type: "message", message: historyUser("next") },
    { type: "message", message: historyError },
    finalEntry("entry-0", "aborted", "b".repeat(32)),
  ]));
  assert.equal(turns.length, 2);
  assert.deepEqual(turns[0].events.filter(event => event.type === "error"), [{ type: "error", data: { code: "aborted" } }]);
  assert.deepEqual(turns[1].events.at(-1), { type: "error", data: { code: "pi_rejected", historyOnly: true } });
});

test("malformed, truncated and inactive-branch terminals do not erase native errors", () => {
  const base = [
    { type: "message", message: historyUser("request") },
    { type: "message", message: historyError },
  ];
  for (const data of [null, { turnId: "entry-0", runId: "a".repeat(32), type: "error" }, { turnId: "entry-0", runId: "a".repeat(32), type: "error", code: {} }]) {
    const [turn] = parseSessionJSONL(nativeHistory([...base, { type: "custom", customType: "tugantry.turn_terminal", data }]));
    assert.equal(turn.events.at(-1).data.historyOnly, true);
  }
  const [truncated] = parseSessionJSONL(nativeHistory(base) + '\n{"type":"custom","customType":"tugantry.turn_terminal"');
  assert.equal(truncated.events.at(-1).data.historyOnly, true);
  const branched = nativeHistory([...base, finalEntry("entry-0", "aborted"), { type: "message", parentId: "entry-0", message: historyError }]);
  assert.equal(parseSessionJSONL(branched)[0].events.at(-1).data.historyOnly, true);
});
