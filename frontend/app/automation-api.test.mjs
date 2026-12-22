import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";

const page = fs.readFileSync(new URL("./page.tsx", import.meta.url), "utf8");
const css = fs.readFileSync(new URL("./globals.css", import.meta.url), "utf8");

test("settings manages personal automation tokens without persisting the secret", () => {
  assert.match(page, /\/api\/v1\/settings\/automation-tokens/);
  assert.match(page, /个人自动化 Token/);
  assert.match(page, /Token 只显示这一次/);
  assert.match(page, /navigator\.clipboard\.writeText\(automationTokenSecret\)/);
  assert.doesNotMatch(page, /localStorage\.setItem\([^\n]*automationToken/i);
});

test("automation token settings card uses the full settings panel width", () => {
  assert.match(css, /\.settings-provider-card, \.automation-token-card \{ width: 100%; max-width: none; margin: 0;/);
});
