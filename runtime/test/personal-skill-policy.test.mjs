import test from 'node:test';
import assert from 'node:assert/strict';
import { randomBytes, createHash } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import { mkdtemp, mkdir, readFile, readdir, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Readable } from 'node:stream';
import { parseSkillDocument, scanPersonalSkills, scanPersonalSkill } from '../personal-skills.mjs';
import { decodeSkillBase64, importPersonalSkill, exportPersonalSkill, readSkillTransferBody } from '../personal-skill-transfer.mjs';
import { packageNodes, skillPolicy } from '../personal-skill-policy.mjs';

const doc = Buffer.from('---\nname: demo\ndescription: Demo\n---\n');
const entry = (path, bytes) => ({ path, data: Buffer.from(bytes).toString('base64') });
async function workspace(t) { const root = await mkdtemp(join(tmpdir(), 'skill-policy-')); t.after(() => rm(root, { recursive: true, force: true })); return root; }

test('YAML compatibility is explicit and raw files survive roundtrip', async t => {
  const root = await workspace(t);
  const document = Buffer.from('---\nname: demo\ndescription: >-\n  生成海报\n  使用表格\ncompatibility: Python 3\nlicense: Internal\nmetadata:\n  version: "2.0.0"\n  output: PNG\n---\n# Original\n');
  assert.equal(parseSkillDocument(document).description, '生成海报 使用表格');
  assert.equal(parseSkillDocument(document).version, '1.0.0');
  await importPersonalSkill(root, [entry('SKILL.md', document)]);
  assert.deepEqual(Buffer.from((await exportPersonalSkill(root, 'demo')).files[0].data, 'base64'), document);
  const { loadSkills } = await import('@earendil-works/pi-coding-agent');
  const loaded = loadSkills({ cwd: root, agentDir: join(root, 'agent'), skillPaths: [join(root, '.agents/skills/demo')], includeDefaults: false });
  assert.equal(loaded.skills[0].name, 'demo');
  assert.equal(loaded.skills[0].description.trim().replace(/\s+/g, ' '), '生成海报 使用表格');
  for (const [yaml, reason] of [
    ['name: demo\ndescription: 123\nlicense: Internal', 'invalid_field_type'],
    ['name: null\ndescription: test\nlicense: Internal', 'invalid_field_type'],
    ['name: demo\ndescription: test\nname: demo', 'invalid_yaml'],
    ['name: demo\ndescription: !!str test', 'unsupported_yaml'],
    ['name: demo\ndescription: &d test', 'unsupported_yaml'],
    ['name: demo\ndescription: test\nmetadata: { x: 123 }', 'invalid_field_type'],
    ['name: demo\ndescription: test\nmetadata: { 123: text }', 'invalid_field_type'],
    ['name: demo\ndescription: test\nallowed-tools: Bash', 'unsupported_field'],
    ['name: demo', 'missing_field'],
    ['name: demo\ndescription: test\n...\nname: injected', 'invalid_yaml'],
  ]) assert.throws(() => parseSkillDocument(Buffer.from(`---\n${yaml}\n---\n`)), { reason });
  assert.equal(parseSkillDocument(Buffer.from('---\nname: demo\ndescription: "123"\n---\n')).description, '123');
});

test('version 2 preserves all previously accepted single-line field values', () => {
  const descriptions = ['123', '0', '-12', '1e3', '0xFF', '.nan', 'true', 'false', 'null', '~', '- report', '? report', 'a:b', 'two  spaces'];
  for (const description of descriptions) {
    const document = Buffer.from(`---\nname: demo\ndescription: ${description}\n---\nOriginal body\n`);
    const expected = { name: 'demo', description, version: '1.0.0' };
    assert.deepEqual(parseSkillDocument(document, skillPolicy(1)), expected, description);
    assert.deepEqual(parseSkillDocument(document), expected, description);
  }
  for (const name of ['123', '0', 'true', 'false', 'null']) {
    const document = Buffer.from(`---\nname: ${name}\ndescription: Old Skill\nversion: 1.2.3\n---\n`);
    const expected = { name, description: 'Old Skill', version: '1.2.3' };
    assert.deepEqual(parseSkillDocument(document, skillPolicy(1), name), expected, name);
    assert.deepEqual(parseSkillDocument(document, skillPolicy(2), name), expected, name);
    assert.throws(() => parseSkillDocument(document, skillPolicy(2), 'different'), { reason: 'name_mismatch' });
  }
  for (const [description, expected] of [
    ['"123"', '123'], ["'null'", 'null'], ["'it''s a report'", "it's a report"], ['"report \\/ table"', 'report / table'],
  ]) {
    const document = Buffer.from(`---\r\n# Old comment\r\nname: demo\r\ndescription: ${description}\r\nversion: "1.0.0"\r\n---\r\n`);
    assert.equal(parseSkillDocument(document, skillPolicy(1)).description, expected);
    assert.equal(parseSkillDocument(document).description, expected);
  }
});

