#!/usr/bin/env node
import { postBridgeBroker } from "./tool-proxy-client.mjs";

const argv = process.argv.slice(2);

if (argv.includes("--version") || argv[0] === "version") {
  process.stdout.write("readonly-subagent version 1.0.0 (TuGantry Runtime controlled)\n");
  process.exit(0);
}

if (!argv.length || argv.includes("--help") || argv.includes("-h")) {
  process.stdout.write(
    "Usage: readonly-subagent <action> [options]\n" +
    "Actions:\n" +
    "  run     --prompt TEXT [--role explore|review] [--scope DIR] [--max-steps N] [--timeout SEC] [--background]\n" +
    "  list\n" +
    "  status  --id SUB_ID\n" +
    "  cancel  --id SUB_ID\n",
  );
  process.exit(0);
}

const VALID_ACTIONS = new Set(["run", "list", "status", "cancel"]);
const action = argv[0];
if (!VALID_ACTIONS.has(action)) {
  fail("unsupported readonly subagent operation");
}

const VALUE_OPTIONS = new Map([
  ["--prompt", "prompt"],
  ["--role", "role"],
  ["--scope", "scope"],
  ["--max-steps", "maxSteps"],
  ["--timeout", "timeoutSeconds"],
  ["--id", "id"],
]);

const FLAG_OPTIONS = new Map([
  ["--background", "background"],
]);

const options = parseOptions(argv.slice(1));

if (action === "run" && !options.prompt) fail("run requires --prompt");
if (["status", "cancel"].includes(action) && !options.id) fail(`${action} requires --id`);
if (options.role !== undefined && !["explore", "review"].includes(options.role)) {
  fail("--role must be explore or review");
}

const httpTimeoutMs = action === "run" && !options.background
  ? ((options.timeoutSeconds ?? 90) * 1000 + 15_000)
  : 30_000;

const brokerURL = process.env.TUGANTRY_READONLY_SUBAGENT_BROKER_URL
  || "http://127.0.0.1:8787/internal/v1/integrations/readonly-subagent/agent";

const body = await postBridgeBroker(
  brokerURL,
  { cwd: process.cwd(), action, ...options },
  {
    timeoutMs: httpTimeoutMs,
    unavailableMessage: "TuGantry readonly subagent broker is unavailable",
    failedLabel: "readonly subagent",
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
      fail("invalid readonly subagent option");
    }
    result[key] = values[++i];
  }
  for (const [key, min, max] of [
    ["maxSteps", 2, 14],
    ["timeoutSeconds", 10, 300],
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
