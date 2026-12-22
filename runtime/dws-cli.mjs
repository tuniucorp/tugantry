#!/usr/bin/env node
import { existsSync, realpathSync } from "node:fs";
import { pathToFileURL } from "node:url";

const source = new URL("./skills/dws/scripts/download-chat-image.mjs", import.meta.url);
const { downloadChatImage, prepareChatImage, dwsBinary } = await import(existsSync(source)
  ? source : "/opt/tugantry/pi/skills/dws/scripts/download-chat-image.mjs");

// Arity is pinned to DWS 1.0.63. Option values must never become command words.
const stringFlags = new Set(["client-id", "client-secret", "fields", "format", "jq", "output", "profile", "timeout", "token",
  "type", "resource-id", "message-id", "msg-id", "open-message-id", "open-conversation-id"]);
const booleanFlags = new Set(["debug", "dry-run", "mock", "verbose", "yes", "help", "version"]);
const shorthand = { f: "format", o: "output", v: "verbose", y: "yes", h: "help" };
const supported = new Set(["type", "resource-id", "message-id", "msg-id", "open-message-id", "open-conversation-id",
  "output", "profile", "timeout", "format", "yes", "dry-run", "help"]);
const messageAliases = new Set(["msg-id", "open-message-id"]);

const help = `TuGantry 旧消息下载兼容入口（mediaId）
dws chat message download-media --type mediaId --resource-id <资源ID> --message-id <消息ID> --open-conversation-id <会话ID> --output <任务内文件或目录>
支持消息别名 --msg-id / --open-message-id、--format json / -f json、单个 --profile、正整数 --timeout、--yes / -y、--dry-run、--help / -h。
仅接受任务内路径，已有文件不会覆盖；返回 output/localPath 是实际保存的相对路径。
不支持格式筛选、凭据覆盖、调试原文、覆盖文件或分段重试。其它 dws 命令保持官方行为。
`;

function flagToken(token) {
  const long = /^--([^=]+)(?:=([\s\S]*))?$/.exec(token);
  if (long) return { name: long[1], inline: long[2] };
  const short = /^-([fovyh])([\s\S]*)$/.exec(token);
  if (short && shorthand[short[1]]) return { name: shorthand[short[1]], inline: short[2] ? short[2].replace(/^=/, "") : undefined };
  return null;
}

export function legacyCommandIndices(args) {
  const expected = ["chat", "message", "download-media"];
  const indices = [];
  let positional = false;
  for (let i = 0; i < args.length && indices.length < expected.length; i++) {
    const token = args[i];
    if (token === "--") { positional = true; continue; }
    if (!positional && token.startsWith("-")) {
      const flag = flagToken(token);
      if (flag && stringFlags.has(flag.name) && flag.inline === undefined) i++;
      continue;
    }
    if (token !== expected[indices.length]) return null;
    indices.push(i);
  }
  return indices.length === expected.length ? indices : null;
}

function invalid(reason = "invalid_arguments") {
  return { exitCode: 2, report: { ok: false, stage: "input", reason, dwsExitCode: null } };
}

export function prepareLegacyDownload(args, cwd = process.cwd()) {
  const indices = legacyCommandIndices(args);
  if (!indices) return null;
  const tokens = args.filter((_, index) => !indices.includes(index));
  const values = new Map();
  for (let i = 0; i < tokens.length; i++) {
    const flag = flagToken(tokens[i]);
    // -o is the root output-redirection flag, not the legacy leaf's --output.
    if (!flag || !supported.has(flag.name) || /^-o/.test(tokens[i])) return invalid("unsupported_arguments");
    let value = flag.inline;
    if (stringFlags.has(flag.name)) {
      if (value === undefined) {
        if (!tokens[i + 1] || tokens[i + 1].startsWith("-")) return invalid();
        value = tokens[++i];
      }
    } else if (booleanFlags.has(flag.name)) {
      if (value !== undefined && !["true", "false"].includes(value)) return invalid();
      value = value !== "false";
    }
    const name = messageAliases.has(flag.name) ? "message-id" : flag.name;
    if (values.has(name) && values.get(name) !== value) return invalid("conflicting_arguments");
    values.set(name, value);
  }
  if ((values.has("format") && values.get("format") !== "json") ||
      (values.has("type") && values.get("type") !== "mediaId")) return invalid("unsupported_arguments");
  if (values.get("help")) return { help: true };
  const imageArgs = [];
  for (const name of ["resource-id", "message-id", "open-conversation-id", "output", "profile", "timeout"]) {
    if (values.has(name)) imageArgs.push("--" + name + "=" + values.get(name));
  }
  const prepared = prepareChatImage(imageArgs, cwd, true);
  return prepared.report ? prepared : { ...prepared, dryRun: values.get("dry-run") === true };
}

function legacyFailure(result) {
  const { report, exitCode } = result;
  const message = report.stage === "input"
    ? "参数不受支持或相互冲突；请运行 dws chat message download-media --help 查看支持用法。"
    : "消息资源下载未完成，请按 stage、reason 与 dwsExitCode 核对原因。";
  return { exitCode, stderr: JSON.stringify({ ...report, success: false, error: { code: exitCode, message } }) + "\n" };
}

export async function runDwsCLI(args, { cwd = process.cwd(), run, execve = process.execve, env = process.env } = {}) {
  const prepared = prepareLegacyDownload(args, cwd);
  if (!prepared) {
    try { execve(dwsBinary, [dwsBinary, ...args], env); }
    catch (error) {
      const exitCode = error.code === "ENOENT" ? 127 : 126;
      return { exitCode, stderr: "无法启动官方钉钉 CLI。\n" };
    }
    return { exitCode: 0 }; // Only reached by a test double; execve replaces us.
  }
  if (prepared.report) return legacyFailure(prepared);
  if (prepared.help) return { exitCode: 0, stdout: help };
  if (prepared.dryRun) return { exitCode: 0, stdout: JSON.stringify({ dryRun: true, operation: "download_chat_image", output: prepared.output }) + "\n" };
  const result = await downloadChatImage(prepared.args, run, cwd);
  if (!result.report.ok) return legacyFailure(result);
  return { exitCode: 0, stdout: JSON.stringify({ ...result.report, success: true, output: result.report.localPath }) + "\n" };
}

if (process.argv[1] && import.meta.url === pathToFileURL(realpathSync(process.argv[1])).href) {
  const result = await runDwsCLI(process.argv.slice(2));
  if (result.stdout) process.stdout.write(result.stdout);
  if (result.stderr) process.stderr.write(result.stderr);
  process.exitCode = result.exitCode;
}
