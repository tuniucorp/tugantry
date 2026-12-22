#!/usr/bin/env node
import { basename } from "node:path";
import { pathToFileURL } from "node:url";
import { validateQichachaArgs, QICHACHA_CLI_VERSION } from "./qichacha-policy.mjs";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";

async function main() {
  const args = process.argv.slice(2);
  let policy;
  try { policy = validateQichachaArgs(args); } catch (error) { fail(error.message); }
  if (args[0] === "--version") return process.stdout.write(`qichacha proxy version ${QICHACHA_CLI_VERSION}\n`);
  if (["--help", "-h"].includes(args[0])) {
    return process.stdout.write("Usage: qichacha <service> <reviewed-tool> [arguments...] --json\n");
  }
  if (policy.kind !== "read") fail("qichacha command is not enabled by TuGantry");

  const endpoint = process.env.TUGANTRY_QICHACHA_URL || "";
  const principal = process.env.TUGANTRY_QICHACHA_PRINCIPAL || "";
  const token = process.env.TUGANTRY_QICHACHA_TOKEN || "";
  const target = resolveToolProxyTarget({ url: endpoint, principal, token, tool: "qichacha", minTokenLength: 32 });
  if (!target) fail("TuGantry qichacha proxy is not configured");
  const response = await fetch(target.endpoint, {
    method: "POST",
    signal: proxyTimeoutSignal(150_000),
    headers: { ...correlationHeaders(), ...target.headers, "content-type": "application/json" },
    body: JSON.stringify({ argv: args }),
  });
  const body = await response.text();
  if (!response.ok) {
    let parsedError = "";
    try { parsedError = JSON.parse(body)?.error || ""; } catch {}
    if (parsedError === "qichacha_not_authorized") fail("qichacha_not_authorized: 企查查尚未配置 API Key，请前往 Skills → 企查查授权配置中添加管理员默认 Key 或个人 Key。");
    fail(`qichacha request failed (${response.status}): ${body.slice(0, 500)}`);
  }
  let result;
  try { result = JSON.parse(body); } catch { fail("qichacha worker returned invalid JSON"); }
  if (result.stdout) process.stdout.write(String(result.stdout));
  if (result.stderr) process.stderr.write(String(result.stderr));
  process.exit(Number.isInteger(result.exitCode) ? result.exitCode : 1);
}

function fail(message, code = 64) {
  process.stderr.write(message + "\n");
  process.exit(code);
}

const invokedName = process.argv[1] ? basename(process.argv[1]) : "";
if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href || ["qichacha", "qichacha-proxy.mjs"].includes(invokedName)) await main();
