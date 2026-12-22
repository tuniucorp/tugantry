import assert from "node:assert/strict";
import test from "node:test";

import { readWorkspaceProjects, readSharedTasks, notificationTarget, preferredTaskStorageKey, selectInitialTask, shouldLoadInitialTaskHistory } from "./workspace-bootstrap.mjs";

const projects = [
  { id: "project-1", tasks: [{ id: "task-1" }, { id: "task-2" }] },
  { id: "project-2", tasks: [{ id: "task-3" }] },
];

test("restores the preferred visible task after a refresh", () => {
  assert.equal(selectInitialTask(projects, [{ id: "shared-1" }], "task-3")?.id, "task-3");
  assert.equal(selectInitialTask(projects, [{ id: "shared-1" }], "shared-1")?.id, "shared-1");
});

test("falls back to the first visible task when the preference is stale", () => {
  assert.equal(selectInitialTask(projects, [], "removed-task")?.id, "task-1");
  assert.equal(selectInitialTask([], [], "removed-task"), null);
});

test("scopes the browser preference to the authenticated username", () => {
  assert.equal(preferredTaskStorageKey(" alice "), "tugantry:selected-task:alice");
  assert.equal(preferredTaskStorageKey(""), "");
});

test("enters history loading before showing the restored task", () => {
  assert.equal(shouldLoadInitialTaskHistory({ id: "task-1", engine: "pi" }, "pi"), true);
  assert.equal(shouldLoadInitialTaskHistory({ id: "task-1", engine: "codex" }, "pi"), false);
  assert.equal(shouldLoadInitialTaskHistory(null, "pi"), false);
});

test("notification target must belong to the authenticated visible task list", () => {
  const own = {id: "a".repeat(32)}, shared = {id: "b".repeat(32)};
  assert.equal(notificationTarget([{tasks:[own]}], [shared], `?task=${own.id}`), own);
  assert.equal(notificationTarget([], [shared], `?task=${shared.id}`), shared);
  assert.equal(notificationTarget([{tasks:[own]}], [], `?task=${shared.id}`), null);
  assert.equal(notificationTarget([{tasks:[own]}], [], "?task=https://evil.example"), null);
});

test("empty Go navigation slices are usable; malformed snapshots cannot authorize another create", () => {
  assert.deepEqual(readWorkspaceProjects({ projects: [{ id: "p", tasks: null }] }), [{ id: "p", tasks: [] }]);
  assert.deepEqual(readWorkspaceProjects({ projects: null }), []);
  assert.deepEqual(readSharedTasks({ tasks: null }), []);
  assert.deepEqual(readSharedTasks({ tasks: [{ id: "t" }] }), [{ id: "t", shared: true, sharedAsCollaborator: true }]);
  for (const body of [{}, { projects: false }, { projects: [{ id: "p" }] }, { projects: [{ id: "p", tasks: [{}] }] }]) {
    assert.throws(() => readWorkspaceProjects(body));
  }
  assert.throws(() => readSharedTasks({ tasks: {} }));
});
