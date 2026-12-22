import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

import { CodexEventMapper } from "../codex-event-map.mjs";
import { CodexAppServer } from "../codex-runtime.mjs";
import { createPiEventMapper } from "../event-map.mjs";
import { closeHistoryIndexes, readPiHistoryPage } from "../history-index.mjs";
import { readTaskHistory } from "../session-history.mjs";
import { TurnRunRegistry } from "../turn-runs.mjs";

const cards = events => events.filter(event => event.type === "artifact").map(event => event.data);
const content = text => [{ type: "text", text }];
const projectID = "a".repeat(32);
const taskID = "b".repeat(32);
const toolID = "call-publish";
const command = output => ({ id: toolID, type: "commandExecution", status: "completed", aggregatedOutput: output });

test("two files published by one shell command survive live delivery, readback, and both engines' history", async t => {
  const root = await mkdtemp(join(tmpdir(), "tugantry-published-cards-"));
  t.after(async () => { await closeHistoryIndexes(); await rm(root, { recursive: true, force: true }); });
  const project = join(root, "project"), task = join(root, "task"), sessions = join(root, "sessions");
  await Promise.all([project, task, sessions].map(dir => mkdir(dir)));
  const sources = ["<h1>十一月销售</h1>", "部门,销售额\n门店,1200\n"];
  await writeFile(join(task, "report.html"), sources[0]);
  await writeFile(join(task, "details.csv"), sources[1]);
  const publisher = fileURLToPath(new URL("../project-files-cli.mjs", import.meta.url));
  const output = execFileSync("sh", ["-ec",
    '"$1" "$2" publish report.html --title 月销售分析 && "$1" "$2" publish details.csv',
    "publish", process.execPath, publisher], {
    cwd: task, encoding: "utf8",
    env: { ...process.env, TUGANTRY_TASK_ID: taskID, TUGANTRY_PROJECT_ID: projectID, TUGANTRY_PROJECT_ROOT: project },
  });
  const receipts = output.trimEnd().split("\n");
  const expected = receipts.map(line => JSON.parse(line).artifacts[0]);
  assert.deepEqual(expected.map(file => file.title), ["月销售分析", "details.csv"]);
  for (const [index, file] of expected.entries()) {
    const prefix = `/api/v1/files/files/${projectID}/`;
    assert.ok(file.url.startsWith(prefix));
    assert.equal(await readFile(join(project, file.url.slice(prefix.length)), "utf8"), sources[index]);
  }
  function check(events, codex = false) {
    const files = cards(events);
    assert.deepEqual(files.map(file => [file.url, file.title]), expected.map(file => [file.url, file.title]));
    if (codex) assert.deepEqual(files.map(file => [file.toolCallId, file.artifactIndex]), [[toolID, 0], [toolID, 1]]);
  }

  const result = { type: "tool_execution_end", toolCallId: toolID, toolName: "bash", result: { content: content(output) } };
  const pi = createPiEventMapper();
  check(pi(result).map(value => value.event));
  assert.deepEqual(cards(pi({ ...result, isError: true }).map(value => value.event)), []);
  const messages = [
    { role: "user", content: content("交付文件") },
    { role: "assistant", content: [{ type: "toolCall", id: toolID, name: "bash", arguments: {} }] },
    { role: "toolResult", toolCallId: toolID, toolName: "bash", content: content(output) },
    { role: "assistant", content: content("已交付"), stopReason: "stop" },
  ];
  const records = messages.map((message, index) => ({ type: "message", id: String(index),
    parentId: index ? String(index - 1) : null, timestamp: "2026-11-27T00:00:00Z", message }));
  await writeFile(join(task, "pi.jsonl"), records.map(JSON.stringify).join("\n") + "\n");
  check((await readTaskHistory(task))[0].events);
  for (const format of [2, 3]) {
    let page;
    do { page = await readPiHistoryPage(task, { format }); } while (page.state === "indexing");
    check(page.turns[0].events);
  }

  const partial = receipts[1] + "\n";
  for (const source of ["thread", "rollout"]) {
    const mapper = new CodexEventMapper();
    const live = mapper.map("item/completed", { item: command(partial) });
    const initial = cards(live);
    assert.deepEqual(initial.map(file => [file.title, file.artifactIndex]), [["details.csv", 0]]);
    const recovered = [{ type: "tool_end", data: { id: toolID, output } }];
    const rollouts = new Map([["old-turn", recovered], ["current-turn", recovered]]);
    assert.deepEqual(mapper.rolloutCorrections(rollouts, "unknown-turn"), []);
    const corrections = source === "thread"
      ? mapper.map("turn/completed", { turn: { status: "completed", items: [command(output)] } })
      : mapper.rolloutCorrections(rollouts, "current-turn");
    check(corrections, true);
    const directory = join(root, "journal", source);
    const { run } = await new TurnRunRegistry().open(directory, taskID, "publish");
    for (const event of live) run.append(event);
    const cursor = run.sequence;
    for (const event of corrections) {
      if (event.type !== "done") run.append(event);
    }
    run.finish({ type: "done", data: { reason: "complete" } });
    await run.persist;
    const reopened = await new TurnRunRegistry().open(directory, taskID);
    check(reopened.run.after(cursor), true);
  }
  assert.deepEqual(cards(new CodexEventMapper().map("item/completed", { item: { ...command(output), status: "failed" } })), []);

  const host = new CodexAppServer({ stateRoot: root });
  host.start = async () => {};
  const threadID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", turnID = "turn-1";
  async function history(threadOutput, rolloutOutput) {
    host.request = async () => ({ thread: { turns: [{ id: turnID, status: "completed",
      items: [{ type: "userMessage", content: content("交付文件") }, command(threadOutput)] }] } });
    const payloads = [{ type: "function_call", name: "exec_command", call_id: toolID, arguments: "{}" }];
    if (rolloutOutput !== null) payloads.push({ type: "function_call_output", call_id: toolID, output: rolloutOutput });
    const lines = payloads.map(payload => JSON.stringify({ type: "response_item",
      payload: { ...payload, internal_chat_message_metadata_passthrough: { turn_id: turnID } } }));
    await writeFile(join(sessions, `rollout-${threadID}.jsonl`), lines.join("\n"));
    check((await host.readHistory(threadID))[0].events, true);
  }
  await history(output, partial);
  await history(partial, output);
  await history(output, null);
});
