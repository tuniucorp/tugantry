import test from "node:test";
import assert from "node:assert/strict";
import { createServer, request } from "node:http";
import { once, EventEmitter } from "node:events";
import { spawn } from "node:child_process";
import { requestWeComFileResult, withWeComFileRequest } from "../wecom-file-request.mjs";

async function server(t, handler) {
  const s = createServer(handler);
  s.listen(0, "127.0.0.1"); await once(s, "listening");
  t.after(() => { s.closeAllConnections(); return new Promise(resolve => s.close(resolve)); });
  return `http://127.0.0.1:${s.address().port}`;
}
const receipt = { status: "success", target: "self", operationId: "synthetic-operation" };

for (const fixture of ["success", "known", "malformed", "empty", "truncated", "network"]) test(`file CLI preserves ${fixture} outcome without retry`, async t => {
  let calls = 0;
  const url = await server(t, (req,res) => {
    calls++;
    if (fixture === "network") return req.socket.destroy();
    if (fixture === "truncated") { res.writeHead(200, { "content-length": "1000" }); res.write('{"status":'); return setTimeout(() => res.destroy(), 10); }
    res.writeHead(fixture === "known" ? 502 : 200, { "content-type": "application/json" });
    res.end(fixture === "success" ? JSON.stringify(receipt) : fixture === "known" ? '{"error":"wecom_media_upload_failed"}' : fixture === "empty" ? '{}' : 'invalid-json');
  });
  const child = spawn(process.execPath, [new URL("../wecom-proxy.mjs", import.meta.url).pathname, "file", "send-self", "--file", "test.txt"], {
    env: { ...process.env, TUGANTRY_WECOM_BROKER_URL: url }, stdio: ["ignore", "pipe", "pipe"],
  });
  let stdout = "", stderr = "";
  child.stdout.on("data", x => { stdout += x; }); child.stderr.on("data", x => { stderr += x; });
  const [code] = await once(child, "close");
  assert.equal(calls, 1);
  if (fixture === "success") { assert.equal(code, 0); assert.deepEqual(JSON.parse(stdout), receipt); }
  else { assert.equal(code, 64); assert.equal(stdout, ""); assert.equal(stderr.trim(), fixture === "known" ? "wecom_media_upload_failed" : "wecom_file_result_unknown"); }
});

test("normal IncomingMessage close does not abort a file, aborted response does", async () => {
  for (const disconnected of [false, true]) {
    const req = new EventEmitter(), res = new EventEmitter();
    res.writableFinished = false;
    await withWeComFileRequest(req,res, async signal => {
      req.emit("close"); assert.equal(signal.aborted, false);
      if (!disconnected) res.writableFinished = true;
      res.emit("close"); assert.equal(signal.aborted, disconnected);
    });
    assert.equal(res.listenerCount("close"), 0); assert.equal(req.listenerCount("aborted"), 0);
  }
});

test("HTTP caller disconnect cancels the in-flight Backend request after body completion", async t => {
  let announce, cancelled;
  const received = new Promise(resolve => { announce = resolve; });
  const stopped = new Promise(resolve => { cancelled = resolve; });
  let calls = 0;
  const backend = await server(t, (req,res) => {
    calls++;
    req.resume(); req.once("end", announce);
    res.once("close", cancelled);
  });
  const runtime = await server(t, async (req,res) => {
    for await (const _ of req) {} // completed request body is not cancellation
    try { await withWeComFileRequest(req,res, signal => requestWeComFileResult(backend, { method: "POST", body: "{}", signal })); }
    catch (error) { assert.equal(error.message, "wecom_file_result_unknown"); }
    if (!res.destroyed) res.end();
  });
  const caller = request(runtime, { method: "POST" });
  caller.on("error", () => {}); caller.end("{}");
  await received; caller.destroy();
  await Promise.race([stopped, new Promise((_,reject) => { const timer = setTimeout(() => reject(new Error("cancellation missing")), 1000); timer.unref(); })]);
  assert.equal(calls, 1);
});