test('legacy compatibility cannot bypass field, alias, name or encoding validation', () => {
  for (const frontmatter of [
    'name: demo\ndescription: true\nallowed-tools: Bash',
    'name: demo\ndescription: [123]',
    'name: demo\ndescription: { value: true }',
    'name: demo\ndescription: &value text\nversion: *value',
    'name: demo\ndescription: !custom text',
    'name: demo\ndescription: true\ndescription: false',
    'name: demo\ndescription: true\nversion: 123',
    'name: skill-creator\ndescription: true',
  ]) assert.throws(() => parseSkillDocument(Buffer.from(`---\n${frontmatter}\n---\n`)), { code: 'invalid_skill_package' }, frontmatter);
  assert.throws(() => parseSkillDocument(Buffer.from('\ufeff---\nname: demo\ndescription: true\n---\n')), { reason: 'invalid_frontmatter' });
  assert.throws(() => parseSkillDocument(Buffer.concat([doc, Buffer.from([0xff])])), { reason: 'invalid_utf8' });
});

test('linear canonical Base64 validation handles near-5-MiB single resources', async t => {
  for (let length = 0; length < 260; length++) { const bytes = randomBytes(length); assert.deepEqual(decodeSkillBase64(bytes.toString('base64'), length), bytes); }
  for (const value of ['AB==', 'AAB=', '=', 'a===', 'AA=A', 'AA==\n', '🦬AAA', 'AAAA=', 'A AA', '-___']) assert.throws(() => decodeSkillBase64(value, 100), { reason: 'invalid_base64' });
  const root = await workspace(t), bytes = randomBytes(skillPolicy().contentBytes - doc.length);
  const files = [entry('SKILL.md', doc), entry('assets/font.bin', bytes)];
  const imported = await importPersonalSkill(root, files);
  assert.equal(imported.contentBytes, skillPolicy().contentBytes);
  const exported = await exportPersonalSkill(root, 'demo');
  assert.deepEqual(Buffer.from(exported.files.find(f => f.path === 'assets/font.bin').data, 'base64'), bytes);
  assert.ok(Buffer.byteLength(JSON.stringify(exported)) < skillPolicy().messageBytes);
  const other = await workspace(t);
  await assert.rejects(() => importPersonalSkill(other, [files[0], entry('assets/font.bin', Buffer.concat([bytes, Buffer.from('x')]))]), { reason: 'content_too_large' });
  await assert.rejects(() => importPersonalSkill(other, files, { policyVersion: 1 }), { reason: 'content_too_large' });
  assert.equal((await readdir(other)).some(p => p.startsWith('.skill-import-')), false);
});

test('document, count, normalized depth and UTF-8 path boundaries are inclusive', async t => {
  const padded = Buffer.concat([doc, Buffer.alloc(skillPolicy().documentBytes - doc.length, 32)]);
  assert.equal(parseSkillDocument(padded).name, 'demo');
  assert.throws(() => parseSkillDocument(Buffer.concat([padded, Buffer.from(' ')])), { reason: 'document_too_large' });
  assert.equal(packageNodes(['a/b/c/d/e']), 5);
  assert.throws(() => packageNodes(['a/b/c/d/e/f']), { reason: 'directory_too_deep' });
  const path = '字'.repeat(80);
  assert.equal(packageNodes([path]), 1);
  assert.throws(() => packageNodes([path + 'x']), { reason: 'path_too_long' });
  assert.throws(() => packageNodes(['a', 'a/b']), { reason: 'duplicate_path' });
  const nodes = Array.from({ length: 128 }, (_, i) => `d${i}/file`);
  assert.equal(packageNodes(nodes), 256);
  assert.throws(() => packageNodes(nodes.map((p, i) => i === 127 ? `extra/${p}` : p)), { reason: 'too_many_nodes' });
  const root = await workspace(t), files = [entry('SKILL.md', doc), ...Array.from({ length: 127 }, (_, i) => entry(`d${i}/file`, ''))];
  assert.equal((await importPersonalSkill(root, files)).fileCount, 128);
  const other = await workspace(t);
  await assert.rejects(() => importPersonalSkill(other, [...files, entry('extra', '')]), { reason: 'too_many_files' });
});

