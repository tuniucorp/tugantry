import assert from "node:assert/strict";
import test from "node:test";
import { SCMPRContinuation, scmPreparationIncomplete } from "../scm-pr-continuation.mjs";

function fixture() {
  let names = ["bash", "read", "write"];
  const control = new SCMPRContinuation();
  control.attach({
    getActiveToolNames: () => [...names],
    setActiveToolsByName: selected => { names = [...selected]; },
    agent: { state: { tools: [] } },
  }, "/fixture");
  const run = control.start("a".repeat(32), new AbortController().signal, "准备 PR 预览");
  const progress = { diffKey: "fixed", generation: "one", readThrough: 16, totalBytes: 64, paged: true };
  control.progress(run, progress, "prepare-pr");
  const call = id => {
    let signal, resolve;
    const complete = control.executeBash(id, undefined, scoped => {
      signal = scoped;
      return new Promise(done => {
        resolve = done;
        scoped.addEventListener("abort", () => done("underlying invocation ended"), { once: true });
      });
    });
    return { complete, signal, resolve };
  };
  return { control, run, progress, call, names: () => names,
    reject: (scriptCallId, runId = run.runId) => control.scriptReadRejected(control.current, { scriptCallId, runId }) };
}

test("SCM rejection can interrupt only the bound invocation and Run", async () => {
  const f = fixture(), first = f.call("first"), parallel = f.call("parallel");
  assert.equal(f.reject("unknown"), false);
  assert.equal(f.reject("first", "b".repeat(32)), false);
  assert.equal(first.signal.aborted, false);
  assert.equal(f.reject("first"), false);
  assert.equal(f.reject("first"), true);
  assert.equal(first.signal.aborted, true);
  assert.equal(parallel.signal.aborted, false);
  assert.deepEqual(f.names(), ["scm_continue_pr_reading"]);
  assert.match((await first.complete).content[0].text, /读取脚本连续被拒绝/);
  parallel.resolve("parallel result");
  assert.equal(await parallel.complete, "parallel result");
  assert.equal(f.run.bashExecutions.size, 0);
});

test("real cursor progress resets consecutive rejections within the same script", async () => {
  const f = fixture(), call = f.call("first");
  assert.equal(f.reject("first"), false);
  f.control.progress(f.run, { ...f.progress, readThrough: 32 }, "prepare-pr");
  assert.equal(f.reject("first"), false);
  assert.equal(call.signal.aborted, false);
  assert.equal(f.reject("first"), true);
  await call.complete;
});

test("a stopped read script cannot turn an authorization failure into recovery", async () => {
  const f = fixture(), call = f.call("first");
  f.control.failed(f.run, "gitea_not_authorized");
  assert.equal(f.reject("first"), false);
  assert.equal(f.reject("first"), true);
  await assert.rejects(call.complete, new RegExp(scmPreparationIncomplete));
  assert.equal(f.run.failed, true);
  assert.deepEqual(f.names(), []);
});
