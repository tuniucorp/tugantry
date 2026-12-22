import test from "node:test";
import assert from "node:assert/strict";
import { createPiEventMapper, forwardMappedEvent, mapPiEvent } from "../event-map.mjs";

test("forwards Pi thinking lifecycle without changing content", () => {
  assert.deepEqual(mapPiEvent({ type: "message_update", assistantMessageEvent: { type: "thinking_start" } }), { action: "send", event: { type: "thinking_start", data: {} } });
  assert.deepEqual(mapPiEvent({ type: "message_update", assistantMessageEvent: { type: "thinking_delta", delta: "分析中" } }), { action: "send", event: { type: "thinking_delta", data: "分析中" } });
  assert.deepEqual(mapPiEvent({ type: "message_update", assistantMessageEvent: { type: "thinking_end" } }), { action: "send", event: { type: "thinking_end", data: {} } });
});

test("ignores malformed thinking deltas", () => {
  assert.equal(mapPiEvent({ type: "message_update", assistantMessageEvent: { type: "thinking_delta", delta: { secret: true } } }), null);
  assert.equal(mapPiEvent(null), null);
});

test("recovers completed Pi Responses thinking when the provider omitted stream deltas", () => {
  const map = createPiEventMapper();
  assert.deepEqual(map({ type: "message_update", assistantMessageEvent: { type: "thinking_start" } }), [
    { action: "send", event: { type: "thinking_start", data: {} } },
  ]);
  assert.deepEqual(map({ type: "message_update", assistantMessageEvent: { type: "thinking_end", content: "完整思考" } }), [
    { action: "send", event: { type: "thinking_delta", data: "完整思考" } },
    { action: "send", event: { type: "thinking_end", data: {} } },
  ]);
});

test("does not duplicate completed Pi Responses thinking after streamed deltas", () => {
  const map = createPiEventMapper();
  map({ type: "message_update", assistantMessageEvent: { type: "thinking_start" } });
  assert.deepEqual(map({ type: "message_update", assistantMessageEvent: { type: "thinking_delta", delta: "流式" } }), [
    { action: "send", event: { type: "thinking_delta", data: "流式" } },
  ]);
  assert.deepEqual(map({ type: "message_update", assistantMessageEvent: { type: "thinking_end", content: "流式完整内容" } }), [
    { action: "send", event: { type: "thinking_end", data: {} } },
  ]);
});

test("maps the complete Pi tool execution lifecycle", () => {
  assert.deepEqual(mapPiEvent({ type: "tool_execution_start", toolCallId: "call-1", toolName: "bash", args: { command: "ls -la" } }), {
    action: "send", event: { type: "tool_start", data: { id: "call-1", name: "bash", summary: "ls -la" } },
  });
  assert.deepEqual(mapPiEvent({ type: "tool_execution_update", toolCallId: "call-1", toolName: "bash", args: { command: "ls -la" }, partialResult: { content: [{ type: "text", text: "partial" }], details: { truncation: null } } }), {
    action: "send", event: { type: "tool_update", data: { id: "call-1", name: "bash", summary: "ls -la", output: "partial", truncated: false } },
  });
  assert.deepEqual(mapPiEvent({ type: "tool_execution_end", toolCallId: "call-1", toolName: "bash", args: { command: "ls -la" }, result: { content: [{ type: "text", text: "done" }] }, isError: false }), {
    action: "send", event: { type: "tool_end", data: { id: "call-1", name: "bash", summary: "ls -la", output: "done", truncated: false, state: "completed" } },
  });
});

test("shows the reviewed DeepSeek web search query in the tool timeline", () => {
  assert.deepEqual(mapPiEvent({ type: "tool_execution_start", toolCallId: "search-1", toolName: "web_search", args: { query: "DeepSeek Responses API 最新能力" } }), {
    action: "send", event: { type: "tool_start", data: { id: "search-1", name: "web_search", summary: "DeepSeek Responses API 最新能力" } },
  });
});

