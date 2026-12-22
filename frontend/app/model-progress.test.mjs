import assert from "node:assert/strict";
import test from "node:test";
import { existsSync } from "node:fs";
import { readFile } from "node:fs/promises";
import ts from "typescript";
import { applyModelProgress, finishModelProgress, modelOutcomeText, modelProgress, modelProgressText } from "./model-progress.mjs";
import { beginActiveRunReplay } from "./active-run-recovery.mjs";
import { applyProcessEvent, finishProcess } from "./process-records.mjs";
import { appendTurnGuidance } from "./turn-guidance.mjs";

// 完整源码使用原模块；独立前端构建使用准备脚本提供的同一份测试输入。
const repositoryHistory = new URL("../../runtime/session-history.mjs", import.meta.url);
const { parseSessionJSONL } = await import(existsSync(repositoryHistory)
  ? repositoryHistory
  : new URL("../.build-inputs/runtime/session-history.mjs", import.meta.url));

const messages = () => [{ id: "user", role: "user", text: "request", createdAt: "2026-10-23T02:00:00Z" }, { id: "answer", role: "assistant", text: "partial", createdAt: "2026-10-23T02:00:00Z" }];
const waiting = { type: "status", data: { state: "running", phase: "model_waiting", startedAt: "2026-10-23T02:00:00Z" } };
test("safe progress copy distinguishes waiting, slow response, retry and compaction", () => {
  const p = modelProgress(waiting.data);
  assert.equal(modelProgressText(p, Date.parse(p.startedAt) + 29999), "正在等待模型响应…");
  assert.match(modelProgressText(p, Date.parse(p.startedAt) + 30000), /响应较慢/);
  assert.equal(modelProgressText(p, Date.parse(p.startedAt) - 1000), "正在等待模型响应…");
  assert.match(modelProgressText(modelProgress({ ...waiting.data, phase: "model_retrying", retryAttempt: 1, retryMax: 2 })), /1\/2/);
  assert.match(modelProgressText(modelProgress({ ...waiting.data, phase: "model_compacting" })), /整理对话上下文/);
  for (const data of [null, { ...waiting.data, startedAt: "invalid" }, { ...waiting.data, phase: "unknown" }, { ...waiting.data, phase: "model_retrying", retryAttempt: 3, retryMax: 2 }]) assert.equal(modelProgress(data), null);
});
test("resumable progress preserves content and clears on output, tools and terminals", () => {
  for (const event of [{ type: "thinking_delta", data: "thought" }, { type: "text_delta", data: "answer" }, { type: "tool_start" }, { type: "done" }, { type: "error", data: { code: "aborted" } }]) {
    const projected = applyModelProgress(applyModelProgress(messages(), waiting), event);
    assert.equal(projected.at(-1).modelProgress, undefined);
    assert.equal(projected.at(-1).text, "partial");
    assert.notEqual(projected.at(-1).modelOutcome, "failed");
  }
  assert.equal(applyModelProgress(applyModelProgress(messages(), waiting), { type: "thinking_delta", data: "" }).at(-1).modelProgress.phase, "model_waiting");
  const failed = applyModelProgress(messages(), { type: "error", data: { code: "pi_rejected" } });
  assert.equal(failed.at(-1).modelOutcome, "failed");
  assert.equal(applyModelProgress(failed, { type: "text_delta", data: "retry succeeded" }).at(-1).modelOutcome, undefined);
  assert.equal(finishModelProgress(applyModelProgress(failed, waiting)).at(-1).modelProgress, undefined);
  assert.equal(applyModelProgress(messages(), { type: "status", data: { state: "running" } }).at(-1).modelProgress, undefined);
});
test("active-run recovery resets stale progress before replaying the new journal", () => {
  const recovered = beginActiveRunReplay(applyModelProgress(messages(), waiting), { taskId: "task", runId: "run", message: "request", startedAt: "2026-10-23T02:00:00Z", engine: "pi" });
  assert.equal(recovered.length, 2);
  assert.equal(recovered.at(-1).modelProgress, undefined);
  assert.equal(applyModelProgress(recovered, waiting).at(-1).modelProgress.phase, "model_waiting");
});

