import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("an idle composer sends interactive Turns directly", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(page, /runtimeFetch\("\/api\/v1\/chat\/stream"/);
  assert.match(page, /body: JSON\.stringify\(\{ message: submittedText, taskId: task\.id,[\s\S]*runId, after \}\)/);
  assert.doesNotMatch(page, /setInterval\(refreshQueue, 1000\)/);
});

test("a running task accepts explicit follow-ups into a visible durable queue", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(page, /authenticatedFetch\(`\/api\/v1\/tasks\/\$\{task\.id\}\/queue`/);
  assert.match(page, /className="prompt-queue"/);
  assert.match(page, /runningTaskIds\.has\(selectedTask\.id\)[\s\S]*queueTaskPrompt/);
  assert.match(page, /Enter 加入等待队列/);
  assert.match(page, /queueing \? "加入等待"/);
  assert.match(page, /memberChatDraft \? "发送消息"/);
  assert.match(page, /\/queue\/events/);
  assert.match(page, /eventType !== "snapshot"/);
  assert.doesNotMatch(page, /setInterval\(\(\) => \{ void loadAndAttachQueuedPrompt\(task\); \}, 1000\)/);
  assert.match(page, /queue\/\$\{queued\.id\}\/steer/);
  assert.match(page, /aria-label=\{`调整方向：\$\{queued\.text\}`\}/);
  assert.match(page, /title=\{queued\.status === "steering" \? "重新调整方向" : "调整方向"\}/);
  assert.match(page, /<SteerIcon \/><span>调整方向<\/span>/);
  assert.match(page, /function SteerIcon\(\)[\s\S]*M5 6v5a4 4 0 0 0 4 4h10[\s\S]*m16 12 3 3-3 3/);
  assert.match(page, /appendTurnGuidance\(current,[\s\S]*task\.engine, task\.id, true\)/);
  assert.match(page, /guidancePending \? "引导中" : "引导"/);
  assert.match(page, /steeringQueueRunIdsRef\.current\.has\(id\)/);
  assert.match(await readFile(new URL("./process-records.mjs", import.meta.url), "utf8"), /existingMessageIndex = messages\.findLastIndex/);
  assert.match(page, /draggable aria-label=\{`拖动排序/);
  assert.match(page, /\/queue\/order/);
  assert.match(page, /onDrop=\{\(event\) => \{ if \(selectedTask && canManage\) queueDrop/);
});

test("composer keeps goal recurrence browser-authorized while each round uses the direct stream", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(page, /aria-pressed=\{goalMode\}/);
  assert.match(page, /setGoalMode\(\(current\) => !current\)/);
  assert.match(page, /runPrompt\(goal\.text, task, false, \[\], true, \{ \.\.\.goal, attempt: goal\.attempt \+ 1 \}\)/);
  assert.match(page, /\/goal\/evaluate/);
  assert.match(page, /goalRunsRef\.current\.set\(runId, goal\)/);
  assert.doesNotMatch(page, /TUGANTRY_GOAL|tugantry-goal-status|buildGoalPrompt/);
  assert.match(page, /目标模式 · 完成或阻塞前自动继续/);
});

test("a completed direct stream is retained without forcing a history reload", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  const runStart = page.indexOf("async function runPrompt");
  const runEnd = page.indexOf("async function stopTaskRun", runStart);
  const directRun = page.slice(runStart, runEnd);
  const finalizer = directRun.slice(directRun.indexOf("finally {"));
  assert.doesNotMatch(finalizer, /fetchTaskHistory/);
  assert.match(directRun, /historyRequired = result\.status === "history_required"/);
  assert.match(finalizer, /if \(historyRequired\) await refreshTaskRunHistory/);
  assert.doesNotMatch(directRun, /message\.includes\("执行已经结束"\)/);
  assert.match(directRun, /finishProcess/);
});
