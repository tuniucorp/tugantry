export function safeErrorCode(value) {
  return typeof value === "string" && /^[a-z][a-z0-9_]{0,95}$/u.test(value) ? value : "execution_failed";
}

const maxCLIOutputCharacters = 4096;

export function logExecutionFailure(req, input, status, errorCode, error, logger = console) {
  const argv = Array.isArray(input?.argv) ? input.argv : [];
  const operation = argv.slice(0, 3).join(" ") === "tugantry file send-staged" ? "file.send_self" : argv.join(" ") === "tugantry file stage" ? "file.stage" : "cli.execute";
  const record = { time: new Date().toISOString(), level: "ERROR", msg: "WeCom worker execution failed", provider: "wecom", operation, status_code: status, error_code: errorCode };
  for (const [field, header, pattern] of [
    ["trace_id", "x-trace-id", /^[0-9a-f]{32}$/u],
    ["task_id", "x-tugantry-task-id", /^[A-Za-z0-9._:-]{1,128}$/u],
    ["run_id", "x-tugantry-run-id", /^[A-Za-z0-9._:-]{1,128}$/u],
    ["domain_username", "x-tugantry-domain-username", /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/u],
  ]) {
    const value = String(req?.headers?.[header] || "");
    if (pattern.test(value)) record[field] = value;
  }
  const failure = error?.cliFailure;
  if (failure && ["media_upload", "message_send"].includes(failure.phase)) {
    record.cli_phase = failure.phase;
    record.cli_exit_code = Number.isSafeInteger(failure.exitCode) ? failure.exitCode : -1;
    record.cli_stdout = sanitizeCLIOutput(failure.stdout);
    record.cli_stderr = sanitizeCLIOutput(failure.stderr);
  }
  const streamFailure = error?.streamFailure;
  if (["media_upload", "message_send"].includes(streamFailure?.phase)) {
    record.wecom_phase = streamFailure.phase;
    record.wecom_error_code = Number.isSafeInteger(streamFailure.errorCode) ? streamFailure.errorCode : -1;
    record.wecom_error_message = sanitizeCLIOutput(streamFailure.message);
  }
  logger.error(JSON.stringify(record));
}

export function sanitizeCLIOutput(value) {
  let text = typeof value === "string" ? value : "";
  text = text
    .replace(/([?&](?:access_token|token|secret|password)=)[^&\s]*/giu, "$1[REDACTED]")
    .replace(/(\bBearer\s+)[A-Za-z0-9._~+/=-]+/giu, "$1[REDACTED]")
    .replace(/("(?:access_token|token|secret|password|chat_id|target_id|upload_id|base64_data|media_id|user_id|userid)"\s*:\s*")[^"]*(")/giu, "$1[REDACTED]$2")
    .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/gu, "�");
  const characters = Array.from(text);
  return characters.length <= maxCLIOutputCharacters ? text : `${characters.slice(0, maxCLIOutputCharacters).join("")}...[TRUNCATED]`;
}