test("emits a structured artifact after a completed Pi tool result", () => {
  const map = createPiEventMapper();
  const task = "a".repeat(32); const chart = "b".repeat(32);
  const output = JSON.stringify({ artifacts: [{ version: 1, kind: "interactive-chart", url: `/api/v1/tasks/${task}/charts/${chart}`, title: "趋势" }] });
  assert.deepEqual(map({ type: "tool_execution_end", toolCallId: "call-chart", toolName: "bash", args: {}, result: { content: [{ type: "text", text: output }] }, isError: false }).map((item) => item.event.type), ["tool_end", "artifact"]);
});

test("does not forward arbitrary tool arguments or malformed tool events", () => {
  assert.deepEqual(mapPiEvent({ type: "tool_execution_start", toolCallId: "call-2", toolName: "custom", args: { token: "secret", query: "private" } }), {
    action: "send", event: { type: "tool_start", data: { id: "call-2", name: "custom", summary: "" } },
  });
  assert.equal(mapPiEvent({ type: "tool_execution_start", toolName: "bash", args: { command: "pwd" } }), null);
});

test("buffers terminal events until the turn has finished cleanup", () => {
  const sent = [];
  const ended = [];
  const active = {
    terminal: null,
    send(event) { sent.push(event); },
    end(event) { ended.push(event); },
  };
  forwardMappedEvent(active, { action: "send", event: { type: "text_delta", data: "回答" } });
  forwardMappedEvent(active, { action: "end", event: { type: "done", data: { reason: "complete" } } });
  assert.deepEqual(sent, [{ type: "text_delta", data: "回答" }]);
  assert.deepEqual(ended, []);
  assert.deepEqual(active.terminal, { type: "done", data: { reason: "complete" } });
});

test("keeps a Pi model error terminal when agent_end follows message_end", () => {
  const active = { terminal: null, send() {}, end() {} };
  forwardMappedEvent(active, mapPiEvent({
    type: "message_end",
    message: { role: "assistant", content: [], stopReason: "error", errorMessage: "403 upstream detail" },
  }));
  forwardMappedEvent(active, mapPiEvent({ type: "agent_end" }));
  assert.deepEqual(active.terminal, { type: "error", data: { code: "pi_rejected" } });
});

test("clears a transient Pi model error after the SDK retry succeeds", () => {
  const active = { terminal: null, send() {}, end() {} };
  forwardMappedEvent(active, mapPiEvent({
    type: "message_end",
    message: { role: "assistant", content: [], stopReason: "error", errorMessage: "429 overloaded" },
  }));
  forwardMappedEvent(active, mapPiEvent({
    type: "message_end",
    message: { role: "assistant", content: [{ type: "text", text: "已完成" }], stopReason: "stop" },
  }));
  forwardMappedEvent(active, mapPiEvent({ type: "agent_end" }));
  assert.deepEqual(active.terminal, { type: "done", data: { reason: "complete" } });
});

test("a later failed Pi retry remains terminal", () => {
  const active = { terminal: null, send() {}, end() {} };
  forwardMappedEvent(active, mapPiEvent({
    type: "message_end",
    message: { role: "assistant", content: [], stopReason: "error", errorMessage: "429 overloaded" },
  }));
  forwardMappedEvent(active, mapPiEvent({
    type: "message_end",
    message: { role: "assistant", content: [{ type: "toolCall", name: "bash" }], stopReason: "toolUse" },
  }));
  forwardMappedEvent(active, mapPiEvent({
    type: "message_end",
    message: { role: "assistant", content: [], stopReason: "error", errorMessage: "429 overloaded again" },
  }));
  forwardMappedEvent(active, mapPiEvent({ type: "agent_end" }));
  assert.deepEqual(active.terminal, { type: "error", data: { code: "pi_rejected" } });
});
