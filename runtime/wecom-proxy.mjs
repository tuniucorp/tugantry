#!/usr/bin/env node
import { requestWeComFileResult } from "./wecom-file-request.mjs";
import { basename } from "node:path";
import { pathToFileURL } from "node:url";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";

export const WECOM_CLI_VERSION = "1.1.0";
const DEFAULT_BROKER_URL = "http://127.0.0.1:8787/internal/v1/integrations/wecom/agent";

export async function main(argv = process.argv.slice(2), env = process.env) {
  if (argv.length === 1 && argv[0] === "--version") return process.stdout.write(`wecom-cli ${WECOM_CLI_VERSION} (TuGantry controlled proxy)\n`);
  if (argv.length === 1 && ["--help", "-h"].includes(argv[0])) return process.stdout.write("TuGantry WeCom proxy. Read: wecom-cli <service> <resource...> <method> [--json '<object>']. Message: wecom-cli message prepare --chat-name NAME --content TEXT. File: wecom-cli file send-self --file FILE [--filename NAME]. Task: wecom-cli task bind-current|unbind-current.\n");
  if (argv[0] === "message" && argv[1] === "prepare") return prepareMessage(argv.slice(2), env);
  if (argv[0] === "file" && ["send-self", "prepare-self"].includes(argv[1])) return sendSelfFile(argv.slice(2), env);
  if (argv[0] === "file") return fail("unsupported TuGantry WeCom file operation");
  const taskAction = parseTaskOperation(argv);
  if (taskAction) return currentTaskBinding(taskAction, env);
  if (argv[0] === "task") return fail("unsupported TuGantry WeCom task operation");
  const endpoint = env.TUGANTRY_WECOM_URL || "";
  const principal = env.TUGANTRY_WECOM_PRINCIPAL || "";
  const token = env.TUGANTRY_WECOM_TOKEN || "";
  const target = resolveToolProxyTarget({ url: endpoint, principal, token, tool: "wecom", minTokenLength: 32, env });
  if (!target) return fail("TuGantry WeCom proxy is not configured");
  const response = await fetch(target.endpoint, {
    method: "POST",
    signal: proxyTimeoutSignal(150_000, env),
    headers: { ...correlationHeaders(), ...target.headers, "content-type": "application/json" },
    body: JSON.stringify({ argv }),
  });
  const body = await response.text();
  if (!response.ok) return fail(`WeCom request failed (${response.status}): ${body.slice(0, 300)}`);
  let result;
  try { result = JSON.parse(body); } catch { return fail("WeCom worker returned invalid JSON"); }
  if (result.stdout) process.stdout.write(String(result.stdout));
  if (result.stderr) process.stderr.write(String(result.stderr));
  process.exitCode = Number.isInteger(result.exitCode) ? result.exitCode : 1;
}
async function prepareMessage(argv, env) {
  const options = parseMessageOptions(argv);
  if (!options.chatName || !options.content) return fail("message prepare requires --chat-name and --content");
  const body = await brokerRequest({ cwd: process.cwd(), action: "prepare", ...options }, env);
  if (body) process.stdout.write(JSON.stringify(body) + "\n");
}
async function sendSelfFile(argv, env) {
  const options = parseFileOptions(argv);
  if (!options.file) return fail("file send-self requires --file");
  const body = await brokerRequest({ cwd: process.cwd(), action: "send-self-file", ...options }, env);
  if (body) process.stdout.write(JSON.stringify(body) + "\n");
}
async function currentTaskBinding(action, env) {
  const body = await brokerRequest({ cwd: process.cwd(), action }, env);
  if (body) process.stdout.write(JSON.stringify(body) + "\n");
}
async function brokerRequest(input, env) {
  const url = env.TUGANTRY_WECOM_BROKER_URL || DEFAULT_BROKER_URL;
  const options = {
    method: "POST", headers: { "content-type": "application/json" },
    body: JSON.stringify(input), signal: AbortSignal.timeout(65_000),
  };
  if (input.action === "send-self-file") {
    try { return await requestWeComFileResult(url, options); }
    catch (error) { fail(error.message); return null; }
  }
  const response = await fetch(url, options).catch(() => null);
  if (!response) { fail("TuGantry WeCom broker is unavailable"); return null; }
  const body = await response.json().catch(() => ({}));
  if (!response.ok) { fail(typeof body.error === "string" ? body.error : `WeCom request failed (${response.status})`); return null; }
  return body;
}
export function parseMessageOptions(argv) {
  const result = {};
  for (let index = 0; index < argv.length; index += 1) {
    const key = { "--chat-name": "chatName", "--content": "content" }[argv[index]];
    if (!key || index + 1 >= argv.length) return {};
    result[key] = argv[++index];
  }
  return result;
}
export function parseFileOptions(argv) {
  const result = {};
  for (let index = 0; index < argv.length; index += 1) {
    const key = { "--file": "file", "--filename": "fileName" }[argv[index]];
    if (!key || index + 1 >= argv.length || result[key]) return {};
    result[key] = argv[++index];
  }
  return result;
}
export function parseTaskOperation(argv) {
  if (argv.length !== 2 || argv[0] !== "task") return "";
  return { "bind-current": "bind", "unbind-current": "unbind" }[argv[1]] || "";
}
function fail(message) { process.stderr.write(message + "\n"); process.exitCode = 64; }
const invokedName = process.argv[1] ? basename(process.argv[1]) : "";
if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href || ["wecom-cli", "wecom-proxy.mjs"].includes(invokedName)) await main();
