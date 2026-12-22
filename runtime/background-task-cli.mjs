#!/usr/bin/env node
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const argv = process.argv.slice(2);

if (argv.includes("--version") || argv[0] === "version") {
  process.stdout.write("background-task version 1.0.0 (TuGantry Runtime + Backend controlled)\n");
  process.exit(0);
}

if (!argv.length || argv.includes("--help") || argv.includes("-h")) {
  process.stdout.write(
    "Usage: background-task <action> [options]\n" +
    "Actions:\n" +
    "  run          --command CMD [--label NAME] [--timeout SEC] [--notify-after SEC]\n" +
    "  list         [--all]\n" +
    "  status       --id BG_ID [--tail-bytes N]\n" +
    "  send-input   --id BG_ID --input TEXT [--newline]\n" +
    "  kill         --id BG_ID\n" +
    "  schedule     --delay SEC --prompt TEXT [--cancel-on never|any|user_message|background_task:ID]\n" +
    "  cancel-timer --timer-id TIMER_ID\n",
  );
  process.exit(0);
}

const VALID_ACTIONS = new Set(["run", "list", "status", "send-input", "kill", "schedule", "cancel-timer"]);
const action = argv[0];
if (!VALID_ACTIONS.has(action)) {
  fail("unsupported background task operation");
}

const VALUE_OPTIONS = new Map([
  ["--command", "command"],
  ["--label", "label"],
  ["--timeout", "timeoutSeconds"],
  ["--notify-after", "notifyAfterSeconds"],
  ["--id", "id"],
  ["--tail-bytes", "tailBytes"],
  ["--input", "input"],
  ["--delay", "delaySeconds"],
  ["--prompt", "prompt"],
  ["--cancel-on", "cancelOnEvent"],
  ["--timer-id", "timerId"],
]);

const FLAG_OPTIONS = new Map([
  ["--all", "all"],
  ["--newline", "newline"],
]);

const options = parseOptions(argv.slice(1));

if (action === "run" && !options.command) fail("run requires --command");
if (["status", "kill", "send-input"].includes(action) && !options.id) fail(`${action} requires --id`);
if (action === "send-input" && options.input === undefined) fail("send-input requires --input");
if (action === "schedule" && (options.delaySeconds === undefined || !options.prompt)) fail("schedule requires --delay and --prompt");
if (action === "cancel-timer" && !options.timerId) fail("cancel-timer requires --timer-id");

if (action === "send-input" && options.newline) {
  options.input = `${options.input}\n`;
}
delete options.newline;

const brokerURL = process.env.TUGANTRY_BACKGROUND_TASK_BROKER_URL || "http://127.0.0.1:8787/internal/v1/integrations/background-task/agent";
const body = await postBridgeBroker(
  brokerURL,
  { cwd: process.cwd(), action, ...options },
  {
    timeoutMs: 30_000,
    unavailableMessage: "TuGantry background task broker is unavailable",
    failedLabel: "background task",
  },
).catch((err) => fail(err.message));
process.stdout.write(JSON.stringify(body, null, 2) + "\n");

function parseOptions(values) {
  const result = {};
  for (let i = 0; i < values.length; i += 1) {
    const token = values[i];
    if (FLAG_OPTIONS.has(token)) {
      result[FLAG_OPTIONS.get(token)] = true;
      continue;
    }
    const key = VALUE_OPTIONS.get(token);
    if (!key || i + 1 >= values.length) {
      fail("invalid background task option");
    }
    result[key] = values[++i];
  }
  for (const [key, min, max] of [
    ["timeoutSeconds", 10, 3600],
    ["notifyAfterSeconds", 10, 3600],
    ["tailBytes", 256, 65536],
    ["delaySeconds", 30, 86400],
  ]) {
    if (result[key] !== undefined) {
      const numeric = Number(result[key]);
      if (!Number.isInteger(numeric) || numeric < min || numeric > max) {
        fail(`${key} must be an integer between ${min} and ${max}`);
      }
      result[key] = numeric;
    }
  }
  return result;
}

function fail(message) {
  process.stderr.write(message + "\n");
  process.exit(2);
}
