import assert from "node:assert/strict";
import test from "node:test";
import { createPiEventMapper, forwardMappedEvent } from "../event-map.mjs";
import { TurnDiagnostics } from "../turn-diagnostics.mjs";
import { TurnEventBatcher } from "../turn-event-batcher.mjs";

function setup() {
  const records = [];
  const diagnostics = new TurnDiagnostics((event, fields) => records.push({ event, ...fields }));
  return { diagnostics, records };
}
const failed = (errorMessage, stopReason = "error") => ({
  type: "message_end", message: { role: "assistant", stopReason, errorMessage, content: [] },
});
const terminal = { type: "error", data: { code: "pi_rejected" } };

test("Pi error metadata stays outside the public event and excludes original data", () => {
  const { diagnostics, records } = setup();
  const secret = "fake-key-private-prompt-url-request-id";
  const event = failed(`Error code: 429 too many requests ${secret}`);
  event.message.content = [{ type: "text", text: secret }];
  diagnostics.observePiEvent(event);
  const mapped = createPiEventMapper()(event);
  assert.deepEqual(mapped, [{ action: "end", event: terminal }]);
  assert.equal(records[0].pi_error_category, "rate_limit");
  assert.equal(records[0].pi_http_status, 429);
  assert.equal(records[0].pi_stop_reason, "error");
  assert.equal(JSON.stringify(records).includes(secret), false);
  assert.equal(JSON.stringify(diagnostics.terminalFields({}, terminal)).includes(secret), false);
});

test("classifies bounded errors conservatively and keeps unknown errors unknown", () => {
  for (const [message, category, status] of [
    ["HTTP status: 401 unauthorized", "authentication_or_permission", 401],
    ["HTTP 403 forbidden", "authentication_or_permission", 403],
    ["quota exceeded", "budget_or_quota", undefined],
    ["maximum context length exceeded", "context_limit", undefined],
    ["no healthy deployment", "model_route", undefined],
    ["HTTP status: 400 invalid input", "request_format", 400],
    ["HTTP status: 503", "upstream_or_transport", 503],
    ["connection timed out", "upstream_or_transport", undefined],
    ["unknown failure 429 /orders/401", "unclassified", undefined],
    ["x".repeat(16384) + " HTTP 429", "unclassified", undefined],
  ]) {
    const { diagnostics, records } = setup();
    diagnostics.observePiEvent(failed(message));
    assert.equal(records[0].pi_error_category, category);
    assert.equal(records[0].pi_http_status, status);
  }
});

test("SDK aborted does not invent a user cancellation", () => {
  const { diagnostics, records } = setup();
  diagnostics.observePiEvent(failed("request aborted", "aborted"));
  const fields = diagnostics.terminalFields({}, terminal);
  assert.equal(records[0].pi_error_category, "cancellation");
  assert.equal(fields.cancellation_source, "sdk_abort_unattributed");
  assert.equal(records.some(record => record.event === "turn_cancel_requested"), false);
});

test("successful SDK retry clears the final failure but preserves an observed attempt", () => {
  const { diagnostics, records } = setup();
  const active = { terminal: null, send() {} };
  const map = createPiEventMapper();
  for (const event of [failed("HTTP 429"), { type: "message_end", message: { role: "assistant", stopReason: "stop" } }, { type: "agent_end" }]) {
    diagnostics.observePiEvent(event);
    for (const mapped of map(event)) forwardMappedEvent(active, mapped);
  }
  assert.equal(active.terminal.type, "done");
  const fields = diagnostics.terminalFields({}, active.terminal);
  assert.equal(fields.pi_error_category, undefined);
  assert.equal(fields.pi_error_attempts, 1);
  assert.equal(fields.pi_recovered_attempts, 1);
  assert.equal(records.length, 1);
});

test("persisted run terminal wins over the SDK terminal for diagnostics only", () => {
  const { diagnostics } = setup();
  const run = { terminal: { type: "error", data: { code: "event_buffer_limit" } }, events: [{}, {}], bytes: 81 };
  const fields = diagnostics.terminalFields(run, { type: "done" });
  assert.equal(fields.state, "error");
  assert.equal(fields.terminal_code, "event_buffer_limit");
  assert.equal(fields.journal_event_count, 2);
  assert.equal(fields.journal_event_bytes, 81);
  assert.deepEqual(run.terminal, { type: "error", data: { code: "event_buffer_limit" } });
});

test("cancellation records first source, deduplicates repeats and never exports arbitrary values", () => {
  const { diagnostics, records } = setup();
  diagnostics.cancelRequested("event_buffer_limit");
  diagnostics.cancelRequested("event_buffer_limit");
  diagnostics.cancelRequested("backend_abort_request");
  diagnostics.cancelRequested("fake-secret");
  const fields = diagnostics.terminalFields({}, terminal);
  assert.equal(fields.cancellation_source, "event_buffer_limit");
  assert.equal(records.length, 3);
  assert.equal(JSON.stringify(records).includes("fake-secret"), false);
  assert.equal(diagnostics.terminalFields({}, { type: "error", data: { code: "fake-secret" } }).terminal_code, "other");
});

