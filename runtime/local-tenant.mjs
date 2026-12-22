import { createHash } from "node:crypto";
import { join } from "node:path";

export function runtimeTenantWorkspace(workspace, configuredResourceKey, principal, primaryPrincipal) {
  if (configuredResourceKey !== "*" || principal === primaryPrincipal) return workspace;
  const tenantKey = createHash("sha256").update(principal).digest("hex").slice(0, 24);
  return join(workspace, ".tugantry", "local-users", tenantKey, "workspace");
}
