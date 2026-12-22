import assert from "node:assert/strict";
import test from "node:test";
import { readFile } from "node:fs/promises";

const skillURL = new URL("../skills/bind-dingtalk-group/SKILL.md", import.meta.url);
const installedSkillPath = "/opt/tugantry/pi/skills/bind-dingtalk-group/SKILL.md";

async function readSkill() {
  try {
    return await readFile(skillURL, "utf8");
  } catch (error) {
    if (error?.code !== "ENOENT") throw error;
    return readFile(installedSkillPath, "utf8");
  }
}

test("DingTalk binding skill adds and removes the exact TuGantry robot", async () => {
  const skill = await readSkill();
  assert.match(skill, /dingtalk-task bind-current/);
  assert.match(skill, /dingtalk-task unbind-current/);
  assert.match(skill, /dws chat bot search --name "TuGantry"/);
  assert.match(skill, /dws chat group bots --group/);
  assert.match(skill, /dws chat group members add-bot/);
  assert.match(skill, /dws chat group members remove-bot/);
  assert.match(skill, /finalize_current_task_dingtalk_group_binding/);
  assert.match(skill, /exact matching.*`robotCode`/);
  assert.match(skill, /openBotId/);
});

test("DingTalk personal binding is runtime-neutral while group binding remains tool-gated", async () => {
  const skill = await readSkill();
  assert.match(skill, /without explicitly mentioning a group chat/);
  assert.match(skill, /without entering the pending confirmation flow/);
  assert.match(skill, /never ask for "confirmation" again/);
  assert.match(skill, /Backend.*task ownership.*audit logging/);
  assert.match(skill, /The current agent does not support DingTalk group binding/);
  assert.match(skill, /never falsely report personal 1-on-1 binding as unavailable/);
});

test("DingTalk binding confirms the robot before finalizing Backend routing", async () => {
  const skill = await readSkill();
  const binding = skill.slice(skill.indexOf("## Bind Group"), skill.indexOf("## Rebind Group"));
  assert.ok(
    binding.indexOf("dws chat group members add-bot") <
      binding.indexOf("finalize_current_task_dingtalk_group_binding"),
  );
  assert.match(skill, /robotConfirmedInGroup.*`true`/);
  assert.match(skill, /dingtalk_bot_not_configured/);
  assert.match(skill, /finalization request.*must not automatically retry with the same parameters/);
  assert.match(skill, /never answer early based on prior messages or existing Backend bindings/);
});

test("DingTalk unbinding stops Backend routing before removing the robot", async () => {
  const skill = await readSkill();
  const unbind = skill.slice(skill.indexOf("## Unbind Group"));
  assert.ok(
    unbind.indexOf("unbind_current_task_from_dingtalk_group") <
      unbind.indexOf("dws chat group members remove-bot"),
  );
  assert.match(unbind, /If removal fails, never restore the Backend binding/);
});
