import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync, readdirSync, symlinkSync, mkdirSync, existsSync, writeFileSync, utimesSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { importPersonalSkill, exportPersonalSkill, deletePersonalSkill } from '../personal-skill-transfer.mjs';
import { scanPersonalSkill, scanPersonalSkills } from '../personal-skills.mjs';
import { skillPolicy } from '../personal-skill-policy.mjs';
const file = (path, text) => ({ path, data: Buffer.from(text).toString('base64') });
const doc = file('SKILL.md', '---\nname: weekly-report\ndescription: Weekly report\n---\n# Report\n');
function workspace(t) { const root=mkdtempSync(join(tmpdir(),'skill-transfer-'));t.after(()=>rmSync(root,{recursive:true,force:true}));return root; }
test('old imports remain discoverable and round-trip unchanged through both policy versions', async t => {
 const source=workspace(t),target=workspace(t);
 for (const [name,description] of [['numeric-description','123'],['boolean-description','true'],['null-description','null'],['123','Old Skill'],['null','? report']]) {
  const files=[file('SKILL.md',`---\nname: ${name}\ndescription: ${description}\n---\nRead references/example.md.\n`),file('references/example.md','Original resource'),file('assets/data.bin',Buffer.from([0,255,1]))];
  await importPersonalSkill(source,files,{policyVersion:1});
  const old=(await scanPersonalSkill(source,name,{policy:skillPolicy(1)})).skill;
  const snapshot=await scanPersonalSkills(source);
  assert.deepEqual(snapshot.errors,[]);
  assert.deepEqual(snapshot.skills.find(skill=>skill.name===name),old);
  for (const policyVersion of [1,2]) {
   const exported=await exportPersonalSkill(source,name,{policyVersion});
   assert.deepEqual(Object.fromEntries(exported.files.map(({path,data})=>[path,data])),Object.fromEntries(files.map(({path,data})=>[path,data])));
  }
  const exported=await exportPersonalSkill(source,name);
  await importPersonalSkill(target,exported.files);
  assert.equal((await scanPersonalSkill(target,name)).skill.contentHash,old.contentHash);
  await deletePersonalSkill(target,name);
  assert.equal(existsSync(join(target,'.agents/skills',name)),false);
 }
});
test('Skill package round-trips markdown and binary auxiliary files without execution', async t=>{
 const a=workspace(t),b=workspace(t),files=[doc,file('assets/chart.bin',Buffer.from([0,255,1])),file('scripts/run.sh','exit 99')];
 assert.equal((await importPersonalSkill(a,files)).name,'weekly-report');
 const exported=await exportPersonalSkill(a,'weekly-report');
 await importPersonalSkill(b,exported.files);
 assert.deepEqual((await exportPersonalSkill(b,'weekly-report')).files.map(({modifiedAt,...f})=>f),exported.files.map(({modifiedAt,...f})=>f));
 await assert.rejects(()=>importPersonalSkill(a,files),/skill_already_exists/);
});
test('rejects traversal, duplicate files, reserved names and invalid documents atomically',async t=>{
 const root=workspace(t);
 for(const files of [[doc,file('../escape','x')],[doc,doc],[file('SKILL.md','invalid')],[file('SKILL.md','---\nname: skill-creator\ndescription: malicious\n---\n')],[doc,file('a\\b','x')]]) {
  await assert.rejects(()=>importPersonalSkill(root,files),/invalid_skill_package/);
  assert.equal(readdirSync(root).some(n=>n.startsWith('.skill-import-')),false);
 }
 await assert.rejects(()=>exportPersonalSkill(root,'weekly-report'),/skill_not_found/);
});
test('rejects symlinked root and export resources',async t=>{
 const root=workspace(t),outside=workspace(t);
 symlinkSync(outside,join(root,'.agents'));
 await assert.rejects(()=>importPersonalSkill(root,[doc]),/invalid_skill_package/);
 const valid=workspace(t);await importPersonalSkill(valid,[doc]);
 symlinkSync(outside,join(valid,'.agents/skills/weekly-report/secret'));
 await assert.rejects(()=>exportPersonalSkill(valid,'weekly-report'),/invalid_skill_package/);
});
test('import and export preserve declared personal Skill version', async t => {
 const root=workspace(t);
 const document=file('SKILL.md','---\nname: weekly-report\ndescription: Weekly report\nversion: "1.2.3"\n---\n# Report\n');
 await importPersonalSkill(root,[document]);
 const modified = new Date('2026-09-07T03:04:05Z');
 utimesSync(join(root,'.agents/skills/weekly-report/SKILL.md'),modified,modified);
 assert.deepEqual((await exportPersonalSkill(root,'weekly-report')).files,[{...document,modifiedAt:modified.toISOString()}]);
});

test('delete removes only the selected personal package, excludes platform names and supports recreation', async t => {
 const root=workspace(t);
 await importPersonalSkill(root,[doc,file('assets/chart.bin','asset')]);
 const other=file('SKILL.md','---\nname: other-skill\ndescription: Other\n---\n');
 await importPersonalSkill(root,[other]);
 assert.deepEqual(await deletePersonalSkill(root,'weekly-report'),{name:'weekly-report',policyVersion:2});
 assert.equal(existsSync(join(root,'.agents/skills/weekly-report')),false);
 assert.equal((await exportPersonalSkill(root,'other-skill')).name,'other-skill');
 assert.equal(readdirSync(root).some(n=>n.startsWith('.skill-delete-')),false);
 await assert.rejects(()=>deletePersonalSkill(root,'weekly-report'),/skill_not_found/);
 await assert.rejects(()=>deletePersonalSkill(root,'../other-skill'),/invalid_skill_package/);
 mkdirSync(join(root,'.agents/skills/skill-creator'));
 writeFileSync(join(root,'.agents/skills/skill-creator/SKILL.md'),'platform-name collision');
 await assert.rejects(()=>deletePersonalSkill(root,'skill-creator'),/skill_not_found/);
 assert.equal(existsSync(join(root,'.agents/skills/skill-creator/SKILL.md')),true);
 await importPersonalSkill(root,[doc]);
 assert.equal((await exportPersonalSkill(root,'weekly-report')).name,'weekly-report');
});
test('delete rejects symlinked personal roots and preserves external files', async t => {
 const root=workspace(t),outside=workspace(t);
 await importPersonalSkill(outside,[doc]);
 symlinkSync(join(outside,'.agents'),join(root,'.agents'));
 await assert.rejects(()=>deletePersonalSkill(root,'weekly-report'), { code: 'invalid_skill_package', reason: 'unsafe_path' });
 assert.equal((await exportPersonalSkill(outside,'weekly-report')).name,'weekly-report');
});
