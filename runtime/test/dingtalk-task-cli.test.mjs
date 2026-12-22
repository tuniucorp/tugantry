import assert from "node:assert/strict";
import test from "node:test";

import { DINGTALK_TASK_CLI_VERSION, parseTaskOperation } from "../dingtalk-task-cli.mjs";

test("DingTalk task CLI exposes only parameterless current-task operations", () => {
  assert.equal(DINGTALK_TASK_CLI_VERSION, "1.0.0");
  assert.equal(parseTaskOperation(["bind-current"]), "bind");
  assert.equal(parseTaskOperation(["unbind-current"]), "unbind");
  assert.equal(parseTaskOperation(["bind-current", "task-id"]), "");
  assert.equal(parseTaskOperation(["bind-group"]), "");
});
