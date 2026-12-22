import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("Skills cards display catalog versions and their owner", async () => {
  const [page, css] = await Promise.all([
    readFile(new URL("./page.tsx", import.meta.url), "utf8"),
    readFile(new URL("./globals.css", import.meta.url), "utf8"),
  ]);

  assert.match(page, /skill\.version/u);
  assert.match(page, /Skill 自身版本/u);
  assert.match(page, /\$\{brand\.name\} 管理/u);
  assert.match(css, /\.skill-version\s*\{/u);
});
