import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, writeFile, appendFile, rm, readFile, symlink, mkdir, rename } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { readPiHistoryPage, closeHistoryIndexes, piTurnPersistence } from "../history-index.mjs";


const user = (id, parentId, text) => ({ type: "message", id, parentId, timestamp: "2026-10-13T01:00:00Z", message: { role: "user", content: [{ type: "text", text }] } });
const assistant = (id, parentId, text, stopReason = "stop") => ({ type: "message", id, parentId, message: { role: "assistant", content: [{ type: "text", text }], stopReason } });
const lines = (records) => records.map(JSON.stringify).join("\n") + "\n";
async function fixture(t) {
  const dir = await mkdtemp(join(tmpdir(), "tugantry-history-index-"));
  t.after(async () => { await closeHistoryIndexes(); await rm(dir, { recursive: true, force: true }); });
  return dir;
}
async function ready(dir, options = {}) {
  let page;
  do { page = await readPiHistoryPage(dir, options); } while (page.state === "indexing");
  return page;
}
async function allFragments(dir, options = {}) {
  let page = await ready(dir, options), result = page.turns;
  while (page.hasMore) { page = await ready(dir, { ...options, before: page.nextCursor }); result = [...page.turns, ...result]; }
  return result;
}

test("indexed history selects the active branch and ignores image bodies over the old limit", async (t) => {
  const dir = await fixture(t);
  const u = user("u1", null, "旧历史🦊");
  u.message.content.push({ type: "image", mimeType: "image/png", data: "x".repeat(22 * 1024 * 1024) });
  await writeFile(join(dir, "one.jsonl"), lines([u, assistant("a1", "u1", "被替换"), assistant("a2", "u1", "保留") ]));
  const page = await ready(dir);
  assert.equal(page.state, "ready");
  assert.equal(page.turns.map((item) => item.message).join(""), "旧历史🦊");
  assert.equal(page.turns.flatMap((item) => item.events).map((event) => event.data).join(""), "保留");
  await assert.rejects(readFile(join(dir, ".history-cache-v2/index.sqlite")), { code: "ENOENT" });
  assert.equal(await piTurnPersistence(dir, "旧历史🦊", Date.parse(u.timestamp), { completed: true }), true);
});

test("branch traversal seeks the newest matching parent without scanning the session", async t => {
  const dir = await fixture(t);
  await writeFile(join(dir, "one.jsonl"), lines([
    user("parent", null, "旧分支"), user("parent", null, "当前分支"), assistant("answer", "parent", "回答"),
  ]));
  const prepare = DatabaseSync.prototype.prepare;
  let parentPlan;
  t.mock.method(DatabaseSync.prototype, "prepare", function (sql) {
    if (sql.startsWith("SELECT seq,parent FROM records WHERE source=? AND id=? ")) {
      const plan = prepare.call(this, "EXPLAIN QUERY PLAN " + sql).all("pi/one.jsonl", "parent");
      parentPlan = plan.map(row => row.detail).join("\n");
    }
    return prepare.call(this, sql);
  });
  const page = await readPiHistoryPage(dir);
  assert.deepEqual(page.turns.map(turn => turn.message), ["当前分支"]);
  assert.match(parentPlan, /source=\? AND id=\?/);
  assert.doesNotMatch(parentPlan, /TEMP B-TREE/);
});

