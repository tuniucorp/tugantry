import assert from 'node:assert/strict';
import test from 'node:test';
import { selectedPlatform } from './platforms.mjs';
import { agentBrowserSource, requireRegressionSuccess, sourceBuildArgs, verifySourceArchive } from './agent-browser-source.mjs';

test('untrusted or truncated source archives are rejected before extraction', () => {
  assert.match(agentBrowserSource.commit, /^[a-f0-9]{40}$/);
  assert.throws(() => verifySourceArchive(Buffer.from('truncated archive')), /摘要不一致/);
  assert.throws(() => verifySourceArchive(Buffer.alloc(0)), /摘要不一致/);
});

test('empty or skipped regression runs cannot produce a patched sidecar', () => {
  for (const result of ['test result: ok. 0 passed; 0 failed; 0 ignored;', 'test result: ok. 9 passed; 0 failed; 1 ignored;', 'test result: ok. 7 passed; 0 failed; 0 ignored;', 'test result: FAILED. 13 passed; 1 failed; 0 ignored;', 'test result: ok. 10 passed; 0 failed; 0 ignored;', 'test result: ok. 13 passed; 0 failed; 1 ignored;', 'test result: ok. 14 passed; 0 failed; 0 ignored;', 'test result: ok. 14 passed; 0 failed; 1 ignored;', 'test result: ok. 15 passed; 0 failed; 0 ignored;', 'test result: ok. 15 passed; 0 failed; 1 ignored;', 'test result: ok. 16 passed; 0 failed; 0 ignored;', 'test result: ok. 22 passed; 0 failed; 0 ignored;', 'test result: ok. 27 passed; 0 failed; 1 ignored;']) {
    assert.throws(() => requireRegressionSuccess(result), /28 项/);
  }
  requireRegressionSuccess('test result: ok. 28 passed; 0 failed; 0 ignored; 0 measured; 1212 filtered out;');
});

test('source builds keep locked dependencies and select native or Windows cross compilation', () => {
  const mac = selectedPlatform('darwin-arm64');
  const macX64 = selectedPlatform('darwin-x64');
  const windows = selectedPlatform('win32-x64');
  assert.deepEqual(sourceBuildArgs(mac, mac), ['build', '--release', '--locked', '--target', mac.triple]);
  assert.deepEqual(sourceBuildArgs(macX64, mac), ['build', '--release', '--locked', '--target', macX64.triple]);
  assert.deepEqual(sourceBuildArgs(mac, macX64), ['build', '--release', '--locked', '--target', mac.triple]);
  assert.deepEqual(sourceBuildArgs(windows, mac), ['xwin', 'build', '--release', '--locked', '--target', windows.triple]);
  assert.deepEqual(sourceBuildArgs(windows, windows), ['build', '--release', '--locked', '--target', windows.triple]);
  assert.throws(() => sourceBuildArgs(mac, windows), /不支持/);
});