// Exercise the production page's actual history projection, including native
// Session parsing. Do not replace replayHistory with a successful mock.
const pageSource = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
const pageAST = ts.createSourceFile("page.tsx", pageSource, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
const historyFunction = pageAST.statements.find(node => ts.isFunctionDeclaration(node) && node.name?.text === "replayHistory");
assert.ok(historyFunction);
const historyCode = ts.transpileModule(historyFunction.getText(pageAST), { compilerOptions: { target: ts.ScriptTarget.ES2022 } }).outputText;
const replayHistory = new Function("applyProcessEvent", "finishProcess", "appendTurnGuidance", "applyModelProgress", "finishModelProgress", `${historyCode}\nreturn replayHistory;`)(applyProcessEvent, finishProcess, appendTurnGuidance, applyModelProgress, finishModelProgress);

function sessionHistory(messages) {
  return parseSessionJSONL(messages.map((message, index) => JSON.stringify({
    type: "message", id: `entry-${index}`, parentId: index ? `entry-${index - 1}` : null,
    timestamp: "2026-10-23T02:00:00Z", message,
  })).join("\n"));
}
const user = () => ({ role: "user", content: [{ type: "text", text: "fixture request" }] });
const failure = () => ({ role: "assistant", content: [], stopReason: "error", errorMessage: "HTTP status: 503 fixture private error" });

test("native history and the real page recover an error followed by an empty successful answer", () => {
  for (const content of [[], [{ type: "text", text: " \n" }], [{ type: "text", text: "recovered answer" }]]) {
    const turns = sessionHistory([user(), failure(), { role: "assistant", content, stopReason: "stop" }]);
    const projected = replayHistory(turns);
    assert.equal(projected.some(message => message.modelOutcome === "failed" || message.modelOutcome === "unconfirmed"), false);
    assert.equal(turns[0].events.some(event => event.type === "error"), false);
    assert.equal(projected.at(-1).text, content[0]?.text?.trim() ? content[0].text : "");
  }
});

test("native history keeps a later final failure, including errors without private error text", () => {
  for (const failed of [failure(), { role: "assistant", content: [], stopReason: "error" }]) {
    const turns = sessionHistory([user(), failure(), { role: "assistant", content: [], stopReason: "toolUse" }, failed]);
    assert.equal(replayHistory(turns).at(-1).modelOutcome, "unconfirmed");
    assert.deepEqual(turns[0].events.filter(event => event.type === "error"), [{ type: "error", data: { code: "pi_rejected", historyOnly: true } }]);
  }
});

test("cancelled and unknown native attempts are not fabricated as successful Turns", () => {
  const cancelled = sessionHistory([user(), failure(), { role: "assistant", content: [], stopReason: "aborted", errorMessage: "request aborted" }]);
  assert.equal(replayHistory(cancelled).at(-1).modelOutcome, "stopped");
  assert.equal(cancelled[0].events.some(event => event.type === "done"), false);
  for (const stopReason of [undefined, "pending", "unknown"]) {
    for (const content of [[], [{ type: "text", text: "partial output" }]]) {
      const turns = sessionHistory([user(), failure(), { role: "assistant", content, stopReason }]);
      assert.equal(replayHistory(turns).at(-1).modelOutcome, "unconfirmed");
      assert.equal(replayHistory(turns).at(-1).text, content[0]?.text || "");
    }
  }
});

test("recovering one native Turn preserves a previous Turn's failure and Codex history", () => {
  const turns = sessionHistory([user(), failure(), user(), failure(), { role: "assistant", content: [], stopReason: "stop" }]);
  const projected = replayHistory(turns);
  assert.equal(turns.length, 2);
  assert.equal(projected[1].modelOutcome, "unconfirmed");
  assert.notEqual(projected.at(-1).modelOutcome, "failed");
  const codex = [{ id: "codex", engine: "codex", message: "fixture", createdAt: "2026-10-23T02:00:00Z", events: [{ type: "text_delta", data: "codex answer" }, { type: "error", data: { code: "codex_rejected" } }] }];
  assert.equal(replayHistory(codex).at(-1).text, "codex answer");
  assert.notEqual(replayHistory(codex).at(-1).modelOutcome, "failed");
  const codexStopped = applyModelProgress([{ id: "codex", role: "assistant", engine: "codex", text: "partial" }], { type: "error", data: { code: "aborted" } });
  assert.equal(codexStopped.at(-1).modelOutcome, undefined);
});

test("recovery across native guidance preserves tools, partial text and artifacts", () => {
  const artifact = { version: 1, kind: "file", url: `/api/v1/files/files/${"a".repeat(32)}/generated/fixture.txt`, title: "fixture result" };
  const turns = sessionHistory([
    user(),
    { ...failure(), content: [{ type: "text", text: "partial answer" }] },
    { role: "assistant", content: [{ type: "toolCall", id: "tool-1", name: "bash", arguments: { command: "fixture command" } }], stopReason: "toolUse" },
    { role: "toolResult", toolCallId: "tool-1", toolName: "bash", content: [{ type: "text", text: JSON.stringify({ artifacts: [artifact] }) }], isError: false },
    { role: "user", content: [{ type: "text", text: "fixture guidance" }] },
    failure(),
    { role: "assistant", content: [], stopReason: "stop" },
  ]);
  assert.equal(turns.length, 1);
  const projected = replayHistory(turns);
  assert.equal(projected.some(message => message.modelOutcome === "failed" || message.modelOutcome === "unconfirmed"), false);
  assert.ok(projected.some(message => message.guidance && message.text === "fixture guidance"));
  assert.equal(projected[1].text, "partial answer");
  assert.ok(projected[1].process.some(step => step.type === "tool" && step.id === "tool-1" && step.state === "completed"));
  assert.ok(projected[1].process.some(step => step.type === "artifact" && step.title === artifact.title));
});

function terminalHistory(code, { turnId = "u1", runId = "a".repeat(32), type = "error" } = {}) {
  const entries = [
    { type: "message", id: "u1", message: user() },
    { type: "message", id: "a1", message: { role: "assistant", content: [{ type: "text", text: "partial answer" }, { type: "toolCall", id: "tool-1", name: "bash", arguments: { command: "fixture" } }], stopReason: "toolUse" } },
    { type: "message", id: "r1", message: { role: "toolResult", toolCallId: "tool-1", toolName: "bash", content: [], isError: false } },
    { type: "message", id: "a2", message: failure() },
    { type: "custom", id: "terminal", customType: "tugantry.turn_terminal", data: { runId, turnId, type, ...(code ? { code } : {}) } },
  ];
  return parseSessionJSONL(entries.map((entry, index) => JSON.stringify({ ...entry, parentId: index ? entries[index - 1].id : null, timestamp: "2026-10-23T02:00:00Z" })).join("\n"));
}

test("a settled cancellation supersedes Pi's generic error in the actual history replay", () => {
  const turns = terminalHistory("aborted");
  const projected = replayHistory(turns);
  assert.equal(projected.at(-1).modelOutcome, "stopped");
  assert.equal(projected.at(-1).text, "partial answer");
  assert.ok(projected.at(-1).process.some(step => step.type === "tool" && step.id === "tool-1"));
  assert.deepEqual(turns[0].events.filter(event => event.type === "error"), [{ type: "error", data: { code: "aborted" } }]);
  assert.equal(modelOutcomeText(projected.at(-1).modelOutcome), "本轮已停止。");
  assert.equal(turns[0].events.some(event => event.type === "done"), false);
});

test("confirmed model failure and completion retain their own final outcomes", () => {
  assert.equal(replayHistory(terminalHistory("pi_rejected")).at(-1).modelOutcome, "failed");
  assert.equal(replayHistory(terminalHistory(undefined, { type: "done" })).at(-1).modelOutcome, undefined);
});

test("legacy or mismatched terminal metadata cannot invent a confirmed outcome", () => {
  const legacy = sessionHistory([user(), failure()]);
  assert.equal(replayHistory(legacy).at(-1).modelOutcome, "unconfirmed");
  assert.match(modelOutcomeText("unconfirmed"), /最终状态待确认/);
  assert.match(modelOutcomeText("failed"), /模型调用失败/);
  for (const options of [{ turnId: "another-turn" }, { runId: "invalid" }, { type: "cancel_requested" }]) {
    assert.equal(replayHistory(terminalHistory("aborted", options)).at(-1).modelOutcome, "unconfirmed");
  }
});

test("live cancellation and active-run recovery use the same outcome semantics", () => {
  const stopped = applyModelProgress(applyModelProgress(messages(), waiting), { type: "error", data: { code: "aborted" } });
  assert.equal(stopped.at(-1).modelOutcome, "stopped");
  assert.equal(stopped.at(-1).modelProgress, undefined);
  const recovered = beginActiveRunReplay(stopped, { taskId: "task", runId: "run", message: "request", startedAt: "2026-10-23T02:00:00Z", engine: "pi" });
  assert.equal(recovered.at(-1).modelOutcome, undefined);
});

test("incomplete PR preparation stays visibly incomplete in live and restored history", () => {
  const event = { type: "error", data: { code: "scm_pr_preparation_incomplete" } };
  const live = applyModelProgress(applyModelProgress(messages(), waiting), event);
  assert.equal(live.at(-1).modelOutcome, "scm_incomplete");
  assert.equal(live.at(-1).modelProgress, undefined);
  assert.equal(replayHistory(terminalHistory(event.data.code)).at(-1).modelOutcome, "scm_incomplete");
  assert.match(modelOutcomeText("scm_incomplete"), /PR 准备尚未完成/);
});

test("only a verified size rejection explains the limit live and after refresh", () => {
  for (const source of ["local", "upstream"]) {
    const event = { type: "error", data: { code: "pi_rejected", reason: "model_request_too_large", source, retryable: false } };
    const outcome = applyModelProgress(messages(), event).at(-1).modelOutcome;
    assert.equal(outcome, "request_too_large");
    assert.match(modelOutcomeText(outcome), /指定.*图片、页码或局部/);
    const page = [{ id: "u1", message: "fixture", engine: "pi", events: [event] }];
    assert.equal(replayHistory(page).at(-1).modelOutcome, outcome);
    assert.equal(applyModelProgress(messages(), { ...event, data: { ...event.data, source: "unknown" } }).at(-1).modelOutcome, "failed");
  }
});
