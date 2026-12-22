import test from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";

let validateDreaminaArgs;
try {
  ({ validateDreaminaArgs } = await import("../../workers/dreamina-adapter/policy.mjs"));
} catch (error) {
  if (error?.code !== "ERR_MODULE_NOT_FOUND") throw error;
}

test("Dreamina adapter permits reviewed read and text generation commands", { skip: !validateDreaminaArgs }, () => {
  assert.deepEqual(validateDreaminaArgs(["user_credit"]), { action: "user_credit", paid: false });
  assert.deepEqual(validateDreaminaArgs(["text2image", "--prompt=一只猫", "--ratio=1:1", "--poll=30"]), { action: "text2image", paid: true });
});

test("Dreamina adapter rejects login, local files and download directories", { skip: !validateDreaminaArgs }, () => {
  for (const argv of [["login"], ["image2image", "--images=/workspace/a.png", "--prompt=x"], ["query_result", "--submit_id=abc123", "--download_dir=/workspace"]]) {
    assert.throws(() => validateDreaminaArgs(argv));
  }
});

test("Dreamina output workflow is defined by the Skill instead of the Runtime prompt", async () => {
  const skill = await readFile(new URL("../skills/dreamina-cli/SKILL.md", import.meta.url), "utf8")
    .catch(() => readFile("/opt/tugantry/pi/skills/dreamina-cli/SKILL.md", "utf8"));
  assert.match(skill, /TUGANTRY_DREAMINA_OUTPUT_ROOT/);
  assert.match(skill, /never fall back to saving inside the task worktree/);
});
