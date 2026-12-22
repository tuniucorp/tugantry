import assert from "node:assert/strict";
import test from "node:test";

import { shouldRestoreComposerFocus } from "./composer-focus.mjs";

test("composer focus returns after the submitted Turn releases the input", () => {
  const submitted = { pendingTaskId: "task-a", selectedTaskId: "task-a", workspaceVisible: true };
  assert.equal(shouldRestoreComposerFocus({ ...submitted, inputDisabled: true }), false);
  assert.equal(shouldRestoreComposerFocus({ ...submitted, inputDisabled: false }), true);
});

test("composer focus is not stolen after the user changes tasks or leaves the workspace", () => {
  assert.equal(shouldRestoreComposerFocus({ pendingTaskId: "task-a", selectedTaskId: "task-b", inputDisabled: false, workspaceVisible: true }), false);
  assert.equal(shouldRestoreComposerFocus({ pendingTaskId: "task-a", selectedTaskId: "task-a", inputDisabled: false, workspaceVisible: false }), false);
});
