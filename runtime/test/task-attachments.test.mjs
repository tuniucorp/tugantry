import assert from "node:assert/strict";
import { mkdtemp, mkdir, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { attachmentPolicy } from "../attachment-policy.mjs";

import {
  attachmentPrompt,
  bindTurnAttachmentRecords,
  maxTaskAttachmentRequestBytes,
  isImageAttachment,
  deleteTaskAttachment,
  mergeTurnAttachments,
  piImageContents,
  normalizeLegacyPiMessageImages,
  readTurnAttachmentRecords,
  recordTurnAttachments,
  resolveTaskAttachments,
  storeTaskAttachment,
  taskAttachment,
  turnWasPersisted,
} from "../task-attachments.mjs";

const onePixelPNG = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=", "base64");

test("15 MiB attachments survive Base64 transport, disk storage and task resolution", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-large-attachments-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  for (const mimeType of ["text/plain", "image/png", "image/jpeg"]) {
    const data = Buffer.alloc(15 * 1024 * 1024, "a");
    if (mimeType === "image/png") onePixelPNG.copy(data);
    if (mimeType === "image/jpeg") {
      data.set([0xff, 0xd8]);
      data.set([0xff, 0xd9], data.length - 2);
    }
    // Runtime verifies signatures; complete image decoding remains Backend's
    // responsibility. These buffers exercise the persisted size boundary.
    const input = { name: "large", mimeType, width: 1, height: 1, data: data.toString("base64") };
    const body = JSON.stringify(input);
    assert.ok(Buffer.byteLength(body) <= maxTaskAttachmentRequestBytes);
    const saved = await storeTaskAttachment(root, JSON.parse(body));
    assert.deepEqual((await taskAttachment(root, saved.id, true)).data, data);
    assert.equal((await resolveTaskAttachments(root, [saved.id]))[0].size, data.length);
    await deleteTaskAttachment(root, saved.id);
    await assert.rejects(storeTaskAttachment(root, { ...input, data: Buffer.alloc(data.length + 1, "a").toString("base64") }), /invalid_attachment/);
    await assert.rejects(storeTaskAttachment(root, { ...input, data: "" }), /invalid_attachment/);
  }
  // The HTTP route must use the expanded envelope rather than the old 10 MiB
  // limit, otherwise storage tests pass while real uploads are rejected.
  const bridge = await readFile(new URL("../bridge.mjs", import.meta.url), "utf8");
  assert.match(bridge, /storeTaskAttachment\(spec\.uploadsDir, await readBody\(req, maxTaskAttachmentRequestBytes\)\)/u);
});

test("documents are task files, never model images, and survive history replay", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-documents-"));
  const saved = await storeTaskAttachment(root, { name: "report.txt", mimeType: "text/plain", width: 0, height: 0, data: Buffer.from("hello").toString("base64") });
  const files = await resolveTaskAttachments(root, [saved.id]);
  assert.equal(files.filter(isImageAttachment).length, 0);
  assert.equal((await taskAttachment(root, saved.id, true)).data.toString(), "hello");
  const prompt = attachmentPrompt("read this", files);
  assert.ok(prompt.includes(files[0].path));
  await recordTurnAttachments(root, "pi", "read this", files, false, prompt);
  const history = mergeTurnAttachments([{ message: prompt }], await readTurnAttachmentRecords(root), "pi");
  assert.equal(history[0].message, "read this");
  assert.equal(history[0].attachments[0].name, "report.txt");
  await assert.rejects(storeTaskAttachment(root, { name: "bad.pdf", mimeType: "application/pdf", width: 0, height: 0, data: Buffer.from("bad").toString("base64") }));
});

