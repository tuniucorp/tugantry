import test from "node:test";
import assert from "node:assert/strict";
import { createWeComStream } from "./stream.mjs";
import { createPeer } from "./test-support/peer.mjs";

test("real SDK accepts a six-second chunk ACK without repeating chunks", { timeout: 25_000 }, async t => {
  const peer = await createPeer(t, (frame, ack) => ack(frame.cmd === "aibot_upload_media_chunk" ? 6000 : 0));
  const stream = createWeComStream({ client: peer.client });
  peer.client.emit("authenticated");
  const result = await stream.uploadFile(Buffer.alloc(1_258_291, 65), "test.txt");
  assert.equal(result.media_id, "synthetic-media");
  assert.equal(peer.frames.filter(f => f.cmd === "aibot_upload_media_chunk").length, 3);
  assert.equal(peer.frames.filter(f => f.cmd === "aibot_upload_media_finish").length, 1);
});

const commands = { init: "aibot_upload_media_init", chunk: "aibot_upload_media_chunk", finish: "aibot_upload_media_finish", send: "aibot_send_msg" };
const control = (budget = 3000, extra = {}) => ({ deadlineAt: performance.now() + budget, ackTimeoutMs: 1000, ...extra });
const upload = (peer, options = {}) => peer.client.uploadMedia(Buffer.alloc(1_258_291, 65), { type: "file", filename: "test.txt", requestControl: control(3000, options) });
const count = (peer, cmd) => peer.frames.filter(f => f.cmd === commands[cmd]).length;

for (const size of [31, 524287, 524288, 524289, 1258291, 20 * 1024 * 1024]) {
  test(`actual wire preserves chunk bytes and one final send: ${size}`, async t => {
    const peer = await createPeer(t);
    const stream = createWeComStream({ client: peer.client });
    peer.client.emit("authenticated");
    const data = Buffer.alloc(size, 65);
    const media = await stream.uploadFile(data, "test.txt");
    await stream.sendFile("synthetic-user", media.media_id);
    const chunks = peer.frames.filter(f => f.cmd === commands.chunk).sort((a,b) => a.body.chunk_index-b.body.chunk_index);
    assert.deepEqual(Buffer.concat(chunks.map(f => Buffer.from(f.body.base64_data, "base64"))), data);
    assert.equal(chunks.length, Math.ceil(size / 524288));
    assert.equal(count(peer, "send"), 1);
    if (size === 20 * 1024 * 1024) {
      await assert.rejects(stream.uploadFile(Buffer.alloc(size + 1), "test.txt"), /invalid_wecom_file/);
      assert.equal(count(peer, "init"), 1);
    }
  });
}

test("all upload phases accept six- and fourteen-second ACKs", { concurrency: 6, timeout: 20000 }, async t => {
  await Promise.all([6000, 14000].flatMap(delay => ["init", "chunk", "finish"].map(phase => t.test(`${phase} ${delay}`, async t => {
    const peer = await createPeer(t, (f, ack) => ack(f.cmd === commands[phase] ? delay : 0));
    const metrics = [];
    await upload(peer, { deadlineAt: performance.now() + 19000, ackTimeoutMs: 15000, onMetric: e => metrics.push(e) });
    assert.equal(count(peer, "chunk"), 3);
    assert.equal(metrics.filter(e => e.outcome === "retry").length, 0);
  }))));
});

