import assert from "node:assert/strict";
import test from "node:test";

import { buildLiteLLMRoutingHeaders, firstHeaderValue, safeRoutingId } from "../litellm-routing-headers.mjs";

test("safeRoutingId accepts bounded ASCII identifiers and rejects injection values", () => {
  assert.equal(safeRoutingId("f3cc6f555f42966708839cb620be4a08"), "f3cc6f555f42966708839cb620be4a08");
  assert.equal(safeRoutingId("  task_1:a.b-c  "), "task_1:a.b-c");
  assert.equal(safeRoutingId(""), "");
  assert.equal(safeRoutingId("   "), "");
  assert.equal(safeRoutingId("bad\r\nX-Injected: 1"), "");
  assert.equal(safeRoutingId("has space"), "");
  assert.equal(safeRoutingId("-leading-dash"), "");
  assert.equal(safeRoutingId("a".repeat(129)), "");
  assert.equal(safeRoutingId(null), "");
});

test("firstHeaderValue handles strings, arrays and empty values", () => {
  assert.equal(firstHeaderValue("abc"), "abc");
  assert.equal(firstHeaderValue(["first", "second"]), "first");
  assert.equal(firstHeaderValue([]), "");
  assert.equal(firstHeaderValue(undefined), "");
});

test("buildLiteLLMRoutingHeaders binds agent turns to taskId and isolates compaction turns", () => {
  assert.deepEqual(
    buildLiteLLMRoutingHeaders({ taskId: "f3cc6f555f42966708839cb620be4a08", callId: "call123", source: "agent" }),
    {
      "X-TuGantry-Call-Source": "agent",
      "X-Litellm-Session-Id": "f3cc6f555f42966708839cb620be4a08",
    },
  );

  assert.deepEqual(
    buildLiteLLMRoutingHeaders({ taskId: "f3cc6f555f42966708839cb620be4a08", callId: "call123", source: "compaction" }),
    {
      "X-TuGantry-Call-Source": "compaction",
      "X-Litellm-Session-Id": "compact-call123",
    },
  );

  const longCallId = "a".repeat(128);
  const compactHeaders = buildLiteLLMRoutingHeaders({ taskId: "task-1", callId: longCallId, source: "compaction" });
  assert.equal(compactHeaders["X-Litellm-Session-Id"].length, 128);
  assert.ok(compactHeaders["X-Litellm-Session-Id"].startsWith("compact-"));

  assert.deepEqual(
    buildLiteLLMRoutingHeaders({ taskId: "bad\nvalue", callId: "", source: "agent" }),
    { "X-TuGantry-Call-Source": "agent" },
  );
  assert.deepEqual(
    buildLiteLLMRoutingHeaders({ taskId: "task-1", callId: "", source: "compaction" }),
    { "X-TuGantry-Call-Source": "compaction" },
  );
  assert.deepEqual(
    buildLiteLLMRoutingHeaders({ taskId: "task-1", source: "unexpected" }),
    { "X-TuGantry-Call-Source": "agent", "X-Litellm-Session-Id": "task-1" },
  );
});
