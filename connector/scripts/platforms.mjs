export const platforms = Object.freeze({
  'darwin-arm64': { os: 'darwin', arch: 'arm64', triple: 'aarch64-apple-darwin', extension: '' },
  'darwin-x64': { os: 'darwin', arch: 'amd64', triple: 'x86_64-apple-darwin', extension: '' },
  'win32-x64': { os: 'windows', arch: 'amd64', triple: 'x86_64-pc-windows-msvc', extension: '.exe' },
});
export function selectedPlatform(value = process.env.CONNECTOR_BUILD_PLATFORM || `${process.platform}-${process.arch}`) {
  if (!Object.hasOwn(platforms, value)) throw new Error(`Unsupported connector platform: ${value}`);
  return { key: value, ...platforms[value] };
}