test("large turns have bounded previews and ordered detail including Unicode", async (t) => {
  const dir = await fixture(t);
  const text = "<&>🦊\n".repeat(6000);
  const a = assistant("a1", "u1", text);
  a.message.content.unshift({ type: "thinking", thinking: text });
  await writeFile(join(dir, "one.jsonl"), lines([user("u1", null, text), a]));
  const page = await ready(dir);
  const preview = page.turns[0];
  assert.equal(page.turns.length, 1);
  assert.equal(page.hasMore, false);
  assert.ok(Buffer.byteLength(preview.message) <= 4096);
  assert.ok(preview.detailCursor);
  const collected = [preview];
  for (let before = preview.detailCursor; before;) {
    const detail = await ready(dir, { before, detail: true });
    assert.ok(Buffer.byteLength(JSON.stringify(detail)) < 100_000);
    collected.push(...detail.turns);
    before = detail.turns.at(-1).detailCursor;
  }
  assert.equal(collected.map(item => item.message).join(""), text);
  const events = collected.flatMap(item => item.events);
  for (const type of ["text_delta", "thinking_delta"]) assert.equal(events.filter(event => event.type === type).map(event => event.data).join(""), text);
  assert.equal(events.filter(event => event.type === "thinking_start").length, 1);
  assert.equal(events.filter(event => event.type === "thinking_end").length, 1);
  assert.deepEqual(collected.map(item => item.fragment.position), collected.map((_, index) => index));
});

test("append, partial EOF and replacement invalidate cursors and preserve complete history", async (t) => {
  const dir = await fixture(t), path = join(dir, "one.jsonl");
  const records = [];
  for (let index = 0; index < 8; index += 1) records.push(user(`u${index}`, index ? `a${index - 1}` : null, `请求${index}`), assistant(`a${index}`, `u${index}`, `回答${index}`));
  await writeFile(path, lines(records));
  const page = await ready(dir);
  assert.equal(page.hasMore, true);
  assert.deepEqual(page.turns.map(turn => turn.id), ["u2", "u3", "u4", "u5", "u6", "u7"]);
  const older = await ready(dir, { before: page.nextCursor });
  assert.deepEqual(older.turns.map(turn => turn.id), ["u0", "u1"]);
  assert.equal(older.hasMore, false);
  await appendFile(path, '{"type":"message","id":"partial"');
  assert.equal((await ready(dir)).state, "ready");
  await assert.rejects(ready(dir, { before: page.nextCursor }), /history_snapshot_changed/);
  await writeFile(path, lines([user("new", null, "替换"), assistant("answer", "new", "新的回答")]));
  const replaced = await allFragments(dir);
  assert.equal(replaced.map((item) => item.message).join(""), "替换");
  await appendFile(path, "{broken}\n");
  await assert.rejects(ready(dir), /./);
});

test("guidance/actors, compaction, schema files and bounded auxiliary records replay together", async (t) => {
  const root = await fixture(t), dir = join(root, "pi"); await mkdir(dir);
  const records = [
    { type: "custom", id: "actor", customType: "tugantry.turn_actor", data: { username: "alice" } },
    user("u1", "actor", "session prompt"), assistant("a1", "u1", "阶段", "stop"),
    { type: "custom", id: "guidance", parentId: "a1", customType: "tugantry.turn_guidance", data: { id: "g1", createdAt: "2026-10-13T01:01:00Z" } },
    user("g-user", "guidance", "引导"), assistant("a2", "g-user", "完成"),
    { type: "compaction", id: "c1", parentId: "a2", summary: "不展示" },
  ];
  await writeFile(join(dir, "old.jsonl"), lines(records));
  await writeFile(join(dir, "new.jsonl"), lines([user("u2", null, "新会话")]));
  await writeFile(join(root, "turn-attachments.jsonl"), lines([{ engine: "pi", message: "附件请求", sessionMessage: "session prompt", attachments: [{ id: "a".repeat(32), name: "image.png", mimeType: "image/png" }] }]));
  await writeFile(join(root, "member-chat.jsonl"), lines([{ id: "b".repeat(32), kind: "chat", message: "@alice 看下", actorUsername: "bob", createdAt: "2026-10-13T01:02:00Z" }]));
  const fragments = await allFragments(dir, { taskRoot: root });
  assert.ok(fragments.some((item) => item.message === "附件请求" && item.attachments.length === 1 && item.actorUsername === "alice"));
  assert.ok(fragments.some((item) => item.events.some((event) => event.type === "user_guidance" && event.data.id === "g1")));
  assert.ok(fragments.some((item) => item.kind === "chat" && item.message === "@alice 看下"));
  assert.ok(fragments.some((item) => item.message === "新会话"));
});

