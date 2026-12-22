import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtempSync,writeFileSync,rmSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {execFileSync} from 'node:child_process';
import {gitIdentity} from '../project-workspace.mjs';

test('standard Git and SCM commits use saved author, reread updates, preserve history', () => {
 const dir=mkdtempSync(join(tmpdir(),'np-git-author-')),config=join(dir,'config'),author=join(dir,'author.json');
 const previous=process.env.TUGANTRY_GIT_AUTHOR_FILE;process.env.TUGANTRY_GIT_AUTHOR_FILE=author;
 const base={...process.env,GIT_CONFIG_GLOBAL:config,GIT_CONFIG_NOSYSTEM:'1'};
 for(const k of ['GIT_AUTHOR_NAME','GIT_AUTHOR_EMAIL','GIT_COMMITTER_NAME','GIT_COMMITTER_EMAIL'])delete base[k];
 const git=(args,extra={})=>execFileSync('git',['-C',dir,...args],{env:{...base,...extra},encoding:'utf8',stdio:['ignore','pipe','pipe']}).trim();
 const save=(name,email)=>{writeFileSync(config,`[user]\n name = "${name}"\n email = "${email}"\n`);writeFileSync(author,JSON.stringify({name,email}));};
 try {
  save('张三','zhangsan@example.com');git(['init']);git(['commit','--allow-empty','-m','First']);
  const first=git(['rev-parse','HEAD']);assert.equal(git(['show','-s','--format=%an <%ae>']), '张三 <zhangsan@example.com>');
  save('Alice','alice@example.com');git(['commit','--allow-empty','-m','SCM'],gitIdentity({displayName:'SSO default',email:'default@example.com'}));
  assert.equal(git(['show','-s','--format=%an <%ae>|%cn <%ce>']), 'Alice <alice@example.com>|Alice <alice@example.com>');
  assert.equal(git(['show','-s','--format=%an <%ae>',first]), '张三 <zhangsan@example.com>');
  writeFileSync(author,'{}');assert.throws(()=>gitIdentity(),/git_author_unavailable/);
 }finally{if(previous===undefined)delete process.env.TUGANTRY_GIT_AUTHOR_FILE;else process.env.TUGANTRY_GIT_AUTHOR_FILE=previous;rmSync(dir,{recursive:true,force:true});}
});
