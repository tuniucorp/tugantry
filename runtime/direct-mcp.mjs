#!/usr/bin/env node
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

export function directMCPEnvironment(source = process.env) {
  const env = { ...source };
  const tokenFile = env.TUGANTRY_MCP_TOKEN_FILE;
  if (tokenFile) {
    delete env.MCP_TOKEN;
    try {
      const token = readFileSync(tokenFile, "utf8");
      if (token.length >= 8 && token.length <= 4096 && token.trim() === token && !/[\r\n\0]/u.test(token)) env.MCP_TOKEN = token;
    } catch {}
  }
  for (const name of ["HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"]) delete env[name];
  if (env.TUGANTRY_MCP_NO_PROXY) {
    env.NO_PROXY = env.TUGANTRY_MCP_NO_PROXY;
    env.no_proxy = env.NO_PROXY;
  }
  return env;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const result = spawnSync("/opt/tugantry/mcp-cli/bin/mcp", process.argv.slice(2), { env: directMCPEnvironment(), stdio: "inherit" });
  if (result.error) {
    process.stderr.write(`mcp failed: ${result.error.message}\n`);
    process.exit(1);
  }
  process.exit(result.status ?? 1);
}
