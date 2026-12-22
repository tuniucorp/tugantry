import test from "node:test";
import assert from "node:assert/strict";
import {loadModelCompatibleWorkspace} from "./workspace-model-recovery.mjs";

const mismatch = () => Response.json({error:"runtime_personal_model_unsupported"}, {status:409});
test("only explicit incompatibility requests an update and retries the bootstrap once", async () => {
  let reads=0, updates=0;
  const result=await loadModelCompatibleWorkspace(async()=>++reads===1?mismatch():Response.json({projects:[]}),async()=>{updates++;return Response.json({updated:true})},()=>{});
  assert.equal(reads,2); assert.equal(updates,1); assert.equal(result.response.status,200);
});
test("generic errors do not restart the runtime", async () => {
  for(const status of [200,403,409,503]) {
    const result=await loadModelCompatibleWorkspace(async()=>Response.json({}, {status}),assert.fail,assert.fail);
    assert.equal(result.updated,false);
  }
});
test("busy runtime is not disturbed again", async () => {
  for(const body of [{error:"runtime_busy"}]) {
    let reads=0;
    await assert.rejects(loadModelCompatibleWorkspace(async()=>{reads++;return mismatch()},async()=>Response.json(body),()=>{}));
    assert.equal(reads,1);
  }
});
test("ambiguous updates reconcile via one workspace read without repeating the mutation", async () => {
  for (const update of [()=>Response.json({}, {status:503}),()=>Response.json({updated:false}),()=>{throw new Error("network")}]) {
    let reads=0, posts=0;
    const verified=await loadModelCompatibleWorkspace(async()=>++reads===1?mismatch():Response.json({projects:[]}),async()=>{posts++;return update()},()=>{});
    assert.equal(verified.response.status,200);assert.equal(reads,2);assert.equal(posts,1);
  }
  await assert.rejects(loadModelCompatibleWorkspace(async()=>mismatch(),async()=>Response.json({updated:false}),()=>{}),/未能确认/);
});
