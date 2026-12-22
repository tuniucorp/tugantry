import { spawn } from "node:child_process";
import { lstatSync, realpathSync } from "node:fs";
import { constants } from "node:os";
import { isAbsolute, relative, resolve, sep } from "node:path";
import { pathToFileURL } from "node:url";
import { parseArgs } from "node:util";

const imageFlags = ["resource-id", "message-id", "open-conversation-id", "output"];
const optionNames = [...imageFlags, "profile", "timeout"];
const options = Object.fromEntries(optionNames.map((name) => [name, { type: "string" }]));
export const dwsBinary = "/opt/tugantry/dingtalk/node_modules/dingtalk-workspace-cli/vendor/dws";
const maxOutputBytes = 1024 * 1024;

// Keep raw provider output in this process until it has been reduced to a receipt.
// In particular, cancellation must not leave the downloader behind after a Turn.
export function runDws(binary, argv, options) {
  return new Promise((finish) => {
    let child;
    try { child = spawn(binary, argv, options); }
    catch (error) { finish({ status: null, error }); return; }
    const streams = { stdout: [], stderr: [] };
    const sizes = { stdout: 0, stderr: 0 };
    let stopped, interruptedSignal, error, killTimer;
    const stop = (reason, signal = "SIGTERM") => {
      if (stopped) return;
      stopped = reason;
      if (reason === "interrupted") interruptedSignal = signal;
      child.kill(signal);
      killTimer = setTimeout(() => child.kill("SIGKILL"), 2000);
      killTimer.unref();
    };
    const onInterrupt = () => stop("interrupted", "SIGINT");
    const onTerminate = () => stop("interrupted", "SIGTERM");
    process.on("SIGINT", onInterrupt);
    process.on("SIGTERM", onTerminate);
    for (const name of ["stdout", "stderr"]) {
      child[name].on("data", (data) => {
        if (stopped) return;
        const bytes = Buffer.isBuffer(data) ? data : Buffer.from(data);
        sizes[name] += bytes.length;
        if (sizes[name] > maxOutputBytes) {
          streams.stdout.length = streams.stderr.length = 0;
          stop("output_limit_exceeded");
        } else streams[name].push(bytes);
      });
    }
    child.on("error", (value) => { error = value; });
    child.on("close", (status, signal) => {
      clearTimeout(killTimer);
      process.off("SIGINT", onInterrupt);
      process.off("SIGTERM", onTerminate);
      finish({ status: error ? null : status, signal, error, stopped, interruptedSignal,
        stdout: Buffer.concat(streams.stdout).toString("utf8"),
        stderr: Buffer.concat(streams.stderr).toString("utf8") });
    });
  });
}

