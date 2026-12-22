import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, mkdirSync, copyFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { spawnSync } from 'node:child_process';

test('catalog tests pass in packaged layout without repository files and reject missing catalog', () => {
  const root = mkdtempSync(join(tmpdir(), 'tugantry-catalog-package-'));
  try {
    const runtime = join(root, 'runtime');
    mkdirSync(join(runtime, 'test'), { recursive: true });
    for (const name of ['company-model-catalog.mjs', 'render-company-models.mjs', 'codex-models.json', 'test/company-model-catalog.test.mjs']) {
      copyFileSync(new URL(`../runtime/${name}`, import.meta.url), join(runtime, name));
    }
    copyFileSync(new URL('../backend/internal/modelcatalog/catalog.json', import.meta.url), join(runtime, 'company-model-catalog.json'));
    const render = spawnSync(process.execPath, [join(runtime, 'render-company-models.mjs'), join(runtime, 'codex-models.json')], { encoding: 'utf8' });
    assert.equal(render.status, 0, render.stderr);
    const env = { ...process.env };
    delete env.NODE_TEST_CONTEXT;
    const run = () => spawnSync(process.execPath, ['--test', join(runtime, 'test/company-model-catalog.test.mjs')], { encoding: 'utf8', env });
    const result = run();
    assert.equal(result.status, 0, result.stdout + result.stderr);
    rmSync(join(runtime, 'company-model-catalog.json'));
    assert.notEqual(run().status, 0, 'missing image catalog must not silently skip validation');
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
