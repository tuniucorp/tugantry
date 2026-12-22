import test from "node:test";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { createReadStream } from "node:fs";
import { mkdir, open, stat } from "node:fs/promises";
import { join } from "node:path";
import { attachmentPolicy } from "../attachment-policy.mjs";
import { startSupervisor } from "./helpers/supervisor-fixture.mjs";

const MiB = 1024 * 1024;
const policy = attachmentPolicy(3);

test("Supervisor reads recent and older pages of long Pi branches on the same snapshot", async t => {
  const { root, api } = await startSupervisor(t, "");
  for (const [key, count] of [["abcd", 8500], ["abce", 16000]]) {
    await t.test(`${count} turns`, async () => {
      const task = key.repeat(8), dir = join(root, ".tugantry", "tasks", task, "pi");
      await mkdir(dir, { recursive: true });
      const path = join(dir, "session.jsonl"), handle = await open(path, "wx"), hash = createHash("sha256");
      try {
        let batch = "";
        for (let i = 0; i < count; i++) {
          const timestamp = new Date(Date.UTC(2026, 11, 1) + i * 1000).toISOString();
          batch += JSON.stringify({ type: "message", id: `u${i}`, parentId: i ? `a${i - 1}` : null, timestamp,
            message: { role: "user", content: [{ type: "text", text: `请求${i}` }] } }) + "\n";
          batch += JSON.stringify({ type: "message", id: `a${i}`, parentId: `u${i}`, timestamp,
            message: { role: "assistant", stopReason: "stop", content: [{ type: "text", text: `回答${i}` }] } }) + "\n";
          if ((i + 1) % 256 === 0 || i + 1 === count) {
            await handle.writeFile(batch); hash.update(batch); batch = "";
          }
        }
      } finally { await handle.close(); }
      const headers = { "x-tugantry-legacy-task-id": task };
      const route = `/v1/tasks/${key}/history?limit=6&format=cursor-v2&prefer=cursor-v3`;
      let first;
      for (let i = 0; i < 6; i++) {
        first = await api(route, { headers });
        if (first.status !== 202) break;
      }
      assert.equal(first.status, 200, JSON.stringify(first.body));
      assert.equal(first.body.formatVersion, 3);
      assert.ok(first.body.nextCursor);
      const older = await api(`/v1/tasks/${key}/history?limit=6&format=cursor-v3&before=${encodeURIComponent(first.body.nextCursor)}`, { headers });
      assert.equal(older.status, 200, JSON.stringify(older.body));
      assert.equal(older.body.snapshot, first.body.snapshot);
      for (const [page, end] of [[first.body, count], [older.body, count - 6]]) {
        const expected = Array.from({ length: 6 }, (_, i) => end - 6 + i);
        assert.deepEqual(page.turns.map(turn => [turn.id, turn.message, turn.events.filter(e => e.type === "text_delta").map(e => e.data).join("")]),
          expected.map(i => [`u${i}`, `请求${i}`, `回答${i}`]));
      }
      const after = createHash("sha256");
      for await (const chunk of createReadStream(path)) after.update(chunk);
      assert.equal(after.digest("hex"), hash.digest("hex"));
    });
  }
});

async function writeHistoryFixture(path, imageLengths, exactSize) {
  const text = { type: "text", text: "昨天的请求" };
  const user = { type: "message", id: "user", timestamp: "2026-11-02T01:00:00Z", message: { role: "user", content: [text] } };
  const answerText = "答".repeat(20_000) + "正文末尾 🦊";
  const answer = { type: "message", id: "answer", parentId: "user", message: { role: "assistant", stopReason: "stop", content: [{ type: "text", text: answerText }] } };
  const image = { type: "image", mimeType: "image/png", data: "" };
  const dataMarker = '"data":""';
  const imageJSON = JSON.stringify(image);
  const imagePrefix = imageJSON.slice(0, imageJSON.indexOf(dataMarker) + dataMarker.length - 1);
  const imageSuffix = '"}';
  const userPrefix = JSON.stringify(user).slice(0, -3);
  const suffix = `]}}\n${JSON.stringify(answer)}\n`;
  const lengths = exactSize ? [exactSize - Buffer.byteLength(userPrefix + "," + imageJSON + suffix)] : imageLengths;
  const handle = await open(path, "wx");
  const hash = createHash("sha256");
  const chunk = "A".repeat(64 * 1024);
  async function write(text) {
    await handle.writeFile(text);
    hash.update(text);
  }
  try {
    await write(userPrefix);
    for (const length of lengths) {
      await write("," + imagePrefix);
      for (let remaining = length; remaining > 0; remaining -= chunk.length) {
        await write(chunk.slice(0, remaining));
      }
      await write(imageSuffix);
    }
    await write(suffix);
  } finally {
    await handle.close();
  }
  return { answerText, digest: hash.digest("hex") };
}

