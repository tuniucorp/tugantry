import assert from "node:assert/strict";
import test from "node:test";

import { completedPiTurnDespitePostTurnError } from "../pi-post-turn.mjs";

test("keeps a completed Pi turn complete when SDK continuation fails during post-turn cleanup", () => {
  assert.equal(completedPiTurnDespitePostTurnError(
    "pi",
    { type: "done", data: { reason: "complete" } },
    new Error("Cannot continue from message role: assistant"),
  ), true);
  assert.equal(completedPiTurnDespitePostTurnError(
    "pi",
    null,
    new Error("Cannot continue from message role: assistant"),
    true,
  ), true);
});

test("does not hide pre-turn, Codex, or unrelated Pi failures", () => {
  const continuation = new Error("Cannot continue from message role: assistant");
  assert.equal(completedPiTurnDespitePostTurnError("pi", null, continuation), false);
  assert.equal(completedPiTurnDespitePostTurnError("pi", null, continuation, false), false);
  assert.equal(completedPiTurnDespitePostTurnError("codex", { type: "done" }, continuation), false);
  assert.equal(completedPiTurnDespitePostTurnError("codex", null, continuation, true), false);
  assert.equal(completedPiTurnDespitePostTurnError("pi", { type: "done" }, new Error("upstream failed")), false);
  assert.equal(completedPiTurnDespitePostTurnError("pi", null, new Error("upstream failed"), true), false);
});
