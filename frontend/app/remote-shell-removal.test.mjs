import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const pageSource = readFileSync(new URL("./page.tsx", import.meta.url), "utf8");

test("settings does not expose SSH private key or remote shell controls", () => {
  assert.doesNotMatch(pageSource, /settings\/warpgate|Warpgate 私钥|SSH 私钥/);
});