test("Supervisor reads attachment-heavy Pi history and details without rewriting the session", async t => {
  const { root, api } = await startSupervisor(t, "");
  const encodedImageBytes = 4 * Math.ceil(policy.imageBytes / 3);
  const cases = [
    { name: "exact 24,876,634-byte legacy session", key: "abcd", size: 24_876_634 },
    { name: "50 MiB of encoded image data in one record", key: "abce", imageLengths: [encodedImageBytes, encodedImageBytes, 10 * MiB] },
    { name: "one historical 50 MiB image", key: "abd0", imageLengths: [4 * Math.ceil(50 * MiB / 3)] },
    { name: "all ten images at the current attachment limit", key: "abcf", imageLengths: Array(policy.maxCount).fill(encodedImageBytes) },
  ];
  for (const { name, key, size, imageLengths } of cases) {
    await t.test(name, async () => {
      const legacyID = key.repeat(8);
      const sessionDir = join(root, ".tugantry", "tasks", legacyID, "pi");
      await mkdir(sessionDir, { recursive: true });
      const path = join(sessionDir, "session.jsonl");
      const { answerText, digest } = await writeHistoryFixture(path, imageLengths, size);
      const fileBytes = (await stat(path)).size;
      if (size) assert.equal(fileBytes, size);
      else assert.ok(fileBytes > imageLengths.reduce((sum, length) => sum + length, 0));
      const headers = { "x-tugantry-legacy-task-id": legacyID };
      const route = `/v1/tasks/${key}/history?limit=6&format=cursor-v2`;
      const started = performance.now();
      let conversation = await api(`${route}&prefer=cursor-v3`, { headers });
      for (let attempt = 0; conversation.status === 202 && attempt < 3; attempt++) conversation = await api(`${route}&prefer=cursor-v3`, { headers });
      const conversationMs = Math.round(performance.now() - started);
      assert.equal(conversation.status, 200, JSON.stringify(conversation.body));
      assert.equal(conversation.body.formatVersion, 3);
      assert.equal(conversation.body.turns[0].message, "昨天的请求");
      const mainText = page => page.turns.flatMap(turn => turn.events).filter(event => event.type === "text_delta").map(event => event.data).join("");
      let reply = mainText(conversation.body), contentCursor = conversation.body.turns[0].contentCursor;
      assert.ok(reply.length > 0, "reply must be present on the initial page");
      assert.ok(!conversation.body.turns[0].detailCursor, "no sequential manual expansion");
      while (contentCursor) {
        conversation = await api(`/v1/tasks/${key}/history?format=cursor-v3&detail=1&section=content&before=${contentCursor}`, { headers });
        assert.equal(conversation.status, 200);
        assert.ok(Buffer.byteLength(JSON.stringify(conversation.body)) < 100_000);
        reply += mainText(conversation.body);
        contentCursor = conversation.body.turns[0].contentCursor;
      }
      assert.equal(reply, answerText);
      let page = await api(route, { headers });
      for (let attempt = 0; page.status === 202 && attempt < 3; attempt++) page = await api(route, { headers });
      const previewMs = Math.round(performance.now() - started);
      assert.equal(page.status, 200, JSON.stringify(page.body));
      assert.equal(page.body.turns[0].message, "昨天的请求");
      let cursor = page.body.turns[0].detailCursor;
      assert.ok(cursor);
      let answer = "";
      for (let slices = 0; cursor && slices < 20; slices++) {
        const detail = await api(`${route}&detail=1&before=${encodeURIComponent(cursor)}`, { headers });
        assert.equal(detail.status, 200, JSON.stringify(detail.body));
        assert.ok(Buffer.byteLength(JSON.stringify(detail.body)) < 100_000);
        answer += detail.body.turns.flatMap(turn => turn.events).filter(event => event.type === "text_delta").map(event => event.data).join("");
        cursor = detail.body.turns.at(-1)?.detailCursor;
      }
      assert.equal(answer, answerText);
      const after = createHash("sha256");
      for await (const chunk of createReadStream(path)) after.update(chunk);
      assert.equal(after.digest("hex"), digest);
      const v1 = await api(`/v1/tasks/${legacyID}/history?limit=6&requireComplete=1`);
      assert.deepEqual(v1, { status: 503, body: { error: "history_incomplete" } });
      t.diagnostic(`${name}: ${fileBytes} bytes, v3 cold first page ${conversationMs} ms, v2 compatibility complete at ${previewMs} ms`);
    });
  }
});
