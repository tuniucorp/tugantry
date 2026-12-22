import test from "node:test";
import assert from "node:assert/strict";
import { WebSocketServer } from "ws";
import { createServer } from "node:net";
import { request } from "node:http";
import { once } from "node:events";
import { spawn } from "node:child_process";
import { mkdtemp, readdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createHash } from "node:crypto";
import { setTimeout as delay } from "node:timers/promises";

async function start(t) {
  const root = await mkdtemp(join(tmpdir(), "wecom-server-"));
  const peer = new WebSocketServer({ port: 0, host: "127.0.0.1" });
  await once(peer, "listening");
  const frames = [];
  let hold = "";
  peer.on("connection", socket => socket.on("message", data => {
    const f = JSON.parse(data); frames.push(f);
    if (f.cmd === hold) return;
    const body = f.cmd === "aibot_upload_media_init" ? { upload_id: "u" } : f.cmd === "aibot_upload_media_finish" ? { type: "file", media_id: "m" } : undefined;
    socket.send(JSON.stringify({ headers: f.headers, errcode: 0, body }));
  }));
  const reserved = createServer(); reserved.listen(0, "127.0.0.1"); await once(reserved, "listening");
  const port = reserved.address().port; await new Promise(resolve => reserved.close(resolve));
  const token = "synthetic-worker-token-01234567890";
  const child = spawn(process.execPath, ["--import", new URL("./test-support/server-preload.mjs", import.meta.url).pathname, new URL("./server.mjs", import.meta.url).pathname], {
    env: { PATH: process.env.PATH, PORT: String(port), WECOM_WORKER_TOKEN: token, WECOM_BOT_ID: "synthetic", WECOM_BOT_SECRET: "synthetic-secret", WECOM_EXECUTABLE: "/usr/bin/true",
      WECOM_TEST_ROOT: root, WECOM_TEST_PEER: `ws://127.0.0.1:${peer.address().port}` }, stdio: ["ignore", "pipe", "pipe"],
  });
  let output = ""; child.stdout.on("data", x => { output += x; }); child.stderr.on("data", x => { output += x; });
  const closed = once(child,"close");
  t.after(async () => {
    child.kill("SIGTERM");
    const timer = setTimeout(() => child.kill("SIGKILL"), 3000);
    await closed; clearTimeout(timer);
    for (const socket of peer.clients) socket.terminate();
    await new Promise(resolve => peer.close(resolve));
    await rm(root,{recursive:true,force:true});
  });
  const url = `http://127.0.0.1:${port}`;
  for (let i=0;;i++) {
    if (await fetch(url+"/readyz").then(r=>r.ok,()=>false)) break;
    if (i>150 || child.exitCode !== null) throw new Error(`worker startup failed: ${output}`);
    await delay(20);
  }
  const headers = { authorization: `Bearer ${token}`, "content-type":"application/json" };
  const call = (body, extra = {}) => fetch(url+"/v1/execute", { method:"POST", headers:{...headers,...extra}, body: JSON.stringify(body) });
  const file = { name:"x.txt", dataBase64:Buffer.from("x").toString("base64"), sha256:createHash("sha256").update("x").digest("hex") };
  const staged = await (await call({principal:"synthetic",argv:["tugantry","file","stage"],file})).json();
  const stageId = JSON.parse(staged.stdout).stageId;
  const input = { principal:"synthetic",argv:["tugantry","file","send-staged","--json",JSON.stringify({target_id:"user",msg_type:"file"})], file:{name:file.name,sha256:file.sha256,dataBase64:"",stageId} };
  return { child, closed, root, url, headers, input, frames, call, output:()=>output, hold:cmd=>{hold=cmd;} };
}

test("actual Worker keeps old Backend compatibility, rejects invalid budgets and cleans consumed stages", async t => {
  const s = await start(t);
  assert.equal((await s.call(s.input, { "x-tugantry-wecom-budget-ms":"invalid" })).status,400);
  const response = await s.call(s.input); // old Backend, no header
  assert.equal(response.status,200); assert.equal(JSON.parse((await response.json()).stdout).success,true);
  assert.equal(s.frames.filter(f=>f.cmd==="aibot_send_msg").length,1);
  assert.deepEqual(await readdir(join(s.root,"files")),[]);
  s.child.kill("SIGTERM"); assert.deepEqual(await s.closed,[0,null]);
});

for (const stop of ["disconnect", "shutdown"]) test(`actual Worker ${stop} drains upload, releases slot and never sends`, async t => {
  const s = await start(t); s.hold("aibot_upload_media_init");
  const caller = request(s.url+"/v1/execute",{method:"POST",headers:s.headers});
  caller.on("error",()=>{}); caller.end(JSON.stringify(s.input));
  for(let i=0; !s.frames.some(f=>f.cmd==="aibot_upload_media_init"); i++) { if(i>100)throw new Error("no upload"); await delay(10); }
  if(stop==="shutdown") { s.child.kill("SIGTERM"); assert.deepEqual(await s.closed,[0,null]); caller.destroy(); }
  else {
    caller.destroy();
    for(let i=0; (await readdir(join(s.root,"files"))).length; i++) { if(i>100)throw new Error("stage not cleaned"); await delay(10); }
    s.hold("");
    const response = await s.call({principal:"synthetic",argv:["identity","whoami"]});
    assert.equal(response.status,200); // busy slot recovered
  }
  assert.equal(s.frames.filter(f=>f.cmd==="aibot_send_msg").length,0);
  assert.ok(!s.output().includes("synthetic-secret"));
});

test("unfinished execute body expires within its trusted budget and releases the slot", async t => {
  const s = await start(t);
  const caller = request(s.url+"/v1/execute", { method:"POST", headers:{ ...s.headers, "x-tugantry-wecom-budget-ms":"100" } });
  const stopped = new Promise(resolve => { caller.on("error",resolve); caller.on("close",resolve); });
  caller.write('{"principal":"synthetic",');
  await Promise.race([stopped, delay(2000).then(()=>{throw new Error("incomplete body was not stopped");})]);
  assert.equal(s.frames.filter(f=>f.cmd.startsWith("aibot_upload_media") || f.cmd==="aibot_send_msg").length,0);
  assert.equal((await s.call({principal:"synthetic",argv:["identity","whoami"]})).status,200);
});
