import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("top navigation opens scheduled tasks beside home", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  const top = page.split('className="primary-navigation-top"')[1].split('className="primary-navigation-bottom"')[0];
  assert.match(top, /首页<\/span>[\s\S]*?aria-label="定时任务"[\s\S]*?openScheduledTasks\(\)/);
  assert.doesNotMatch(top, /工作台/);
  assert.doesNotMatch(page.split('className="account-menu"')[1].split('className="account-bar"')[0], /openScheduledTasks/);
  assert.match(page, /authenticatedFetch\("\/api\/v1\/scheduled-tasks"/);
  assert.match(page, /schedule\.projectName} \/ {schedule\.taskName/);
  assert.match(page, /schedule\.lastRunStatus/);
});

test("schedule list actions execute on the session route and reload server state in place", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(page, /\/api\/v1\/scheduled-tasks\/\$\{schedule\.id\}\/actions\/\$\{action\}/);
  assert.match(page.split("async function applyScheduledTaskAction")[1].split("async function openScheduledTaskSource")[0], /await loadScheduledTasks\(\)/);
  assert.doesNotMatch(page, /原任务对话中确认/);
  assert.doesNotMatch(page, /window\.confirm\([^\n]*定时任务/);
});

test("scheduled tasks workspace renders one-shot rules, completed badges, and actionable errors", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(page, /scheduleType\?: "cron" \| "once"/);
  assert.match(page, /status: "active" \| "paused" \| "completed"/);
  assert.match(page, /一次性 ·/);
  assert.match(page, /不再重复/);
  assert.match(page, /scheduled_run_at_in_past/);
  assert.match(page, /scheduled_task_already_completed/);
  assert.match(page, /schedule\.status === "paused" \? <button[\s\S]*?"resume"[\s\S]*?: null/);
});
