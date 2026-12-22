import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { TurnRunRegistry, validTurnRunID } from "../turn-runs.mjs";

test("turn run replays events after a stable cursor without re-creation", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-runs-"));
  try {
    const registry = new TurnRunRegistry();
    const runID = "a".repeat(32);
    const first = await registry.open(root, runID, "fingerprint");
    assert.equal(first.created, true);
    first.run.append({ type: "text_delta", data: "one" });
    first.run.append({ type: "text_delta", data: "two" });
    first.run.finish({ type: "done", data: { reason: "complete" } });
    await first.run.persist;

    const duplicate = await registry.open(root, runID, "fingerprint");
    assert.equal(duplicate.created, false);
    assert.deepEqual(duplicate.run.after(1).map((entry) => [entry.seq, entry.type]), [[2, "text_delta"], [3, "done"]]);
    assert.equal(duplicate.run.terminal.seq, 3);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("unfinished journal becomes an explicit unknown result after Runtime restart", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-runs-"));
  try {
    const runID = "b".repeat(32);
    const firstRegistry = new TurnRunRegistry();
    const first = await firstRegistry.open(root, runID, "fingerprint");
    first.run.append({ type: "tool_start", data: { id: "call-1", name: "bash" } });
    await first.run.persist;

    const restored = await new TurnRunRegistry().open(root, runID, "fingerprint");
    await restored.run.persist;
    assert.equal(restored.created, false);
    assert.equal(restored.run.terminal.type, "error");
    assert.deepEqual(restored.run.terminal.data, { code: "runtime_restarted" });
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("run id cannot be reused with different input", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-runs-"));
  try {
    const registry = new TurnRunRegistry();
    const runID = "c".repeat(32);
    await registry.open(root, runID, "first");
    await assert.rejects(registry.open(root, runID, "second"), /run_id_conflict/);
    assert.equal(validTurnRunID(runID), true);
    assert.equal(validTurnRunID("../escape"), false);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("concurrent admission creates one run and rejects conflicting input", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-runs-"));
  try {
    const registry = new TurnRunRegistry();
    const runID = "e".repeat(32);
    const [first, duplicate] = await Promise.all([
      registry.open(root, runID, "same"),
      registry.open(root, runID, "same"),
    ]);
    assert.equal(Number(first.created) + Number(duplicate.created), 1);
    assert.equal(first.run, duplicate.run);

    const conflictingRunID = "f".repeat(32);
    const results = await Promise.allSettled([
      registry.open(root, conflictingRunID, "first"),
      registry.open(root, conflictingRunID, "second"),
    ]);
    assert.equal(results.filter((result) => result.status === "fulfilled").length, 1);
    assert.match(results.find((result) => result.status === "rejected").reason.message, /run_id_conflict/);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("subscriber disconnect does not cancel the independent run", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-runs-"));
  try {
    const { run } = await new TurnRunRegistry().open(root, "d".repeat(32), "fingerprint");
    const subscriber = new AbortController();
    const waiting = run.wait(0, subscriber.signal);
    subscriber.abort();
    await assert.rejects(waiting, { name: "AbortError" });
    run.append({ type: "text_delta", data: "continued" });
    run.finish({ type: "done", data: { reason: "complete" } });
    await run.persist;
    assert.deepEqual(run.after(0).map((entry) => entry.type), ["text_delta", "done"]);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("event buffer cancellation reports its source and preserves the existing terminal", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-diagnostics-"));
  try {
    const { run } = await new TurnRunRegistry({ maxEvents: 1 }).open(root, "1".repeat(32), "fingerprint");
    const failures = [], cancellations = [];
    run.onDiagnostic = source => failures.push(source);
    run.cancel = source => cancellations.push(source);
    run.append({ type: "text_delta", data: "first" });
    run.append({ type: "text_delta", data: "second" });
    await run.persist;
    assert.deepEqual(failures, ["event_buffer_limit"]);
    assert.deepEqual(cancellations, ["event_buffer_limit"]);
    assert.deepEqual(run.terminal.data, { code: "event_buffer_limit" });
  } finally { await rm(root, { recursive: true, force: true }); }
});

test("journal append failure reports only a fixed source even after cancellation was cleared", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-diagnostics-"));
  try {
    const { run } = await new TurnRunRegistry().open(root, "2".repeat(32), "fingerprint");
    const failures = [];
    run.onDiagnostic = source => failures.push(source);
    run.path = join(root, "missing-parent", "run.jsonl");
    run.finish({ type: "done", data: { reason: "complete" } });
    await run.persist;
    assert.equal(run.persistenceError.code, "ENOENT");
    assert.deepEqual(failures, ["journal_persist_failed"]);
    assert.equal(run.terminal.type, "done");
  } finally { await rm(root, { recursive: true, force: true }); }
});

test("terminal byte overflow reports its source even if a diagnostic observer throws", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-diagnostics-"));
  try {
    const { run } = await new TurnRunRegistry({ maxBytes: 1 }).open(root, "3".repeat(32), "fingerprint");
    const failures = [];
    run.onDiagnostic = source => { failures.push(source); throw new Error("observer failed"); };
    assert.doesNotThrow(() => run.finish({ type: "done", data: { reason: "complete" } }));
    await run.persist;
    assert.deepEqual(failures, ["event_buffer_limit"]);
    assert.deepEqual(run.terminal.data, { code: "event_buffer_limit" });
  } finally { await rm(root, { recursive: true, force: true }); }
});

test("terminal runs are evicted from memory under LRU/TTL bounds and reload transparently from disk", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-evict-"));
  try {
    const registry = new TurnRunRegistry({ maxMemoryRuns: 2, memoryIdleMs: 40 });
    const ids = ["4".repeat(32), "5".repeat(32), "6".repeat(32)];
    for (const id of ids) {
      const { run } = await registry.open(root, id, "fp-" + id);
      run.append({ type: "text_delta", data: "hello-" + id.slice(0, 4) });
      run.finish({ type: "done", data: { reason: "complete" } });
      await run.persist;
    }
    assert.ok(registry.runs.size <= 2, `expected LRU cap <= 2, got ${registry.runs.size}`);

    await new Promise((resolve) => setTimeout(resolve, 120));
    assert.equal(registry.runs.size, 0, "expected idle terminal runs to evict from RAM");

    // Reopening an evicted terminal run reloads full events from disk journal.
    const reloaded = await registry.open(root, ids[0], "fp-" + ids[0]);
    assert.equal(reloaded.created, false);
    assert.deepEqual(reloaded.run.after(0).map((entry) => entry.type), ["text_delta", "done"]);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("process events fold under disk and memory budgets while essential events survive intact across 100,000 mixed events", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-classified-"));
  try {
    const registry = new TurnRunRegistry({
      maxEssentialEvents: 32768,
      maxEssentialBytes: 6 * 1024 * 1024,
      maxProcessDiskBytes: 64 * 1024,
      maxMemoryEvents: 256,
      maxMemoryBytes: 64 * 1024,
    });
    const runID = "7".repeat(32);
    const { run } = await registry.open(root, runID, "fp-long");
    run.append({ type: "turn_started", data: { message: "改图", actorUsername: "alice" } });
    const expectedAnswer = [];
    for (let index = 0; index < 100000; index++) {
      if (index % 2000 === 0) {
        const piece = `段${index / 2000}|`;
        expectedAnswer.push(piece);
        run.append({ type: "text_delta", data: piece });
      } else {
        run.append({ type: "thinking_delta", data: "思" });
      }
    }
    run.finish({ type: "done", data: { reason: "complete" } });
    await run.persist;

    assert.equal(run.terminal.type, "done");
    assert.equal(run.totalEventCount, 100002);
    assert.ok(run.events.length <= 256, `expected memory window <= 256, got ${run.events.length}`);
    assert.ok(run.processDiskBytes <= 64 * 1024, `process disk bytes exceeded cap: ${run.processDiskBytes}`);
    assert.ok(run.foldedProcessCount > 0, "expected non-persisted process events to fold");

    // Slow subscriber reading from cursor 0 recovers every essential event from disk + memory.
    const replayed = await run.readAfter(0);
    assert.equal(replayed[0].type, "turn_started");
    assert.equal(replayed.at(-1).type, "done");
    assert.equal(replayed.filter((e) => e.type === "text_delta").map((e) => e.data).join(""), expectedAnswer.join(""));
    // Verify sequence gaps exist where process events were folded (so streamTurn can emit process_folded).
    let hasGap = false;
    for (let index = 1; index < replayed.length; index++) {
      assert.ok(replayed[index].seq > replayed[index - 1].seq);
      if (replayed[index].seq > replayed[index - 1].seq + 1) hasGap = true;
    }
    assert.equal(hasGap, true);

    // Cold reload after restart reads done terminal from sparse JSONL without misclassifying as runtime_restarted.
    const cold = await new TurnRunRegistry().open(root, runID, "fp-long");
    assert.equal(cold.created, false);
    assert.equal(cold.run.terminal.type, "done");
    const coldReplayed = await cold.run.readAfter(0);
    assert.equal(coldReplayed.filter((e) => e.type === "text_delta").map((e) => e.data).join(""), expectedAnswer.join(""));
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("tool_end output is safely rune-truncated at 12,000 runes when persisted to journal", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-truncate-"));
  try {
    const { run } = await new TurnRunRegistry().open(root, "8".repeat(32), "fp-trunc");
    const longOutput = "中".repeat(12005) + "🚀";
    run.append({ type: "tool_end", data: { id: "call-1", name: "bash", state: "completed", output: longOutput, truncated: false } });
    run.finish({ type: "done", data: { reason: "complete" } });
    await run.persist;

    const events = await run.readAfter(0);
    assert.equal(events[0].type, "tool_end");
    assert.equal([...events[0].data.output].length, 12000);
    assert.equal(events[0].data.truncated, true);
    assert.equal(events[0].data.output.includes("\uFFFD"), false);
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("three concurrent long runs stay isolated and finish cleanly without interference", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-concurrent-"));
  try {
    const registry = new TurnRunRegistry({
      maxProcessDiskBytes: 8 * 1024,
      maxMemoryEvents: 64,
      maxMemoryBytes: 16 * 1024,
    });
    const runIDs = ["9".repeat(32), "a".repeat(31) + "1", "b".repeat(31) + "2"];
    await Promise.all(runIDs.map(async (runID, slot) => {
      const { run } = await registry.open(root, runID, `fp-${slot}`);
      run.append({ type: "turn_started", data: { message: `task-${slot}` } });
      for (let step = 0; step < 500; step++) {
        run.append({ type: "thinking_delta", data: `think-${slot}-${step}` });
        if (step % 50 === 0) run.append({ type: "text_delta", data: `[${slot}:${step}]` });
      }
      run.finish({ type: "done", data: { reason: "complete" } });
      await run.persist;
      const replayed = await run.readAfter(0);
      assert.equal(replayed.at(-1).type, "done");
      assert.equal(
        replayed.filter((e) => e.type === "text_delta").map((e) => e.data).join(""),
        Array.from({ length: 10 }, (_, idx) => `[${slot}:${idx * 50}]`).join(""),
      );
    }));
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});
