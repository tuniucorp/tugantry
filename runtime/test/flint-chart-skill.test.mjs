import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("Flint Chart consumes platform task identity without prompt-specific arguments", async () => {
  const skill = await readFile(new URL("../skills/flint-chart/SKILL.md", import.meta.url), "utf8")
    .catch(() => readFile("/opt/tugantry/pi/skills/flint-chart/SKILL.md", "utf8"));
  assert.match(skill, /Pi and Codex both inject `TUGANTRY_TASK_ID`/);
  assert.match(skill, /do not add `--task-id`/);
  assert.doesNotMatch(skill, /runtime instruction supplies/);
});