test("XLSX analysis guidance follows actual format and keeps formula and editing choices", () => {
  const workbook = { name: "data.xlsx", path: "/task/data.xlsx", mimeType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", actualFormat: "xlsx" };
  const prompt = attachmentPrompt("分析数据", [workbook, { name: "notes.txt", path: "/task/notes.txt", mimeType: "text/plain", actualFormat: "text" }]);
  assert.ok(prompt.startsWith("分析数据\n\n"));
  assert.match(prompt, /read_only=True, data_only=True/u);
  assert.match(prompt, /iter_rows\(values_only=True\)/u);
  assert.match(prompt, /finally 中 wb\.close\(\)/u);
  assert.match(prompt, /公式文本时用 data_only=False/u);
  assert.match(prompt, /需要合并信息、样式、图表、透视定义或编辑保存时/u);
  assert.match(prompt, /不要用只读工作簿覆盖原文件/u);
  assert.match(prompt, /"path":"\/task\/data\.xlsx","actualFormat":"xlsx"/u);
  assert.match(attachmentPrompt("分析数据", [{ ...workbook, name: "renamed.bin" }]), /read_only=True/u);

  for (const attachment of [
    { ...workbook, mimeType: "application/vnd.ms-excel", actualFormat: "html-table" },
    { ...workbook, mimeType: "application/vnd.ms-excel", actualFormat: "spreadsheetml" },
    { ...workbook, actualFormat: undefined },
    { name: "data.csv", path: "/task/data.csv", mimeType: "text/csv", actualFormat: "csv" },
    { name: "report.docx", path: "/task/report.docx", mimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", actualFormat: "docx" },
    { name: "slides.pptx", path: "/task/slides.pptx", mimeType: "application/vnd.openxmlformats-officedocument.presentationml.presentation", actualFormat: "pptx" },
    { id: "a".repeat(32), name: "screen.png", mimeType: "image/png", actualFormat: "png", size: 1 },
  ]) {
    assert.doesNotMatch(attachmentPrompt("处理文件", [attachment]), /read_only=True/u);
  }
  assert.equal(attachmentPrompt("普通消息", []), "普通消息");
});

test("JSON file data does not collide with attachment metadata", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-json-"));
  const saved = await storeTaskAttachment(root, { name: "data.json", mimeType: "application/json", width: 0, height: 0, data: Buffer.from('{"hello":"world"}').toString("base64") });
  assert.equal(saved.file, saved.id + ".file.json");
  assert.equal((await taskAttachment(root, saved.id, true)).data.toString(), '{"hello":"world"}');
  await deleteTaskAttachment(root, saved.id);
  await assert.rejects(taskAttachment(root, saved.id));
});

test("stores task images under opaque ids and rejects spoofed content", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-attachments-"));
  const saved = await storeTaskAttachment(root, {
    name: "../../clipboard.png",
    mimeType: "image/png",
    width: 1,
    height: 1,
    data: onePixelPNG.toString("base64"),
  });
  assert.match(saved.id, /^[a-f0-9]{32}$/);
  assert.equal(saved.name, "clipboard.png");
  const loaded = await taskAttachment(root, saved.id, true);
  assert.deepEqual(loaded.data, onePixelPNG);
  await assert.rejects(
    storeTaskAttachment(root, { name: "fake.png", mimeType: "image/png", width: 1, height: 1, data: Buffer.from("not an image").toString("base64") }),
    /invalid_attachment/,
  );
  await deleteTaskAttachment(root, saved.id);
  await assert.rejects(taskAttachment(root, saved.id), /ENOENT/);
});

test("stores chart artifacts but never resolves them as model image input", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-chart-artifact-"));
  const fallbackAttachmentId = "a".repeat(32);
  const artifact = Buffer.from(JSON.stringify({ version: 1, width: 640, height: 360, fallbackAttachmentId, option: { xAxis: {}, yAxis: {}, series: [] } }));
  const saved = await storeTaskAttachment(root, {
    name: "chart.echarts.json", mimeType: "application/vnd.tugantry.echarts+json", width: 640, height: 360, data: artifact.toString("base64"),
  });
  assert.equal((await taskAttachment(root, saved.id, true)).data.toString("utf8"), artifact.toString("utf8"));
  await assert.rejects(resolveTaskAttachments(root, [saved.id]), /invalid_attachments/);
  const oversizedChart = JSON.stringify({ version: 1, width: 640, height: 360, fallbackAttachmentId, option: { title: "a".repeat(1024 * 1024) } });
  await assert.rejects(storeTaskAttachment(root, {
    name: "large.echarts.json", mimeType: "application/vnd.tugantry.echarts+json", width: 640, height: 360,
    data: Buffer.from(oversizedChart).toString("base64"),
  }), /invalid_attachment/);
});