test("indexing is explicit and symlink/cursor errors never appear as empty history", async (t) => {
  const dir = await fixture(t);
  await writeFile(join(dir, "one.jsonl"), lines([user("u1", null, "hello")]));
  assert.equal((await readPiHistoryPage(dir, { budgetMs: 0 })).state, "indexing");
  assert.equal((await ready(dir)).state, "ready");
  await assert.rejects(ready(dir, { before: "not-a-cursor" }), /invalid_history_cursor/);
  await symlink(join(dir, "one.jsonl"), join(dir, "linked.jsonl"));
  await assert.rejects(ready(dir), /history_unavailable/);
});

test("browser retries resume a paused snapshot across polling windows, including an older page", async t => {
  const dir = await fixture(t), path = join(dir, "session.jsonl");
  const records = [];
  for (let i = 0; i < 8; i++) {
    records.push(user(`u${i}`, i ? `a${i - 1}` : null, `请求${i}`), assistant(`a${i}`, `u${i}`, `回答${i}`));
  }
  await writeFile(path, lines(records));
  t.mock.timers.enable({ apis: ["Date", "setTimeout"] });
  const slice = { format: 3, budgetMs: 0 };
  assert.equal((await readPiHistoryPage(dir, slice)).state, "indexing");
  t.mock.timers.tick(6 * 60_000);
  const pendingRead = readPiHistoryPage(dir, slice);
  // The old idle timer fires behind an already queued read.
  t.mock.timers.tick(4 * 60_000);
  assert.equal((await pendingRead).state, "indexing");
  await appendFile(path, lines([user("u8", "a7", "随后追加"), assistant("a8", "u8", "新回答")]));
  t.mock.timers.tick(6 * 60_000);

  const first = await readPiHistoryPage(dir, { format: 3 });
  assert.equal(first.state, "ready");
  assert.deepEqual(first.turns.map(turn => turn.id), ["u2", "u3", "u4", "u5", "u6", "u7"]);
  assert.ok(first.nextCursor);
  const latest = await readPiHistoryPage(dir, { format: 3 });
  assert.equal(latest.turns.at(-1).id, "u8");
  assert.notEqual(latest.snapshot, first.snapshot);
  await assert.rejects(readPiHistoryPage(dir, { format: 3, before: first.nextCursor }), /history_snapshot_changed/);
  t.mock.timers.tick(11 * 60_000);
  const older = await readPiHistoryPage(dir, { format: 3, before: latest.nextCursor });
  assert.equal(older.snapshot, latest.snapshot);
  assert.deepEqual(older.turns.map(turn => turn.id), ["u0", "u1", "u2"]);
});

test("an abandoned display build expires and the next read starts from the current file", async t => {
  const dir = await fixture(t), path = join(dir, "session.jsonl");
  await writeFile(path, lines([user("u1", null, "旧请求"), assistant("a1", "u1", "旧回答")]));
  t.mock.timers.enable({ apis: ["Date", "setTimeout"] });
  assert.equal((await readPiHistoryPage(dir, { budgetMs: 0 })).state, "indexing");
  await appendFile(path, lines([user("u2", "a1", "新请求"), assistant("a2", "u2", "新回答")]));
  t.mock.timers.tick(10 * 60_000);
  const page = await readPiHistoryPage(dir);
  assert.equal(page.state, "ready");
  assert.deepEqual(page.turns.map(turn => turn.id), ["u1", "u2"]);
});

test("replacing a paused display build's source requires a fresh snapshot", async t => {
  const dir = await fixture(t), path = join(dir, "session.jsonl"), replacement = join(dir, "replacement");
  await writeFile(path, lines([user("u1", null, "原始会话")]));
  t.mock.timers.enable({ apis: ["Date"] });
  assert.equal((await readPiHistoryPage(dir, { budgetMs: 0 })).state, "indexing");
  await writeFile(replacement, lines([user("u2", null, "替换后的会话")]));
  await rename(replacement, path);
  t.mock.timers.tick(31_000);
  await assert.rejects(readPiHistoryPage(dir), /history_snapshot_changed/);
  assert.deepEqual((await readPiHistoryPage(dir)).turns.map(turn => turn.id), ["u2"]);
});

