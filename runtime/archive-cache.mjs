import {lstat, readFile, rm} from 'node:fs/promises';
import {dirname, join} from 'node:path';

const protectedParts = new Set(['.git', '.tugantry', 'artifacts', 'uploads', 'generated', 'dist', 'build', 'shared-workbenches', 'node_modules']);

// Only use package roots from the Git index, never recursively scan arbitrary
// employee files or follow links into another task/shared cache.
export async function cleanArchivedTaskCaches(root, git) {
  const report = {removed: [], skipped: 0, failed: 0};
  const index = await git(['-C', root, 'ls-files', '-z'], {maxStdout: 4 << 20});
  const head = await git(['-C', root, 'ls-tree', '-r', '--name-only', '-z', 'HEAD'], {maxStdout: 4 << 20});
  if (index.stdoutTruncated || head.stdoutTruncated) return {...report, skipped: 1};
  const tracked = new Set([...index.stdout.split('\0'), ...head.stdout.split('\0')].filter(Boolean));
  for (const manifest of index.stdout.split('\0').filter(p => p === 'package.json' || p.endsWith('/package.json'))) {
    if (manifest.split('/').some(p => protectedParts.has(p))) continue;
    const folder = dirname(manifest);
    const prefix = folder === '.' ? '' : folder + '/';
    try {
      if (!await plainPath(root, manifest, false)) continue;
      const pkg = JSON.parse(await readFile(join(root, manifest), 'utf8'));
      if (!pkg || typeof pkg !== 'object' || Array.isArray(pkg)) continue;
      for (const suffix of ['node_modules', '.next/cache']) {
        const path = prefix + suffix;
        if (!await plainPath(root, path, true)) continue;
        // A tracked file (including a staged deletion) anywhere beneath the
        // directory makes the whole directory ineligible for automatic cleanup.
        if ([...tracked].some(p => p === path || p.startsWith(path + '/'))) { report.skipped++; continue; }
        const ignored = await git(['-C', root, 'check-ignore', '-q', '--', path + '/'], {allowExit: [0, 1]});
        if (ignored.code !== 0) { report.skipped++; continue; }
        if (suffix === 'node_modules' && !await reproducibleInstall(root, prefix, tracked)) { report.skipped++; continue; }
        await rm(join(root, path), {recursive: true, force: false});
        report.removed.push(path);
      }
    } catch { report.failed++; } // Cache cleanup must not undo an archived task.
  }
  return report;
}

async function plainPath(root, relative, directory) {
  const parts = relative.split('/');
  if (parts.some(p => !p || p === '.' || p === '..')) return false;
  const base = await lstat(root);
  if (!base.isDirectory() || base.isSymbolicLink()) return false;
  let current = root;
  for (let i = 0; i < parts.length; i++) {
    current = join(current, parts[i]);
    let info;
    try { info = await lstat(current); } catch (e) { if (e.code === 'ENOENT') return false; throw e; }
    if (info.isSymbolicLink() || info.dev !== base.dev) return false;
    if (i < parts.length - 1 || directory) { if (!info.isDirectory()) return false; }
    else if (!info.isFile() || info.size > 8 << 20) return false;
  }
  return true;
}

async function reproducibleInstall(root, prefix, tracked) {
  const contracts = [
    ['package-lock.json', 'node_modules/.package-lock.json', text => { const lock = JSON.parse(text); return Number.isInteger(lock.lockfileVersion) && !!(lock.packages || lock.dependencies); }],
    ['pnpm-lock.yaml', 'node_modules/.modules.yaml', text => /^lockfileVersion:/m.test(text)],
    ['yarn.lock', 'node_modules/.yarn-integrity', text => /yarn lockfile|^__metadata:/m.test(text)],
  ];
  for (const [lock, marker, validate] of contracts) {
    if (!tracked.has(prefix + lock) || !await plainPath(root, prefix + lock, false) || !await plainPath(root, prefix + marker, false)) continue;
    try { if (validate(await readFile(join(root, prefix + lock), 'utf8'))) return true; } catch { /* retain unverifiable dependencies */ }
  }
  return false;
}
