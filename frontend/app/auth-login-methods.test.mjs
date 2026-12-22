import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const page = readFileSync(new URL("./page.tsx", import.meta.url), "utf8");

test("settings expose only the standard Keycloak login path", () => {
  assert.doesNotMatch(page, /\/api\/v1\/auth\/passkey/);
  assert.doesNotMatch(page, /绑定 Passkey|Touch ID \/ Face ID 登录/);
});
