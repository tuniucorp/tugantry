import assert from "node:assert/strict";
import test from "node:test";

import { QICHACHA_CLI_VERSION, qichachaTools, validateQichachaArgs } from "../qichacha-policy.mjs";

test("qichacha proxy exposes only the reviewed read-only catalog", () => {
  assert.equal(QICHACHA_CLI_VERSION, "1.0.10");
  assert.equal(qichachaTools.get("company").has("get_company_registration_info"), true);
  assert.equal(qichachaTools.get("tender").has("search_tenders"), true);
  assert.equal(qichachaTools.has("history"), false);
  assert.equal(qichachaTools.has("document"), false);
  assert.deepEqual(validateQichachaArgs(["company", "get_company_registration_info", "某公司", "--json"]), { kind: "read", service: "company", tool: "get_company_registration_info" });
  assert.throws(() => validateQichachaArgs(["company", "unreviewed_tool", "某公司", "--json"]), /allowlist/);
  assert.throws(() => validateQichachaArgs(["company", "get_company_registration_info", "某公司"]), /JSON/);
  assert.throws(() => validateQichachaArgs(["company", "get_company_registration_info", "某公司", "--authorization=stolen", "--json"]), /credential/);
});
