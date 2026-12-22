import test from "node:test";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdtemp, readdir, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createFileDelivery } from "./file-delivery.mjs";
import { createFileOperation } from "./file-operation.mjs";
import { createWeComStream } from "./stream.mjs";
import { createPeer } from "./test-support/peer.mjs";

const chunk = "aibot_upload_media_chunk";
const finish = "aibot_upload_media_finish";
const send = "aibot_send_msg";

test("VAT three-chunk ACK distribution completes once within the original file budget", { timeout: 48_000 }, async t => {
  // Actual observed first-attempt latency; use real timers and the pinned SDK.
  const delays = [14_590, 25_003, 27_824];
  const peer = await createPeer(t, (frame, ack) => ack(frame.cmd === chunk ? delays[frame.body.chunk_index] : 0));
  const stream = createWeComStream({ client: peer.client });
  peer.client.emit("authenticated");
  const root = await mkdtemp(join(tmpdir(), "wecom-slow-upload-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const delivery = createFileDelivery({ root, uploadFile: stream.uploadFile, sendFile: stream.sendFile });
  const data = Buffer.alloc(1_258_291, 65);
  const sha256 = createHash("sha256").update(data).digest("hex");
  const staged = await delivery.stage({ name: "slow.txt", sha256, dataBase64: data.toString("base64") });
  const events = [];
  const operation = createFileOperation({ onMetric: event => events.push(event) });
  t.after(operation.dispose);
  assert.deepEqual(await delivery.send({ stageId: staged.stageId, targetId: "synthetic-user", name: "slow.txt", sha256 }, operation), { success: true });
  const chunks = peer.frames.filter(frame => frame.cmd === chunk);
  assert.deepEqual(chunks.map(frame => frame.body.chunk_index).sort(), [0, 1, 2]);
  assert.deepEqual(Buffer.concat(chunks.sort((a, b) => a.body.chunk_index - b.body.chunk_index).map(frame => Buffer.from(frame.body.base64_data, "base64"))), data);
  assert.equal(peer.frames.filter(frame => frame.cmd === finish).length, 1);
  assert.equal(peer.frames.filter(frame => frame.cmd === send).length, 1);
  assert.equal(events.filter(event => ["retry", "ack_timeout", "late_ack"].includes(event.outcome)).length, 0);
  assert.equal(peer.client.wsManager.pendingAcks.size, 0);
  assert.equal(peer.client.wsManager.replyQueues.size, 0);
  assert.deepEqual(await readdir(root), []);
});

test("a 25-second rejected chunk stops without finish, send or retransmission", { timeout: 35_000 }, async t => {
  const peer = await createPeer(t, (frame, ack) => {
    if (frame.cmd === chunk) ack(frame.body.chunk_index === 0 ? 25_003 : 27_824, frame.body.chunk_index === 0 ? 40007 : 0);
    else ack();
  });
  const stream = createWeComStream({ client: peer.client });
  peer.client.emit("authenticated");
  await assert.rejects(stream.uploadFile(Buffer.alloc(1_258_291, 65), "rejected.txt"), error => error.kind === "ack_rejected" && error.errcode === 40007);
  assert.equal(peer.frames.filter(frame => frame.cmd === chunk).length, 3);
  assert.equal(peer.frames.filter(frame => [finish, send].includes(frame.cmd)).length, 0);
  assert.equal(peer.client.wsManager.pendingAcks.size, 0);
  assert.equal(peer.client.wsManager.replyQueues.size, 0);
});
