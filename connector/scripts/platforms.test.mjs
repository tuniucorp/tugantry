import { selectedPlatform } from './platforms.mjs';
import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync } from 'node:fs';
test('Windows 10 defaults to x64 MSVC and retains supported build platforms', () => {
  const p = selectedPlatform('win32-x64');
  assert.equal(p.triple, 'x86_64-pc-windows-msvc');
  assert.equal(p.extension, '.exe');
  assert.throws(() => selectedPlatform('win32-arm64'), /Unsupported/);
  assert.throws(() => selectedPlatform('linux-x64'), /Unsupported/);
  assert.equal(selectedPlatform('darwin-arm64').extension, '');
  assert.equal(selectedPlatform('darwin-x64').triple, 'x86_64-apple-darwin');
});
test('Windows installer remains per-user and installs missing WebView2', () => {
  const config = JSON.parse(readFileSync(new URL('../src-tauri/tauri.windows.conf.json', import.meta.url)));
  assert.deepEqual(config.bundle.targets, ['nsis']);
  assert.equal(config.bundle.windows.nsis.installMode, 'currentUser');
  assert.equal(config.bundle.windows.webviewInstallMode.type, 'downloadBootstrapper');
});
