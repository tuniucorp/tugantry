import assert from "node:assert/strict";
import test from "node:test";

import { shouldReloadForFrontendVersion } from "./frontend-version.mjs";

const oldVersion = "1".repeat(40);
const newVersion = "2".repeat(40);

test("reloads a restored page when the deployed frontend version changed", () => {
  assert.equal(shouldReloadForFrontendVersion(oldVersion, newVersion), true);
});

test("keeps the page when versions match or cannot be trusted", () => {
  assert.equal(shouldReloadForFrontendVersion(newVersion, newVersion), false);
  assert.equal(shouldReloadForFrontendVersion("development", newVersion), false);
  assert.equal(shouldReloadForFrontendVersion(oldVersion, undefined), false);
  assert.equal(shouldReloadForFrontendVersion(oldVersion, "not-a-version"), false);
});
