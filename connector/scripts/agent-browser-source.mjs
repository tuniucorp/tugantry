import { createHash } from 'node:crypto';

export const agentBrowserSource = Object.freeze({
  version: '0.34.0',
  commit: '548b159b30eef119ccf6846c8bc807d0eaa3f6f8',
  archiveChecksum: 'ecd259c984d3f2d51209e80b4dd289e21e1b1212713a510dd690049b1ca5f606',
  patchVersion: 'tugantry.7',
  regressionTests: 28,
});

export const sha256 = (content) => createHash('sha256').update(content).digest('hex');

export function verifySourceArchive(content) {
  if (sha256(content) !== agentBrowserSource.archiveChecksum) {
    throw new Error('agent-browser 固定源码归档摘要不一致');
  }
}

export function requireRegressionSuccess(output) {
  if (!new RegExp(`^test result: ok\\. ${agentBrowserSource.regressionTests} passed; 0 failed; 0 ignored;`, 'm').test(output)) {
    throw new Error(`agent-browser 异常、升级、定位与真实 Chromium 可见性回归未完整通过 ${agentBrowserSource.regressionTests} 项`);
  }
}

export function sourceBuildArgs(platform, host) {
  if (
    platform.key !== host.key &&
    !(host.key === 'darwin-arm64' && (platform.key === 'win32-x64' || platform.key === 'darwin-x64')) &&
    !(host.key === 'darwin-x64' && platform.key === 'darwin-arm64')
  ) {
    throw new Error('不支持的 agent-browser 交叉构建');
  }
  return [...(platform.key === 'win32-x64' && host.key !== 'win32-x64' ? ['xwin'] : []), 'build', '--release', '--locked', '--target', platform.triple];
}