test("a rewrite followed by growth cannot publish metadata and text from different revisions", async t => {
  const dir = await fixture(t), path = join(dir, "one.jsonl");
  const old = [user("u1", null, "旧请求"), assistant("a1", "u1", "旧回答")];
  const changed = [user("u2", null, "新请求"), assistant("a2", "u2", "新回答"), user("u3", "a2", "追加")];
  await writeFile(path, lines(old));
  assert.equal((await readPiHistoryPage(dir, { format: 3, budgetMs: 0 })).state, "indexing");
  await writeFile(path, lines(changed));
  await assert.rejects(readPiHistoryPage(dir, { format: 3 }), /history_snapshot_changed/);
  const latest = await readPiHistoryPage(dir, { format: 3 });
  assert.deepEqual(latest.turns.map(turn => [turn.id, turn.message]), [["u2", "新请求"], ["u3", "追加"]]);
});

test("member chat checkpoints complete lines when the next record spans several chunks", async t => {
  const root = await fixture(t), dir = join(root, "pi"), path = join(root, "member-chat.jsonl");
  await mkdir(dir);
  const chat = (id, message) => ({ id: id.repeat(32), kind: "chat", actorUsername: "bob", message, createdAt: "2026-10-13T01:00:00Z" });
  const old = chat("a", "@bob 原消息"), changed = chat("b", "@bob 新消息"), next = chat("c", "@bob 已追加");
  await writeFile(path, lines([old]));
  const options = { taskRoot: root, format: 3 };
  assert.equal((await readPiHistoryPage(dir, { ...options, budgetMs: 0 })).state, "indexing");
  const final = JSON.stringify({ ...next, extra: "x".repeat(190_000) });
  await writeFile(path, lines([changed]) + final.slice(0, -2));
  await assert.rejects(readPiHistoryPage(dir, options), /history_snapshot_changed/);
  assert.deepEqual((await ready(dir, options)).turns.map(turn => turn.id), [changed.id]);
  // A valid last record can finish without a newline, and a later append adds it.
  await appendFile(path, final.slice(-2));
  assert.deepEqual((await ready(dir, options)).turns.map(turn => turn.message), [changed.message, next.message]);
  await appendFile(path, "\n" + lines([chat("d", "@bob 收到")]));
  assert.deepEqual((await ready(dir, options)).turns.map(turn => turn.id), [changed.id, next.id, "d".repeat(32)]);
});

test("native verification cannot confirm an answer from a replaced session file", async t => {
  const dir = await fixture(t), path = join(dir, "one.jsonl");
  const original = user("u1", null, "原来的请求"), replacement = user("u2", null, "现在的请求");
  await writeFile(path, lines([original, assistant("a1", "u1", "原来的回答")]));
  assert.equal((await readPiHistoryPage(dir, { mode: "native", budgetMs: 0 })).state, "indexing");
  await writeFile(join(dir, "replacement"), lines([replacement, assistant("a2", "u2", "现在的回答")]));
  await rename(join(dir, "replacement"), path);
  const startedAt = Date.parse(original.timestamp);
  await assert.rejects(piTurnPersistence(dir, "原来的请求", startedAt, { completed: true }), /history_snapshot_changed/);
  assert.equal(await piTurnPersistence(dir, "原来的请求", startedAt, { completed: true }), false);
  assert.equal(await piTurnPersistence(dir, "现在的请求", startedAt, { completed: true }), true);
});

