import assert from "node:assert/strict";
import { access, readFile, readdir } from "node:fs/promises";
import test from "node:test";

async function resolveSkillRoot() {
  const candidates = [
    new URL("../skills/patent-disclosure/", import.meta.url),
    new URL("../../pi/skills/patent-disclosure/", import.meta.url),
  ];
  for (const candidate of candidates) {
    try {
      await access(new URL("SKILL.md", candidate));
      return candidate;
    } catch (error) {
      if (error?.code !== "ENOENT") throw error;
    }
  }
  throw new Error("patent-disclosure Skill is missing from both source and installed Runtime layouts");
}

const skillRoot = await resolveSkillRoot();

test("patent disclosure skill is a lightweight, pinned TuGantry adaptation", async () => {
  const skill = await readFile(new URL("SKILL.md", skillRoot), "utf8");
  const upstream = await readFile(new URL("references/upstream.md", skillRoot), "utf8");
  const entries = await readdir(skillRoot);

  assert.match(skill, /technical disclosures/);
  assert.match(skill, /Office Action/);
  assert.match(skill, /only when the user explicitly requests novelty searching, retrieval, or policy research/);
  assert.match(skill, /Never install dependencies inside the Runtime/);
  assert.match(skill, /office-python/);
  assert.match(upstream, /ecd62fdb45b9792bb5fb2ebe8dc61157e04faab0/);
  assert.match(upstream, /The initial release does not bundle or execute upstream Python\/browser scripts/);
  assert.deepEqual(entries.sort(), ["SKILL.md", "SKILL.zh-CN.md", "references"]);
});

test("patent disclosure references cover the four distinct workflows", async () => {
  for (const name of ["disclosure.md", "reader.md", "office-action.md", "policy-research.md", "LICENSE.upstream"]) {
    const content = await readFile(new URL(`references/${name}`, skillRoot), "utf8");
    assert.ok(content.length > 200, `${name} should contain useful guidance`);
  }
});
