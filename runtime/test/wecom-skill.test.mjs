import assert from "node:assert/strict";
import test from "node:test";
import { readFile } from "node:fs/promises";

async function readWeComSkill() {
  try {
    return await readFile(new URL("../skills/wecom-cli/SKILL.md", import.meta.url), "utf8");
  } catch (error) {
    if (error?.code !== "ENOENT") {
      throw error;
    }
    return readFile("/opt/tugantry/pi/skills/wecom-cli/SKILL.md", "utf8");
  }
}

test("WeCom personal task binding executes directly while Backend keeps authorization", async () => {
  const skill = await readWeComSkill();
  assert.match(skill, /wecom-cli task bind-current/);
  assert.match(skill, /without asking for confirmation again/);
  assert.match(skill, /Backend.*task ownership.*audit logging/);
});

test("WeCom self file delivery sends directly after an explicit user request", async () => {
	const skill = await readWeComSkill();
	const fileSection = skill.split("## Send a Task File to Yourself")[1].split("## Security Boundaries")[0];
	assert.doesNotMatch(skill, /project-files publish/);
	assert.match(fileSection, /wecom-cli file send-self --file/);
	assert.match(fileSection, /same authenticated/);
	assert.match(fileSection, /AIBot WebSocket/);
	assert.match(fileSection, /wecom_command_not_enabled.*expected policy/);
	assert.match(fileSection, /your own WeCom/);
	assert.match(fileSection, /without asking for confirmation again/);
	assert.doesNotMatch(fileSection, /confirmationKey|tugantry-confirm/u);
	assert.match(fileSection, /must actually execute a new `wecom-cli file send-self`/);
	assert.match(fileSection, /never claim.*re-sent, sent, or executed/);
});
