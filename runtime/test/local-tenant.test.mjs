import assert from "node:assert/strict";
import test from "node:test";

import { runtimeTenantWorkspace } from "../local-tenant.mjs";

test("production and the local primary employee keep the mounted workspace root", () => {
  assert.equal(runtimeTenantWorkspace("/workspace", "employee-a", "employee-a", ""), "/workspace");
  assert.equal(runtimeTenantWorkspace("/workspace", "*", "alice-key", "alice-key"), "/workspace");
});

test("secondary local employees receive stable isolated workspace roots", () => {
  const bob = runtimeTenantWorkspace("/workspace", "*", "bob-key", "alice-key");
  assert.match(bob, /^\/workspace\/\.tugantry\/local-users\/[a-f0-9]{24}\/workspace$/);
  assert.equal(runtimeTenantWorkspace("/workspace", "*", "bob-key", "alice-key"), bob);
  assert.notEqual(runtimeTenantWorkspace("/workspace", "*", "carol-key", "alice-key"), bob);
});
