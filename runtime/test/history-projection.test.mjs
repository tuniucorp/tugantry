import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, writeFile, readFile, rm, appendFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { readPiHistoryPage, closeHistoryIndexes } from "../history-index.mjs";

const user = (text = "合成请求") => ({ type: "message", id: "user", timestamp: "2026-11-03T01:00:00Z", message: { role: "user", content: [{ type: "text", text }] } });
const answer = (id, parentId, content) => ({ type: "message", id, parentId, message: { role: "assistant", stopReason: "stop", content } });
const text = value => ({ type: "text", text: value });
async function fixture(t, records) {
  const dir = await mkdtemp(join(tmpdir(), "tugantry-reply-first-"));
  t.after(async () => { await closeHistoryIndexes(); await rm(dir, { recursive: true, force: true }); });
  const path = join(dir, "one.jsonl");
  await writeFile(path, records.map(JSON.stringify).join("\n") + "\n");
  return { dir, path };
}
async function ready(dir, options = {}) {
  let page;
  do { page = await readPiHistoryPage(dir, { format: 3, ...options }); } while (page.state === "indexing");
  return page;
}
const body = turn => turn.events.filter(event => event.type === "text_delta").map(event => event.data).join("");

test("100 tool calls do not delay the reply or fetch tool bodies; process pages batch tools", async t => {
  const records = [user()];
  let parent = "user";
  for (let index = 0; index < 100; index++) {
    records.push(answer(`a${index}`, parent, [{ type: "toolCall", id: `call-${index}`, name: "read", arguments: { path: "synthetic.txt" } }]));
    parent = `r${index}`;
    records.push({ type: "message", id: parent, parentId: `a${index}`, message: { role: "toolResult", toolCallId: `call-${index}`, toolName: "read", content: [text(`private-tool-output-${index}`)] } });
  }
  const reply = "答".repeat(6000) + "末尾🦊";
  records.push(answer("final", parent, [text(reply)]));
  const { dir, path } = await fixture(t, records);
  const before = await readFile(path);
  const page = await ready(dir);
  assert.equal(body(page.turns[0]), reply);
  assert.equal(page.turns[0].contentCursor, "");
  assert.doesNotMatch(JSON.stringify(page), /private-tool-output/);
  const summary = page.turns[0].events.find(event => event.type === "history_process");
  assert.deepEqual(summary.data.names, ["read"]);
  let cursor = summary.data.cursor, calls = [], requests = 0;
  while (cursor) {
    const next = await ready(dir, { before: cursor, section: "process" });
    assert.equal(next.turns[0].readCursor, cursor);
    calls.push(...next.turns[0].events.filter(event => event.type === "tool_end"));
    cursor = next.turns[0].detailCursor; requests++;
  }
  assert.equal(calls.length, 100);
  assert.equal(calls.at(-1).data.output, "private-tool-output-99");
  assert.ok(requests <= 2, `process requests=${requests}`);
  assert.deepEqual(await readFile(path), before);
  await assert.rejects(ready(dir, { before: summary.data.cursor, section: "content" }), /invalid_history_cursor/);
  const legacy = await readPiHistoryPage(dir);
  assert.equal(legacy.formatVersion, 2);
  assert.ok(legacy.turns[0].detailCursor);
});

test("long input and reply have independent, lossless content cursors", async t => {
  const input = "长输入<&>🦊\n".repeat(7000);
  const reply = "| 内容 | 值 |\n| --- | --- |\n" + "<&>🦊\\\"中文\n".repeat(15000) + "末尾✅";
  const { dir, path } = await fixture(t, [user(input), answer("answer", "user", [text(reply)])]);
  // Exercise escaped surrogate pairs as well as literal UTF-8 across checkpoints.
  await writeFile(path, (await readFile(path, "utf8")).replaceAll("🦊", "\\ud83e\\udd8a"));
  const initial = (await ready(dir)).turns[0];
  assert.ok(body(initial).length > 0);
  assert.ok(initial.inputCursor);
  assert.ok(initial.contentCursor);
  let fullInput = initial.message, fullReply = body(initial);
  for (const field of ["inputCursor", "contentCursor"]) {
    let cursor = initial[field], count = 0;
    while (cursor) {
      const page = await ready(dir, { before: cursor, section: "content" });
      assert.ok(Buffer.byteLength(JSON.stringify(page)) < 100_000);
      fullInput += page.turns[0].message;
      fullReply += body(page.turns[0]);
      cursor = page.turns[0][field];
      assert.ok(++count < 100);
    }
  }
  assert.equal(fullInput, input);
  assert.equal(fullReply, reply);
});