function jsonOutput(text) {
  // Progress messages may precede the JSON on stderr.
  const start = text?.search(/^\s*\{/m) ?? -1;
  if (start < 0) return {};
  try { return JSON.parse(text.slice(start)) ?? {}; }
  catch { return {}; }
}

function failure(stage, reason, dwsExitCode, exitCode = dwsExitCode ?? 1, details = {}) {
  return { exitCode, report: { ok: false, stage, reason, dwsExitCode, ...details } };
}

function dwsFailure(result) {
  if (result.stopped) {
    const exitCode = result.stopped === "interrupted" ? 128 + constants.signals[result.interruptedSignal] : 1;
    return failure("command", result.stopped, result.status, exitCode);
  }
  if (result.status === null) {
    const signal = constants.signals[result.signal];
    if (signal) return failure("command", "interrupted", null, 128 + signal);
    return failure("command", "command_unavailable", null, result.error?.code === "ENOENT" ? 127 : 1);
  }
  const error = jsonOutput(result.stderr).error ?? jsonOutput(result.stdout).error ?? {};
  const message = typeof error.message === "string" ? error.message : "";
  const code = error.server_error_code;
  const details = typeof code === "string" && /^[A-Z][A-Z0-9_]{0,63}$/.test(code) ? { serverCode: code } : {};
  let stage = "command";
  let reason = "dws_error";
  if (/下载消息资源失败|写入消息资源失败|消息资源大小校验失败/.test(message)) {
    stage = "download";
    const status = message.match(/下载消息资源失败[:：]\s*HTTP ([1-5][0-9]{2})\b/);
    if (status) details.httpStatus = Number(status[1]);
    else if (/timeout|timed out|context deadline exceeded/i.test(message)) reason = "timeout";
    else if (/x509:|tls: failed to verify certificate/i.test(message)) reason = "tls_error";
  } else if (code === "NO_PERMISSION" || message.includes("[AUTH_PERMISSION_DENIED]")) {
    stage = "resolve";
    reason = "permission_denied";
  } else if (/目标文件已存在|--output|下载临时文件|输出目录|发布消息资源|读取工作目录/.test(message)) {
    stage = "output";
    if (message.includes("目标文件已存在")) reason = "file_exists";
  } else if (error.operation === "tools/call" || /资源下载接口|下载地址/.test(message)) {
    stage = "resolve";
  }
  return failure(stage, reason, result.status, result.status, details);
}

export function prepareChatImage(args, cwd = process.cwd(), allowAbsoluteOutput = false) {
  let values, tokens;
  try { ({ values, tokens } = parseArgs({ args, options, tokens: true })); }
  catch { return failure("input", "invalid_arguments", null, 2); }
  const seen = new Map();
  for (const token of tokens) {
    if (seen.has(token.name) && seen.get(token.name) !== token.value) return failure("input", "conflicting_arguments", null, 2);
    seen.set(token.name, token.value);
  }
  if (imageFlags.some((name) => !values[name]?.trim()) ||
      (values.profile !== undefined && (!values.profile.trim() || values.profile.includes(","))) ||
      (values.timeout !== undefined && (!/^[1-9][0-9]*$/.test(values.timeout) || !Number.isSafeInteger(Number(values.timeout))))) {
    return failure("input", "invalid_arguments", null, 2);
  }
  // The legacy adapter accepts absolute paths only when they remain inside cwd.
  // The platform script continues to require relative paths. DWS performs the
  // atomic filesystem checks again, including races after this preflight.
  if (values.output.includes("\\") || /^[A-Za-z]:/.test(values.output) ||
      (isAbsolute(values.output) && !allowAbsoluteOutput)) return failure("input", "invalid_arguments", null, 2);
  const localOutput = relative(resolve(cwd), resolve(cwd, values.output));
  if (localOutput === ".." || localOutput.startsWith(".." + sep) || isAbsolute(localOutput)) {
    return failure("input", "invalid_arguments", null, 2);
  }
  try {
    let path = realpathSync(cwd);
    for (const part of localOutput.split(sep).filter(Boolean)) {
      path = resolve(path, part);
      try { if (lstatSync(path).isSymbolicLink()) return failure("input", "invalid_arguments", null, 2); }
      catch (error) { if (error.code === "ENOENT") break; throw error; }
    }
  } catch { return failure("output", "invalid_directory", null, 1); }
  values.output = (localOutput || ".") + (localOutput && values.output.endsWith("/") ? "/" : "");
  const argv = ["chat", "+messages-resource-download", "--type", "mediaId", "--format", "json"];
  const normalizedArgs = [];
  for (const name of optionNames) if (values[name] !== undefined) normalizedArgs.push("--" + name + "=" + values[name]);
  argv.push(...normalizedArgs);
  return { argv, args: normalizedArgs, output: values.output };
}

export async function downloadChatImage(args, run = runDws, cwd = process.cwd()) {
  const prepared = prepareChatImage(args, cwd);
  if (prepared.report) return prepared;
  // Capture both streams before they can reach the task journal. DWS owns the
  // authenticated URL, TLS, destination validation and atomic file creation.
  const result = await run(dwsBinary, prepared.argv, { cwd, stdio: ["ignore", "pipe", "pipe"] });
  if (result.status !== 0 || result.stopped) return dwsFailure(result);

  const output = jsonOutput(result.stdout);
  const receipt = output.data ?? output;
  if (typeof receipt.localPath !== "string" || !receipt.localPath || isAbsolute(receipt.localPath) ||
      !Number.isSafeInteger(receipt.sizeBytes) || receipt.sizeBytes <= 0) {
    return failure("output", "invalid_receipt", 0, 1);
  }
  try {
    const file = resolve(cwd, receipt.localPath);
    const localPath = relative(realpathSync(cwd), realpathSync(file));
    const stat = lstatSync(file);
    if (!localPath || localPath === ".." || localPath.startsWith(".." + sep) || isAbsolute(localPath) ||
        !stat.isFile() || stat.size !== receipt.sizeBytes) {
      return failure("output", "file_verification_failed", 0, 1);
    }
    return { exitCode: 0, report: { ok: true, dwsExitCode: 0, localPath, sizeBytes: stat.size } };
  } catch {
    return failure("output", "file_verification_failed", 0, 1);
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const { exitCode, report } = await downloadChatImage(process.argv.slice(2));
  console.log(JSON.stringify(report));
  process.exitCode = exitCode;
}
