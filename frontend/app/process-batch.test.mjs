import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

import { groupProcessTimeline, processBatchSummary, processStepPreview } from "./process-batch.mjs";

test("groups only consecutive process steps and preserves answers in timeline order", () => {
  const firstThinking = { type: "thinking", id: "thinking-1", text: "先检查" };
  const firstTool = { type: "tool", id: "tool-1", name: "read", summary: "README.md" };
  const answer = { type: "answer", id: "answer-1", text: "已经找到入口。" };
  const secondThinking = { type: "thinking", id: "thinking-2", text: "继续修改" };
  const secondTool = { type: "tool", id: "tool-2", name: "edit", summary: "page.tsx" };

  assert.deepEqual(groupProcessTimeline([firstThinking, firstTool, answer, secondThinking, secondTool]), [
    { kind: "process", id: "process-thinking-1", steps: [firstThinking, firstTool] },
    { kind: "answer", id: "answer-answer-1", step: answer },
    { kind: "process", id: "process-thinking-2", steps: [secondThinking, secondTool] },
  ]);
});

test("keeps consecutive answers outside process groups", () => {
  const first = { type: "answer", id: "answer-1", text: "第一段" };
  const second = { type: "answer", id: "answer-2", text: "第二段" };
  assert.deepEqual(groupProcessTimeline([first, second]), [
    { kind: "answer", id: "answer-answer-1", step: first },
    { kind: "answer", id: "answer-answer-2", step: second },
  ]);
});

test("places structured artifacts in event order outside process batches", () => {
  const tool = { type: "tool", id: "tool-1", name: "bash", state: "completed" };
  const artifact = { type: "artifact", version: 1, id: "chart-1", kind: "interactive-chart", url: "/chart", title: "趋势" };
  const answer = { type: "answer", id: "answer-1", text: "趋势如下。" };
  assert.deepEqual(groupProcessTimeline([tool, artifact, answer]), [
    { kind: "process", id: "process-tool-1", steps: [tool] },
    { kind: "artifact", id: "artifact-interactive-chart-chart-1", step: artifact },
    { kind: "answer", id: "answer-answer-1", step: answer },
  ]);
});

test("running batch uses the latest process kind and a one-line preview", () => {
  assert.deepEqual(processBatchSummary([
    { type: "thinking", text: "先检查\n项目" },
    { type: "tool", name: "bash", summary: "npm   test\n--run", state: "running" },
  ], true), { label: "正在执行", preview: "npm test --run" });

  assert.deepEqual(processBatchSummary([
    { type: "tool", name: "read", summary: "/workspace/README.md", state: "completed" },
    { type: "thinking", text: "继续分析\n结果", active: true },
  ], true), { label: "正在思考", preview: "继续分析 结果" });
});

test("completed batch reports all distinct file and command actions in product order", () => {
  assert.deepEqual(processBatchSummary([
    { type: "tool", name: "bash", summary: "git status", state: "completed" },
    { type: "tool", name: "read", summary: "README.md", state: "completed" },
    { type: "tool", name: "apply_patch", summary: "app/page.tsx", state: "completed" },
    { type: "tool", name: "edit", summary: "app/page.tsx", state: "completed" },
  ], false), { label: "编辑了文件 · 读取了文件 · 执行了命令", preview: "app/page.tsx" });
});

test("completed batch handles one action, thinking only, and other tools", () => {
  assert.equal(processBatchSummary([{ type: "tool", name: "read", summary: "README.md" }], false).label, "读取了文件");
  assert.equal(processBatchSummary([{ type: "thinking", text: "完成" }], false).label, "思考完成");
  assert.equal(processBatchSummary([{ type: "tool", name: "mcp", summary: "查询" }], false).label, "执行了工具");
});

test("does not mount collapsed process bodies or detail content", () => {
  const page = readFileSync(new URL("./process-timeline.tsx", import.meta.url), "utf8");

  assert.match(page, /expanded && <div className="process-batch-body">/);
  assert.match(page, /expanded && step\.text && <div className="thinking-body">/);
  assert.match(page, /expanded && step\.output && <pre>/);
  assert.match(page, /expanded && step\.truncated && <p className="tool-truncated">/);
});

test("keeps collapsed process previews bounded and excludes tool output", () => {
  assert.equal(processStepPreview({ type: "thinking", text: `第一行\n${"长".repeat(300)}` }).length, 240);
  assert.equal(processStepPreview({ type: "tool", summary: "npm test", output: "不应进入摘要" }), "npm test");
  assert.equal(processStepPreview({ type: "tool", output: "完整工具输出" }), "");
});
