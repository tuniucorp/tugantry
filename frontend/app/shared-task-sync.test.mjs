import assert from "node:assert/strict";
import test from "node:test";

import { applySharedTaskRuntimeUpdates, canConfigureTaskRuntime, changedSharedTaskIDs, mergeTaskRuntimeUpdate, reconcileSharedTaskFlags, reconcileSharedTaskList, reconcileTaskSharedFlag, taskHeaderSubtitle, unreadSharedTaskIDs } from "./shared-task-sync.mjs";

test("shared task sync reports only existing tasks whose turn version changed", () => {
  assert.deepEqual(
    changedSharedTaskIDs(
      { taskA: 1, taskB: 3 },
      { taskA: 2, taskB: 3, taskC: 1 },
    ),
    ["taskA"],
  );
});

test("shared task sync treats the first snapshot as a baseline", () => {
  assert.deepEqual(changedSharedTaskIDs({}, { taskA: 4 }), []);
});

test("shared task sync marks only background task updates unread", () => {
  assert.deepEqual(unreadSharedTaskIDs(["taskA", "taskB"], "taskA"), ["taskB"]);
  assert.deepEqual(unreadSharedTaskIDs(["taskA"], null), ["taskA"]);
});

test("shared task sync reconciles DingTalk-bound owner tasks without members", () => {
  const projects = [{ id: "project", tasks: [{ id: "taskA" }, { id: "taskB", shared: true }] }];
  assert.deepEqual(reconcileSharedTaskFlags(projects, ["taskA"]), [
    { id: "project", tasks: [{ id: "taskA", shared: true }, { id: "taskB", shared: false }] },
  ]);
});

test("a task owner can configure a task after sharing it", () => {
  assert.equal(canConfigureTaskRuntime({ shared: true }), true);
});

test("a collaborator cannot configure the owner's task runtime", () => {
  assert.equal(canConfigureTaskRuntime({ shared: true, sharedAsCollaborator: true }), false);
  assert.equal(canConfigureTaskRuntime(null), false);
});

test("an owner's own shared task keeps showing its project in the header", () => {
  const projects = [{ id: "project", name: "项目 A" }];
  assert.equal(
    taskHeaderSubtitle({ id: "taskA", projectId: "project", shared: true, dingTalkBound: true }, projects),
    "项目 A",
  );
});

test("a task received through the shared-task list shows owner and project", () => {
  const projects = [{ id: "project", name: "项目 A" }];
  assert.equal(
    taskHeaderSubtitle(
      { id: "taskB", projectId: "project", shared: true, sharedAsCollaborator: true, ownerDisplayName: "张三", ownerUsername: "zhangsan", projectName: "项目 B" },
      projects,
    ),
    "张三 共享 · 项目 B",
  );
  assert.equal(
    taskHeaderSubtitle({ id: "taskC", projectId: "other", sharedAsCollaborator: true }, projects),
    "共享任务 共享 · 共享项目",
  );
});

test("the header falls back to the generic project label", () => {
  assert.equal(taskHeaderSubtitle({ id: "taskD", projectId: "missing" }, []), "项目 1");
  assert.equal(taskHeaderSubtitle(null, []), "项目 1");
});

test("a runtime update preserves owner-side sharing metadata", () => {
  assert.deepEqual(
    mergeTaskRuntimeUpdate(
      { id: "taskA", engine: "pi", modelId: "deepseek-flash", shared: true },
      { id: "taskA", engine: "codex", modelId: "kimi-k3" },
    ),
    { id: "taskA", engine: "codex", modelId: "kimi-k3", shared: true },
  );
});

test("shared task polling synchronizes an automatic model switch", () => {
  assert.deepEqual(
    applySharedTaskRuntimeUpdates(
      [{ id: "taskA", engine: "pi", modelId: "deepseek-flash", shared: true }],
      [{ taskId: "taskA", engine: "pi", modelId: "kimi-k3", reasoningEffort: "high" }],
    ),
    [{ id: "taskA", engine: "pi", modelId: "kimi-k3", reasoningEffort: "high", shared: true }],
  );
});

test("shared task polling synchronizes reasoning effort", () => {
  assert.deepEqual(
    applySharedTaskRuntimeUpdates(
      [{ id: "taskA", engine: "pi", modelId: "deepseek-flash", reasoningEffort: "high", shared: true }],
      [{ taskId: "taskA", engine: "pi", modelId: "deepseek-flash", reasoningEffort: "low" }],
    ),
    [{ id: "taskA", engine: "pi", modelId: "deepseek-flash", reasoningEffort: "low", shared: true }],
  );
});

test("shared task list reconciliation preserves reference identity when unchanged", () => {
  const current = [{ id: "taskA", name: "任务 A", engine: "pi", modelId: "deepseek-flash", shared: true }];
  assert.equal(
    reconcileSharedTaskList(current, [{ id: "taskA", name: "任务 A", engine: "pi", modelId: "deepseek-flash", shared: true }]),
    current,
  );
  const changed = [{ id: "taskA", name: "任务 A-改", engine: "pi", modelId: "deepseek-flash", shared: true }];
  assert.equal(reconcileSharedTaskList(current, changed), changed);
  const empty = [];
  assert.equal(reconcileSharedTaskList(empty, []), empty);
});

test("single task shared flag reconciliation avoids allocating a new object when unchanged", () => {
  const owned = { id: "taskA", shared: false };
  assert.equal(reconcileTaskSharedFlag(owned, {}), owned);
  const updated = reconcileTaskSharedFlag(owned, { taskA: 1 });
  assert.notEqual(updated, owned);
  assert.equal(updated.shared, true);
  assert.equal(reconcileTaskSharedFlag(updated, { taskA: 2 }), updated);
  const collaborator = { id: "taskB", ownerUsername: "alice", shared: true };
  assert.equal(reconcileTaskSharedFlag(collaborator, {}), collaborator);
  assert.equal(reconcileTaskSharedFlag(null, { taskA: 1 }), null);
});
