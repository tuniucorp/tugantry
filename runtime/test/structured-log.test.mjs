import assert from "node:assert/strict";
import test from "node:test";

import { correlation, correlationHeaders, safeBackendErrorCode, validDomainUsername, validTraceId } from "../structured-log.mjs";

test("runtime correlation keeps trace, task, run, and domain username identifiers", () => {
  assert.deepEqual(correlation({
    traceId: "0123456789abcdef0123456789abcdef",
    taskId: "task-1",
    runId: "fedcba9876543210fedcba9876543210",
    username: "employee.one",
  }), {
    trace_id: "0123456789abcdef0123456789abcdef",
    task_id: "task-1",
    run_id: "fedcba9876543210fedcba9876543210",
    username: "employee.one",
  });
});

test("tool proxy headers propagate correlation without credentials", () => {
  assert.deepEqual(correlationHeaders({
    TUGANTRY_TRACE_ID: "0123456789abcdef0123456789abcdef",
    TUGANTRY_TASK_ID: "task-1",
    TUGANTRY_RUN_ID: "fedcba9876543210fedcba9876543210",
    TUGANTRY_DOMAIN_USERNAME: "employee.one",
    SECRET: "must-not-propagate",
  }), {
    "x-trace-id": "0123456789abcdef0123456789abcdef",
    "x-tugantry-task-id": "task-1",
    "x-tugantry-run-id": "fedcba9876543210fedcba9876543210",
    "x-tugantry-domain-username": "employee.one",
  });
});

test("runtime trace ids are strict lowercase 128-bit values", () => {
  assert.equal(validTraceId("0123456789abcdef0123456789abcdef"), true);
  assert.equal(validTraceId("0123456789ABCDEF0123456789ABCDEF"), false);
  assert.equal(validTraceId("short"), false);
});

test("runtime domain usernames are restricted to audited account syntax", () => {
  assert.equal(validDomainUsername("employee.one"), true);
  assert.equal(validDomainUsername("employee@example.com"), false);
  assert.equal(validDomainUsername(".employee"), false);
});

test("backend proxy errors expose only bounded machine-readable codes", () => {
  assert.equal(safeBackendErrorCode('{"error":"es_mcp_run_forbidden"}'), "es_mcp_run_forbidden");
  assert.equal(safeBackendErrorCode('{"error":"UPPERCASE"}'), "");
  assert.equal(safeBackendErrorCode('{"error":"secret: leaked"}'), "");
  assert.equal(safeBackendErrorCode("not-json"), "");
});
