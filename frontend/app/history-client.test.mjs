import test from "node:test";
import assert from "node:assert/strict";
import { appendHistoryDetail, loadPiHistory, loadPiConversation, loadPiConversationDetail } from "./history-client.mjs";

const ready = { formatVersion: 2, state: "ready", snapshot: "snapshot", turns: [{ id: "turn", message: "", events: [] }] };

test("Pi retries indexing and requires a versioned, explicit result", async () => {
  const paths = [];
  const result = await loadPiHistory("task", async path => {
    paths.push(path);
    return paths.length === 1 ? Response.json({ formatVersion: 2, state: "indexing" }, { status: 202 }) : Response.json(ready);
  }, undefined, "", false, { wait: async () => {} });
  assert.equal(result.turns.length, 1);
  assert.deepEqual(paths, Array(2).fill("/api/v1/tasks/task/history?limit=6&format=cursor-v2"));
  await assert.rejects(loadPiHistory("task", async () => Response.json({ turns: [] })), { code: "history_runtime_update_required" });
  const empty = await loadPiHistory("task", async () => Response.json({ ...ready, turns: [], state: "empty" }));
  assert.deepEqual(empty.turns, []);
});

test("a visible first page recovers one changed snapshot within its original polling window", async () => {
  const indexing = () => Response.json({ formatVersion: 3, state: "indexing" }, { status: 202 });
  const conflict = () => Response.json({ error: "history_snapshot_expired" }, { status: 409 });
  const steps = [indexing, conflict, indexing, () => Response.json({ ...ready, formatVersion: 3 })];
  const paths = [];
  let now = 0;
  const options = { retryInitialSnapshot: true, preferV3: true, now: () => now, wait: async ms => { now += ms; } };
  const page = await loadPiHistory("task", async path => { paths.push(path); return steps.shift()(); }, undefined, "", false, options);
  assert.equal(page.snapshot, "snapshot");
  assert.deepEqual(paths, Array(4).fill("/api/v1/tasks/task/history?limit=6&format=cursor-v2&prefer=cursor-v3"));
  assert.equal(now, 4000);
  let reads = 0;
  await assert.rejects(loadPiConversation("task", async () => { reads++; return conflict(); }, undefined, "", undefined, true),
    { code: "history_snapshot_expired", status: 409 });
  assert.equal(reads, 2);
});

test("snapshot recovery is limited to an opted-in first page and the exact conflict", async () => {
  for (const [before, detail, optIn, status, code] of [
    ["", false, false, 409, "history_snapshot_expired"], ["older", false, true, 409, "history_snapshot_expired"],
    ["part", true, true, 409, "history_snapshot_expired"], ["", false, true, 409, "runtime_engine_mismatch"],
    ["", false, true, 403, "forbidden"], ["", false, true, 503, "history_incomplete"],
  ]) {
    let reads = 0;
    const fetcher = async () => { reads++; return Response.json({ error: code }, { status }); };
    await assert.rejects(loadPiHistory("task", fetcher, undefined, before, detail, { retryInitialSnapshot: optIn }), { code, status });
    assert.equal(reads, 1);
  }
  const conflict = () => Response.json({ error: "history_snapshot_expired" }, { status: 409 });
  let now = 0, reads = 0;
  await assert.rejects(loadPiHistory("task", async () => { reads++; now = 30_000; return conflict(); }, undefined, "", false,
    { now: () => now, retryInitialSnapshot: true }), { code: "history_snapshot_expired", status: 409 });
  assert.equal(reads, 1);
  const controller = new AbortController();
  reads = 0;
  await assert.rejects(loadPiConversation("task", async () => { reads++; controller.abort(); return conflict(); },
    controller.signal, "", undefined, true), { name: "AbortError" });
  assert.equal(reads, 1);
});

