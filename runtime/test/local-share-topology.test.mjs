import assert from "node:assert/strict";
import { access, readFile } from "node:fs/promises";
import test from "node:test";

const root = new URL("../../", import.meta.url);

test("share development topology gives Alice and Bob independent runtimes and volumes", async (t) => {
  try {
    await access(new URL("scripts/dev-local.sh", root));
  } catch {
    t.skip("repository topology assertions do not run inside the Runtime image");
    return;
  }
  const [compose, makefile, script] = await Promise.all([
    readFile(new URL("docker-compose.share.yml", root), "utf8"),
    readFile(new URL("Makefile", root), "utf8"),
    readFile(new URL("scripts/dev-local.sh", root), "utf8"),
  ]);
  for (const service of ["alice-runtime", "bob-runtime", "alice-file-browser", "bob-file-browser", "ocr-adapter", "media-worker", "markitdown-worker", "chart-worker", "xiaohongshu-worker"]) {
    assert.match(compose, new RegExp(`^  ${service}:`, "m"));
  }
  assert.match(compose, /RESOURCE_KEY: \$\{LOCAL_ALICE_RESOURCE_KEY/);
  assert.match(compose, /RESOURCE_KEY: \$\{LOCAL_BOB_RESOURCE_KEY/);
  assert.match(compose, /alice-workspace:\/workspace/);
  assert.match(compose, /bob-workspace:\/workspace/);
  assert.match(makefile, /DEV_COMPOSE_PROJECT=tugantry-share/);
  assert.match(makefile, /DEV_RUNTIME_TOPOLOGY=dual/);
  assert.match(makefile, /^dev-share-codex:/m);
  assert.match(makefile, /LOCAL_RUNTIME_ENGINE=codex/);
  assert.match(compose, /RUNTIME_ENGINE: \$\{LOCAL_RUNTIME_ENGINE:-pi\}/);
  assert.match(compose, /TUGANTRY_RUNTIME_ENGINE: \$\{LOCAL_RUNTIME_ENGINE:-pi\}/);
  assert.match(makefile, /DEV_OCR_ADAPTER_PORT=8892/);
  assert.match(makefile, /DEV_MEDIA_WORKER_PORT=8893/);
  assert.match(makefile, /DEV_MARKITDOWN_WORKER_PORT=8894/);
  assert.match(makefile, /DEV_CHART_WORKER_PORT=8902/);
  assert.match(makefile, /DEV_XIAOHONGSHU_WORKER_PORT=8896/);
  assert.equal((compose.match(/^  media-worker:/gm) || []).length, 1);
  assert.equal((compose.match(/^  markitdown-worker:/gm) || []).length, 1);
  assert.equal((compose.match(/^  chart-worker:/gm) || []).length, 1);
  assert.equal((compose.match(/^  office-worker:/gm) || []).length, 0);
  assert.equal((compose.match(/^  xiaohongshu-worker:/gm) || []).length, 1);
  assert.match(compose, /TUGANTRY_MEDIA_PRINCIPAL: \$\{LOCAL_ALICE_RESOURCE_KEY\}/);
  assert.match(compose, /TUGANTRY_MEDIA_PRINCIPAL: \$\{LOCAL_BOB_RESOURCE_KEY\}/);
  assert.match(compose, /TUGANTRY_MARKITDOWN_PRINCIPAL: \$\{LOCAL_ALICE_RESOURCE_KEY\}/);
  assert.match(compose, /TUGANTRY_MARKITDOWN_PRINCIPAL: \$\{LOCAL_BOB_RESOURCE_KEY\}/);
  assert.match(compose, /TUGANTRY_XHS_PRINCIPAL: \$\{LOCAL_ALICE_RESOURCE_KEY\}/);
  assert.match(compose, /TUGANTRY_XHS_PRINCIPAL: \$\{LOCAL_BOB_RESOURCE_KEY\}/);
  assert.match(script, /RUNTIME_BRIDGE_ROUTES=/);
  assert.match(script, /alice\/gitea\/credential\.json/);
  assert.match(script, /bob\/gitea\/credential\.json/);
  assert.match(compose, /alice\/dws\/config:\/home\/node\/\.dws/);
  assert.match(compose, /alice\/dws\/keychain:\/home\/node\/\.local\/share\/dws-cli/);
  assert.match(compose, /bob\/dws\/config:\/home\/node\/\.dws/);
  assert.match(compose, /bob\/dws\/keychain:\/home\/node\/\.local\/share\/dws-cli/);
});
