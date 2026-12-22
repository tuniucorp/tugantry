import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { ToolExecutionBarrier } from "../tool-execution-barrier.mjs";

test("guidance waits for every active tool to finish", async () => {
  const barrier = new ToolExecutionBarrier();
  barrier.observe({ type: "tool_start", data: { id: "command-1" } });
  barrier.observe({ type: "tool_start", data: { id: "command-2" } });

  let released = false;
  const waiting = barrier.waitUntilIdle().then(() => { released = true; });
  await Promise.resolve();
  assert.equal(released, false);

  barrier.observe({ type: "tool_end", data: { id: "command-1" } });
  await Promise.resolve();
  assert.equal(released, false);

  barrier.observe({ type: "tool_end", data: { id: "command-2" } });
  await waiting;
  assert.equal(released, true);
});

test("guidance proceeds immediately when no tool is active", async () => {
  const barrier = new ToolExecutionBarrier();
  await barrier.waitUntilIdle();
});

test("reset releases guidance when the active Turn ends", async () => {
  const barrier = new ToolExecutionBarrier();
  barrier.observe({ type: "tool_start", data: { id: "command-1" } });
  let released = false;
  const waiting = barrier.waitUntilIdle().then(() => { released = true; });

  barrier.reset();
  await waiting;
  assert.equal(released, true);
});

test("production and local Runtime images package the tool barrier", async (t) => {
  for (const name of ["Dockerfile", "Dockerfile.local"]) {
    let source;
    try {
      source = await readFile(new URL(`../${name}`, import.meta.url), "utf8");
    } catch (error) {
      if (error?.code === "ENOENT") return t.skip("source packaging check runs before the Runtime image discards Dockerfiles");
      throw error;
    }
    assert.match(source, /COPY[^\n]*runtime\/tool-execution-barrier\.mjs[^\n]*\/opt\/tugantry\/runtime\//);
  }
});
