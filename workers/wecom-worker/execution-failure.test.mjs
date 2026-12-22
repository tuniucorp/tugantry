import assert from "node:assert/strict";
import test from "node:test";

import { logExecutionFailure, safeErrorCode, sanitizeCLIOutput } from "./execution-failure.mjs";

test("logs a structured file failure without argv, file data, or unsafe correlation", () => {
  const lines = [];
  const request = { headers: {
    "x-trace-id": "0123456789abcdef0123456789abcdef",
    "x-tugantry-task-id": "task-1",
    "x-tugantry-run-id": "run-1",
    "x-tugantry-domain-username": "alice",
  } };
  const input = { argv: ["tugantry", "file", "send-staged", "--json", "secret-chat-id"], file: { dataBase64: "secret-file" } };
  logExecutionFailure(request, input, 502, "wecom_media_upload_failed", null, { error: (line) => lines.push(line) });
  const record = JSON.parse(lines[0]);
  assert.equal(record.operation, "file.send_self");
  assert.equal(record.error_code, "wecom_media_upload_failed");
  assert.equal(record.trace_id, request.headers["x-trace-id"]);
  assert.equal(record.task_id, "task-1");
  assert.equal(record.run_id, "run-1");
  assert.equal(record.domain_username, "alice");
  assert.doesNotMatch(lines[0], /secret/);
  assert.equal("argv" in record, false);
  assert.equal("file" in record, false);
});

test("logs redacted CLI failure output without hiding the upstream error reason", () => {
  const lines = [];
  const error = { cliFailure: {
    phase: "message_send",
    exitCode: 7,
    stdout: JSON.stringify({ errcode: 93000, errmsg: "invalid chat", chat_id: "secret-chat" }),
    stderr: "Bearer secret-token request failed?access_token=secret-access",
  } };
  logExecutionFailure({}, { argv: ["tugantry", "file", "send-staged", "--json", "secret-chat"] }, 502, "wecom_file_send_failed", error, { error: (line) => lines.push(line) });
  const record = JSON.parse(lines[0]);
  assert.equal(record.cli_phase, "message_send");
  assert.equal(record.cli_exit_code, 7);
  assert.match(record.cli_stdout, /invalid chat/);
  assert.doesNotMatch(lines[0], /secret-chat|secret-token|secret-access/);
});

test("bounds CLI output included in logs", () => {
  assert.match(sanitizeCLIOutput("x".repeat(5000)), /\[TRUNCATED\]$/);
  assert.ok(Array.from(sanitizeCLIOutput("x".repeat(5000))).length < 4200);
});

test("redacts an internal file delivery target", () => {
  assert.equal(sanitizeCLIOutput('{"target_id":"secret-user"}'), '{"target_id":"[REDACTED]"}');
});

test("logs a sanitized authenticated stream rejection", () => {
  const lines = [];
  const error = { streamFailure: { phase: "message_send", errorCode: 40073, message: '非法的 chat_id {"target_id":"secret-user"}' } };
  logExecutionFailure({}, { argv: ["tugantry", "file", "send-staged", "--json", "secret-user"] }, 502, "wecom_file_send_failed", error, { error: (line) => lines.push(line) });
  const record = JSON.parse(lines[0]);
  assert.equal(record.wecom_phase, "message_send");
  assert.equal(record.wecom_error_code, 40073);
  assert.match(record.wecom_error_message, /非法的 chat_id/);
  assert.doesNotMatch(lines[0], /secret-user/);
});

test("rejects unsafe error codes", () => {
  assert.equal(safeErrorCode("wecom_file_send_failed"), "wecom_file_send_failed");
  assert.equal(safeErrorCode("token=secret"), "execution_failed");
});

test("logs upload failure while redacting SDK response identifiers and bytes", () => {
  const lines = [];
  const error = { streamFailure: { phase: "media_upload", errorCode: 40007, message: 'invalid media_id {"upload_id":"private-upload","base64_data":"private-bytes","media_id":"private-media"}' } };
  logExecutionFailure({}, {}, 502, "wecom_media_upload_failed", error, { error: line => lines.push(line) });
  const record = JSON.parse(lines[0]);
  assert.equal(record.wecom_phase, "media_upload");
  assert.equal(record.wecom_error_code, 40007);
  assert.match(record.wecom_error_message, /invalid media_id/);
  assert.doesNotMatch(lines[0], /private-/);
});
