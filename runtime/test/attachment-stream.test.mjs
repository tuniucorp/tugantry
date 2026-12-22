import assert from "node:assert/strict";
import test from "node:test";
import { mkdtemp, readFile, readdir, rm, writeFile, symlink } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { Readable } from "node:stream";
import { createHash } from "node:crypto";
import { promisify } from "node:util";
import { execFile } from "node:child_process";
import { fileURLToPath } from "node:url";
import { attachmentPolicy, maxAttachmentDocumentBytes, validateAttachmentSet } from "../attachment-policy.mjs";
import { storeTaskAttachment, storeTaskAttachmentStream, taskAttachment, openTaskAttachment, resolveTaskAttachments, mergeGuidanceAttachments, recordGuidanceAttachments, readGuidanceAttachments, deleteTaskAttachment } from "../task-attachments.mjs";
const exec = promisify(execFile);
const parser = fileURLToPath(new URL("../attachment-document.py", import.meta.url));
async function directory(t) { const path = await mkdtemp(join(tmpdir(), "tugantry-stream-")); t.after(() => rm(path, { recursive: true, force: true })); return path; }
function meta(data, extra = {}) { return { name: "数据.csv", mimeType: "text/csv", width: 0, height: 0, size: data.length, sha256: createHash("sha256").update(data).digest("hex"), textEncoding: "utf-8", actualFormat: "csv", ...extra }; }

test("50 MiB binary upload/readback has unchanged hash; metadata lookup does not read body", async t => {
  assert.equal(maxAttachmentDocumentBytes(), 50 * 1024 * 1024);
  const dir = await directory(t), data = Buffer.alloc(50 * 1024 * 1024, "a"), input = meta(data);
  async function* chunks() { for (let offset = 0; offset < data.length; offset += 65536) yield data.subarray(offset, offset + 65536); }
  const saved = await storeTaskAttachmentStream(dir, input, chunks(), attachmentPolicy());
  const { stream } = await openTaskAttachment(dir, saved.id);
  const hash = createHash("sha256"); let size = 0;
  for await (const chunk of stream) { hash.update(chunk); size += chunk.length; }
  assert.equal(size, data.length); assert.equal(hash.digest("hex"), input.sha256);
  await assert.rejects(resolveTaskAttachments(dir, [saved.id], attachmentPolicy(1)), /too_large/);
  await assert.rejects(resolveTaskAttachments(dir, [saved.id], attachmentPolicy(3)), /too_large/);
  assert.equal((await resolveTaskAttachments(dir, [saved.id], attachmentPolicy())).length, 1);
  await writeFile(join(dir, `${saved.id}.attachment`, saved.file), Buffer.alloc(data.length, 0));
  assert.equal((await taskAttachment(dir, saved.id)).size, data.length);
  await assert.rejects(openTaskAttachment(dir, saved.id));
});

test("size, digest, truncated streams and cancellation never publish partial files", async t => {
  const dir = await directory(t), data = Buffer.from("valid");
  for (const [input, source] of [
    [meta(data, { size: 50 * 1024 * 1024 + 1 }), Readable.from([data])],
    [meta(data, { sha256: "0".repeat(64) }), Readable.from([data])],
    [meta(data), Readable.from([data.subarray(0, 1)])],
    [meta(data), (async function* () { yield data.subarray(0, 1); throw new Error("cancelled"); })()],
  ]) {
    await assert.rejects(storeTaskAttachmentStream(dir, input, source, attachmentPolicy()));
    assert.deepEqual(await readdir(dir), []);
  }
  await assert.rejects(storeTaskAttachmentStream(dir, meta(data), Readable.from([data]), attachmentPolicy(1)), /unconfirmed/);
});

