import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("account help button overrides global button padding and stays circular", async () => {
  const css = await readFile(new URL("./globals.css", import.meta.url), "utf8");
  const rule = css.match(/\.help-circle\s*\{([^}]+)\}/u)?.[1] || "";
  assert.match(rule, /box-sizing:\s*border-box/u);
  assert.match(rule, /flex:\s*0 0 24px/u);
  assert.match(rule, /width:\s*24px/u);
  assert.match(rule, /height:\s*24px/u);
  assert.match(rule, /padding:\s*0/u);
  assert.match(rule, /border-radius:\s*999px/u);
});
