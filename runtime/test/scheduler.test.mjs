import assert from "node:assert/strict";
import test from "node:test";
import { readFile } from "node:fs/promises";

import { BoundedScheduler, ExclusiveMaintenanceGate, QueueFullError } from "../scheduler.mjs";

test("scheduler runs three turns and queues overflow in order", async () => {
  const scheduler = new BoundedScheduler(3, 2);
  const leases = await Promise.all([scheduler.acquire().promise, scheduler.acquire().promise, scheduler.acquire().promise]);
  const fourth = scheduler.acquire(); const fifth = scheduler.acquire();
  assert.equal(fourth.queued, true); assert.equal(fifth.queued, true);
  assert.equal(scheduler.active, 3); assert.equal(scheduler.queued, 2);
  leases[0](); const releaseFourth = await fourth.promise;
  assert.equal(scheduler.active, 3); assert.equal(scheduler.queued, 1);
  releaseFourth(); const releaseFifth = await fifth.promise;
  for (const release of [leases[1], leases[2], releaseFifth]) release();
  assert.equal(scheduler.active, 0); assert.equal(scheduler.queued, 0);
});

test("scheduler rejects queue overflow", async () => {
  const scheduler = new BoundedScheduler(1, 1);
  const release = await scheduler.acquire().promise;
  scheduler.acquire();
  assert.throws(() => scheduler.acquire(), QueueFullError);
  release();
});

test("scheduler removes an aborted queued turn", async () => {
  const scheduler = new BoundedScheduler(1, 2);
  const release = await scheduler.acquire().promise;
  const controller = new AbortController();
  const queued = scheduler.acquire(controller.signal);
  controller.abort();
  await assert.rejects(queued.promise, { name: "AbortError" });
  assert.equal(scheduler.queued, 0);
  release();
});

test("exclusive maintenance rejects existing work and blocks newly arriving work", async () => {
  const gate = new ExclusiveMaintenanceGate();
  const releaseExisting = await gate.enterShared();
  assert.equal(gate.tryEnterExclusive(), null);
  releaseExisting();

  const releaseMaintenance = gate.tryEnterExclusive();
  assert.equal(typeof releaseMaintenance, "function");
  let entered = false;
  const waiting = gate.enterShared().then((release) => {
    entered = true;
    return release;
  });
  await Promise.resolve();
  assert.equal(entered, false);
  releaseMaintenance();

  const releaseWaiting = await waiting;
  assert.equal(entered, true);
  assert.equal(gate.shared, 1);
  releaseWaiting();
  assert.equal(gate.shared, 0);
});

test("Turn admission waits for DingTalk maintenance before marking its worker busy", async () => {
  const source = await readFile(new URL("../bridge.mjs", import.meta.url), "utf8");
  const gateAdmission = source.indexOf("const releaseDingTalkRuntimeUse = await dingtalkMaintenanceGate.enterShared()", source.indexOf("async function startTurn"));
  const busyAssignment = source.indexOf("worker.busy = true", gateAdmission);
  assert.ok(gateAdmission >= 0 && busyAssignment > gateAdmission);
});
