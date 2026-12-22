import test from "node:test";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdtemp, readdir, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import AiBot from "@wecom/aibot-node-sdk";
import { createFileDelivery } from "./file-delivery.mjs";
import { createWeComStream } from "./stream.mjs";

for (const size of [32, 512 * 1024 + 19]) {
  test(`uploads and sends ${size} bytes through the same pinned SDK session`, async () => {
    const root = await mkdtemp(join(tmpdir(), "tugantry-wecom-file-"));
    const client = new AiBot.WSClient({ botId: "test", secret: "test", logger: { debug() {}, info() {}, warn() {}, error() {} } });
    const stream = createWeComStream({ client });
    Object.defineProperty(client, "isConnected", { value: true });
    client.emit("authenticated");
    const calls = [];
    client.wsManager.sendReply = async (_id, body, cmd) => {
      calls.push({ cmd, body });
      if (cmd === "aibot_upload_media_init") return { body: { upload_id: "session-upload" } };
      if (cmd === "aibot_upload_media_finish") return { body: { type: "file", media_id: "session-media", created_at: 1 } };
      return { errcode: 0 };
    };
    try {
      const delivery = createFileDelivery({ root, uploadFile: stream.uploadFile, sendFile: stream.sendFile });
      const data = Buffer.alloc(size, 42);
      const sha256 = createHash("sha256").update(data).digest("hex");
      const staged = await delivery.stage({ name: "季度报告.pdf", sha256, dataBase64: data.toString("base64") });
      const request = { stageId: staged.stageId, targetId: "trusted-user", name: staged.fileName, sha256 };
      await delivery.send(request);
      const chunks = Math.ceil(size / (512 * 1024));
      assert.deepEqual(calls.map(c => c.cmd), ["aibot_upload_media_init", ...Array(chunks).fill("aibot_upload_media_chunk"), "aibot_upload_media_finish", "aibot_send_msg"]);
      assert.equal(calls[0].body.filename, "季度报告.pdf");
      assert.equal(calls[0].body.total_size, size);
      assert.equal(calls[0].body.md5, createHash("md5").update(data).digest("hex"));
      const chunkCalls = calls.slice(1, 1 + chunks);
      chunkCalls.forEach((c, i) => { assert.equal(c.body.upload_id, "session-upload"); assert.equal(c.body.chunk_index, i); });
      assert.deepEqual(Buffer.concat(chunkCalls.map(c => Buffer.from(c.body.base64_data, "base64"))), data);
      assert.deepEqual(calls.at(-1).body, { chatid: "trusted-user", msgtype: "file", file: { media_id: "session-media" } });
      assert.deepEqual(await readdir(root), []);
      await assert.rejects(delivery.send(request), /wecom_file_stage_not_found/);
    } finally { await rm(root, { recursive: true, force: true }); }
  });
}

for (const phase of ["media_upload", "message_send", "invalid_response"]) {
  test(`consumes staging without retry on ${phase} failure`, async () => {
    const root = await mkdtemp(join(tmpdir(), "tugantry-wecom-failure-"));
    let uploads = 0;
    let sends = 0;
    const failure = { errcode: 40007, errmsg: "invalid media_id" };
    const delivery = createFileDelivery({ root,
      uploadFile: async () => { uploads++; if (phase === "media_upload") throw failure; return phase === "invalid_response" ? {} : { type: "file", media_id: "media" }; },
      sendFile: async () => { sends++; throw failure; },
    });
    try {
      const data = Buffer.from("report");
      const sha256 = createHash("sha256").update(data).digest("hex");
      const staged = await delivery.stage({ name: "report.pdf", sha256, dataBase64: data.toString("base64") });
      const request = { stageId: staged.stageId, targetId: "trusted-user", name: staged.fileName, sha256 };
      await assert.rejects(delivery.send(request), error => {
        assert.equal(error.code, phase === "invalid_response" ? "invalid_wecom_media_response" : phase === "media_upload" ? "wecom_media_upload_failed" : "wecom_file_send_failed");
        if (phase !== "invalid_response") { assert.equal(error.streamFailure.phase, phase); assert.equal(error.streamFailure.errorCode, 40007); }
        assert.ok(!error.message.includes("invalid media_id"));
        return true;
      });
      assert.equal(uploads, 1);
      assert.equal(sends, phase === "message_send" ? 1 : 0);
      assert.deepEqual(await readdir(root), []);
      await assert.rejects(delivery.send(request), /wecom_file_stage_not_found/);
    } finally { await rm(root, { recursive: true, force: true }); }
  });
}

test("refuses upload before authentication", async () => {
  const client = new AiBot.WSClient({ botId: "test", secret: "test" });
  const stream = createWeComStream({ client });
  await assert.rejects(stream.uploadFile(Buffer.from("report"), "report.pdf"), /wecom_stream_unavailable/);
});
