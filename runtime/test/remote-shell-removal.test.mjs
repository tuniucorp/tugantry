import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import test from "node:test";

const source = (path) => readFileSync(new URL(path, import.meta.url), "utf8");

test("employee Runtime does not package or expose the retired remote shell capability", () => {
  for (const path of ["../bridge.mjs", "../model-config.mjs", "../skill-catalog.mjs"]) {
    assert.doesNotMatch(source(path), /warpgate-(?:cli|mcp)|skills\/warpgate|\/api\/v1\/task-admin\/warpgate/);
  }
  for (const path of ["../Dockerfile", "../Dockerfile.local"]) {
    const file = new URL(path, import.meta.url);
    if (existsSync(file)) {
      assert.doesNotMatch(readFileSync(file, "utf8"), /warpgate-(?:cli|mcp)|skills\/warpgate/);
    }
  }
  assert.equal(existsSync(new URL("../warpgate-cli.mjs", import.meta.url)), false);
  assert.equal(existsSync(new URL("../warpgate-mcp.mjs", import.meta.url)), false);
  assert.equal(existsSync(new URL("../skills/warpgate/SKILL.md", import.meta.url)), false);
});
