#!/usr/bin/env node
import { basename } from "node:path";
import { pathToFileURL } from "node:url";
import { postBridgeBroker } from "./tool-proxy-client.mjs";

export const DINGTALK_TASK_CLI_VERSION = "1.0.0";
const DEFAULT_BROKER_URL = "http://127.0.0.1:8787/internal/v1/integrations/dingtalk/agent";

export async function main(argv = process.argv.slice(2), env = process.env) {
  if (argv.length === 1 && argv[0] === "--version") return process.stdout.write(`dingtalk-task ${DINGTALK_TASK_CLI_VERSION} (TuGantry controlled proxy)\n`);
  if (argv.length === 1 && ["--help", "-h"].includes(argv[0])) return process.stdout.write("TuGantry DingTalk task binding proxy. Usage: dingtalk-task bind-current|unbind-current\n");
  const action = parseTaskOperation(argv);
  if (!action) return fail("unsupported TuGantry DingTalk task operation");
  let body;
  try {
    body = await postBridgeBroker(
      env.TUGANTRY_DINGTALK_TASK_BROKER_URL || DEFAULT_BROKER_URL,
      { cwd: process.cwd(), action },
      { unavailableMessage: "TuGantry DingTalk task broker is unavailable", failedLabel: "DingTalk task" },
    );
  } catch (error) {
    return fail(error.message);
  }
  process.stdout.write(JSON.stringify(body) + "\n");
}

export function parseTaskOperation(argv) {
  if (argv.length !== 1) return "";
  return { "bind-current": "bind", "unbind-current": "unbind" }[argv[0]] || "";
}

function fail(message) { process.stderr.write(message + "\n"); process.exitCode = 64; }
const invokedName = process.argv[1] ? basename(process.argv[1]) : "";
if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href || ["dingtalk-task", "dingtalk-task-cli.mjs"].includes(invokedName)) await main();
