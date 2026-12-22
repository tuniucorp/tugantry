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

test("semantic image library uses the owner-bound credentialless broker and artifacts", async () => {
  const [skill, cli] = await Promise.all([
    readFirst([
      new URL("../skills/image-library/SKILL.md", import.meta.url),
      "/opt/tugantry/pi/skills/image-library/SKILL.md",
    ]),
    readFile(new URL("../image-library-cli.mjs", import.meta.url), "utf8"),
  ]);
  assert.match(skill, /Do not scan directories/u); assert.match(skill, /private object storage/u);
  assert.match(cli, /internal\/v1\/integrations\/image-library\/agent/u); assert.match(cli, /artifacts/u); assert.doesNotMatch(cli, /TOS|ACCESS_KEY|SECRET_KEY/u);
});
