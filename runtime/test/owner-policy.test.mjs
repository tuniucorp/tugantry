import assert from "node:assert/strict";
import test from "node:test";

import { ownerCommandViolation } from "../owner-policy.mjs";

test("owner shell reserves DWS credential mutations for the authorization API", () => {
  for (const command of [
    "dws auth login",
    "dws auth exchange",
    "dws --format json --yes auth login --device",
    "env LANG=zh_CN.UTF-8 /usr/local/bin/dws auth export --base64",
    "dws auth logout && echo done",
    "dws auth import --input bundle --base64",
    "dws auth migrate-keychain --to file-dek",
  ]) {
    assert.equal(ownerCommandViolation(command), "dingtalk_auth_managed_by_tugantry", command);
  }
});

test("owner shell keeps normal DWS work and safe auth status available", () => {
  for (const command of [
    "dws auth status --format json",
    "dws chat search --query TuGantry测试2 --format json",
    "dws chat group members --id cid-test --format json",
    "rg 'dws auth login' docs",
    "echo dws auth login",
  ]) {
    assert.equal(ownerCommandViolation(command), "", command);
  }
});
