import assert from "node:assert/strict";
import test from "node:test";

import { CodexEventMapper, codexThreadHistory } from "../codex-event-map.mjs";

test("history snapshots keep live Turns open and preserve real terminal outcomes", () => {
  for (const [status, terminal] of [["inProgress", []], ["completed", ["complete"]], ["failed", ["codex_rejected"]], ["interrupted", ["aborted"]]]) {
    const [turn] = codexThreadHistory({ turns: [{ id: "t", status, items: [
      { type: "userMessage", content: [{ type: "text", text: "check" }] },
      { type: "agentMessage", text: "working" },
    ] }] });
    assert.ok(turn.events.some(e => e.type === "text_delta" && e.data === "working"));
    assert.deepEqual(turn.events.filter(e => ["done", "error"].includes(e.type)).map(e => e.data.reason ?? e.data.code), terminal);
  }
});

const abortedControl = `<turn_aborted>
The user interrupted the previous turn on purpose. Any running unified exec processes may still be running in the background. If any tools/commands were aborted, they may have partially executed.
</turn_aborted>`;

test("maps Codex reasoning, command output, text, and completion into TuGantry events", () => {
  const mapper = new CodexEventMapper();
  assert.deepEqual(mapper.map("item/started", { item: { id: "reason-1", type: "reasoning" } }), []);
  assert.deepEqual(mapper.map("item/reasoning/textDelta", { itemId: "reason-1", delta: "分析" }), [{ type: "thinking_start", data: {} }, { type: "thinking_delta", data: "分析" }]);
  assert.deepEqual(mapper.map("item/completed", { item: { id: "reason-1", type: "reasoning" } }), [{ type: "thinking_end", data: {} }]);
  assert.deepEqual(mapper.map("item/started", { item: { id: "cmd-1", type: "commandExecution", command: "git status" } }), [{ type: "tool_start", data: { id: "cmd-1", name: "bash", summary: "git status" } }]);
  assert.deepEqual(mapper.map("item/commandExecution/outputDelta", { itemId: "cmd-1", delta: "one" })[0].data.output, "one");
  assert.deepEqual(mapper.map("item/commandExecution/outputDelta", { itemId: "cmd-1", delta: " two" })[0].data.output, "one two");
  assert.equal(mapper.map("item/completed", { item: { id: "cmd-1", type: "commandExecution", command: "git status", status: "completed", aggregatedOutput: "done" } })[0].data.state, "completed");
  assert.deepEqual(mapper.map("item/agentMessage/delta", { delta: "完成" }), [{ type: "text_delta", data: "完成" }]);
  assert.deepEqual(mapper.map("turn/completed", { turn: { status: "completed" } }), [{ type: "done", data: { reason: "complete" } }]);
});

test("preserves command output already present when Codex publishes item started", () => {
  const mapper = new CodexEventMapper();
  assert.deepEqual(mapper.map("item/started", { item: {
    id: "cmd-fast", type: "commandExecution", command: "for i in 1 2 3; do echo tick-$i; done",
    aggregatedOutput: "tick-1\n",
  } }), [
    { type: "tool_start", data: { id: "cmd-fast", name: "bash", summary: "for i in 1 2 3; do echo tick-$i; done" } },
    { type: "tool_update", data: { id: "cmd-fast", name: "bash", summary: "for i in 1 2 3; do echo tick-$i; done", output: "tick-1\n", truncated: false } },
  ]);
  assert.equal(mapper.map("item/commandExecution/outputDelta", { itemId: "cmd-fast", delta: "tick-2\n" })[0].data.output, "tick-1\ntick-2\n");
  assert.equal(mapper.map("item/commandExecution/outputDelta", { itemId: "cmd-fast", delta: "tick-3\n" })[0].data.output, "tick-1\ntick-2\ntick-3\n");
  assert.equal(mapper.map("item/completed", { item: {
    id: "cmd-fast", type: "commandExecution", command: "for i in 1 2 3; do echo tick-$i; done",
    status: "completed", aggregatedOutput: "tick-2\ntick-3\n",
  } })[0].data.output, "tick-1\ntick-2\ntick-3\n");
});

