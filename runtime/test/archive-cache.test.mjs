import assert from 'node:assert/strict';
import {execFileSync} from 'node:child_process';
import {access, mkdtemp, mkdir, readFile, rm, symlink, writeFile} from 'node:fs/promises';
import {join} from 'node:path';
import {tmpdir} from 'node:os';
import test from 'node:test';
import {archiveProjectTaskWorkspace, ensureProjectTaskWorkspace, restoreProjectTaskWorkspace} from '../project-workspace.mjs';

async function fixture(t) {
  const root = await mkdtemp(join(tmpdir(), 'tugantry-archive-cache-'));
  t.after(() => rm(root, {recursive:true, force:true}));
  const spec = await ensureProjectTaskWorkspace(root, 'c024', 'a12f', '1'.repeat(32));
  const file = async (path, text = 'cache') => { await mkdir(join(spec.cwd, path, '..'), {recursive:true}); await writeFile(join(spec.cwd, path), text); };
  await file('frontend/package.json', '{"name":"example"}');
  await file('frontend/package-lock.json', '{"lockfileVersion":3,"packages":{}}');
  await file('.gitignore', 'node_modules/\n.next/\n');
  execFileSync('git', ['-C',spec.cwd,'add','.']);
  await file('frontend/node_modules/.package-lock.json', '{}');
  await file('frontend/node_modules/dependency/index.js');
  await file('frontend/.next/cache/compiler.bin');
  await file('frontend/.next/standalone/server.js', 'output');
  await file('notes.md', 'uncommitted user notes');
  await file('artifacts/report.html', 'published output');
  await mkdir(join(root,'.tugantry/dev/go-build'), {recursive:true});
  await writeFile(join(root,'.tugantry/dev/go-build/shared'), 'shared cache');
  return {root,spec,file,archive:() => archiveProjectTaskWorkspace(root,'c024','a12f','1'.repeat(32))};
}

test('archive clears reconstructible cache but restore retains source, output and shared caches', async t => {
  const f = await fixture(t);
  const archived = await f.archive();
  for (const p of ['frontend/node_modules','frontend/.next/cache']) await assert.rejects(access(join(archived.archiveCwd,p)), {code:'ENOENT'});
  for (const p of ['notes.md','artifacts/report.html','frontend/package-lock.json','frontend/.next/standalone/server.js']) await access(join(archived.archiveCwd,p));
  await access(join(f.root,'.tugantry/dev/go-build/shared'));
  const report = JSON.parse(await readFile(join(archived.archiveTaskRoot,'archive-cache-cleanup.json'),'utf8'));
  assert.equal(report.removed.length,2);
  await restoreProjectTaskWorkspace(f.root,'c024','a12f');
  assert.equal(await readFile(join(f.spec.cwd,'notes.md'),'utf8'),'uncommitted user notes');
});

test('tracked dependency modifications and missing locks prevent dependency removal', async t => {
  const f = await fixture(t);
  execFileSync('git',['-C',f.spec.cwd,'add','-f','frontend/node_modules/dependency/index.js']);
  await f.file('frontend/node_modules/dependency/index.js','modified source');
  const archived = await f.archive();
  assert.equal(await readFile(join(archived.archiveCwd,'frontend/node_modules/dependency/index.js'),'utf8'),'modified source');
  const g = await fixture(t);
  await rm(join(g.spec.cwd,'frontend/package-lock.json'));
  const other = await g.archive();
  await access(join(other.archiveCwd,'frontend/node_modules/dependency/index.js'));
});

test('symlinked cache cannot remove data outside the archived task', async t => {
  const f = await fixture(t);
  const outside = join(f.root,'external'); await mkdir(outside); await writeFile(join(outside,'keep'),'user data');
  await rm(join(f.spec.cwd,'frontend/node_modules'),{recursive:true});
  await symlink(outside,join(f.spec.cwd,'frontend/node_modules'),'dir');
  await f.archive();
  assert.equal(await readFile(join(outside,'keep'),'utf8'),'user data');
});

test('invalid locks preserve dependencies and non-ignored directories are not cleared', async t => {
  const f = await fixture(t);
  await f.file('frontend/package-lock.json','broken lock');
  await f.file('.gitignore','');
  const archived = await f.archive();
  await access(join(archived.archiveCwd,'frontend/node_modules/dependency/index.js'));
  await access(join(archived.archiveCwd,'frontend/.next/cache/compiler.bin'));
});

test('archive conflict leaves the active task and its caches intact', async t => {
  const f = await fixture(t);
  await mkdir(join(f.spec.stateRoot,'archive/tasks/a12f'),{recursive:true});
  await assert.rejects(f.archive(), /task_archive_conflict/);
  await access(join(f.spec.cwd,'frontend/node_modules/dependency/index.js'));
  await access(join(f.spec.cwd,'frontend/.next/cache/compiler.bin'));
});
