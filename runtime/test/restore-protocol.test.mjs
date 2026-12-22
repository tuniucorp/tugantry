import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, mkdir, rm, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { NavigationStore } from "../navigation-store.mjs";
import { inspectRecoveryWorkspace } from "../restore-inspect.mjs";
import { readSupervisorPort } from "./helpers/supervisor-port.mjs";

test("maintenance inventory detects business file changes without exposing paths or contents", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "restore-inventory-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const store = await NavigationStore.open(root); store.close();
  await mkdir(join(root,"projects"));
  await writeFile(join(root,"projects/private.txt"),"private business data");
  const first = await inspectRecoveryWorkspace(root);
  const second = await inspectRecoveryWorkspace(root);
  assert.deepEqual(first,second);
  assert.equal(first.files.files,1);
  assert.ok(!JSON.stringify(first).includes("private"));
  await writeFile(join(root,"projects/private.txt"),"changed business data");
  const changed=await inspectRecoveryWorkspace(root);
  assert.equal(changed.navigation.digest,first.navigation.digest);
  assert.notEqual(changed.files.digest,first.files.digest);
  await mkdir(join(root,"projects/empty-folder"));
  const directoryChanged = await inspectRecoveryWorkspace(root);
  assert.notEqual(directoryChanged.files.digest, changed.files.digest);
});

test("real Bridge authenticates restoration and blocks navigation until exact activation", { timeout: 20000 }, async (t) => {
  const root=await mkdtemp(join(tmpdir(),"restore-protocol-"));
  const store=await NavigationStore.open(root);store.close();
  await mkdir(join(root,"home"));
  const token="isolated-test-bridge-token-long-enough";
  const principal="restore-test-owner";
  const child=spawn(process.execPath,[new URL("../bridge.mjs",import.meta.url).pathname],{cwd:root,env:{PATH:process.env.PATH,HOME:join(root,"home"),PORT:"0",PI_WORKSPACE:root,RESOURCE_KEY:principal,BRIDGE_TOKEN:token,TUGANTRY_RUNTIME_ENGINE:"pi",TUGANTRY_MODEL_PROVIDER:"litellm",TUGANTRY_MODEL_ID:"deepseek-flash",TUGANTRY_LITELLM_MODELS:"deepseek-flash",TUGANTRY_LITELLM_BASE_URL:"https://litellm.example/v1",TUGANTRY_LITELLM_API_KEY:"isolated-test-no-real-key",TUGANTRY_STORAGE_RESTORE_REQUIRED:"1"},stdio:["ignore","pipe","pipe"]});
  let output="";child.stdout.on("data",chunk=>output+=chunk);child.stderr.on("data",chunk=>output+=chunk);
  t.after(async()=>{if(child.exitCode===null){child.kill("SIGTERM");await once(child,"exit");}await rm(root,{recursive:true,force:true});});
  let base;
  let ready=false;
  for(let i=0;i<100;i++){
    if(child.exitCode!==null)assert.fail(`Bridge exited before readiness: ${output.slice(-2000)}`);
    const port=readSupervisorPort(output);
    if(port!==undefined){
      base=`http://127.0.0.1:${port}`;
      try{ready=(await fetch(base+"/readyz")).ok;}catch{}
    }
    if(ready)break;
    await new Promise(resolve=>setTimeout(resolve,50));
  }
  assert.ok(ready,`Bridge readiness unavailable: ${output.slice(-2000)}`);
  const attempt="1".repeat(32);
  const headers={authorization:`Bearer ${token}`,"x-tugantry-principal":principal,"x-tugantry-restore-attempt":attempt};
  assert.equal((await fetch(base+"/v1/storage/restore-check")).status,401);
  assert.equal((await fetch(base+"/v1/storage/restore-check",{headers:{...headers,"x-tugantry-principal":"another-owner"}})).status,403);
  const dbPath=join(root,".tugantry/state/navigation.db");
  const before=await readFile(dbPath);
  assert.equal((await fetch(base+"/v1/navigation",{headers})).status,425);
  const checked=await fetch(base+"/v1/storage/restore-check",{headers});assert.equal(checked.status,200);
  const proof=await checked.json();assert.equal(proof.projects,0);
  assert.deepEqual(await readFile(dbPath),before);
  const post=(body)=>fetch(base+"/v1/storage/restore-activate",{method:"POST",headers:{...headers,"content-type":"application/json"},body:JSON.stringify(body)});
  assert.equal((await post(null)).status,400);
  assert.equal((await fetch(base+"/v1/storage/restore-activate",{method:"POST",headers:{...headers,"content-type":"application/json"},body:"{"})).status,400);
  assert.equal((await fetch(base+"/readyz")).status,200);
  assert.equal((await post({attemptId:"2".repeat(32),digest:proof.digest})).status,409);
  assert.equal((await fetch(base+"/v1/navigation",{headers})).status,425);
  assert.equal((await post({attemptId:attempt,digest:proof.digest})).status,200);
  assert.equal((await post({attemptId:attempt,digest:proof.digest})).status,200);
  const navigation=await fetch(base+"/v1/navigation",{headers});assert.equal(navigation.status,200);
  assert.deepEqual((await navigation.json()).projects,[]);
});
