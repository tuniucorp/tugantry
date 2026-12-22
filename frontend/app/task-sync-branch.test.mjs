import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const pageSource = readFileSync(new URL("./page.tsx", import.meta.url), "utf8");

test("task push and pull resolve the configured project branch", () => {
  const start = pageSource.indexOf("async function syncTask");
  const end = pageSource.indexOf("async function openProjectFiles", start);
  assert.notEqual(start, -1);
  assert.notEqual(end, -1);

  const syncTaskSource = pageSource.slice(start, end);
  assert.equal(syncTaskSource.match(/git config --get tugantry\.projectBranch/g)?.length, 2);
  assert.equal(syncTaskSource.match(/只有该配置缺失的旧项目才使用 main/g)?.length, 2);
  assert.doesNotMatch(syncTaskSource, /项目 main/);
});
