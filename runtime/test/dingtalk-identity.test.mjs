import assert from "node:assert/strict";
import test from "node:test";

import { resolveDingTalkStaffEmail } from "../dingtalk-identity.mjs";

test("resolves the roster email with a fixed DWS invocation", async () => {
  let invocation;
  const email = await resolveDingTalkStaffEmail("012932135720154911", async (...args) => {
    invocation = args;
    return {
      stdout: JSON.stringify({
        success: true,
        result: { fields: [{ fieldCode: "邮箱", fieldName: "邮箱", value: "tester@example.com" }] },
      }),
    };
  });
  assert.equal(email, "tester@example.com");
  assert.deepEqual(invocation[1], [
    "contact", "user", "profile", "get", "--staff-id", "012932135720154911", "--fields", "邮箱", "--format", "json",
  ]);
});

test("rejects invalid staff ids and missing email values", async () => {
  await assert.rejects(() => resolveDingTalkStaffEmail("../staff", async () => ({ stdout: "{}" })), /invalid_dingtalk_staff_id/);
  await assert.rejects(
    () => resolveDingTalkStaffEmail("staff-1", async () => ({
      stdout: JSON.stringify({ success: true, result: { fields: [{ fieldCode: "邮箱", value: "" }] } }),
    })),
    /dingtalk_staff_email_unavailable/,
  );
});
