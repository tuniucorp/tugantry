import assert from "node:assert/strict";
import test from "node:test";
import { readResources } from "./resources.mjs";

const files = { "memory.max": "1073741824\n", "memory.peak": "700000000\n", "memory.current": "200000000\n", "memory.events": "low 0\nhigh 0\nmax 0\noom 0\noom_kill 0\n", "cpu.max": "40000 100000\n" };
const source = overrides => path => {
  assert.match(path, /^\/sys\/fs\/cgroup\/(memory\.(max|peak|current|events)|cpu\.max)$/);
  const name = path.split("/").at(-1);
  return { ...files, ...overrides }[name];
};

test("capacity observations retain exact fixed counters and label their lifetime scope", () => {
  const value = readResources(source({}));
  assert.equal(value.available, true);
  assert.equal(value.scope, "container_lifetime");
  assert.equal(value.memoryLimitBytes, 1024 ** 3);
  assert.equal(value.memoryPeakBytes, 700000000);
  assert.equal(value.oomKill, 0);
  assert.equal(value.cpuQuotaMicros / value.cpuPeriodMicros, 0.4);
});

test("missing, malformed and unbounded counters stay unavailable instead of false zeroes", () => {
  for (const overrides of [{ "memory.peak": undefined }, { "memory.max": "max" }, { "cpu.max": "max 100000" }, { "memory.events": "oom private-data" }, { "memory.peak": "9".repeat(5000) }, { "memory.peak": "9007199254740992" }]) {
    const value = readResources(source(overrides));
    assert.equal(value.available, false);
    assert.equal(value.memoryPeakBytes, undefined);
    assert.equal(value.oomKill, undefined);
    assert.doesNotMatch(JSON.stringify(value), /private/);
  }
});