test("limits attachment references and restores them into matching history turns", async (t) => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-turn-attachments-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const uploads = join(root, "uploads");
  await mkdir(uploads);
  const saved = await storeTaskAttachment(uploads, {
    name: "screen.png", mimeType: "image/png", width: 1, height: 1, data: onePixelPNG.toString("base64"),
  });
  const attachments = await resolveTaskAttachments(uploads, [saved.id]);
  await assert.rejects(resolveTaskAttachments(uploads, [saved.id, saved.id]), /invalid_attachments/);
  await assert.rejects(resolveTaskAttachments(uploads, ["a", "b", "c", "d", "e"], attachmentPolicy(1)), /attachment_count_exceeded/);
  const ids = [saved.id];
  for (let index = 1; index <= 20; index++) {
    const file = await storeTaskAttachment(uploads, { name: `document-${index}.txt`, mimeType: "text/plain", width: 0, height: 0, data: Buffer.from(`document ${index}`).toString("base64") });
    ids.push(file.id);
  }
  assert.equal((await resolveTaskAttachments(uploads, ids.slice(0, 4), attachmentPolicy(1))).length, 4);
  await assert.rejects(resolveTaskAttachments(uploads, ids.slice(0, 5), attachmentPolicy(1)), /attachment_count_exceeded/);
  assert.equal((await resolveTaskAttachments(uploads, ids.slice(0, 10))).length, 10);
  await assert.rejects(resolveTaskAttachments(uploads, ids.slice(0, 11)), /attachment_count_exceeded/);
  assert.equal((await resolveTaskAttachments(uploads, ids.slice(0, 20), attachmentPolicy(2))).length, 20);
  await assert.rejects(resolveTaskAttachments(uploads, ids, attachmentPolicy(2)), /attachment_count_exceeded/);
  await recordTurnAttachments(root, "pi", "看图", attachments);
  await recordTurnAttachments(root, "pi", "看图", []);
  await recordTurnAttachments(root, "pi", "看图", attachments);
  const records = await readTurnAttachmentRecords(root);
  const turns = mergeTurnAttachments([
    { id: "old", message: "看图", events: [], createdAt: "before-ledger" },
    { id: "1", message: "看图", events: [], createdAt: "now" },
    { id: "2", message: "看图", events: [], createdAt: "now" },
    { id: "3", message: "看图", events: [], createdAt: "now" },
  ], records, "pi");
  assert.equal(turns[0].attachments, undefined);
  assert.equal(turns[1].attachments[0].id, saved.id);
  assert.deepEqual(turns[2].attachments, []);
  assert.equal(turns[3].attachments[0].id, saved.id);
  assert.doesNotMatch(await readFile(join(root, "turn-attachments.jsonl"), "utf8"), /data|path/);
});

test("replacing an image turn removes stale attachment history", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-replace-attachments-"));
  const uploads = join(root, "uploads");
  await mkdir(uploads);
  const saved = await storeTaskAttachment(uploads, {
    name: "screen.png", mimeType: "image/png", width: 1, height: 1, data: onePixelPNG.toString("base64"),
  });
  await recordTurnAttachments(root, "codex", "原请求", await resolveTaskAttachments(uploads, [saved.id]));
  await recordTurnAttachments(root, "codex", "改为纯文本", [], true);
  const records = await readTurnAttachmentRecords(root);
  assert.equal(records.length, 1);
  assert.equal(records[0].message, "改为纯文本");
  assert.deepEqual(records[0].attachments, []);
});

test("Codex retry preserves the preceding attachment record when the failed Turn had no ledger entry", async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-failed-attachment-retry-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const previous = [{ id: "a".repeat(32), name: "old.png", mimeType: "image/png", width: 1, height: 1, size: 9 }];
  await recordTurnAttachments(root, "codex", "previous", previous);
  await bindTurnAttachmentRecords(root, async () => [{ id: "previous-native", message: "previous" }, { id: "failed-native", message: "failed" }], "codex");
  await recordTurnAttachments(root, "codex", "retry failed", [], "failed-native", "retry failed", "retry-native");
  const records = await readTurnAttachmentRecords(root);
  const turns = mergeTurnAttachments([{ id: "previous-native", message: "previous" }, { id: "retry-native", message: "retry failed" }], records, "codex");
  assert.equal(records.length, 2);
  assert.deepEqual(turns[0].attachments, previous);
  assert.deepEqual(turns[1].attachments, []);
  await bindTurnAttachmentRecords(root, () => { throw new Error("bound ledgers must not load history"); }, "codex");
});

