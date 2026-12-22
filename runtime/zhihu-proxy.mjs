#!/usr/bin/env node
import { basename } from "node:path";
import { pathToFileURL } from "node:url";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";
import { validateZhihuArgs, ZHIHU_PROXY_VERSION } from "./zhihu-policy.mjs";

async function main() {
  const args = process.argv.slice(2);
  let policy;
  try { policy = validateZhihuArgs(args); } catch (error) { fail(error.message); }
  if (args[0] === "--version") return process.stdout.write(`zhihu proxy version ${ZHIHU_PROXY_VERSION}\n`);
  if (["--help", "-h"].includes(args[0])) {
    return process.stdout.write("Usage: zhihu call <search-zhihu|search-global|hot|answer> '<json-arguments>'\n");
  }
  if (policy.kind !== "read") fail("zhihu command is not enabled by TuGantry");
  const endpoint = process.env.TUGANTRY_ZHIHU_URL || "";
  const principal = process.env.TUGANTRY_ZHIHU_PRINCIPAL || "";
  const token = process.env.TUGANTRY_ZHIHU_TOKEN || "";
  const target = resolveToolProxyTarget({ url: endpoint, principal, token, tool: "zhihu", minTokenLength: 32 });
  if (!target) fail("TuGantry zhihu proxy is not configured");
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
    if (parsedError === "zhihu_not_authorized") fail("zhihu_not_authorized: 知乎尚未配置 Access Secret，请前往 Skills → 知乎授权配置中添加管理员默认密钥或个人密钥。");
    fail(`zhihu request failed (${response.status}): ${body.slice(0, 300)}`);
  }
  let result;
  try { result = JSON.parse(body); } catch { fail("zhihu backend returned invalid JSON"); }
  if (result.stdout) process.stdout.write(String(result.stdout));
  if (result.stderr) process.stderr.write(String(result.stderr));
  process.exit(Number.isInteger(result.exitCode) ? result.exitCode : 1);
}
function fail(message, code = 64) { process.stderr.write(`${message}\n`); process.exit(code); }
const invokedName = process.argv[1] ? basename(process.argv[1]) : "";
if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href || ["zhihu", "zhihu-proxy.mjs"].includes(invokedName)) await main();
