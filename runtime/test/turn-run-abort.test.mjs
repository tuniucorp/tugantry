import assert from "node:assert/strict";
import test from "node:test";

import { abortTurnRun, terminalAfterCancellation } from "../turn-runs.mjs";

test("a terminal Turn is idempotently reported as finished", () => {
  let cancelled = false;
  const result = abortTurnRun({
    terminal: { type: "done" },
    cancel() { cancelled = true; },
  });
  assert.deepEqual(result, { status: 200, body: { ok: true, state: "finished" } });
  assert.equal(cancelled, false);
});

test("only the selected live Turn cancellation callback is invoked", () => {
  let selectedCancelled = false;
  let otherCancelled = false;
  const selected = { terminal: null, cancel(source) { assert.equal(source, "backend_abort_request"); selectedCancelled = true; } };
  const other = { terminal: null, cancel() { otherCancelled = true; } };
  const result = abortTurnRun(selected);
  assert.deepEqual(result, { status: 202, body: { ok: true, state: "cancelling" } });
  assert.equal(selectedCancelled, true);
  assert.equal(otherCancelled, false);
});

test("a non-terminal Turn without an active cancellation callback is not running", () => {
  assert.deepEqual(abortTurnRun({ terminal: null, cancel: null }), {
    status: 409,
    body: { error: "task_not_running" },
  });
});

test("an accepted cancellation overrides Pi's generic message error", () => {
  assert.deepEqual(
    terminalAfterCancellation({ type: "error", data: { code: "pi_rejected" } }, true),
    { type: "error", data: { code: "aborted" } },
  );
});

test("a completed result wins a final cancellation race", () => {
  const done = { type: "done", data: { reason: "complete" } };
  assert.equal(terminalAfterCancellation(done, true), done);
});