test("Codex native Turn identity keeps repeated prompts separate across edits and failed Turns", async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-native-attachment-retry-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const first = [{ id: "a".repeat(32), name: "first.png" }];
  const second = [{ id: "b".repeat(32), name: "second.png" }];
  await recordTurnAttachments(root, "codex", "same", first);
  await recordTurnAttachments(root, "codex", "same", second);
  await bindTurnAttachmentRecords(root, async () => [{ id: "first", message: "same" }, { id: "second", message: "same" }], "codex");
  await recordTurnAttachments(root, "codex", "edited", [], "second", "edited", "replacement");
  const turns = mergeTurnAttachments([{ id: "first", message: "same" }, { id: "replacement", message: "edited" }], await readTurnAttachmentRecords(root), "codex");
  assert.equal(turns[0].attachments[0].id, first[0].id);
  assert.deepEqual(turns[1].attachments, []);
  assert.equal((await readTurnAttachmentRecords(root)).some(record => record.nativeTurnId === "second"), false);
  const detached = mergeTurnAttachments([{ id: "other", message: "same" }], [{ engine: "codex", nativeTurnId: "first", message: "same", attachments: first }], "codex");
  assert.equal(detached[0].attachments, undefined);
});

test("legacy attachment evidence predating a failed duplicate cannot bind to that failed Turn", async () => {
  const records = [{ engine: "codex", message: "same", createdAt: "2026-10-13T08:00:10Z", attachments: [{ id: "a".repeat(32) }] }];
  const turns = mergeTurnAttachments([
    { id: "completed", message: "same", createdAt: "2026-10-13T08:00:00Z" },
    { id: "failed", message: "same", createdAt: "2026-10-13T08:01:00Z" },
  ], records, "codex");
  assert.equal(turns[0].attachments.length, 1);
  assert.equal(turns[1].attachments, undefined);
});

test("native vision keeps the displayed message unchanged while restoring attachments", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-native-vision-history-"));
  const sessionMessage = "看图";
  const attachments = [{ id: "11111111111111111111111111111111", name: "screen.png", mimeType: "image/png", width: 1, height: 1, size: 9 }];
  await recordTurnAttachments(root, "pi", "看图", attachments, false, sessionMessage);
  const turns = mergeTurnAttachments([{ id: "1", message: sessionMessage, events: [] }], await readTurnAttachmentRecords(root), "pi");
  assert.equal(turns[0].message, "看图");
  assert.equal(turns[0].attachments[0].id, attachments[0].id);
});

test("Pi image content uses the SDK top-level data and mimeType shape", async () => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-pi-images-"));
  const saved = await storeTaskAttachment(root, {
    name: "screen.png",
    mimeType: "image/png",
    width: 1,
    height: 1,
    data: onePixelPNG.toString("base64"),
  });
  const attachments = await resolveTaskAttachments(root, [saved.id]);

  assert.deepEqual(await piImageContents(root, attachments), [{
    type: "image",
    data: onePixelPNG.toString("base64"),
    mimeType: "image/png",
    tugantryAttachmentId: saved.id,
  }]);
});

test("normalizes legacy Pi image objects restored from an existing session", () => {
  const data = onePixelPNG.toString("base64");
  const messages = [{
    role: "user",
    content: [{ type: "text", text: "识别图片" }, { type: "image", source: { type: "base64", mediaType: "image/png", data } }],
  }];
  assert.deepEqual(normalizeLegacyPiMessageImages(messages), [{
    role: "user",
    content: [{ type: "text", text: "识别图片" }, { type: "image", data, mimeType: "image/png" }],
  }]);
  assert.ok(messages[0].content[1].source);
});

test("detects a user turn persisted after a prompt started", () => {
  const startedAt = Date.parse("2026-07-20T07:05:37.000Z");
  assert.equal(turnWasPersisted([
    { message: "旧请求", createdAt: "2026-07-20T07:05:36.000Z" },
    { message: "看图", createdAt: "2026-07-20T07:05:37.642Z" },
  ], "看图", startedAt), true);
  assert.equal(turnWasPersisted([
    { message: "看图", createdAt: "2026-07-20T07:04:00.000Z" },
  ], "看图", startedAt), false);
});

test("editing an unrecorded Pi turn preserves the earlier same-name attachment bound by native ID", async t => {
  const root = await mkdtemp(join(tmpdir(), "pi-bound-attachments-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const earlier = [{ id: "a".repeat(32), name: "same.png", mimeType: "image/png", width: 1, height: 1, size: 10 }];
  await recordTurnAttachments(root, "pi", "same", earlier, false, "same", "first");
  await recordTurnAttachments(root, "pi", "edited", [], "missing-turn", "edited", "replacement");
  const turns = mergeTurnAttachments([{ id: "first", message: "same" }, { id: "replacement", message: "edited" }], await readTurnAttachmentRecords(root), "pi");
  assert.deepEqual(turns[0].attachments, earlier);
  assert.deepEqual(turns[1].attachments, []);
});
