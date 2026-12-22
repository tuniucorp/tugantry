import test from "node:test";
import assert from "node:assert/strict";
import { appendConversationContent } from "./history-content.mjs";
import { beginActiveRunReplay } from "./active-run-recovery.mjs";

const initial = () => [
  { id: "earlier", role: "assistant", text: "更早的回答" },
  { id: "turn:user", role: "user", text: "输入", createdAt: "2026-11-03T01:00:00Z", engine: "pi", historyTurnId: "turn", historyContent: { id: "turn", inputCursor: "input-1", contentCursor: "reply-1" } },
  { id: "turn:assistant", role: "assistant", text: "回复", createdAt: "2026-11-03T01:00:00Z", engine: "pi", process: [{ type: "history-process", id: "p1", names: ["read"], cursor: "process-1" }, { type: "answer", id: "answer-2", text: "回复" }], historyTurnId: "turn", historyContent: { id: "turn", inputCursor: "input-1", contentCursor: "reply-1" } },
  { id: "later", role: "user", text: "后来的输入" },
];
const piece = (cursor, data = {}) => ({ id: "turn", message: "", events: [], readCursor: cursor, ...data });

test("input and reply continuations are independent and append exactly once to their original turn", () => {
  const original = initial();
  let messages = appendConversationContent(original, "turn", "reply-1", piece("reply-1", { events: [{ type: "text_delta", data: "末尾🦊" }] }));
  assert.equal(messages[2].text, "回复末尾🦊");
  assert.equal(messages[2].process[1].text, "回复末尾🦊");
  assert.equal(messages[1].text, "输入");
  assert.equal(messages[1].historyContent.inputCursor, "input-1");
  assert.equal(messages[0], original[0]); assert.equal(messages.at(-1), original.at(-1));
  assert.equal(appendConversationContent(messages, "turn", "reply-1", piece("reply-1")), messages);
  messages = appendConversationContent(messages, "turn", "input-1", piece("input-1", { message: "尾部" }));
  assert.equal(messages[1].text, "输入尾部");
  assert.equal(messages[2].historyContent, undefined);
  assert.equal(original[2].text, "回复");
});

test("guidance, whitespace, intermediate text and delivery cards survive page boundaries", () => {
  let messages = initial();
  messages = appendConversationContent(messages, "turn", "reply-1", piece("reply-1", { contentCursor: "reply-2", events: [
    { type: "user_guidance", data: { id: "g1", message: "   ", createdAt: "2026-11-03T01:01:00Z" } },
  ] }));
  assert.equal(messages.find(message => message.guidance).text, "   ");
  messages = appendConversationContent(messages, "turn", "reply-2", piece("reply-2", { contentCursor: "reply-3", events: [
    { type: "user_guidance", data: { id: "g1", message: "补充\n" } },
    { type: "text_delta", data: "   " },
  ] }));
  messages = appendConversationContent(messages, "turn", "reply-3", piece("reply-3", { events: [
    { type: "text_delta", data: "最终回复" },
    { type: "artifact", data: { version: 1, kind: "file", id: "file", url: "/api/v1/files/file", title: "合成文件" } },
  ] }));
  assert.equal(messages.find(message => message.guidance).text, "   补充\n");
  assert.equal(messages[2].text, "回复");
  const tail = messages.find(message => message.id === "turn:guidance:g1:assistant");
  assert.equal(tail.text, "   最终回复");
  assert.equal(tail.process[0].text, "   最终回复");
  assert.equal(tail.process[1].type, "artifact");
  assert.equal(messages.at(-1).id, "later");
});

test("live journal takes ownership and rejects delayed content without duplicating a running turn", () => {
  const history = initial().slice(1, 3);
  const active = { taskId: "task", runId: "run", message: "输入", startedAt: "2026-11-03T01:00:00Z", engine: "pi" };
  const messages = beginActiveRunReplay(history, active);
  assert.equal(messages.length, 2);
  assert.equal(messages[0].historyContent, undefined);
  assert.equal(messages[1].historyContent, undefined);
  assert.equal(messages[1].text, "");
  assert.equal(appendConversationContent(messages, "turn", "reply-1", piece("reply-1", { events: [{ type: "text_delta", data: "过期回复" }] })), messages);
});

test("foreign turn, cursor mismatch and repeated continuation fail without altering displayed content", () => {
  const messages = initial();
  assert.throws(() => appendConversationContent(messages, "turn", "reply-1", { ...piece("reply-1"), id: "other" }));
  assert.throws(() => appendConversationContent(messages, "turn", "reply-1", piece("other")));
  assert.throws(() => appendConversationContent(messages, "turn", "reply-1", piece("reply-1", { contentCursor: "reply-1" })));
  assert.equal(messages[2].text, "回复");
});

test("running history with guidance is replaced as one turn before journal replay", () => {
  for (const hasAssistant of [true, false]) {
    const history = initial().slice(0, hasAssistant ? 3 : 2);
    history.push({ id: "turn:guidance:g1", role: "user", guidance: true, text: "补充要求", historyTurnId: "turn", historyContent: { id: "turn", contentCursor: "reply-1" } });
    if (hasAssistant) history.push({ id: "turn:guidance:g1:assistant", role: "assistant", text: "补充后的部分回答", historyTurnId: "turn" });
    const messages = beginActiveRunReplay(history, { taskId: "task", runId: "run", message: "输入", startedAt: "2026-11-03T01:00:00Z", engine: "pi" });
    assert.equal(messages.length, 3);
    assert.equal(messages[0], history[0]);
    assert.equal(messages[1].text, "输入");
    assert.equal(messages[2].role, "assistant");
    assert.equal(messages[2].text, "");
    assert.equal(messages.some(message => message.historyContent), false);
    assert.equal(appendConversationContent(messages, "turn", "reply-1", piece("reply-1")), messages);
  }
});
