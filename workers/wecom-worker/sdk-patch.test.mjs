import test from "node:test";
import assert from "node:assert/strict";
import { cp, mkdtemp, readFile, writeFile, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { fileURLToPath } from "node:url";
import { applySDKPatch, PATCH_VERSION } from "./apply-sdk-patch.mjs";

async function copySDK(t) {
  const root = await mkdtemp(join(tmpdir(), "wecom-patch-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  await cp(fileURLToPath(new URL("../", import.meta.resolve("@wecom/aibot-node-sdk"))), root, { recursive: true });
  return root;
}

test("pinned patch verifies idempotently and exposes matching CJS/ESM/types", async t => {
  const root = await copySDK(t);
  const before = await readFile(join(root, "dist/index.cjs.js"));
  assert.equal(applySDKPatch(root).version, PATCH_VERSION); applySDKPatch(root);
  assert.deepEqual(await readFile(join(root, "dist/index.cjs.js")), before);
  for (const name of ["dist/index.cjs.js", "dist/index.esm.js", "dist/index.d.ts", "dist/client.d.ts", "dist/ws.d.ts", "dist/types/api.d.ts"]) {
    const source = await readFile(join(root,name), "utf8"); assert.match(source, /requestControl/);
    assert.ok(!source.includes("sourceMappingURL"));
    await assert.rejects(readFile(join(root, name + ".map")), { code: "ENOENT" });
  }
});
for (const change of ["version", "bundle", "receipt", "unrecognized-input"]) test(`fails closed on ${change} mismatch`, async t => {
  const root = await copySDK(t);
  if (change === "version") await writeFile(join(root,"package.json"), '{"version":"1.0.8"}');
  if (change === "bundle") await writeFile(join(root,"dist/index.esm.js"), "tampered");
  if (change === "receipt") await writeFile(join(root,"tugantry-patch.json"), '{"version":"unknown"}');
  if (change === "unrecognized-input") await rm(join(root,"tugantry-patch.json"));
  const before = await readFile(join(root,"dist/index.cjs.js"));
  assert.throws(() => applySDKPatch(root));
  assert.deepEqual(await readFile(join(root,"dist/index.cjs.js")), before);
});