test("all narrations, delivery cards, guidance and terminal status remain in the main timeline", async t => {
  const artifact = { version: 1, kind: "file", url: `/api/v1/files/${"a".repeat(32)}/generated/example.docx`, title: "合成文件" };
  const records = [user(), answer("a1", "user", [text("中途说明"), { type: "thinking", thinking: "仅展开时读取的思考" }, { type: "toolCall", id: "call", name: "write", arguments: { path: "example.docx" } }]),
    { type: "message", id: "result", parentId: "a1", message: { role: "toolResult", toolCallId: "call", toolName: "write", content: [text(JSON.stringify({ artifacts: [artifact] }))] } },
    { type: "custom", id: "guide", parentId: "result", customType: "tugantry.turn_guidance", data: { id: "guidance-1", createdAt: "2026-11-03T01:01:00Z" } },
    { ...user("补充要求"), id: "guidance-user", parentId: "guide" }, answer("a2", "guidance-user", [text("最后的回复")])];
  const { dir } = await fixture(t, records);
  const page = await ready(dir), events = page.turns[0].events;
  assert.deepEqual(events.map(event => event.type), ["text_delta", "history_process", "artifact", "user_guidance", "text_delta"]);
  assert.equal(body(page.turns[0]), "中途说明最后的回复");
  assert.equal(events[2].data.title, "合成文件");
  const details = await ready(dir, { before: events[1].data.cursor, section: "process" });
  assert.equal(details.turns[0].events.find(event => event.type === "thinking_delta").data, "仅展开时读取的思考");
  assert.equal(details.turns[0].events.find(event => event.type === "tool_end").data.state, "completed");
});

test("snapshot and task isolation applies to both new cursor purposes", async t => {
  const { dir, path } = await fixture(t, [user(), answer("a1", "user", [text("内容".repeat(40_000))])]);
  const first = await ready(dir);
  await appendFile(path, JSON.stringify({ type: "compaction", id: "c1", parentId: "a1", summary: "合成压缩" }) + "\n");
  await assert.rejects(ready(dir, { before: first.turns[0].contentCursor, section: "content" }), /history_snapshot_changed/);
  const other = await fixture(t, [user(), answer("a1", "user", [text("另一个任务")])]);
  await assert.rejects(ready(other.dir, { before: first.turns[0].contentCursor, section: "content" }), /history_snapshot_changed/);
});

test("display offsets remain correct at raw I/O boundaries and with reordered content fields", async t => {
  const reply = '🦊中文\\"\n' + "  \t".repeat(800) + "正文末尾✅";
  for (let offset = 65530; offset <= 65542; offset++) {
    const { dir, path } = await fixture(t, []);
    const prefix = '{"padding":"', suffix = '","type":"message","id":"user","message":{"content":[{"text":"';
    const input = "边界输入🦊";
    const first = prefix + "A".repeat(offset - Buffer.byteLength(prefix + suffix)) + suffix + input + '","type":"text"}],"role":"user"}}';
    const second = { type: "message", id: "reply", parentId: "user", message: { content: [{ text: reply, type: "text" }], role: "assistant", stopReason: "stop" } };
    await writeFile(path, first + "\n" + JSON.stringify(second) + "\n");
    const page = await ready(dir);
    assert.equal(page.turns[0].message, input, `offset=${offset}`);
    assert.equal(body(page.turns[0]), reply, `offset=${offset}`);
  }
  const invalid = await fixture(t, [user(), answer("bad", "user", [{ type: "text", text: 42 }])]);
  await assert.rejects(ready(invalid.dir), /history_unavailable/);
});

test("later success and explicit completion supersede an earlier aborted projection", async t => {
  const stopped = answer("stopped", "user", [text("中途说明")]); stopped.message.stopReason = "aborted";
  const { dir } = await fixture(t, [user(), stopped, answer("final", "stopped", [text("恢复后完成")])]);
  const page = await ready(dir);
  assert.equal(body(page.turns[0]), "中途说明恢复后完成");
  assert.equal(page.turns[0].events.some(event => event.type === "error"), false);
});

test("historical tool results without a matching start remain available on demand", async t => {
  const { dir } = await fixture(t, [user(), {
    type: "message", id: "orphan", parentId: "user", message: { role: "toolResult", toolCallId: "old-call", toolName: "read", content: [text("旧执行结果")], isError: true },
  }, answer("final", "orphan", [text("仍然保留回复")])]);
  const page = await ready(dir);
  assert.equal(body(page.turns[0]), "仍然保留回复");
  const summary = page.turns[0].events.find(event => event.type === "history_process");
  const details = await ready(dir, { before: summary.data.cursor, section: "process" });
  const tool = details.turns[0].events.find(event => event.type === "tool_end");
  assert.equal(tool.data.output, "旧执行结果");
  assert.equal(tool.data.state, "failed");
});
