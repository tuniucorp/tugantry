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

test("MiniMax H3 skill uses the credentialless broker and conversational confirmation", async () => {
  const [skill, cli] = await Promise.all([
    readFirst([
      new URL("../skills/minimax-h3/SKILL.md", import.meta.url),
      "/opt/tugantry/pi/skills/minimax-h3/SKILL.md",
    ]),
    readFile(new URL("../minimax-cli.mjs", import.meta.url), "utf8"),
  ]);
  assert.match(skill, /reply in plain chat.*ask whether to proceed/);
  assert.match(skill, /next message/);
  assert.match(skill, /tugantry-confirm confirm/);
  assert.match(skill, /never invoke `video generate` again/);
  assert.match(skill, /\/api\/v1\/files\/files\/<projectId>\/generated\/minimax/);
  assert.match(skill, /never output `\/workspace\/\.\.\.`/);
  assert.match(skill, /never submit confidential, sensitive, or restricted internal data/);
  assert.match(skill, /image-01`: `0\.025 CNY \/ image/);
  assert.match(skill, /2K: `0\.80 CNY \/ second/);
  assert.match(skill, /768P: `0\.50 CNY \/ second/);
  assert.match(skill, /total_tokens.*cannot be used to compute billing cost/);
  assert.match(skill, /final MiniMax invoice governs/);
  assert.match(skill, /minimax image retrieve --operation-id/);
  assert.match(cli, /internal\/v1\/integrations\/minimax\/agent/);
  assert.match(cli, /minimaxVideoBrowserPath\(body\.projectId, body\.operationId, filename\)/);
  assert.doesNotMatch(cli, /MINIMAX_API_KEY/);
});

test("MiniMax backend client pins the reviewed image and video models", async (t) => {
  let backendClient;
  try {
    backendClient = await readFile(new URL("../../backend/internal/integrations/minimax/client.go", import.meta.url), "utf8");
  } catch (error) {
    if (error?.code === "ENOENT") {
      t.skip("backend source is intentionally absent from the employee Runtime image");
      return;
    }
    throw error;
  }
  assert.match(backendClient, /"MiniMax-H3"/);
  assert.match(backendClient, /"image-01"/);
});