test("a queued snapshot retry checks its deadline and page visibility before sending", async t => {
  const tab = { visibilityState: "visible" };
  globalThis.document = tab;
  t.after(() => { delete globalThis.document; });
  for (const condition of ["expired", "hidden"]) {
    let now = 0, reads = 0;
    tab.visibilityState = "visible";
    const conflict = Promise.withResolvers(), release = Promise.withResolvers(), thirdStarted = Promise.withResolvers();
    const first = loadPiHistory("first", async () => {
      reads++;
      await conflict.promise;
      return Response.json({ error: "history_snapshot_expired" }, { status: 409 });
    }, undefined, "", false, { retryInitialSnapshot: true, now: () => now });
    const block = async () => { await release.promise; return Response.json(ready); };
    const second = loadPiConversation("second", block);
    const third = loadPiConversation("third", () => { thirdStarted.resolve(); return block(); });
    const failure = assert.rejects(first, { code: "history_snapshot_expired" });
    conflict.resolve();
    await thirdStarted.promise;
    await new Promise(resolve => setImmediate(resolve));
    if (condition === "expired") now = 30_001;
    else tab.visibilityState = "hidden";
    release.resolve();
    await Promise.all([second, third, failure]);
    assert.equal(reads, 1);
  }
});

test("detail is requested separately and enforces position and turn identity", async () => {
  const preview = { id: "turn", message: "开", events: [], fragment: { position: 0 }, detailCursor: "a+b" };
  const piece = { ...preview, message: "始", fragment: { position: 1 }, detailCursor: undefined };
  const detail = await loadPiHistory("task", async path => {
    assert.equal(path, "/api/v1/tasks/task/history/detail?cursor=a%2Bb");
    return Response.json({ ...ready, turns: [piece] });
  }, undefined, preview.detailCursor, true);
  assert.equal(appendHistoryDetail(preview, detail.turns).message, "开始");
  assert.equal(preview.message, "开");
  assert.throws(() => appendHistoryDetail(preview, [{ ...piece, id: "different" }]));
  assert.throws(() => appendHistoryDetail(preview, [{ ...piece, fragment: { position: 2 } }]));
  await assert.rejects(loadPiHistory("task", async () => Response.json({ error: "history_snapshot_expired" }, { status: 409 }), undefined, preview.detailCursor, true), { code: "history_snapshot_expired" });
});

test("conversation negotiates v3 once and keeps old Runtime v2 without a probing failure", async () => {
  for (const formatVersion of [2, 3]) {
    const paths = [];
    const page = await loadPiConversation("task", async path => {
      paths.push(path); return Response.json({ ...ready, formatVersion });
    });
    assert.equal(page.formatVersion, formatVersion);
    assert.deepEqual(paths, ["/api/v1/tasks/task/history?limit=6&format=cursor-v2&prefer=cursor-v3"]);
    await loadPiConversation("task", async path => {
      assert.equal(path, `/api/v1/tasks/task/history?limit=6&format=cursor-v${formatVersion}&before=older`);
      return Response.json({ ...ready, formatVersion });
    }, undefined, "older", formatVersion);
  }
});

test("content and process are separately authorized reads with a matching cursor acknowledgement", async () => {
  for (const section of ["content", "process"]) {
    await loadPiConversationDetail("task", async path => {
      assert.equal(path, `/api/v1/tasks/task/history/detail?cursor=cursor&format=cursor-v3&section=${section}`);
      return Response.json({ ...ready, formatVersion: 3, turns: [{ ...ready.turns[0], readCursor: "cursor" }] });
    }, undefined, "cursor", section);
  }
  await assert.rejects(loadPiConversationDetail("task", async () => Response.json({ ...ready, formatVersion: 3 }), undefined, "cursor"));
  await assert.rejects(loadPiConversationDetail("task", async () => Response.json({ error: "task_not_found" }, { status: 404 }), undefined, "cursor"), { code: "task_not_found", status: 404 });
});

test("at most two reads run together and aborting a queued task does not send its request", async () => {
  const waiting = [], paths = [];
  const fetcher = path => new Promise(resolve => { paths.push(path); waiting.push(() => resolve(Response.json(ready))); });
  const first = loadPiConversation("first", fetcher);
  const second = loadPiConversation("second", fetcher);
  const controller = new AbortController();
  const cancelled = loadPiConversation("cancelled", fetcher, controller.signal);
  const rejection = assert.rejects(cancelled, { name: "AbortError" });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(paths.length, 2);
  controller.abort(); await rejection;
  waiting.forEach(resolve => resolve());
  await Promise.all([first, second]);
  assert.equal(paths.length, 2);
});
