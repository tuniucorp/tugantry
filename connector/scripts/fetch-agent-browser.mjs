import { chmod, mkdir, mkdtemp, readFile, rename, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { spawnSync } from 'node:child_process';
import { selectedPlatform } from './platforms.mjs';
import { agentBrowserSource, requireRegressionSuccess, sha256, sourceBuildArgs, verifySourceArchive } from './agent-browser-source.mjs';

const platform = selectedPlatform();
const host = selectedPlatform(`${process.platform}-${process.arch}`);
const buildArgs = sourceBuildArgs(platform, host);
const vendor = fileURLToPath(new URL('../vendor/agent-browser/', import.meta.url));
const binaries = fileURLToPath(new URL('../src-tauri/binaries/', import.meta.url));
const target = fileURLToPath(new URL('../.build/agent-browser-cdp-target/', import.meta.url));
const patch = await readFile(new URL('../patches/agent-browser-0.34.0-cdp-exceptions.patch', import.meta.url));
const env = { ...process.env, CARGO_TARGET_DIR: target };
delete env.CARGO_BUILD_TARGET;

function run(command, args, cwd, capture = false) {
  const result = spawnSync(command, args, { cwd, env, stdio: ['ignore', capture ? 'pipe' : 'inherit', 'inherit'], maxBuffer: 32 * 1024 * 1024 });
  if (result.error) throw result.error;
  if (result.status !== 0) {
    if (capture && result.stdout) process.stdout.write(result.stdout);
    throw new Error(`${command} 执行失败 (${result.status ?? 'signal'})`);
  }
  return capture ? result.stdout : undefined;
}

await mkdir(vendor, { recursive: true });
const archivePath = join(vendor, `source-${agentBrowserSource.commit}.tar.gz`);
let archive;
try { archive = await readFile(archivePath); }
catch (error) {
  if (error.code !== 'ENOENT') throw error;
  const url = process.env.AGENT_BROWSER_SOURCE_URL || `https://codeload.github.com/vercel-labs/agent-browser/tar.gz/${agentBrowserSource.commit}`;
  archive = run('curl', ['-fsSL', '--retry', '3', '--retry-all-errors', '--connect-timeout', '30', '--max-time', '180', url], undefined, true);
  verifySourceArchive(archive);
  await writeFile(`${archivePath}.pending`, archive);
  await rename(`${archivePath}.pending`, archivePath);
}
verifySourceArchive(archive);

const work = await mkdtemp(join(tmpdir(), 'tugantry-agent-browser-build-'));
try {
  const source = join(work, 'source');
  await mkdir(source);
  await writeFile(join(work, 'source.tar.gz'), archive);
  await writeFile(join(work, 'exceptions.patch'), patch);
  run('tar', ['-xzf', join(work, 'source.tar.gz'), '--strip-components=1', '-C', source]);
  run('git', ['apply', '--check', join(work, 'exceptions.patch')], source);
  run('git', ['apply', join(work, 'exceptions.patch')], source);
  const cli = join(source, 'cli');
  const lock = await readFile(join(cli, 'Cargo.lock'));
  const regression = run('cargo', ['test', '--locked', 'tugantry_cdp_exceptions', '--', '--nocapture', '--test-threads=1'], cli, true).toString();
  process.stdout.write(regression);
  requireRegressionSuccess(regression);
  run('cargo', buildArgs, cli);
  if (!lock.equals(await readFile(join(cli, 'Cargo.lock')))) throw new Error('agent-browser 锁文件被修改');
  const license = (await readFile(new URL('../resources/agent-browser.LICENSE', import.meta.url), 'utf8')).replace(/\r\n/g, '\n');
  const archiveLicense = (await readFile(join(source, 'LICENSE'), 'utf8')).replace(/\r\n/g, '\n');
  if (license !== archiveLicense) throw new Error('agent-browser 许可证与固定源码不一致');
  const built = join(target, platform.triple, 'release', `agent-browser${platform.extension}`);
  if (platform.key === host.key) {
    const version = run(built, ['--version'], cli, true).toString().trim();
    if (version !== `agent-browser ${agentBrowserSource.version}+${agentBrowserSource.patchVersion}`) throw new Error('agent-browser 构建版本不一致');
  }
  const binary = await readFile(built);
  const directory = join(vendor, platform.key);
  await mkdir(directory, { recursive: true });
  await mkdir(binaries, { recursive: true });
  for (const path of [join(directory, `agent-browser${platform.extension}`), join(binaries, `agent-browser-${platform.triple}${platform.extension}`)]) {
    await writeFile(`${path}.pending`, binary, { mode: 0o755 });
    await chmod(`${path}.pending`, 0o755);
    await rename(`${path}.pending`, path);
  }
  const sourceInfo = { schemaVersion: 1, ...agentBrowserSource, patchChecksum: sha256(patch), cargoLockChecksum: sha256(lock), regressionTestsPassed: agentBrowserSource.regressionTests };
  const info = { ...sourceInfo,
    target: platform.triple, rustc: run('rustc', ['--version'], cli, true).toString().trim(),
    artifactStage: 'before_tauri_signing', artifactChecksum: sha256(binary) };
  await writeFile(join(directory, 'build-info.json'), JSON.stringify(info, null, 2) + '\n');
  await writeFile(join(vendor, 'source-info.json'), JSON.stringify(sourceInfo, null, 2) + '\n');
  process.stdout.write(`built agent-browser ${agentBrowserSource.version}/${agentBrowserSource.patchVersion} for ${platform.key}\n`);
} finally {
  await rm(work, { recursive: true, force: true });
}