test('one target scan preserves the old complete hash and ignores unrelated invalid packages', async t => {
  const root = await workspace(t), files = [entry('SKILL.md', doc), entry('a/z', 'nested'), entry('a.txt', 'sibling')];
  await importPersonalSkill(root, files);
  const hash = createHash('sha256');
  for (const f of files) hash.update(f.path).update('\0').update(Buffer.from(f.data, 'base64')).update('\0');
  assert.equal((await scanPersonalSkill(root, 'demo')).skill.contentHash, hash.digest('hex'));
  await mkdir(join(root, '.agents/skills/broken'));
  await writeFile(join(root, '.agents/skills/broken/SKILL.md'), 'broken');
  assert.equal((await exportPersonalSkill(root, 'demo')).files.length, files.length);
  assert.equal((await scanPersonalSkills(root)).errors.length, 1);
});

test('cancelled import cleans staging and exposes no half package', async t => {
  const root = await workspace(t), controller = new AbortController();
  const pending = importPersonalSkill(root, [entry('SKILL.md', doc), ...Array.from({ length: 100 }, (_, i) => entry(`assets/f${i}`, randomBytes(10000)))], { signal: controller.signal });
  controller.abort();
  await assert.rejects(pending, { name: 'AbortError' });
  assert.equal((await readdir(root)).some(p => p.startsWith('.skill-import-')), false);
  await assert.rejects(readFile(join(root, '.agents/skills/demo/SKILL.md')), { code: 'ENOENT' });
});

test('export rejects files changing during collection instead of returning a partial package', async t => {
  const root = await workspace(t), files = [entry('SKILL.md', doc), ...Array.from({ length: 100 }, (_, i) => entry(`assets/f${i}`, Buffer.alloc(48000, i)))];
  await importPersonalSkill(root, files);
  const path = join(root, '.agents/skills/demo/SKILL.md');
  let generation = 0;
  const changed = () => Buffer.from(`---\nname: demo\ndescription: Generation ${String(++generation).padStart(10, '0')}\n---\n`);
  writeFileSync(path, changed());
  // Same inode and length keep each document valid while real async reads
  // observe different generations across the two complete package scans.
  const timer = setInterval(() => writeFileSync(path, changed(), { flag: 'r+' }), 1);
  try { await assert.rejects(exportPersonalSkill(root, 'demo'), { code: 'skill_changed' }); }
  finally { clearInterval(timer); }
});

test('the 100-Skill limit admits the boundary and blocks another installation', async t => {
  const root = await workspace(t);
  for (let i = 0; i < skillPolicy().skills; i++) {
    const name = `package-${i}`, dir = join(root, '.agents/skills', name);
    await mkdir(dir, { recursive: true });
    await writeFile(join(dir, 'SKILL.md'), `---\nname: ${name}\ndescription: Synthetic\n---\n`);
  }
  const snapshot = await scanPersonalSkills(root);
  assert.equal(snapshot.skills.length, 100);
  assert.deepEqual(snapshot.errors, []);
  await assert.rejects(importPersonalSkill(root, [entry('SKILL.md', doc)]), { reason: 'too_many_skills' });
  await mkdir(join(root, '.agents/skills/over-limit'));
  const rejected = await scanPersonalSkills(root);
  assert.deepEqual(rejected.skills, []);
  assert.equal(rejected.errors[0].reason, 'too_many_skills');
});

test('version 1 remains bounded and rejects expanded YAML fields', async t => {
  const root = await workspace(t);
  const extended = Buffer.from('---\nname: demo\ndescription: Demo\ncompatibility: Python\n---\n');
  await assert.rejects(() => importPersonalSkill(root, [entry('SKILL.md', extended)], { policyVersion: 1 }), { reason: 'legacy_format' });
  assert.equal((await importPersonalSkill(root, [entry('SKILL.md', doc)], { policyVersion: 1 })).policyVersion, 1);
  await assert.rejects(() => exportPersonalSkill(root, 'demo', { policyVersion: 9 }), { code: 'skill_policy_unsupported' });
});

test('transfer JSON rejects trailing data and over-limit streams with typed errors', async () => {
  assert.deepEqual(await readSkillTransferBody(Readable.from([Buffer.from('{"a":1}')]), 7), { a: 1 });
  await assert.rejects(readSkillTransferBody(Readable.from([Buffer.from('{} {}')]), 10), { reason: 'invalid_json' });
  await assert.rejects(readSkillTransferBody(Readable.from([Buffer.alloc(11)]), 10), { reason: 'message_too_large' });
});
