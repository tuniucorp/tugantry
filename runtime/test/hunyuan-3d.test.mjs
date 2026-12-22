import test from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";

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

test("Hunyuan 3D skill uses the controlled broker and durable artifact path", async () => {
  const [skill, cli] = await Promise.all([
    readFirst([
      new URL("../skills/hunyuan-3d/SKILL.md", import.meta.url),
      "/opt/tugantry/pi/skills/hunyuan-3d/SKILL.md",
    ]),
    readFile(new URL("../hunyuan-3d-cli.mjs", import.meta.url), "utf8"),
  ]);
  assert.match(skill, /plain chat reply.*ask the user directly whether to proceed/);
  assert.match(skill, /next message/);
  assert.match(skill, /tugantry-confirm confirm/);
  assert.match(skill, /24 hours/);
  assert.match(cli, /internal\/v1\/integrations\/hunyuan-3d\/agent/);
  assert.match(cli, /generated\/hunyuan-3d/);
  assert.match(skill, /OBJ \(ZIP\), GLB, and preview image/);
  assert.match(cli, /file\.previewImageUrl/);
  assert.match(cli, /kind:"image"/);
  assert.doesNotMatch(cli, /TENCENTCLOUD_SECRET/);
});

test("Hunyuan 3D backend client uses the reviewed Tencent API contract", async (context) => {
  let clientSource;
  try {
    clientSource = await readFile(new URL("../../backend/internal/integrations/hunyuan3d/client.go", import.meta.url), "utf8");
  } catch (error) {
    if (error?.code === "ENOENT") {
      context.skip("backend source is not packaged in employee Runtime images");
      return;
    }
    throw error;
  }
  assert.match(clientSource, /https:\/\/api\.ai3d\.cloud\.tencent\.com/);
  assert.match(clientSource, /\/v1\/ai3d\/submit/);
  assert.match(clientSource, /\/v1\/ai3d\/query/);
  assert.match(clientSource, /req\.Header\.Set\("Authorization", apiKey\)/);
  assert.doesNotMatch(clientSource, /TC3-HMAC-SHA256|TENCENTCLOUD_SECRET/);
});
