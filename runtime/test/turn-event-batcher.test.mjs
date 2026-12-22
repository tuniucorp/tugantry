import assert from "node:assert/strict";
import test from "node:test";

import { TurnEventBatcher } from "../turn-event-batcher.mjs";

test("emits first delta immediately and coalesces 32,769 single-char deltas losslessly", () => {
  const sent = [];
  const batcher = new TurnEventBatcher((event) => sent.push(event), { delayMs: 50, maxBytes: 8192 });
  const total = 32769;
  for (let index = 0; index < total; index++) {
    batcher.append({ type: "text_delta", data: index % 2 === 0 ? "a" : "b" });
  }
  batcher.close();

  assert.equal(sent[0].type, "text_delta");
  assert.equal(sent[0].data, "a");
  assert.ok(sent.length < 10, `expected <= 10 coalesced chunks, got ${sent.length}`);
  const reconstructed = sent.map((item) => item.data).join("");
  assert.equal(reconstructed.length, total);
  assert.equal(reconstructed.slice(0, 6), "ababab");
  assert.equal(reconstructed.slice(-5), "ababa");

  const stats = batcher.stats();
  assert.equal(stats.raw_text_deltas, total);
  assert.equal(stats.emitted_text_deltas, sent.length);
  assert.equal(stats.raw_thinking_deltas, 0);
});

test("splits oversized Unicode Chinese and emoji deltas without corrupting surrogate pairs", () => {
  const sent = [];
  const batcher = new TurnEventBatcher((event) => sent.push(event), { delayMs: 50, maxBytes: 16 });
  const text = "牛派改图🚀测试弧形曲线🎉完成";
  batcher.append({ type: "text_delta", data: text });
  batcher.close();

  assert.ok(sent.length >= 2);
  for (const item of sent) {
    assert.ok(Buffer.byteLength(item.data) <= 16);
    assert.equal(item.data.includes("\uFFFD"), false);
  }
  assert.equal(sent.map((item) => item.data).join(""), text);
});

test("flushes pending deltas before tool, thinking, guidance, and artifact boundaries", () => {
  const sent = [];
  const batcher = new TurnEventBatcher((event) => sent.push(event), { delayMs: 500, maxBytes: 8192 });

  batcher.append({ type: "thinking_start", data: {} });
  batcher.append({ type: "thinking_delta", data: "先" });
  batcher.append({ type: "thinking_delta", data: "看" });
  batcher.append({ type: "thinking_delta", data: "图" });
  batcher.append({ type: "thinking_end", data: {} });
  batcher.append({ type: "tool_start", data: { id: "call-1", name: "bash", summary: "ls" } });
  batcher.append({ type: "tool_end", data: { id: "call-1", name: "bash", state: "completed", output: "ok" } });
  batcher.append({ type: "artifact", data: { version: 1, id: "art-1", kind: "image" } });
  batcher.append({ type: "text_delta", data: "已" });
  batcher.append({ type: "text_delta", data: "完" });
  batcher.append({ type: "user_guidance", data: { id: "g-1", message: "换大一点" } });
  batcher.append({ type: "text_delta", data: "好" });
  batcher.append({ type: "text_delta", data: "的" });
  batcher.close();

  assert.deepEqual(
    sent.map((item) => [item.type, typeof item.data === "string" ? item.data : item.data?.id || ""]),
    [
      ["thinking_start", ""],
      ["thinking_delta", "先"],
      ["thinking_delta", "看图"],
      ["thinking_end", ""],
      ["tool_start", "call-1"],
      ["tool_end", "call-1"],
      ["artifact", "art-1"],
      ["text_delta", "已"],
      ["text_delta", "完"],
      ["user_guidance", "g-1"],
      ["text_delta", "好"],
      ["text_delta", "的"],
    ],
  );
  assert.equal(batcher.stats().tool_events, 2);
});

test("throttles replaceable bash tool_update snapshots and drops stale snapshot on tool_end", () => {
  let clock = 1000;
  const sent = [];
  const batcher = new TurnEventBatcher((event) => sent.push(event), {
    delayMs: 50,
    maxBytes: 8192,
    toolUpdateIntervalMs: 1000,
    now: () => clock,
  });

  batcher.append({ type: "tool_start", data: { id: "b1", name: "bash" } });
  batcher.append({ type: "tool_update", data: { id: "b1", name: "bash", output: "line 1" } });
  clock += 100;
  batcher.append({ type: "tool_update", data: { id: "b1", name: "bash", output: "line 1\nline 2" } });
  clock += 200;
  batcher.append({ type: "tool_update", data: { id: "b1", name: "bash", output: "line 1\nline 2\nline 3" } });
  // tool_end arrives before throttle window expires: stale pending update must be dropped.
  batcher.append({ type: "tool_end", data: { id: "b1", name: "bash", state: "completed", output: "final" } });

  // Second bash call that spans across throttle interval should emit latest snapshot on next interval.
  clock += 1200;
  batcher.append({ type: "tool_start", data: { id: "b2", name: "bash" } });
  batcher.append({ type: "tool_update", data: { id: "b2", name: "bash", output: "step 1" } });
  clock += 500;
  batcher.append({ type: "tool_update", data: { id: "b2", name: "bash", output: "step 2" } });
  clock += 600;
  batcher.append({ type: "tool_update", data: { id: "b2", name: "bash", output: "step 3" } });
  batcher.append({ type: "tool_end", data: { id: "b2", name: "bash", state: "completed", output: "done" } });

  // Non-bash tool updates pass through untouched.
  batcher.append({ type: "tool_update", data: { id: "r1", name: "read", output: "chunk-1" } });
  batcher.append({ type: "tool_update", data: { id: "r1", name: "read", output: "chunk-2" } });
  batcher.close();

  assert.deepEqual(
    sent.map((item) => [item.type, item.data?.id, item.data?.output || ""]),
    [
      ["tool_start", "b1", ""],
      ["tool_update", "b1", "line 1"],
      ["tool_end", "b1", "final"],
      ["tool_start", "b2", ""],
      ["tool_update", "b2", "step 1"],
      ["tool_update", "b2", "step 3"],
      ["tool_end", "b2", "done"],
      ["tool_update", "r1", "chunk-1"],
      ["tool_update", "r1", "chunk-2"],
    ],
  );
  assert.equal(batcher.stats().raw_tool_updates, 8);
  assert.equal(batcher.stats().emitted_tool_updates, 5);
});

test("flushes buffered deltas on timer without extending deadline on continuous input and ignores calls after close", async () => {
  const sent = [];
  const batcher = new TurnEventBatcher((event) => sent.push(event), { delayMs: 25, maxBytes: 8192 });
  batcher.append({ type: "text_delta", data: "1" });
  batcher.append({ type: "text_delta", data: "2" });
  await new Promise((resolve) => setTimeout(resolve, 10));
  batcher.append({ type: "text_delta", data: "3" });
  await new Promise((resolve) => setTimeout(resolve, 30));

  assert.deepEqual(sent.map((item) => item.data), ["1", "23"]);

  batcher.append({ type: "text_delta", data: "4" });
  batcher.close();
  assert.deepEqual(sent.map((item) => item.data), ["1", "23", "4"]);

  assert.equal(batcher.append({ type: "text_delta", data: "late" }), false);
  await new Promise((resolve) => setTimeout(resolve, 40));
  assert.deepEqual(sent.map((item) => item.data), ["1", "23", "4"]);
});