test("JPEG end marker crossing a stream block remains readable for old and new uploads", async t => {
  const dir = await directory(t), data = Buffer.alloc(65537, 1);
  data.set([0xff, 0xd8], 0); data.set([0xff, 0xd9], data.length - 2);
  const input = meta(data, { name: "photo.jpg", mimeType: "image/jpeg", width: 1, height: 1, actualFormat: "jpeg" });
  const old = await storeTaskAttachment(dir, { ...input, data: data.toString("base64") });
  const current = await storeTaskAttachmentStream(dir, input, Readable.from([data]), attachmentPolicy());
  for (const saved of [old, current]) {
    const { stream } = await openTaskAttachment(dir, saved.id);
    assert.deepEqual(Buffer.concat(await Array.fromAsync(stream)), data);
  }
  for (const dimensions of [{ width: 4001, height: 4000 }, { width: 16385, height: 1 }]) {
    await assert.rejects(storeTaskAttachmentStream(dir, { ...input, ...dimensions }, Readable.from([data]), attachmentPolicy()), /invalid_attachment_dimensions/);
  }
});

test("strict UTF-16 and GBK preserve original bytes; compatible XLS reads Chinese and leading zeros", async t => {
  const dir = await directory(t);
  const text = "姓名,编号,金额\n张三,0012,123.45\n";
  const utf16 = Buffer.concat([Buffer.from([0xff, 0xfe]), Buffer.from(text, "utf16le")]);
  const gbk = Buffer.from([0xd0,0xd5,0xc3,0xfb,0x2c,0xb1,0xe0,0xba,0xc5,0x0a,0xd5,0xc5,0xc8,0xfd,0x2c,0x30,0x30,0x31,0x32]);
  for (const [data, encoding] of [[utf16, "utf-16le"], [gbk, "gb18030"]]) {
    const saved = await storeTaskAttachmentStream(dir, meta(data, { textEncoding: encoding, formatVersion: 2 }), Readable.from([data]), attachmentPolicy());
    assert.deepEqual((await taskAttachment(dir, saved.id, true)).data, data);
  }
  for (const [format, source] of [
    ["html-table", "<table><tr><td>张三</td><td>0012</td><td>123.45</td></tr></table>"],
    ["spreadsheetml", '<Workbook xmlns="urn:schemas-microsoft-com:office:spreadsheet"><Worksheet><Table><Row><Cell><Data>张三</Data></Cell><Cell><Data>0012</Data></Cell><Cell><Data>123.45</Data></Cell></Row></Table></Worksheet></Workbook>'],
  ]) {
    const data = Buffer.from(source), saved = await storeTaskAttachmentStream(dir, meta(data, { name: "客户.xls", mimeType: "application/vnd.ms-excel", actualFormat: format, formatVersion: 2 }), Readable.from([data]), attachmentPolicy());
    const result = await exec("python3", [parser, "read", `${saved.id}.attachment/${saved.file}`, format, "utf-8"], { cwd: dir });
    assert.deepEqual(JSON.parse(result.stdout), [["张三", "0012", "123.45"]]);
    assert.deepEqual((await taskAttachment(dir, saved.id, true)).data, data);
  }
  const invalid = Buffer.from([0xff]);
  await assert.rejects(storeTaskAttachmentStream(dir, meta(invalid, { textEncoding: "gb18030", formatVersion: 2 }), Readable.from([invalid]), attachmentPolicy()));
});

test("10/11 and every full-size document/image mix; generated or foreign IDs cannot be substituted", async t => {
  const policy = attachmentPolicy();
  for (let imageCount = 0; imageCount <= 10; imageCount++) {
    const files = Array.from({ length: 10 }, (_, i) => i < imageCount
      ? { mimeType: "image/png", size: 15 * 1024 * 1024 }
      : { mimeType: "text/plain", size: 50 * 1024 * 1024 });
    validateAttachmentSet(files, policy);
    assert.throws(() => validateAttachmentSet([...files, { mimeType: "text/plain", size: 1 }], policy), /count_exceeded/);
  }
  for (const file of [{ mimeType: "image/png", size: 15 * 1024 * 1024 + 1 }, { mimeType: "text/plain", size: 50 * 1024 * 1024 + 1 }]) {
    assert.throws(() => validateAttachmentSet([file], policy), /too_large/);
  }
  const dir = await directory(t), data = Buffer.from("中文");
  const saved = await storeTaskAttachmentStream(dir, meta(data), Readable.from([data]), policy);
  await assert.rejects(resolveTaskAttachments(dir, [saved.id, saved.id], policy), /invalid_attachments/);
  await assert.rejects(taskAttachment(await directory(t), saved.id));
  await rm(join(dir, `${saved.id}.attachment`, saved.file)); await symlink(join(dir, `${saved.id}.json`), join(dir, `${saved.id}.attachment`, saved.file));
  await assert.rejects(taskAttachment(dir, saved.id));
});

