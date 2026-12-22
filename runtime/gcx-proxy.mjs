#!/usr/bin/env node
import { basename } from "node:path";
import { pathToFileURL } from "node:url";
import { GCX_CLI_VERSION, validateGcxArgs } from "./gcx-policy.mjs";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";

async function main() {
  const args = process.argv.slice(2);
  if (args.length === 0) {
    process.stdout.write("TuGantry Grafana GCX proxy. Use: gcx <command> [options].\n");
    process.exit(0);
  }
  let policy;
  try {
    policy = validateGcxArgs(args);
  } catch (error) {
    fail(error.message);
  }
  if (policy.kind === "local") {
    if (args[0] === "--version" || args[0] === "version") {
      process.stdout.write(`gcx version ${GCX_CLI_VERSION} (TuGantry worker proxy)\n`);
    } else {
      process.stdout.write("TuGantry Grafana GCX proxy. Use: gcx <command> [options].\n");
    }
    process.exit(0);
  }

  const target = resolveToolProxyTarget({
    url: process.env.TUGANTRY_GCX_URL || "",
    principal: process.env.TUGANTRY_GCX_PRINCIPAL || "",
    token: process.env.TUGANTRY_GCX_TOKEN || "",
    tool: "gcx",
    minTokenLength: 32,
  });
  if (!target) fail("TuGantry gcx proxy is not configured");

  const response = await fetch(target.endpoint, {
    method: "POST",
    signal: proxyTimeoutSignal(300_000),
    headers: { ...correlationHeaders(), ...target.headers, "content-type": "application/json" },
    body: JSON.stringify({ argv: args }),
  });
  const body = await response.text();
  if (!response.ok) {
    let parsedError = "";
    try {
      parsedError = JSON.parse(body)?.error || "";
    } catch {}
    if (parsedError === "grafana_not_authorized") {
      fail("grafana_not_authorized: Grafana URL or Service Account Token is not configured. Configure Admin default or personal credentials under Skills -> Grafana (gcx) -> Authorization (Skills -> Grafana 监控查询 -> 授权配置).");
    }
    if (parsedError === "gcx_unavailable") {
      fail("gcx_unavailable: gcx-worker is not configured on Backend (set GCX_WORKER_URL and GCX_WORKER_TOKEN, e.g. via deploy/k8s/workers/).");
    }
    fail(`gcx request failed (${response.status}): ${body.slice(0, 500)}`);
  }

  let result;
  try {
    result = JSON.parse(body);
  } catch {
    fail("gcx worker returned invalid JSON");
  }
  if (result.stdout) process.stdout.write(String(result.stdout));
  if (result.stderr) process.stderr.write(String(result.stderr));
  process.exit(Number.isInteger(result.exitCode) ? result.exitCode : 1);
}

function fail(message, code = 64) {
  process.stderr.write(`${message}\n`);
  process.exit(code);
}

const invokedName = process.argv[1] ? basename(process.argv[1]) : "";
if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href || ["gcx", "gcx-proxy.mjs"].includes(invokedName)) {
  await main();
}