test("native verification rechecks an earlier source when another file delayed completion", async t => {
  const dir = await fixture(t), path = join(dir, "first.jsonl");
  const original = user("u1", null, "原请求"), replacement = user("u2", null, "新请求");
  await writeFile(path, lines([original, assistant("a1", "u1", "原回答")]));
  const large = user("u3", null, "另一份会话");
  large.message.content.push({ type: "image", data: "x".repeat(1024 * 1024) });
  await writeFile(join(dir, "second.jsonl"), lines([large]));
  // The first file is complete while the second still has multiple chunks to read.
  for (let i = 0; i < 5; i++) {
    assert.equal((await readPiHistoryPage(dir, { mode: "native", budgetMs: 0 })).state, "indexing");
  }
  await writeFile(join(dir, "replacement"), lines([replacement, assistant("a2", "u2", "新回答")]));
  await rename(join(dir, "replacement"), path);
  const start = Date.parse(original.timestamp);
  await assert.rejects(piTurnPersistence(dir, "原请求", start, { completed: true }), /history_snapshot_changed/);
  assert.equal(await piTurnPersistence(dir, "原请求", start, { completed: true }), false);
  assert.equal(await piTurnPersistence(dir, "新请求", start, { completed: true }), true);
});

test("native proof accepts an intact earlier source after a normal append", async t => {
  const dir = await fixture(t), path = join(dir, "first.jsonl");
  const original = user("u1", null, "已完成的请求");
  await writeFile(path, lines([original, assistant("a1", "u1", "回答")]));
  const large = user("u2", null, "另一份会话");
  large.message.content.push({ type: "image", data: "x".repeat(1024 * 1024) });
  await writeFile(join(dir, "second.jsonl"), lines([large]));
  for (let i = 0; i < 5; i++) await readPiHistoryPage(dir, { mode: "native", budgetMs: 0 });
  await appendFile(path, lines([user("u3", "a1", "后续请求")]));
  assert.equal(await piTurnPersistence(dir, "已完成的请求", Date.parse(original.timestamp), { completed: true }), true);
});

test("native turn verification still stops at its build deadline and can retry cleanly", async t => {
  const dir = await fixture(t), path = join(dir, "session.jsonl");
  const u = user("u1", null, "持久化核验");
  u.message.content.push({ type: "image", data: "x".repeat(1024 * 1024) });
  await writeFile(path, lines([u, assistant("a1", "u1", "回答")]));
  const startedAt = Date.parse(u.timestamp);
  let now = startedAt;
  const clock = t.mock.method(Date, "now", () => (now += 1000));
  await assert.rejects(piTurnPersistence(dir, "持久化核验", startedAt, { completed: true }), /history_incomplete/);
  clock.mock.restore();
  assert.equal(await piTurnPersistence(dir, "持久化核验", startedAt, { completed: true }), true);
});

test("native persistence is independent from auxiliary corruption and cached bodies are never invented", async (t) => {
  const root = await fixture(t), dir = join(root, "pi"); await mkdir(dir);
  const u = user("u1", null, "原生记录");
  await writeFile(join(dir, "one.jsonl"), lines([u, assistant("a1", "u1", "成功")]));
  await writeFile(join(root, "member-chat.jsonl"), "{broken}\n");
  await assert.rejects(ready(dir, { taskRoot: root }), /./);
  assert.equal(await piTurnPersistence(dir, u.message.content[0].text, Date.parse(u.timestamp), { completed: true, taskRoot: root }), true);
  assert.equal(await piTurnPersistence(dir, "另一个请求", Date.parse(u.timestamp)), false);
  await rm(join(root, "member-chat.jsonl"));
  assert.equal((await ready(dir, { taskRoot: root })).state, "ready");
  await rm(join(dir, "one.jsonl"));
  await assert.rejects(ready(dir, { taskRoot: root }), /history_unavailable/);
});

test("new task metadata can be empty without initializing Git, while parent symlinks fail closed", async (t) => {
  const root = await fixture(t), taskRoot = join(root, "tasks/new"), dir = join(taskRoot, "pi");
  assert.equal((await ready(dir, { taskRoot, workspace: root })).state, "empty");
  await symlink(taskRoot, join(root, "redirected"));
  await assert.rejects(ready(join(root, "redirected/pi"), { taskRoot: join(root, "redirected"), workspace: root }), /history_unavailable/);
});