for (const phase of ["init", "chunk", "finish"]) {
  test(`explicit ${phase} rejection stops upload without retry or send`, async t => {
    const peer = await createPeer(t, (f, ack) => ack(0, f.cmd === commands[phase] ? 850003 : 0));
    await assert.rejects(upload(peer), e => e.kind === "ack_rejected" && e.errcode === 850003);
    assert.equal(count(peer, "send"), 0);
    assert.equal(count(peer, "finish"), phase === "finish" ? 1 : 0);
    assert.ok(count(peer, "chunk") <= 3);
    assert.equal(peer.client.wsManager.pendingAcks.size, 0);
  });
  for (const stop of ["abort", "disconnect"]) test(`${stop} at ${phase} drains owned ACKs and stops later phases`, async t => {
    const controller = new AbortController();
    const peer = await createPeer(t, (f, ack, socket) => {
      if (f.cmd !== commands[phase]) return ack();
      if (stop === "abort") controller.abort(); else socket.terminate();
    });
    await assert.rejects(upload(peer, { signal: controller.signal }), e => e.kind === (stop === "abort" ? "aborted" : "disconnected"));
    assert.equal(peer.client.wsManager.pendingAcks.size, 0);
    assert.equal(peer.client.wsManager.replyQueues.size, 0);
    assert.equal(count(peer, "send"), 0);
    assert.equal(count(peer, "finish"), phase === "finish" ? 1 : 0);
  });
}

test("a missing chunk ACK fails once without enqueueing a duplicate chunk", async t => {
  const peer = await createPeer(t, (f, ack) => { if (f.cmd !== commands.chunk) ack(); });
  await assert.rejects(peer.client.uploadMedia(Buffer.from("x"), { type: "file", filename: "x.txt", requestControl: control(6500) }), e => e.kind === "ack_timeout");
  assert.equal(count(peer, "chunk"), 1);
  assert.equal(count(peer, "finish"), 0);
  assert.equal(peer.client.wsManager.pendingAcks.size, 0);
});

test("absolute deadline ends an upload even when ACK allowance is longer", async t => {
  const peer = await createPeer(t, () => {});
  const started = performance.now();
  await assert.rejects(upload(peer, { deadlineAt: started + 80, ackTimeoutMs: 15000 }), e => e.kind === "budget_exhausted");
  assert.ok(performance.now() - started < 1000);
  assert.equal(count(peer, "chunk"), 0);
  assert.equal(peer.client.wsManager.pendingAcks.size, 0);
});

test("a late ACK is counted but cannot complete or resend an expired request", async t => {
  const events = [];
  const peer = await createPeer(t, (_f, ack) => ack(250));
  await assert.rejects(upload(peer, { ackTimeoutMs: 100, onMetric: e => events.push(e) }), e => e.kind === "ack_timeout");
  await new Promise(resolve => setTimeout(resolve, 500));
  assert.equal(events.filter(e => e.outcome === "late_ack").length, 1);
  assert.equal(count(peer, "chunk"), 0);
  assert.equal(peer.client.wsManager.tugantryLateAcks.size, 0);
});

test("chunk timeout ignores its later ACK and never restarts the upload", async t => {
  const peer = await createPeer(t, (f, ack) => ack(f.cmd === commands.chunk ? 250 : 0));
  const events = [];
  await assert.rejects(peer.client.uploadMedia(Buffer.from("x"), { type: "file", filename: "x.txt", requestControl: control(2000, { ackTimeoutMs: 100, onMetric: e => events.push(e) }) }), e => e.kind === "ack_timeout");
  await new Promise(resolve => setTimeout(resolve, 350));
  assert.equal(count(peer, "chunk"), 1);
  assert.equal(count(peer, "finish"), 0);
  assert.equal(count(peer, "send"), 0);
  assert.equal(events.filter(e => e.outcome === "retry").length, 0);
  assert.equal(events.filter(e => e.outcome === "late_ack").length, 1);
  assert.equal(events.find(e => e.outcome === "late_ack").errcode, 0);
  assert.equal(events.find(e => e.outcome === "late_ack").chunkIndex, 0);
  await peer.client.sendMessage("user", { msgtype: "markdown", markdown: { content: "still connected" } });
});

test("canceling queued file frame never transmits it or duplicates the unrelated head", async t => {
  const peer = await createPeer(t, (_f, ack) => ack(60));
  const manager = peer.client.wsManager;
  const first = manager.sendReply("shared-synthetic-id", { text: "normal" });
  const controller = new AbortController();
  const queued = manager.sendReply("shared-synthetic-id", { file: "must-not-send" }, commands.send, control(3000, { signal: controller.signal }));
  controller.abort();
  await assert.rejects(queued, e => e.kind === "aborted");
  await first;
  assert.equal(peer.frames.filter(f => f.headers.req_id === "shared-synthetic-id").length, 1);
  assert.equal(manager.pendingAcks.size, 0);
});

