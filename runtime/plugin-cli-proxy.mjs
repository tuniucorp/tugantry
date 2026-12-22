#!/usr/bin/env node
import { basename } from "node:path";
import { pathToFileURL } from "node:url";
import { correlationHeaders, proxyTimeoutSignal } from "./structured-log.mjs";
import { parseDeclaredPlugins } from "./plugin-loader.mjs";
import { resolveToolProxyTarget } from "./tool-proxy-client.mjs";

export function resolvePluginInvocation(invokedName, args, plugins = parseDeclaredPlugins()) {
  const cli = basename(invokedName || "");
  const plugin = plugins.find((p) => p.kind !== "skill" && (p.cli === cli || p.id === cli));
  if (!plugin) {
    throw new Error(`unknown TuGantry plugin CLI: ${cli || "(empty)"}`);
  }
  if (!Array.isArray(args) || args.length === 0) {
    throw new Error(`missing arguments for ${plugin.cli}; try --help`);
  }
  if (args.length === 1 && ["--version", "-v"].includes(args[0])) {
    return { kind: "version", plugin };
  }
  if (args.length === 1 && ["--help", "-h"].includes(args[0])) {
    return { kind: "help", plugin };
  }
  if (plugin.allowedSubcommands.length > 0 && !plugin.allowedSubcommands.includes(args[0])) {
    throw new Error(`${plugin.cli}: subcommand '${args[0]}' is not allowlisted`);
  }
  return { kind: "execute", plugin, argv: args };
}

export function resolvePluginEndpoint(pluginId, env = process.env) {
  const keyPrefix = `TUGANTRY_PLUGIN_${pluginId.toUpperCase().replace(/-/g, "_")}`;
  const explicitURL = env[`${keyPrefix}_URL`] || "";
  const backendBase = (env.TUGANTRY_PLUGIN_BACKEND_URL || "").replace(/\/+$/, "");
  const endpoint = explicitURL || (backendBase ? `${backendBase}/${pluginId}/execute` : "");
  const principal = env[`${keyPrefix}_PRINCIPAL`] || env.TUGANTRY_PLUGIN_PRINCIPAL || "";
  const token = env[`${keyPrefix}_TOKEN`] || env.TUGANTRY_PLUGIN_TOKEN || "";
  return { endpoint, principal, token };
}

async function main() {
  const args = process.argv.slice(2);
  let resolved;
  try {
    resolved = resolvePluginInvocation(process.argv[1] || "", args);
  } catch (error) {
    fail(error.message);
  }
  const { kind, plugin } = resolved;
  if (kind === "version") {
    process.stdout.write(`${plugin.cli} plugin version ${plugin.version}\n`);
    return;
  }
  if (kind === "help") {
    const subs = plugin.allowedSubcommands.length ? `<${plugin.allowedSubcommands.join("|")}>` : "<subcommand>";
    process.stdout.write(`Usage: ${plugin.cli} ${subs} [args...]\n${plugin.description}\n`);
    return;
  }
  const { endpoint, principal, token } = resolvePluginEndpoint(plugin.id);
  const target = resolveToolProxyTarget({ url: endpoint, principal, token, tool: `plugin/${plugin.id}`, minTokenLength: 32 });
  if (!target) {
    fail(`TuGantry plugin '${plugin.id}' proxy is not configured`);
  }
  const response = await fetch(target.endpoint, {
    method: "POST",
    signal: proxyTimeoutSignal(120_000),
    headers: {
      ...correlationHeaders(),
      "x-tugantry-cwd": process.cwd(),
      ...target.headers,
      "content-type": "application/json",
    },
    body: JSON.stringify({ argv: resolved.argv }),
  });
  const body = await response.text();
  if (!response.ok) {
    fail(`${plugin.cli} request failed (${response.status}): ${body.slice(0, 300)}`);
  }
  let result;
  try {
    result = JSON.parse(body);
  } catch {
    fail(`${plugin.cli} worker returned invalid JSON`);
  }
  if (result.stdout) process.stdout.write(String(result.stdout));
  if (result.stderr) process.stderr.write(String(result.stderr));
  process.exit(Number.isInteger(result.exitCode) ? result.exitCode : 1);
}

function fail(message, code = 64) {
  process.stderr.write(`${message}\n`);
  process.exit(code);
}

const scriptURL = pathToFileURL(process.argv[1] ?? "").href;
const invokedBase = process.argv[1] ? basename(process.argv[1]) : "";
const plugins = parseDeclaredPlugins();
if (import.meta.url === scriptURL || invokedBase === "plugin-cli-proxy.mjs" || plugins.some((p) => p.cli === invokedBase || p.id === invokedBase)) {
  await main();
}