test("history above the old aggregate limit and repeated native IDs across schema files remain visible", async (t) => {
  const dir = await fixture(t);
  for (let index = 0; index < 3; index += 1) {
    const u = user("same-id", null, `会话${index}`);
    u.message.content.push({ type: "image", data: "x".repeat(18 * 1024 * 1024) });
    await writeFile(join(dir, `session-${index}.jsonl`), lines([u, assistant("answer", "same-id", `答复${index}`)]));
  }
  const history = await allFragments(dir);
  assert.deepEqual(history.filter((item) => item.message).map((item) => item.message), ["会话0", "会话1", "会话2"]);
  assert.equal(new Set(history.map((item) => item.id)).size, 3);
});

test("discarded strings still validate escapes, UTF-8 and syntax across input chunk boundaries", async (t) => {
  const dir = await fixture(t), path = join(dir, "one.jsonl");
  const u = user("u1", null, "可见");
  u.message.content.push({ type: "image", data: "x".repeat(128 * 1024) + "\n引号\"反斜杠\\🦊" + "x".repeat(128 * 1024) });
  await writeFile(path, lines([u, assistant("a1", "u1", "保留")]));
  assert.equal((await ready(dir)).state, "ready");
  await writeFile(path, lines([u]).replace('引号', '\u0001'));
  await assert.rejects(ready(dir), /./);
});

test("a live append does not prevent reading the earlier complete snapshot", async (t) => {
  const dir = await fixture(t), path = join(dir, "one.jsonl");
  await writeFile(path, lines([user("u1", null, "进行中的请求"), assistant("a1", "u1", "部分回答", "toolUse")]));
  assert.equal((await readPiHistoryPage(dir, { budgetMs: 0 })).state, "indexing");
  await appendFile(path, lines([assistant("a2", "a1", "最终回答")]));
  const oldSnapshot = await ready(dir);
  assert.equal(oldSnapshot.state, "ready");
  const latest = await ready(dir);
  assert.equal(latest.turns.flatMap((item) => item.events).map((event) => event.data).join(""), "部分回答最终回答");
});

test("a complete malformed record at EOF cannot masquerade as an unfinished append", async (t) => {
  const dir = await fixture(t), path = join(dir, "one.jsonl");
  await writeFile(path, '{"message":{"role":"user","content":[]}}');
  await assert.rejects(ready(dir), /history_unavailable/);
});

test("native completion matches the latest identical prompt inside the time window", async (t) => {
  const dir = await fixture(t), path = join(dir, "one.jsonl"), startedAt = Date.parse("2026-10-13T01:00:00Z");
  const records = [user("u1", null, "相同输入"), assistant("a1", "u1", "先失败", "error"), user("u2", "a1", "相同输入"), assistant("a2", "u2", "后成功")];
  await writeFile(path, lines(records));
  assert.equal(await piTurnPersistence(dir, "相同输入", startedAt, { completed: true }), true);
  records[1].message.stopReason = "stop"; records[3].message.stopReason = "error"; records[3].message.errorMessage = "failed";
  await writeFile(path, lines(records));
  assert.equal(await piTurnPersistence(dir, "相同输入", startedAt, { completed: true }), false);
  assert.equal(await piTurnPersistence(dir, "相同输入", startedAt), true);
});

test("an archived task's stale cache does not block other task histories", async (t) => {
  const root = await fixture(t), first = join(root, "first"), second = join(root, "second");
  await mkdir(join(first, "pi"), { recursive: true });
  await writeFile(join(first, "pi/one.jsonl"), lines([user("u1", null, "归档历史")]));
  assert.equal((await readPiHistoryPage(join(first, "pi"), { taskRoot: first, workspace: root, budgetMs: 0 })).state, "indexing");
  await rename(first, join(root, "archived"));
  await mkdir(join(second, "pi"), { recursive: true });
  await writeFile(join(second, "pi/one.jsonl"), lines([user("u2", null, "其他任务")]));
  assert.equal((await ready(join(second, "pi"), { taskRoot: second, workspace: root })).state, "ready");
  assert.ok((await readFile(join(root, "archived/pi/one.jsonl"), "utf8")).includes("归档历史"));
});