test("disconnect rejects all consecutive queued file requests", async t => {
  const peer = await createPeer(t, () => {});
  const manager = peer.client.wsManager;
  const promises = Array.from({ length: 4 }, () => manager.sendReply("queued-id", {}, commands.send, control()));
  const all = Promise.allSettled(promises);
  peer.client.disconnect();
  assert.ok((await all).every(r => r.status === "rejected" && r.reason.kind === "disconnected"));
  assert.equal(manager.replyQueues.size, 0);
  assert.equal(manager.pendingAcks.size, 0);
});

test("canceling a written final send reports abort and never resends; text still works", async t => {
  const controller = new AbortController();
  const peer = await createPeer(t, (f, ack) => { if (f.body?.msgtype === "file") controller.abort(); else ack(); });
  await assert.rejects(peer.client.sendMediaMessage("user", "file", "media", undefined, control(3000, { signal: controller.signal })), e => e.kind === "aborted");
  await peer.client.sendMessage("user", { msgtype: "markdown", markdown: { content: "ordinary" } });
  assert.equal(peer.frames.filter(f => f.body?.msgtype === "file").length, 1);
  assert.equal(peer.client.wsManager.replyAckTimeout, 5000);
});

test("late ACK tombstones are bounded and do not retain file bodies", async t => {
  const peer = await createPeer(t, () => {});
  const manager = peer.client.wsManager;
  const outcomes = await Promise.allSettled(Array.from({ length: 1100 }, (_, i) => manager.sendReply(`bounded-${i}`, { secret: "no-retention" }, commands.send, control(4000, { ackTimeoutMs: 50 }))));
  assert.ok(outcomes.every(r => r.status === "rejected"));
  assert.equal(manager.tugantryLateAcks.size, 1024);
  for (const value of manager.tugantryLateAcks.values()) assert.deepEqual(Object.keys(value).sort(), ["chunkIndex", "onMetric", "phase", "startedAt", "timer"]);
});

test("ESM bundle exposes the same actual wire upload control", async t => {
  const esm = await import(new URL("./index.esm.js", import.meta.resolve("@wecom/aibot-node-sdk")));
  assert.equal(esm.WSClient.tugantryCompatibility, "1.0.7-tugantry.2");
  const peer = await createPeer(t, (_f, ack) => ack(), esm.WSClient);
  assert.equal((await upload(peer)).media_id, "synthetic-media");
});

for (const errcode of [0, 40007, undefined, "secret-code"]) {
  test(`late ACK retains only a numeric result classification: ${String(errcode)}`, async t => {
    const events = [];
    const peer = await createPeer(t, (frame, ack) => ack(200, 0, { errcode, errmsg: "private-upstream-text" }));
    await assert.rejects(upload(peer, { ackTimeoutMs: 50, onMetric: event => events.push(event) }), error => error.kind === "ack_timeout");
    await new Promise(resolve => setTimeout(resolve, 300));
    const late = events.filter(event => event.outcome === "late_ack");
    assert.equal(late.length, 1);
    assert.equal(late[0].errcode, Number.isSafeInteger(errcode) ? errcode : undefined);
    assert.equal(count(peer, "chunk"), 0);
    assert.equal(count(peer, "finish"), 0);
    assert.equal(count(peer, "send"), 0);
    assert.ok(!JSON.stringify(events).includes("private-upstream-text"));
    assert.ok(!JSON.stringify(events).includes("secret-code"));
  });
}

