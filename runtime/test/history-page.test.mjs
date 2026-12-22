import assert from "node:assert/strict";
import test from "node:test";

import { historyPageMaxBytes, historyPageSize, paginateHistoryTurns } from "../history-page.mjs";

const turns = Array.from({ length: 14 }, (_, index) => ({ id: `turn-${index + 1}` }));

test("history pages contain the latest six turns and page backward", () => {
  assert.equal(historyPageSize, 6);
  const latest = paginateHistoryTurns(turns);
  assert.deepEqual(latest.turns.map((turn) => turn.id), ["turn-9", "turn-10", "turn-11", "turn-12", "turn-13", "turn-14"]);
  assert.equal(latest.hasMore, true);

  const previous = paginateHistoryTurns(turns, latest.nextCursor);
  assert.deepEqual(previous.turns.map((turn) => turn.id), ["turn-3", "turn-4", "turn-5", "turn-6", "turn-7", "turn-8"]);
  assert.equal(previous.hasMore, true);

  const oldest = paginateHistoryTurns(turns, previous.nextCursor);
  assert.deepEqual(oldest.turns.map((turn) => turn.id), ["turn-1", "turn-2"]);
  assert.equal(oldest.hasMore, false);
  assert.equal(oldest.nextCursor, "");
});

test("turn cursor remains stable when newer turns are appended", () => {
  const latest = paginateHistoryTurns(turns);
  const withNewTurn = [...turns, { id: "turn-15" }];
  assert.deepEqual(
    paginateHistoryTurns(withNewTurn, latest.nextCursor).turns.map((turn) => turn.id),
    ["turn-3", "turn-4", "turn-5", "turn-6", "turn-7", "turn-8"],
  );
});

test("invalid or unknown history cursors are rejected", () => {
  assert.throws(() => paginateHistoryTurns(turns, "not-a-cursor"), /invalid_history_cursor/);
  const cursor = paginateHistoryTurns(turns).nextCursor;
  assert.throws(() => paginateHistoryTurns(turns.filter((turn) => turn.id !== "turn-9"), cursor), /invalid_history_cursor/);
});

test("history pages stop before adding a turn that would exceed 100K", () => {
  assert.equal(historyPageMaxBytes, 100_000);
  const largeTurns = Array.from({ length: 5 }, (_, index) => ({
    id: `large-${index + 1}`,
    message: String(index + 1).repeat(40 * 1024),
  }));

  const latest = paginateHistoryTurns(largeTurns);
  assert.deepEqual(latest.turns.map((turn) => turn.id), ["large-4", "large-5"]);
  assert.ok(Buffer.byteLength(JSON.stringify(latest)) <= historyPageMaxBytes);
  assert.equal(latest.hasMore, true);

  const previous = paginateHistoryTurns(largeTurns, latest.nextCursor);
  assert.deepEqual(previous.turns.map((turn) => turn.id), ["large-2", "large-3"]);
  assert.ok(Buffer.byteLength(JSON.stringify(previous)) <= historyPageMaxBytes);
});

test("an individually oversized turn is returned alone so pagination can advance", () => {
  const oversized = { id: "oversized", message: "x".repeat(historyPageMaxBytes + 1) };
  const latest = paginateHistoryTurns([{ id: "older" }, oversized]);

  assert.deepEqual(latest.turns.map((turn) => turn.id), ["oversized"]);
  assert.ok(Buffer.byteLength(JSON.stringify(latest)) > historyPageMaxBytes);
  assert.equal(latest.hasMore, true);
  assert.deepEqual(paginateHistoryTurns([{ id: "older" }, oversized], latest.nextCursor).turns.map((turn) => turn.id), ["older"]);
});