test("journal failures are observable after a terminal and logging failures cannot affect a turn", () => {
  const { diagnostics, records } = setup();
  diagnostics.terminalFields({}, terminal);
  diagnostics.runFailure("journal_persist_failed");
  diagnostics.runFailure("journal_persist_failed");
  assert.equal(records.length, 1);
  assert.equal(records[0].failure_source, "journal_persist_failed");
  const broken = new TurnDiagnostics(() => { throw new Error("fake-secret"); });
  assert.doesNotThrow(() => broken.observePiEvent(failed("HTTP 429")));
  assert.doesNotThrow(() => broken.cancelRequested("user_abort"));
  assert.doesNotThrow(() => broken.runFailure("journal_persist_failed"));
});

test("legacy response failure and thrown failures get safe metadata without storing errors", () => {
  const { diagnostics, records } = setup();
  diagnostics.observePiEvent({ type: "response", success: false, error: "HTTP 503 fake-secret", body: "fake-secret" });
  assert.equal(records[0].pi_failure_source, "response");
  assert.equal(records[0].pi_stop_reason, "missing");
  assert.equal(JSON.stringify(records).includes("fake-secret"), false);
  const other = setup().diagnostics;
  const fields = other.terminalFields({}, terminal, new Error("HTTP 400 invalid input fake-secret"));
  assert.equal(fields.pi_failure_source, "exception");
  assert.equal(fields.pi_http_status, 400);
  assert.equal(JSON.stringify(fields).includes("fake-secret"), false);
});

test("classification and formatting failures cannot escape the observer", () => {
  const { diagnostics, records } = setup();
  const hostile = { get message() { throw new Error("private getter"); } };
  assert.doesNotThrow(() => diagnostics.observePiEvent(hostile));
  assert.doesNotThrow(() => diagnostics.finish({}, terminal, hostile));
  assert.equal(records[0].state, "unknown");
  assert.equal(JSON.stringify(records).includes("private getter"), false);
  assert.equal(new TurnDiagnostics(() => {}).terminalFields({}, null).state, "unknown");
});

test("bare SDK aborted is observed without changing public terminal semantics", () => {
  const { diagnostics, records } = setup();
  diagnostics.observePiEvent({ type: "message_end", message: { role: "assistant", stopReason: "aborted" } });
  assert.equal(records[0].event, "pi_stop_observed");
  diagnostics.finish({}, { type: "done" });
  diagnostics.finish({}, terminal);
  assert.equal(records.length, 2);
  assert.equal(records[1].state, "done");
  assert.equal(records[1].pi_error_attempts, 0);
});

test("terminal diagnostics include classified batcher and journal counts without leaking text", () => {
  const { diagnostics, records } = setup();
  const sent = [];
  const secret = "private-user-answer-text";
  const batcher = new TurnEventBatcher((event) => sent.push(event));
  diagnostics.attachBatcher(batcher);
  batcher.append({ type: "thinking_delta", data: secret });
  batcher.append({ type: "thinking_delta", data: secret });
  batcher.append({ type: "tool_start", data: { id: "t1", name: "bash" } });
  batcher.append({ type: "tool_update", data: { id: "t1", name: "bash", output: secret } });
  batcher.append({ type: "tool_end", data: { id: "t1", name: "bash", state: "completed", output: secret } });
  batcher.append({ type: "text_delta", data: secret });
  batcher.append({ type: "text_delta", data: secret });
  batcher.close();

  const run = {
    terminal: { type: "done", data: { reason: "complete" } },
    events: sent,
    totalEventCount: 100,
    totalEventBytes: 4096,
    essentialEventCount: 12,
    essentialBytes: 1024,
    processDiskBytes: 2048,
    foldedProcessCount: 80,
  };
  diagnostics.finish(run, run.terminal);
  assert.equal(records.length, 1);
  assert.equal(records[0].journal_event_count, 100);
  assert.equal(records[0].journal_event_bytes, 4096);
  assert.equal(records[0].raw_text_deltas, 2);
  assert.equal(records[0].raw_thinking_deltas, 2);
  assert.equal(records[0].raw_tool_updates, 1);
  assert.equal(records[0].emitted_text_deltas, 2);
  assert.equal(records[0].emitted_thinking_deltas, 2);
  assert.equal(records[0].emitted_tool_updates, 1);
  assert.equal(records[0].tool_events, 2);
  assert.equal(records[0].journal_process_folded_count, 80);
  assert.equal(records[0].journal_essential_events, 12);
  assert.equal(JSON.stringify(records).includes(secret), false);
});