test("slow chunks honor a shorter remaining upload budget without retry or final send", async t => {
  const controller = new AbortController();
  const events = [];
  const peer = await createPeer(t, (frame, ack) => ack(frame.cmd === commands.chunk ? 250 : 0));
  await assert.rejects(upload(peer, { deadlineAt: performance.now() + 100, signal: controller.signal, ackTimeoutMs: 40000, onMetric: event => events.push(event) }), error => error.kind === "budget_exhausted");
  await new Promise(resolve => setTimeout(resolve, 350));
  assert.equal(count(peer, "chunk"), 3);
  assert.equal(count(peer, "finish"), 0);
  assert.equal(count(peer, "send"), 0);
  assert.equal(events.filter(event => event.outcome === "retry").length, 0);
  assert.equal(events.filter(event => event.outcome === "late_ack").length, 3);
  assert.equal(peer.client.wsManager.pendingAcks.size, 0);
  assert.equal(peer.client.wsManager.replyQueues.size, 0);
});

test("wire diagnostics separate queue and local write time without retaining frames", async t => {
  const peer = await createPeer(t);
  const events = [];
  await upload(peer, { onMetric: event => events.push(event) });
  const written = events.filter(event => event.phase === "chunk" && event.outcome === "written");
  assert.deepEqual(written.map(event => event.chunkIndex).sort(), [0, 1, 2]);
  for (const event of written) {
    assert.ok(Number.isFinite(event.queueMs) && event.queueMs >= 0);
    assert.ok(Number.isFinite(event.writeMs) && event.writeMs >= 0);
    assert.ok(Number.isFinite(event.bufferedBytes) && event.bufferedBytes >= 0);
    assert.equal(event.body, undefined);
  }
});

test("malformed upload ACK is rejected and cannot trigger finish or retry", async t => {
  const peer = await createPeer(t, (frame, ack) => ack(0, 0, frame.cmd === commands.chunk ? { errcode: "0" } : undefined));
  await assert.rejects(upload(peer), error => error.kind === "invalid_response");
  await new Promise(resolve => setTimeout(resolve, 50));
  const chunks = count(peer, "chunk");
  assert.ok(chunks >= 1 && chunks <= 3, `expected 1..3 chunk frames without retry, got ${chunks}`);
  assert.equal(count(peer, "finish"), 0);
  assert.equal(count(peer, "send"), 0);
  assert.equal(peer.client.wsManager.pendingAcks.size, 0);
});

test("file send cannot opt into the upload ACK allowance", async t => {
  const peer = await createPeer(t);
  await assert.rejects(peer.client.sendMediaMessage("user", "file", "media", undefined, control(45000, { ackTimeoutMs: 40000 })), error => error.kind === "invalid_control");
  assert.equal(count(peer, "send"), 0);
});

test("local socket write error drains the request without resend or connection shutdown", async t => {
  const peer = await createPeer(t);
  const original = peer.client.wsManager.send.bind(peer.client.wsManager);
  let writes = 0;
  peer.client.wsManager.send = (frame, callback) => {
    if (frame.cmd === commands.init) { writes++; setImmediate(() => callback(new Error("private-write-error"))); }
    else original(frame, callback);
  };
  await assert.rejects(upload(peer), error => error.kind === "disconnected" && !error.message.includes("private-write-error"));
  assert.equal(writes, 1);
  assert.equal(peer.client.wsManager.pendingAcks.size, 0);
  assert.equal(peer.client.wsManager.replyQueues.size, 0);
  await peer.client.sendMessage("user", { msgtype: "markdown", markdown: { content: "unrelated" } });
});

test("text and final file sends retain their five-second ACK boundary", { concurrency: 2, timeout: 12000 }, async t => {
  await Promise.all([false,true].map(file => t.test(file ? "file" : "text", async t => {
    const peer = await createPeer(t, () => {});
    const stream = createWeComStream({ client: peer.client }); peer.client.emit("authenticated");
    const started = performance.now();
    const sent = file ? stream.sendFile("user", "media") : stream.sendMarkdown("user", "test");
    await assert.rejects(sent, e => file ? ["ack_timeout", "budget_exhausted"].includes(e.kind) : /5000ms/u.test(e.message));
    assert.ok(performance.now() - started >= 4900);
    assert.equal(count(peer,"send"),1);
  })));
});
