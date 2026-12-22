import assert from "node:assert/strict";
import test from "node:test";

import { replaceLatestTurn } from "../latest-turn.mjs";

test("replaces only the latest user turn by navigating without a summary", async () => {
  const calls = [];
  const session = {
    sessionManager: { getBranch: () => [
      { id: "user-1", type: "message", message: { role: "user" } },
      { id: "assistant-1", type: "message", message: { role: "assistant" } },
      { id: "user-2", type: "message", message: { role: "user" } },
      { id: "assistant-2", type: "message", message: { role: "assistant" } },
    ] },
    async navigateTree(id, options) { calls.push({ id, options }); return { cancelled: false }; },
  };
  assert.equal(await replaceLatestTurn(session), "user-2");
  assert.deepEqual(calls, [{ id: "user-2", options: { summarize: false } }]);
});

test("rejects replacement when the task has no user turn", async () => {
  const session = { sessionManager: { getBranch: () => [] }, navigateTree() { throw new Error("unexpected"); } };
  await assert.rejects(replaceLatestTurn(session), /latest_turn_not_found/);
});