test("table reader preserves sparse row/column positions and refuses ambiguous layouts without changing the original", async t => {
  const dir = await directory(t), file = join(dir, "table.xls");
  const workbook = body => `<Workbook xmlns="urn:schemas-microsoft-com:office:spreadsheet" xmlns:ss="urn:schemas-microsoft-com:office:spreadsheet">${body}</Workbook>`;
  const source = workbook('<Worksheet><Table><Row ss:Index="3"><Cell ss:Index="2"><Data>0012</Data></Cell></Row></Table></Worksheet>');
  await writeFile(file, source);
  const result = await exec("python3", [parser, "read", file, "spreadsheetml", "utf-8"], { cwd: dir });
  assert.deepEqual(JSON.parse(result.stdout), [[], [], ["", "0012"]]);
  for (const [format, data] of [
    ["html-table", '<table><tr><td colspan="2">0012</td></tr></table>'],
    ["html-table", '<table><tr><td>first</td></tr></table><table><tr><td>second</td></tr></table>'],
    ["spreadsheetml", workbook('<Worksheet><Table><Row><Cell ss:MergeAcross="1"><Data>0012</Data></Cell></Row></Table></Worksheet>')],
    ["spreadsheetml", workbook('<Worksheet><Table><Row><Cell><Data>one</Data></Cell></Row></Table></Worksheet>'.repeat(2))],
  ]) {
    await writeFile(file, data);
    await exec("python3", [parser, "validate", file, format, "utf-8"], { cwd: dir });
    await assert.rejects(exec("python3", [parser, "read", file, format, "utf-8"], { cwd: dir }), /attachment_reader_layout_unsupported/);
    assert.equal(await readFile(file, "utf-8"), data);
  }
  await writeFile(file, workbook('<Worksheet><Table><Row ss:Index="100001"><Cell><Data>value</Data></Cell></Row></Table></Worksheet>'));
  await assert.rejects(exec("python3", [parser, "read", file, "spreadsheetml", "utf-8"], { cwd: dir }), /attachment_reader_limit/);
});

test("guidance ledger restores repeated text by run/native-turn and guidance IDs", async t => {
  const dir = await directory(t), data = Buffer.from("reference"), saved = await storeTaskAttachmentStream(dir, meta(data), Readable.from([data]), attachmentPolicy());
  const record = { runId: "a".repeat(32), guidanceId: "b".repeat(32), nativeTurnId: "native-2", ordinal: 1, state: "accepted", createdAt: new Date().toISOString(), message: "继续", attachments: [saved] };
  await recordGuidanceAttachments(dir, record);
  const turns = mergeGuidanceAttachments([
    { id: "native-1", events: [{ type: "user_guidance", data: { id: "guidance-1", message: "继续" } }] },
    { id: "native-2", events: [{ type: "user_guidance", data: { id: "guidance-1", message: "继续" } }] },
  ], await readGuidanceAttachments(dir));
  assert.equal(turns[0].events[0].data.attachments, undefined);
  assert.equal(turns[1].events[0].data.attachments[0].id, saved.id);
  await assert.rejects(deleteTaskAttachment(dir, saved.id, dir), /in_use/);
});

test("confirmed rejected guidance releases its pending reference without weakening accepted history", async t => {
  const dir = await directory(t), data = Buffer.from("rejected reference");
  const saved = await storeTaskAttachmentStream(dir, meta(data), Readable.from([data]), attachmentPolicy());
  const record = { runId: "c".repeat(32), guidanceId: "d".repeat(32), message: "continue", attachments: [saved] };
  await recordGuidanceAttachments(dir, { ...record, state: "pending" });
  await assert.rejects(deleteTaskAttachment(dir, saved.id, dir), /in_use/);
  await recordGuidanceAttachments(dir, { ...record, state: "failed" });
  await deleteTaskAttachment(dir, saved.id, dir);
  await assert.rejects(taskAttachment(dir, saved.id));
});
