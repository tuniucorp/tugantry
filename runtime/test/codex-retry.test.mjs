import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp, readFile, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join} from 'node:path';
import {createCodexRuntime, codexRPCError} from '../codex-runtime.mjs';

for (const mode of ['fork','first','paged','busy','failure','empty']) test(`Codex retry: ${mode}`, async t => {
 const root=await mkdtemp(join(tmpdir(),'np-retry-'));t.after(()=>rm(root,{recursive:true,force:true}));
 const requests=[];let starts=0;
 const host={start:async()=>{},request:async(method,params)=>{
  requests.push({method,params});
  if(method==='thread/start')return {thread:{id:++starts===1?'original':'retry-first'}};
  if(method==='thread/turns/list'){
   if(mode==='empty')return {data:[]};
   if(mode==='busy')return {data:[{id:'latest',status:'inProgress'}]};
   if(mode==='first')return {data:[{id:'latest',status:'interrupted'}]};
   if(mode==='paged')return params.cursor?{data:[{id:'previous',status:'completed'}]}:{data:[{id:'latest',status:'failed'}],nextCursor:'next'};
   return {data:[{id:'latest',status:'interrupted'},{id:'previous',status:'completed'}]};
  }
  if(method==='thread/fork'){
   if(mode==='failure')throw codexRPCError(method,{code:-32600,message:'secret token and private paths'});
   return {thread:{id:'retry-fork'}};
  }
  throw new Error('Unexpected method '+method);
 }};
 const runtime=await createCodexRuntime({host,cwd:root,taskRoot:root,projectRoot:root,modelId:'deepseek-flash'});
 if(['busy','empty','failure'].includes(mode)){
  await assert.rejects(runtime.replaceLatest(), e=>e.code==='codex_retry_failed' && e.diagnostic.stage=== (mode==='failure'?'retry_fork':'retry_list'));
  assert.equal(runtime.threadID,'original');assert.equal((await readFile(join(root,'codex-thread-id'),'utf8')).trim(),'original');assert.equal(starts,1);
 }else{
  assert.equal(await runtime.replaceLatest(), 'latest');
  assert.equal(runtime.threadID,mode==='first'?'retry-first':'retry-fork');
  assert.equal((await readFile(join(root,'codex-thread-id'),'utf8')).trim(),runtime.threadID);
  assert.equal(runtime.modelSyncPending,true);
  if(mode!=='first'){
   const fork=requests.find(x=>x.method==='thread/fork').params;
   assert.equal(fork.lastTurnId,'previous');assert.equal(fork.threadId,'original');assert.equal(fork.approvalPolicy,'never');assert.equal(fork.cwd,root);
  }
 }
 assert.equal(requests.some(x=>x.method==='thread/rollback'),false);
});

test('Codex RPC diagnostics never contain upstream free text',()=>{
 const e=codexRPCError('thread/fork',{code:-32600,message:'Bearer SECRET /private/path prompt'});
 assert.deepEqual(e.diagnostic,{rpc_method:'thread/fork',rpc_code:-32600,rpc_reason:'rpc_rejected'});
 assert.doesNotMatch(JSON.stringify(e)+e.message,/SECRET|private|prompt/);
 assert.equal(codexRPCError('thread/rollback',{code:-32600,message:'paginated threads do not support thread/rollback'}).diagnostic.rpc_reason,'paginated_rollback_unsupported');
});