test("paging an evicted task does not rebuild it or evict another task's usable snapshot", async t => {
  const root = await fixture(t);
  t.mock.timers.enable({ apis: ["Date"] });
  const pages = [];
  for (let i = 0; i < 33; i++) {
    const dir = join(root, String(i)), records = [];
    await mkdir(dir);
    for (let n = 0; n < 7; n++) {
      records.push(user(`u${n}`, n ? `a${n - 1}` : null, `任务${i}轮${n}`), assistant(`a${n}`, `u${n}`, "完成"));
    }
    await writeFile(join(dir, "one.jsonl"), lines(records));
    pages.push(await readPiHistoryPage(dir, { format: 3 }));
    t.mock.timers.tick(1);
  }
  const firstDir = join(root, "0");
  const expired = { format: 3, before: pages[0].nextCursor, budgetMs: 0 };
  await assert.rejects(readPiHistoryPage(firstDir, expired), /history_snapshot_changed/);
  await assert.rejects(readPiHistoryPage(firstDir, { ...expired, before: "invalid" }), /invalid_history_cursor/);
  const older = await readPiHistoryPage(join(root, "1"), { format: 3, before: pages[1].nextCursor });
  assert.equal(older.snapshot, pages[1].snapshot);
  assert.equal(older.turns[0].message, "任务1轮0");
});

test("a warm page that adds projection data releases older caches before returning", async t => {
  const root = await fixture(t), first = join(root, "first"), second = join(root, "second");
  await mkdir(first); await mkdir(second);
  await writeFile(join(first, "one.jsonl"), lines([user("u1", null, "另一任务")]));
  const answer = assistant("a2", "u2", "回答");
  answer.message.content = Array.from({ length: 200 }, (_, i) => ({ type: "text", text: `段落${i}` }));
  await writeFile(join(second, "two.jsonl"), lines([user("u2", null, "详细记录"), answer]));
  // Account for the remaining cache budget as pages in the first task.
  // The second task's projection grows by its real SQLite page count.
  const prepare = DatabaseSync.prototype.prepare, databases = new Set();
  let firstDatabase, extraPages = 0;
  t.mock.method(DatabaseSync.prototype, "prepare", function (sql) {
    const stmt = prepare.call(this, sql);
    if (sql !== "PRAGMA page_count") return stmt;
    firstDatabase ??= this;
    databases.add(this);
    return { get: () => ({ page_count: stmt.get().page_count + (this === firstDatabase ? extraPages : 0) }) };
  });
  await ready(first); await ready(second);
  assert.equal(databases.size, 2);
  const actualPages = [...databases].reduce((sum, db) => sum + prepare.call(db, "PRAGMA page_count").get().page_count, 0);
  extraPages = 16384 - actualPages;
  assert.equal((await ready(second, { format: 3 })).turns[0].id, "u2");
  assert.equal(firstDatabase.isOpen, false);
});


test("explicit terminals supersede transient errors and distinguish a following user turn", async t => {
  const dir = await fixture(t);
  const records = [
    user("u1", null, "第一次"), assistant("a1", "u1", "失败后重试", "error"),
    assistant("a2", "a1", "工具调用", "toolUse"),
    { type: "custom", id: "t1", parentId: "a2", customType: "tugantry.turn_terminal", data: { turnId: "u1", runId: "a".repeat(32), type: "done" } },
    user("u2", "t1", "第二次"), assistant("a3", "u2", "停止", "aborted"),
    { type: "custom", id: "t2", parentId: "a3", customType: "tugantry.turn_terminal", data: { turnId: "u2", runId: "b".repeat(32), type: "error", code: "aborted" } },
  ];
  await writeFile(join(dir, "one.jsonl"), lines(records));
  const { turns } = await ready(dir);
  assert.deepEqual(turns.map(turn => turn.message), ["第一次", "第二次"]);
  assert.deepEqual(turns[0].events.filter(event => event.type === "done" || event.type === "error"), [{ type: "done", data: { reason: "complete" } }]);
  assert.deepEqual(turns[1].events.filter(event => event.type === "error"), [{ type: "error", data: { code: "aborted" } }]);
});

