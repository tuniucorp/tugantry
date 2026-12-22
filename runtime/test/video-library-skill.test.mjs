import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

async function readFirst(paths) {
  for (const path of paths) {
    try {
      return await readFile(path, "utf8");
    } catch (error) {
      if (error?.code !== "ENOENT") throw error;
    }
  }
  throw new Error(`none of the expected files exist: ${paths.join(", ")}`);
}

test("semantic video library skill uses the owner-bound credentialless broker", async () => {
  const [skill, cli] = await Promise.all([
    readFirst([
      new URL("../skills/video-library/SKILL.md", import.meta.url),
      "/opt/tugantry/pi/skills/video-library/SKILL.md",
    ]),
    readFile(new URL("../video-library-cli.mjs", import.meta.url), "utf8"),
  ]);
  assert.match(skill, /Do not search for `TUGANTRY_TASK_ID`/u);
  assert.match(skill, /explicitly asks to import/u);
  assert.match(skill, /current project root or current task worktree/u);
  assert.match(skill, /`contentPath` is the only durable playback reference/u);
  assert.match(skill, /Never cite or reconstruct the original project\/PVC import path/u);
  assert.match(cli, /internal\/v1\/integrations\/video-library\/agent/u);
  assert.match(cli, /import.*--file/u);
  assert.doesNotMatch(cli, /ACCESS_KEY|SECRET_KEY|VOLC|ARK_API/u);
});

test("runtime images install semantic media library skills", async (t) => {
  for (const file of ["../Dockerfile", "../Dockerfile.local"]) {
    let source;
    try {
      source = await readFile(new URL(file, import.meta.url), "utf8");
    } catch (error) {
      if (error?.code === "ENOENT") {
        t.skip("Dockerfile source is intentionally absent from the employee Runtime image");
        return;
      }
      throw error;
    }
    assert.match(source, /skills\/minimax-h3\/SKILL\.md/u);
    assert.match(source, /skills\/video-library\/SKILL\.md/u);
    assert.match(source, /skills\/image-library\/SKILL\.md/u);
    assert.match(source, /\/usr\/local\/bin\/video-library/u);
    assert.match(source, /\/usr\/local\/bin\/image-library/u);
    assert.match(source, /video-library-import\.mjs/u);
    assert.match(source, /image-library-import\.mjs/u);
  }
});
