import assert from "node:assert/strict";
import test from "node:test";
import { startSupervisor } from "./helpers/supervisor-fixture.mjs";

async function assertServing(runtime) {
  const listening = runtime.records().find(record => record.event === "supervisor_listening");
  assert.ok(Number.isInteger(listening.port) && listening.port > 0 && listening.port <= 65535);
  assert.equal(runtime.port, listening.port);
  for (const path of ["/healthz", "/readyz"]) {
    const response = await runtime.api(path);
    assert.equal(response.status, 200);
    assert.equal(response.body.engine, "pi");
  }
}

test("Supervisor reports and serves the port actually assigned for PORT=0", { timeout: 30000 }, async t => {
  const runtime = await startSupervisor(t, "success", { PORT: "0" });
  await assertServing(runtime);
  assert.deepEqual(await runtime.stop(), { code: 0, signal: null });
});

test("parallel Supervisor fixtures hold distinct ports until shutdown", { timeout: 60000 }, async t => {
  const runtimes = await Promise.all(Array.from({ length: 4 }, () => startSupervisor(t, "success")));
  assert.equal(new Set(runtimes.map(runtime => runtime.port)).size, runtimes.length);
  await Promise.all(runtimes.map(assertServing));
  for (const result of await Promise.all(runtimes.map(runtime => runtime.stop()))) {
    assert.deepEqual(result, { code: 0, signal: null });
  }
});
