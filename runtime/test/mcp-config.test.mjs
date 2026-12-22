import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
test("MCP config contains a clean default profile without prebound internal servers", async () => {
  let raw;
  try {
    raw = await readFile(new URL("../mcp-config.json", import.meta.url), "utf8");
  } catch (error) {
    if (error?.code !== "ENOENT") throw error;
    raw = await readFile("/opt/tugantry/mcp-cli/config.json", "utf8");
  }
  const config = JSON.parse(raw);
  const configured = Object.keys(config.profiles.tugantry.servers).sort();
  assert.deepEqual(configured, []);
});
