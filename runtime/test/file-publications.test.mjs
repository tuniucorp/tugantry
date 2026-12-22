import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { access, mkdtemp, mkdir, readFile, rm, symlink, utimes, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { publicationContext, publishForWorker } from "../file-publication-broker.mjs";
import { publishProjectFile, verifyPublishedFile } from "../project-file-publisher.mjs";
import { closeHistoryIndexes, readPiHistoryPage } from "../history-index.mjs";
import { mergePublishedTurns, recordPublication } from "../file-publications.mjs";
import { TurnRunRegistry } from "../turn-runs.mjs";
import { principal, startSupervisor } from "./helpers/supervisor-fixture.mjs";

const cli = fileURLToPath(new URL("../project-files-cli.mjs", import.meta.url));
const titles = events => events.filter(event => event.type === "artifact").map(event => event.data.title);
const checksum = bytes => createHash("sha256").update(bytes).digest("hex");

for (const engine of ["pi", "codex"]) test(`${engine} publishes through a real shell, including partial success, live and after reload`, { skip: engine === "codex" && !process.env.TUGANTRY_TEST_CODEX_BIN ? "set TUGANTRY_TEST_CODEX_BIN to the pinned app-server executable" : false }, async t => {
  const shellQuote = text => "'" + text.replaceAll("'", "'\\''") + "'";
  const publish = [process.execPath, cli, "publish"].map(shellQuote).join(" ");
  const sources = ["docx", "pdf"].map(ext => fileURLToPath(new URL("./fixtures/publication." + ext, import.meta.url)));
  const command = [
    "cp " + shellQuote(sources[0]) + " 行程.docx", "cp " + shellQuote(sources[1]) + " 行程.pdf",
    publish + " '行程.docx' --title '福建行程交付版' | head -c 260", "printf '\\n--cut--\\n'",
    "mkdir stage", "(cd stage && " + publish + " '../行程.pdf' > /dev/null)",
    publish + " '行程.pdf'", publish + " '缺失.pdf'",
  ].join("\n");
  const environment = { PATH: "/usr/bin:/bin", TUGANTRY_TEST_PUBLICATION_COMMAND: command,
    TUGANTRY_RUNTIME_ENGINE: engine, TUGANTRY_LITELLM_CODEX_API_KEY: "test-only-codex-key",
    ...(engine === "codex" ? { TUGANTRY_TEST_CODEX_BIN: process.env.TUGANTRY_TEST_CODEX_BIN } : {}) };
  const runtime = await startSupervisor(t, "file_publication", environment);
  const create = { engine, modelId: "deepseek-flash" };
  const project = await runtime.api("/v1/navigation/projects", { method: "POST", body: { ...create, name: "交付测试" } });
  assert.equal(project.status, 201);
  const task = await runtime.api(`/v1/navigation/projects/${project.body.id}/tasks`, { method: "POST", body: { ...create, name: "新发布" } });
  assert.equal(task.status, 201);
  const route = `/v1/projects/${project.body.key}/tasks/${task.body.key}`;
  const runId = "c".repeat(32);
  const res = await runtime.api(route + "/turns", { method: "POST", body: { principal, actor: principal, runId, message: "发布新文件" } });
  assert.equal(res.status, 202);
  const journal = (await runtime.api(route + "/turns/" + runId + "/events")).body;
  assert.deepEqual(titles(journal), ["福建行程交付版", "行程.pdf"], JSON.stringify(journal));
  const downloadNames = events => events.filter(e => e.type === "artifact").map(e => e.data.downloadName);
  assert.deepEqual(downloadNames(journal), ["行程.docx", "行程.pdf"]);
  const commandEnd = journal.find(e => e.type === "tool_end" && e.data.name === "bash");
  assert.equal(Buffer.byteLength(commandEnd.data.output.split("\n--cut--\n")[0]), 260);
  assert.ok(journal.filter(e => e.type === "artifact").every(e => e.seq < commandEnd.seq));
  const failures = journal.filter(e => e.type === "tool_end" && e.data.name === "project-files");
  assert.equal(failures.length, 1, JSON.stringify(journal));
  const [failed] = failures;
  assert.equal(failed?.data.summary, "缺失.pdf");
  assert.equal(failed.data.state, "failed");
  for (const [i, {data}] of journal.filter(e => e.type === "artifact").entries()) {
    assert.equal(data.artifactIndex, i);
    assert.equal(checksum(await readFile(join(runtime.root, "projects", project.body.key, data.url.split(project.body.id + "/")[1]))),
      checksum(await readFile(sources[i])));
  }
  const browserHistory = engine === "pi" ? "?limit=6&format=cursor-v2&prefer=cursor-v3" : "?limit=6";
  for (const suffix of engine === "pi" ? ["", "?limit=6&format=cursor-v2", browserHistory] : ["", browserHistory]) {
    const history = await runtime.api(route + "/history" + suffix);
    assert.equal(history.status, 200);
    if (suffix === browserHistory) assert.equal(history.body.pagination, engine === "pi" ? "cursor-v3" : "cursor-v1");
    assert.deepEqual(titles(history.body.turns[0].events), titles(journal), suffix);
    assert.deepEqual(downloadNames(history.body.turns[0].events), downloadNames(journal), suffix);
    assert.ok(history.body.turns[0].events.some(e => e.type === "tool_end" && e.data.id === failed.data.id && e.data.output === failed.data.output));
  }
  const reconnect = await runtime.api(route + "/turns/" + runId + "/events?after=" + journal.find(e => e.type === "artifact").seq);
  assert.deepEqual(titles(reconnect.body), ["行程.pdf"]);
  await runtime.stop();
  const past = new Date(Date.now() - 26 * 60 * 60 * 1000);
  await utimes(join(runtime.root, ".tugantry", "projects", project.body.key, "tasks", task.body.key, "turn-runs", runId + ".jsonl"), past, past);
  const restarted = await startSupervisor(t, "file_publication", { ...environment, PI_WORKSPACE: runtime.root });
  assert.equal((await restarted.api(route + "/turns/" + runId + "/events")).status, 404);
  const fresh = await restarted.api(route + "/history" + browserHistory);
  assert.equal(fresh.status, 200);
  assert.deepEqual(titles(fresh.body.turns[0].events), titles(journal));
  assert.deepEqual(downloadNames(fresh.body.turns[0].events), downloadNames(journal));
});

async function saveAndRegister(worker, input) {
  const saved = await publishProjectFile({ projectRoot: worker.projectRoot, taskRoot: worker.cwd,
    projectID: worker.projectID, taskID: worker.legacyTaskID }, input);
  return publishForWorker(worker, { ...input, title: saved.artifacts[0].title, downloadName: saved.artifacts[0].downloadName,
    projectPath: saved.projectPath, sha256: saved.sha256, size: saved.size });
}

async function fixture(t, engine = "codex") {
  const root = await mkdtemp(join(tmpdir(), "new-file-publication-"));
  t.after(() => rm(root, { recursive: true, force: true }));
  const events = [], cwd = join(root, "work"), projectRoot = join(root, "project"), taskRoot = join(root, "private");
  await Promise.all([cwd, projectRoot, taskRoot].map(path => mkdir(path)));
  const worker = { engine, cwd, projectRoot, taskRoot, projectID: "a".repeat(32), legacyTaskID: "b".repeat(32),
    executionProfile: "owner_normal", runtime: { threadID: "thread", publicationTurnId: () => "turn" },
    active: { runId: "c".repeat(32), publicationCalls: new Set(["call"]), published: new Set(), send: event => events.push(event) } };
  const input = { cwd, file: "A.docx", title: "", callID: "call", projectID: worker.projectID, taskID: worker.legacyTaskID, runID: worker.active.runId, threadID: "thread" };
  return { worker, input, events };
}

test("registered versions recover across reader restarts and cannot be reordered by partial stdout", async t => {
  const {worker, input, events} = await fixture(t);
  await writeFile(join(worker.cwd, "A.docx"), "word");
  await writeFile(join(worker.cwd, "B.pdf"), "pdf");
  const word = await saveAndRegister(worker, input);
  await saveAndRegister(worker, { ...input, file: "B.pdf" });
  await saveAndRegister(worker, input);
  assert.deepEqual(titles(events), ["A.docx", "B.pdf"]);
  const process = [{ type: "tool_start", data: { id: "call", name: "bash" } }, { type: "tool_end", data: { id: "call", state: "failed" } },
    { type: "artifact", data: { ...events[1].data, artifactIndex: 0 } }];
  const restored = mergePublishedTurns(worker.taskRoot, "codex", [{ id: "turn", events: process }]);
  assert.deepEqual(titles(restored[0].events), ["A.docx", "B.pdf"]);
  assert.deepEqual(restored[0].events.filter(e => e.type === "artifact").map(e => e.data.artifactIndex), [0, 1]);
  assert.deepEqual(await readFile(join(worker.projectRoot, word.projectPath), "utf8"), "word");
  assert.deepEqual(titles(mergePublishedTurns(worker.taskRoot, "codex", [{ id: "different-turn", events: [] }])[0].events), []);
});

test("registration checks the saved bytes and the owning task before emitting an event", async t => {
  const f = await fixture(t);
  await writeFile(join(f.worker.cwd, "report.docx"), "verified");
  const file = await saveAndRegister(f.worker, { ...f.input, file: "report.docx" });
  const request = { ...f.input, title: "report.docx", projectPath: file.projectPath, size: file.size, sha256: file.sha256 };
  for (const changed of [
    { projectPath: file.projectPath.replace(f.worker.legacyTaskID, "f".repeat(32)) },
    { projectPath: "../report.docx" }, { sha256: "0".repeat(64) }, { size: file.size + 1 },
  ]) await assert.rejects(publishForWorker(f.worker, { ...request, ...changed }), /invalid_publication_receipt/);
  const stored = join(f.worker.projectRoot, file.projectPath);
  await rm(stored);
  await symlink(join(f.worker.cwd, "report.docx"), stored);
  await assert.rejects(publishForWorker(f.worker, request), /invalid_publication_receipt/);
  assert.equal(f.events.length, 1);
});

test("different filenames with identical bytes keep distinct cards across publication retries", async t => {
  const { worker, input, events } = await fixture(t);
  const names = ["客户确认单.pdf", "内部确认单.pdf", "A B.pdf", "A-B.pdf"];
  for (const name of names) {
    await writeFile(join(worker.cwd, name), "same content");
    await saveAndRegister(worker, { ...input, file: name });
  }
  for (const name of names) await saveAndRegister(worker, { ...input, file: name });
  assert.deepEqual(titles(events), names);
  assert.equal(new Set(events.map(event => event.data.url)).size, names.length);
});

test("download names bind to the published source even with a short caption or an old receipt", async t => {
  const { worker, input, events } = await fixture(t);
  const name = "行".repeat(79) + " (终稿).XLSX";
  await writeFile(join(worker.cwd, name), "workbook");
  const file = await saveAndRegister(worker, { ...input, file: name, title: "报价附件" });
  assert.equal(events[0].data.title, "报价附件");
  assert.equal(events[0].data.downloadName, name);
  for (const downloadName of [undefined, "另一份报价.XLSX", "../报价.XLSX"]) {
    const verified = await verifyPublishedFile(worker, { ...file, title: "报价附件", downloadName });
    assert.equal(verified.artifacts[0].url, file.artifacts[0].url);
    assert.equal(verified.artifacts[0].downloadName, undefined);
  }
  const unsafe = "行程|内部.pdf";
  await writeFile(join(worker.cwd, unsafe), "pdf");
  const fallback = await saveAndRegister(worker, { ...input, file: unsafe });
  assert.equal(fallback.artifacts[0].title, unsafe);
  assert.equal(fallback.artifacts[0].downloadName, undefined);
});

test("Codex readback matches a changed native turn ID only to a unique command in the same thread", async t => {
  const { worker, input } = await fixture(t);
  await writeFile(join(worker.cwd, input.file), "word");
  await saveAndRegister(worker, input);
  const turn = (id, command = "call") => ({ id, events: [{ type: "tool_end", data: { id: command, name: "bash", state: "completed" } }] });
  const read = (turns, thread = "thread") => mergePublishedTurns(worker.taskRoot, "codex", turns, thread).map(t => titles(t.events));
  assert.deepEqual(read([turn("history-id"), turn("another", "other")]), [["A.docx"], []]);
  assert.deepEqual(read([turn("history-id")], "another-thread"), [[]]);
  assert.deepEqual(read([turn("history-id"), turn("another")]), [[], []]);
  assert.deepEqual(read([turn("history-id"), turn("turn")]), [[], ["A.docx"]]);
  worker.active.runId = "d".repeat(32);
  worker.active.published.clear();
  worker.runtime.publicationTurnId = () => "other-native-turn";
  await saveAndRegister(worker, input);
  assert.deepEqual(read([turn("history-id")]), [[]]);
});

test("a confirmed file survives a missing native command on its exact turn only", async t => {
  const { worker, input } = await fixture(t, "pi");
  await writeFile(join(worker.cwd, input.file), "word");
  await saveAndRegister(worker, input);
  const terminal = { type: "error", data: { code: "aborted" } };
  const history = mergePublishedTurns(worker.taskRoot, "pi", ["turn", "unrelated"].map(id => ({ id, events: [terminal] })));
  assert.deepEqual(history.map(turn => titles(turn.events)), [["A.docx"], []]);
  assert.deepEqual(history[0].events.at(-1), terminal);
  const sessions = join(worker.taskRoot, "pi");
  await mkdir(sessions);
  t.after(() => closeHistoryIndexes());
  const user = { type: "message", id: "turn", timestamp: "2026-12-01T00:00:00Z", message: { role: "user", content: "发布文件" } };
  await writeFile(join(sessions, "new.jsonl"), JSON.stringify(user) + "\n");
  const read = async format => (await readPiHistoryPage(sessions, { taskRoot: worker.taskRoot, format })).turns.flatMap(turn => titles(turn.events));
  for (const format of [2, 3]) assert.deepEqual(await read(format), ["A.docx"]);
  // Two session branches can share a Pi user entry ID. A missing command cannot distinguish them.
  await writeFile(join(sessions, "fork.jsonl"), JSON.stringify(user) + "\n");
  for (const format of [2, 3]) assert.deepEqual(await read(format), []);
});

test("a full live journal cannot acknowledge a card it did not enqueue", async t => {
  const { worker, input } = await fixture(t);
  const { run } = await new TurnRunRegistry({ maxEvents: 1 }).open(worker.taskRoot, worker.active.runId, "new");
  run.append({ type: "turn_started", data: { message: "publish" } });
  worker.active.send = event => run.append(event);
  worker.active.publicationOpen = () => !run.terminal;
  await writeFile(join(worker.cwd, input.file), "word");
  await assert.rejects(saveAndRegister(worker, input), /publication_stream_closed/);
  assert.deepEqual(titles(run.events), []);
  assert.equal(run.terminal.data.code, "event_buffer_limit");
  assert.deepEqual(titles(mergePublishedTurns(worker.taskRoot, "codex", [{ id: "turn", events: [] }])[0].events), ["A.docx"]);
  await run.persist;
});

test("large new publications paginate individually in both Pi history formats", async t => {
  const { worker } = await fixture(t, "pi");
  t.after(() => closeHistoryIndexes());
  const sessions = join(worker.taskRoot, "pi");
  await mkdir(sessions);
  const messages = [
    { role: "user", content: [{ type: "text", text: "新任务" }] },
    { role: "assistant", content: [{ type: "toolCall", id: "call", name: "bash", arguments: {} }] },
    { role: "toolResult", toolCallId: "call", toolName: "bash", content: [] },
  ];
  const records = messages.map((message, i) => ({ type: "message", id: String(i), parentId: i ? String(i - 1) : null,
    timestamp: "2026-12-01T00:00:00Z", message }));
  await writeFile(join(sessions, "new.jsonl"), records.map(record => JSON.stringify(record)).join("\n") + "\n");
  const expected = [];
  for (let i = 0; i < 320; i++) {
    const digest = checksum(String(i)), title = i + "-文件.pdf";
    const projectPath = `generated/artifacts/${worker.legacyTaskID}/report-${digest.slice(0,16)}.pdf`;
    const url = `/api/v1/files/files/${worker.projectID}/${projectPath}`;
    recordPublication(worker.taskRoot, { engine: "pi", turn: "0", run: worker.active.runId, call: "call" },
      { projectPath, sha256: digest, size: 1, artifacts: [{ version: 1, kind: "file", url, title }] });
    expected.push(title);
  }
  for (const format of [2, 3]) {
    let before = "";
    const actual = [];
    let pages = 0;
    do {
      const page = await readPiHistoryPage(sessions, { taskRoot: worker.taskRoot, format, before,
        detail: Boolean(before), section: before && format === 3 ? "content" : "" });
      assert.ok(Buffer.byteLength(JSON.stringify(page)) < 100_000);
      actual.push(...page.turns.flatMap(turn => titles(turn.events)));
      before = page.turns.at(-1)?.[format === 3 ? "contentCursor" : "detailCursor"] || "";
      assert.ok(++pages < 150);
    } while (before);
    assert.ok(pages > 1);
    assert.deepEqual(actual, expected);
  }
});

test("a registry failure leaves reusable verified bytes, and separate concurrent tasks and later runs stay isolated", async t => {
  const [a,b] = await Promise.all([fixture(t),fixture(t)]);
  await Promise.all([a,b].map(f => writeFile(join(f.worker.cwd, "A.docx"), "same bytes")));
  assert.equal(publicationContext(a.worker, { ...a.input, threadID: "stale" }), null);
  assert.equal(publicationContext(a.worker, { ...a.input, callID: "other-call" }), null);
  assert.equal(publicationContext({ ...a.worker, executionProfile: "collaborator_safe" }, a.input), null);
  const left = join(a.worker.taskRoot, "file-publications.sqlite");
  await symlink(join(a.worker.cwd, "A.docx"), left);
  await Promise.all([assert.rejects(saveAndRegister(a.worker, a.input), /publication_store/), saveAndRegister(b.worker, b.input)]);
  assert.deepEqual(titles(a.events), []);
  assert.deepEqual(titles(b.events), ["A.docx"]);
  await rm(left);
  const receipt = await saveAndRegister(a.worker, a.input);
  assert.equal(receipt.sha256, checksum("same bytes"));
  assert.deepEqual(titles(a.events), ["A.docx"]);
  const empty = await fixture(t);
  mergePublishedTurns(empty.worker.taskRoot, "pi", [{ id:"unrelated",events:[] }]);
  await assert.rejects(access(join(empty.worker.taskRoot, "file-publications.sqlite")), { code: "ENOENT" });
});