test("uses a more complete command output from Codex completion without shortening live output", () => {
  const mapper = new CodexEventMapper();
  mapper.map("item/started", { item: { id: "cmd-final", type: "commandExecution", command: "build" } });
  mapper.map("item/commandExecution/outputDelta", { itemId: "cmd-final", delta: "building\n" });
  assert.equal(mapper.map("item/completed", { item: {
    id: "cmd-final", type: "commandExecution", command: "build", status: "completed",
    aggregatedOutput: "building\ndone\n",
  } })[0].data.output, "building\ndone\n");
});

test("reconciles a missing first command chunk from the completed Codex turn", () => {
  const mapper = new CodexEventMapper();
  mapper.map("item/started", { item: { id: "cmd-reconcile", type: "commandExecution", command: "ticks" } });
  mapper.map("item/commandExecution/outputDelta", { itemId: "cmd-reconcile", delta: "tick-2\n" });
  assert.equal(mapper.map("item/completed", { item: {
    id: "cmd-reconcile", type: "commandExecution", command: "ticks", status: "completed",
    aggregatedOutput: "tick-2\n",
  } })[0].data.output, "tick-2\n");
  assert.deepEqual(mapper.map("turn/completed", { turn: {
    status: "completed",
    items: [{
      id: "cmd-reconcile", type: "commandExecution", command: "ticks", status: "completed",
      aggregatedOutput: "tick-1\ntick-2\n",
    }],
  } }), [
    { type: "tool_end", data: { id: "cmd-reconcile", name: "bash", summary: "ticks", output: "tick-1\ntick-2\n", truncated: false, state: "completed" } },
    { type: "done", data: { reason: "complete" } },
  ]);
});

test("maps live Codex hosted web search into the standard tool timeline", () => {
  const mapper = new CodexEventMapper();
  assert.deepEqual(mapper.map("item/started", { item: { id: "ws-1", type: "webSearch", query: "DeepSeek 最新发布" } }), [
    { type: "tool_start", data: { id: "ws-1", name: "web_search", summary: "DeepSeek 最新发布" } },
  ]);
  assert.deepEqual(mapper.map("item/completed", { item: { id: "ws-1", type: "webSearch", query: "DeepSeek 最新发布", status: "completed" } }), [
    { type: "tool_end", data: { id: "ws-1", name: "web_search", summary: "DeepSeek 最新发布", output: "", truncated: false, state: "completed" } },
  ]);
});

test("suppresses empty reasoning items and recovers a non-streamed summary", () => {
  const mapper = new CodexEventMapper();
  assert.deepEqual(mapper.map("item/started", { item: { id: "empty", type: "reasoning" } }), []);
  assert.deepEqual(mapper.map("item/completed", { item: { id: "empty", type: "reasoning", summary: [] } }), []);
  assert.deepEqual(mapper.map("item/completed", { item: { id: "summary", type: "reasoning", summary: ["先检查"] } }), [
    { type: "thinking_start", data: {} },
    { type: "thinking_delta", data: "先检查" },
    { type: "thinking_end", data: {} },
  ]);
});

test("maps a completed non-streamed Codex agent message without duplicating streamed text", () => {
  const mapper = new CodexEventMapper();
  assert.deepEqual(mapper.map("item/completed", { item: { id: "message-1", type: "agentMessage", text: "fallback" } }), [{ type: "text_delta", data: "fallback" }]);
  assert.deepEqual(mapper.map("item/agentMessage/delta", { itemId: "message-2", delta: "streamed" }), [{ type: "text_delta", data: "streamed" }]);
  assert.deepEqual(mapper.map("item/completed", { item: { id: "message-2", type: "agentMessage", text: "streamed" } }), []);
});

test("emits structured artifacts for live and persisted Codex tool results", () => {
  const task = "a".repeat(32); const chart = "b".repeat(32);
  const output = JSON.stringify({ artifacts: [{ version: 1, kind: "interactive-chart", url: `/api/v1/tasks/${task}/charts/${chart}`, title: "趋势" }] });
  const mapper = new CodexEventMapper();
  assert.deepEqual(mapper.map("item/completed", { item: { id: "cmd-chart", type: "commandExecution", command: "flint-chart render", status: "completed", aggregatedOutput: output } }).map((event) => event.type), ["tool_end", "artifact"]);
  const turns = codexThreadHistory({ turns: [{ id: "turn", status: "completed", items: [
    { type: "userMessage", content: [{ type: "text", text: "画图" }] },
    { id: "cmd-chart", type: "commandExecution", command: "flint-chart render", status: "completed", aggregatedOutput: output },
  ] }] });
  assert.deepEqual(turns[0].events.map((event) => event.type), ["tool_start", "tool_end", "artifact", "done"]);
});