test("a long SCM answer replays from the accepted terminal after reopening the index in v2 and v3", async t => {
  const dir = await fixture(t);
  const scmAnswer = "PR 预览\n" + '段落「核对」\n\t"'.repeat(420);
  const data = { turnId: "u1", runId: "a".repeat(32), type: "done", scmAnswer };
  const records = [user("u1", null, "给我预览"), assistant("a1", "u1", "本段结束"),
    { type: "custom", id: "wrong", parentId: "a1", customType: "tugantry.turn_terminal", data: { ...data, turnId: "another", scmAnswer: "其他轮次" } },
    { type: "custom", id: "right", parentId: "wrong", customType: "tugantry.turn_terminal", data }];
  await writeFile(join(dir, "one.jsonl"), lines(records));
  for (const format of [2, 3]) {
    await closeHistoryIndexes();
    const [turn] = (await ready(dir, { format })).turns;
    assert.deepEqual(turn.events.at(-1), { type: "done", data: { reason: "complete", scmAnswer } });
  }
});

test("guidance attachments use the persisted message and attachment identity", async t => {
  const taskRoot = await fixture(t), dir = join(taskRoot, "pi");
  await mkdir(dir);
  const guidanceId = "a".repeat(32), runId = "b".repeat(32), createdAt = "2026-10-13T01:01:00Z";
  await writeFile(join(dir, "one.jsonl"), lines([
    user("u1", null, "开始"), assistant("a1", "u1", "执行工具", "toolUse"),
    { type: "custom", id: "g1", parentId: "a1", customType: "tugantry.turn_guidance", data: { id: guidanceId, createdAt } },
    user("u2", "g1", "包含文件引用的模型输入"),
  ]));
  const attachments = [{ id: "c".repeat(32), name: "文档.pdf", mimeType: "application/pdf", size: 123 }];
  await writeFile(join(taskRoot, "guidance-attachments.jsonl"), lines([{ guidanceId, runId, message: "用户引导", attachments, createdAt, state: "accepted" }]));
  const { turns } = await ready(dir, { taskRoot });
  assert.deepEqual(turns[0].events.find(event => event.type === "user_guidance").data, { id: guidanceId, message: "用户引导", attachments, runId, createdAt });
});

test("a lone incomplete record cannot be presented as an empty task", async t => {
  const dir = await fixture(t);
  await writeFile(join(dir, "one.jsonl"), '{"type":"message","id":"unfinished"');
  await assert.rejects(ready(dir), /history_unavailable/);
});

test("large visible text still consumes the parsed record budget", async t => {
  const dir = await fixture(t);
  await writeFile(join(dir, "large-text.jsonl"), lines([user("u1", null, "a".repeat(32 * 1024 * 1024))]));
  await assert.rejects(ready(dir), /history_incomplete/);
});

test("oversized optional error facts cannot invalidate an otherwise readable history", async t => {
  const dir = await fixture(t);
  const unrelated = { type: "custom", customType: "other", id: "extra", parentId: "u", data: { reason: "x".repeat(5500) } };
  const terminal = { type: "custom", customType: "tugantry.turn_terminal", id: "end", parentId: "extra",
    data: { type: "error", runId: "a".repeat(32), turnId: "u", code: "pi_rejected", reason: "model_request_too_large", source: "y".repeat(5500), retryable: false } };
  await writeFile(join(dir, "one.jsonl"), lines([user("u", null, "message"), unrelated, terminal]));
  assert.deepEqual((await ready(dir)).turns[0].events.at(-1).data, { code: "pi_rejected" });
});
