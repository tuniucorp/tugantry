import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

test("Mermaid skill documents the inline contract and security boundary", async () => {
  const skill = await readFile(new URL("../skills/mermaid-diagrams/SKILL.md", import.meta.url), "utf8")
    .catch((error) => {
      if (error?.code !== "ENOENT") throw error;
      return readFile("/opt/tugantry/pi/skills/mermaid-diagrams/SKILL.md", "utf8");
    });
  assert.match(skill, /fenced `mermaid` block/);
  assert.match(skill, /flowchart/);
  assert.match(skill, /sequenceDiagram/);
  assert.match(skill, /Do not include Mermaid frontmatter/);
  assert.match(skill, /Do not emit Mermaid inside Thinking or tool output/);
});

test("Pi and Codex Runtime images verify the Mermaid skill", async (t) => {
  for (const dockerfile of ["../Dockerfile", "../Dockerfile.local"]) {
    let body;
    try {
      body = await readFile(new URL(dockerfile, import.meta.url), "utf8");
    } catch (error) {
      if (error?.code === "ENOENT") {
        await readFile("/opt/tugantry/pi/skills/mermaid-diagrams/SKILL.md", "utf8");
        t.skip("Dockerfile source is intentionally absent from the employee Runtime image");
        return;
      }
      throw error;
    }
    assert.match(body, /skills\/mermaid-diagrams\/SKILL\.md/);
    assert.match(body, /skills\/mermaid-diagrams/);
  }
});