test("reconstructs safe TuGantry history from a Codex thread", () => {
  const turns = codexThreadHistory({ createdAt: 1, turns: [{ id: "turn-1", startedAt: 2, status: "completed", items: [
    { id: "u", type: "userMessage", content: [{ type: "text", text: "修复测试" }] },
    { id: "r", type: "reasoning", summary: ["先检查"], content: [] },
    { id: "c", type: "commandExecution", command: "npm test", status: "completed", aggregatedOutput: "ok", commandActions: [], cwd: "/work" },
    { id: "a", type: "agentMessage", text: "已修复" },
  ] }] });
  assert.equal(turns.length, 1);
  assert.equal(turns[0].message, "修复测试");
  assert.equal(turns[0].events.find((event) => event.type === "tool_end")?.data.output, "ok");
  assert.equal(turns[0].events.at(-1).type, "done");
});

test("keeps the first Codex user message as the Turn input and replays later input as guidance", () => {
  const turns = codexThreadHistory({ createdAt: 1, turns: [{ id: "turn-1", startedAt: 2, status: "completed", items: [
    { id: "u-original", type: "userMessage", content: [{ type: "text", text: "原始请求" }] },
    { id: "a-before", type: "agentMessage", text: "先检查" },
    { id: "u-guidance", type: "userMessage", createdAt: 3, content: [{ type: "text", text: "改为先跑测试" }] },
    { id: "a-final", type: "agentMessage", text: "已按引导完成" },
  ] }] });
  assert.equal(turns[0].message, "原始请求");
  assert.deepEqual(turns[0].events.map((event) => event.type), ["text_delta", "user_guidance", "text_delta", "done"]);
  assert.deepEqual(turns[0].events[1].data, {
    id: "u-guidance",
    message: "改为先跑测试",
    createdAt: "1970-01-01T00:00:03.000Z",
  });
});

test("scopes fallback guidance ids to their Codex Turn", () => {
  const turns = codexThreadHistory({
    turns: [
      { id: "turn-a", items: [{ type: "userMessage", content: [{ type: "text", text: "请求 A" }] }, { type: "userMessage", content: [{ type: "text", text: "引导 A" }] }] },
      { id: "turn-b", items: [{ type: "userMessage", content: [{ type: "text", text: "请求 B" }] }, { type: "userMessage", content: [{ type: "text", text: "引导 B" }] }] },
    ],
  });

  assert.equal(turns[0].events.find((event) => event.type === "user_guidance")?.data.id, "turn-a:guidance-1");
  assert.equal(turns[1].events.find((event) => event.type === "user_guidance")?.data.id, "turn-b:guidance-1");
});

test("removes the Codex interruption control prefix while preserving the real user input", () => {
  const turns = codexThreadHistory({ createdAt: 1, turns: [{ id: "turn-1", startedAt: 2, status: "completed", items: [
    { id: "control", type: "userMessage", content: [{ type: "text", text: abortedControl }] },
    { id: "user", type: "userMessage", content: [{ type: "text", text: "为什么会显示这段内容" }] },
    { id: "assistant", type: "agentMessage", text: "已定位" },
  ] }, { id: "turn-2", startedAt: 3, status: "completed", items: [
    { id: "combined", type: "userMessage", content: [{ type: "text", text: `${abortedControl}\n修复它` }] },
    { id: "assistant-2", type: "agentMessage", text: "已修复" },
  ] }] });

  assert.equal(turns[0].message, "为什么会显示这段内容");
  assert.doesNotMatch(JSON.stringify(turns[0]), /turn_aborted/);
  assert.equal(turns[0].events.some((event) => event.type === "user_guidance"), false);
  assert.equal(turns[1].message, "修复它");
});

