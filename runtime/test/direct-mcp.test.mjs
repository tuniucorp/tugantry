import assert from "node:assert/strict";
import test from "node:test";
import { mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { directMCPEnvironment } from "../direct-mcp.mjs";

test("direct mcp clears proxies while retaining the injected token and configurable NO_PROXY", () => {
  const env = directMCPEnvironment({ HTTP_PROXY: "http://proxy", https_proxy: "http://proxy", MCP_TOKEN: "owner-token", TUGANTRY_MCP_NO_PROXY: "mcp.example,.example" });
  assert.equal(env.HTTP_PROXY, undefined); assert.equal(env.https_proxy, undefined);
  assert.equal(env.MCP_TOKEN, "owner-token");
  assert.equal(env.NO_PROXY, "mcp.example,.example"); assert.equal(env.no_proxy, env.NO_PROXY);
});

test("direct mcp reads the latest local employee token from a mounted file", () => {
  const dir = mkdtempSync(join(tmpdir(), "tugantry-mcp-"));
  const tokenFile = join(dir, "token");
  writeFileSync(tokenFile, "employee-token", { mode: 0o600 });
  const env = directMCPEnvironment({ TUGANTRY_MCP_TOKEN_FILE: tokenFile, MCP_TOKEN: "stale-token" });
  assert.equal(env.MCP_TOKEN, "employee-token");
});