test("restores image prompt text and attachments before active Run recovery", async () => {
  const { mergeTurnAttachments } = await import("../task-attachments.mjs");
  const message = "请分析这些附件。";
  const tag = '<image name=[Image #1] path="/workspace/.tugantry/projects/6910/tasks/7b3/uploads/0123456789abcdef0123456789abcdef.jpg">\n</image>\n';
  const createdAt = "2026-10-04T04:00:00.000Z";
  const native = codexThreadHistory({ turns: [{ id: "turn", startedAt: Date.parse(createdAt) / 1000, items: [
    { type: "userMessage", content: [{ type: "text", text: tag + message }] },
  ] }] });
  const attachments = [{ id: "0123456789abcdef0123456789abcdef", mimeType: "image/jpeg" }];
  const turns = mergeTurnAttachments(native, [{ engine: "codex", message, attachments }], "codex");
  assert.equal(turns[0].message, message);
  assert.deepEqual(turns[0].attachments, attachments);
  assert.equal(turns.length, 1);
  assert.equal(turns[0].events.some(event => event.type === "user_guidance"), false);
});

test("only removes leading empty platform image metadata, not user XML or repeated Turns", async () => {
  const { normalizeCodexUserText } = await import("../codex-event-map.mjs");
  const tag = '<image name=[Image #1] path="/workspace/.tugantry/projects/p/tasks/t/uploads/0123456789abcdef0123456789abcdef.png">\n</image>\n';
  assert.equal(normalizeCodexUserText(tag + tag.replace('#1', '#2') + '正文'), '正文');
  for (const value of ['解释：\n' + tag, '```xml\n' + tag + '```', tag.replace('/workspace/', '/example/'), tag.replace('\n</image>', '正文</image>')]) {
    assert.equal(normalizeCodexUserText(value), value);
  }
  const turns = codexThreadHistory({ turns: [1, 2].map(id => ({ id: String(id), items: [{ type: "userMessage", content: [{ type: "text", text: tag + '相同请求' }] }] })) });
  assert.equal(turns.length, 2);
  assert.deepEqual(turns.map(turn => turn.message), ['相同请求', '相同请求']);
});

test("expanded image layout restores attachment history without exposing transport tags", async () => {
  const { normalizeCodexUserText } = await import("../codex-event-map.mjs");
  const { mergeTurnAttachments } = await import("../task-attachments.mjs");
  const id = "0123456789abcdef0123456789abcdef";
  const tag = `<image name=[Image #1] path="/workspace/.tugantry/projects/p/tasks/t/uploads/${id}.attachment/${id}.png">\n</image>\n`;
  const message = "核对图片";
  assert.equal(normalizeCodexUserText(tag + message), message);
  const mismatched = tag.replace(`${id}.png`, `${"a".repeat(32)}.png`);
  assert.equal(normalizeCodexUserText(mismatched + message), mismatched + message);
  const turns = codexThreadHistory({ turns: [{ id: "native", status: "completed", items: [
    { type: "userMessage", content: [{ type: "text", text: tag + message }] },
    { type: "agentMessage", text: "已看到" },
    { type: "userMessage", content: [{ type: "text", text: message }] },
  ] }] });
  const attachments = [{ id, mimeType: "image/png" }];
  mergeTurnAttachments(turns, [{ engine: "codex", message, attachments }], "codex");
  assert.deepEqual(turns[0].attachments, attachments);
  assert.deepEqual(turns[0].events.filter(event => event.type === "user_guidance").map(event => event.data.message), [message]);
  assert.doesNotMatch(JSON.stringify(turns), /\.attachment|<image/);
});

test("Codex retry notification is nonterminal but final errors remain controlled", () => {
  const mapper = new CodexEventMapper();
  assert.deepEqual(mapper.map("error", { willRetry: true, error: { message: "private upstream body" } }), []);
  for (const params of [{ willRetry: false }, {}]) {
    assert.deepEqual(mapper.map("error", params), [{ type: "error", data: { code: "codex_error" } }]);
  }
});

test('public commands retain empty successful/failed output without fabricating missing evidence', async () => {
  const { codexPublicProcessEvent } = await import('../codex-event-map.mjs');
  for (const [status, exitCode] of [['completed', 0], ['failed', 1]]) {
    const event = codexPublicProcessEvent({ type: 'commandExecution', status, exitCode, aggregatedOutput: null });
    assert.equal(event.type, 'tool_end');
    assert.match(event.data.output, /无输出正文/);
    assert.match(event.data.output, new RegExp(`退出码：${exitCode}`));
  }
  assert.equal(codexPublicProcessEvent({ type: 'commandExecution', aggregatedOutput: null }).type, 'output_omitted');
  assert.equal(codexPublicProcessEvent({ type: 'commandExecution', status: 'completed', exitCode: 0, aggregatedOutput: {} }).type, 'output_omitted');
});
