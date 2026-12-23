import * as historyClient from "./history-client.mjs";
import { parseContextUsage } from "./context-usage.mjs";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import ts from "typescript";

import * as recovery from "./active-run-recovery.mjs";
import * as attachments from "./composer-attachments.mjs";
import { appendAnswer, appendThinking, endThinking, startThinking, updateTool } from "./process-records.mjs";
import { applyModelProgress } from "./model-progress.mjs";
import { beginActiveRunReplay, shouldClearStaleRunState, taskRunTerminalErrorMessage, taskRunTransportFailureMessage } from "./active-run-recovery.mjs";
import { createRandomHexId } from "./random-id.mjs";

const pageSource = await readFile(new URL("./page.tsx", import.meta.url), "utf8");

const active = {
  taskId: "task-1",
  runId: "run-1",
  message: "执行一个较长的任务",
  startedAt: "2026-07-24T00:07:00.000Z",
  engine: "pi",
  actorUsername: "alice",
};

test("reuses and resets the partially persisted active Turn before journal replay", () => {
  const history = [
    { id: "old-user", role: "user", kind: "agent", text: "之前的任务", createdAt: "2026-07-23T23:00:00.000Z", engine: "pi" },
    { id: "old-assistant", role: "assistant", kind: "agent", text: "之前的回答", process: [{ type: "answer", text: "之前的回答" }], createdAt: "2026-07-23T23:00:01.000Z", engine: "pi" },
    { id: "native-user", role: "user", kind: "agent", text: active.message, createdAt: "2026-07-24T00:07:01.000Z", engine: "pi", actorUsername: "alice" },
    { id: "native-assistant", role: "assistant", kind: "agent", text: "步骤 6/10", process: [{ type: "tool", id: "write-1" }], createdAt: "2026-07-24T00:07:02.000Z", engine: "pi" },
  ];

  const recovered = beginActiveRunReplay(history, active);

  assert.equal(recovered.length, history.length);
  assert.equal(recovered[0], history[0]);
  assert.equal(recovered[1], history[1]);
  assert.equal(recovered[2].id, "native-user");
  assert.equal(recovered[3].id, "native-assistant");
  assert.equal(recovered[3].text, "");
  assert.deepEqual(recovered[3].process, []);
});

test("does not erase an earlier completed Turn with the same prompt", () => {
  const history = [
    { id: "old-user", role: "user", kind: "agent", text: active.message, createdAt: "2026-07-24T00:05:00.000Z", engine: "pi" },
    { id: "old-assistant", role: "assistant", kind: "agent", text: "已经完成", process: [{ type: "answer", text: "已经完成" }], createdAt: "2026-07-24T00:05:10.000Z", engine: "pi" },
  ];

  const recovered = beginActiveRunReplay(history, active);

  assert.equal(recovered.length, 4);
  assert.equal(recovered[1], history[1]);
  assert.equal(recovered[2].id, "task-1:run-1:user");
  assert.equal(recovered[3].id, "task-1:run-1:assistant");
});

test("reuses an active Turn even when execution was queued before persistence", () => {
  const history = [
    { id: "native-user", role: "user", kind: "agent", text: active.message, createdAt: "2026-07-24T00:10:00.000Z", engine: "pi", actorUsername: "alice" },
    { id: "native-assistant", role: "assistant", kind: "agent", text: "刚开始执行", process: [{ type: "answer", text: "刚开始执行" }], createdAt: "2026-07-24T00:10:01.000Z", engine: "pi" },
  ];

  const recovered = beginActiveRunReplay(history, active);

  assert.equal(recovered.length, 2);
  assert.equal(recovered[0].id, "native-user");
  assert.equal(recovered[1].id, "native-assistant");
  assert.equal(recovered[1].text, "");
});

test("does not merge another member's matching prompt into the active shared Turn", () => {
  const history = [
    { id: "bob-user", role: "user", kind: "agent", text: active.message, createdAt: "2026-07-24T00:07:01.000Z", engine: "pi", actorUsername: "bob" },
    { id: "bob-assistant", role: "assistant", kind: "agent", text: "Bob 的回答", createdAt: "2026-07-24T00:07:02.000Z", engine: "pi" },
  ];

  const recovered = beginActiveRunReplay(history, active);

  assert.equal(recovered.length, 4);
  assert.equal(recovered[1], history[1]);
  assert.equal(recovered[2].actorUsername, "alice");
});

test("reconciles a browser-only running marker from the Backend inactive state", () => {
  assert.equal(shouldClearStaleRunState({ active: false }, false), true);
  assert.equal(shouldClearStaleRunState({ active: true, runId: "" }, false), true);
  assert.equal(shouldClearStaleRunState({ active: true, runId: "run-1" }, false), false);
});

test("does not race a stream owned by the current page", () => {
  assert.equal(shouldClearStaleRunState({ active: false }, true), false);
});

test("treats an aborted terminal event as a normal user stop", () => {
  assert.equal(taskRunTerminalErrorMessage("aborted"), null);
  assert.equal(taskRunTerminalErrorMessage("task_busy"), "已有成员正在运行这个任务，请等待当前 Turn 完成。");
  assert.equal(taskRunTerminalErrorMessage("runtime_restarted"), "运行环境在任务执行期间重启，本次结果不明确，请检查任务输出后再决定是否重试。");
  assert.equal(taskRunTerminalErrorMessage("provider_error"), "Agent 运行失败，请稍后重试");
});

test("retries resumable transport failures without leaking browser error text", () => {
  assert.equal(taskRunTransportFailureMessage(true, 0), null);
  assert.match(taskRunTransportFailureMessage(false, 0), /尚未确认安全续传/);
  assert.match(taskRunTransportFailureMessage(true, 20), /任务仍由运行环境保留/);
  assert.doesNotMatch(taskRunTransportFailureMessage(true, 20), /Load failed/);
});

test("active-run recovery clears stale running and stopping indicators", () => {
  const resumeActiveTaskRun = pageSource.match(/async function resumeActiveTaskRun[\s\S]*?\n  }\n\n  async function runPrompt/)?.[0] || "";

  assert.match(resumeActiveTaskRun, /shouldClearStaleRunState/);
  assert.match(resumeActiveTaskRun, /setRunningTaskIds[\s\S]*next\.delete\(task\.id\)/);
  assert.match(resumeActiveTaskRun, /setStoppingTaskIds[\s\S]*next\.delete\(task\.id\)/);
});

test("detached running markers are reconciled without polling live streams", () => {
  assert.match(pageSource, /activeRunProbeInFlightRef/);
  assert.match(pageSource, /runningTaskIds\.size === 0/);
  assert.match(pageSource, /abortControllersRef\.current\.has\(taskID\)[\s\S]*continue/);
  assert.match(pageSource, /setInterval\(reconcileDetachedRuns, 5000\)/);
  assert.match(pageSource, /addEventListener\("focus", reconcileWhenVisible\)/);
  assert.match(pageSource, /addEventListener\("visibilitychange", reconcileWhenVisible\)/);
});

test("terminal SSE releases the reader without waiting for proxy EOF", () => {
  const consumeTaskRun = pageSource.match(/async function consumeTaskRun[\s\S]*?\n  }\n\n  async function resumeActiveTaskRun/)?.[0] || "";

  assert.match(consumeTaskRun, /eventType === "done"[\s\S]*terminal = true;[\s\S]*break;/);
  assert.match(consumeTaskRun, /eventType === "error"[\s\S]*taskRunTerminalErrorMessage/);
  assert.match(consumeTaskRun, /if \(terminal\)[\s\S]*reader\.cancel\(\)[\s\S]*break;/);
});

test("mid-stream reader failures reconnect the same resumable Run", () => {
  const consumeTaskRun = pageSource.match(/async function consumeTaskRun[\s\S]*?\n  }\n\n  async function resumeActiveTaskRun/)?.[0] || "";

  assert.match(consumeTaskRun, /chunk = await reader\.read\(\)/);
  assert.match(consumeTaskRun, /reader\.read\(\)[\s\S]*?taskRunTransportFailureMessage\(resumable, reconnects\)[\s\S]*?streamReadFailed = true;[\s\S]*?break;/);
  assert.match(consumeTaskRun, /if \(streamReadFailed\)[\s\S]*?reconnects \+= 1;[\s\S]*?await waitToReconnect\(\);[\s\S]*?continue;/);
});

test("stop keeps the active event subscription until Runtime emits a terminal event", () => {
  const stopTaskRun = pageSource.match(/async function stopTaskRun[\s\S]*?\n  }\n\n  async function sendMemberMessage/)?.[0] || "";

  assert.match(stopTaskRun, /setStoppingTaskIds/);
  assert.match(stopTaskRun, /\/abort/);
  assert.match(stopTaskRun, /body\.state === "finished"[\s\S]*abortControllersRef/);
  assert.match(stopTaskRun, /setRunningTaskIds[\s\S]*next\.delete\(task\.id\)/);
  assert.match(stopTaskRun, /selectTask\(task, runtimeEngine, true\)/);
  assert.doesNotMatch(stopTaskRun, /body\.state === "cancelling"[\s\S]*abortControllersRef/);
});

test('retry preparation failure gives a specific recovery instruction', () => {
  assert.equal(taskRunTerminalErrorMessage('codex_retry_failed'), '无法准备重试，原会话已保留。请发送一条新消息继续，或联系管理员。');
});

// Run the actual page handlers, including their HTTP/SSE and finalization paths.
// State setters are synchronous so assertions observe the resulting projection.
const pageAST = ts.createSourceFile("page.tsx", pageSource, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
const handlerNames = new Set([
  "fetchTaskHistory", "consumeTaskRun", "resumeActiveTaskRun", "attachQueuedTaskRun", "runPrompt",
  "advanceTaskRecovery", "isTaskRecoveryCurrent", "refreshTaskRunHistory",
]);
const handlerSources = [];
function collectHandlers(node) {
  if ((ts.isFunctionDeclaration(node) && handlerNames.has(node.name?.text)) ||
      (ts.isClassDeclaration(node) && node.name?.text === "TerminalTaskRunError")) {
    handlerSources.push(node.getText(pageAST));
  }
  ts.forEachChild(node, collectHandlers);
}
collectHandlers(pageAST);
const handlerCode = ts.transpileModule(handlerSources.join("\n"), {
  compilerOptions: { target: ts.ScriptTarget.ES2022 },
}).outputText;
const testTask = { id: "task-1", engine: "pi" };
const savedMessages = [{ id: "saved", role: "assistant", text: "已保存的完整回答", message: "", events: [] }];
const savedHistory = { formatVersion: 2, state: "ready", snapshot: "test", turns: savedMessages };
const partialMessages = [{ id: "partial", role: "assistant", text: "已接收的部分回答" }];
const jsonResponse = (status, body) => Response.json(body, { status });
const terminalResponse = (type = "done", data = {}) => new Response(`event: ${type}\ndata: ${JSON.stringify(data)}\n\n`);

function pageHarness(respond = () => undefined, overrides = {}) {
  const state = {
    error: "", name: "测试用户", running: new Set(), stopping: new Set(), attached: new Set(),
    queues: {},
    messages: { [testTask.id]: [...partialMessages] }, pages: {}, requests: [], finishedGoals: [], clearedGoals: [],
    updateCalls: 0,
  };
  const set = (field) => (value) => { state[field] = typeof value === "function" ? value(state[field]) : value; };
  const scope = {
    ...recovery, ...attachments, ...historyClient, parseContextUsage, appendAnswer, appendThinking, startThinking, endThinking, updateTool, applyModelProgress, createRandomHexId,
    storeTaskContextUsage: () => {},
    window: { setTimeout: callback => setTimeout(callback, 0), clearTimeout },
    selectedTask: testTask, selectedTaskIdRef: { current: testTask.id }, historyLoading: false,
    abortControllersRef: { current: new Map() }, taskRecoveryVersionsRef: { current: new Map() },
    activeGoalIdsRef: { current: new Map() }, goalRunsRef: { current: new Map() },
    completedQueueRunIdsRef: { current: new Set() }, knownQueueRunIdsRef: { current: new Map() },
    attachedQueueRunIds: state.attached, attachmentCapabilities: {}, taskMessages: state.messages,
    conversationAutoFollowRef: { current: false }, inputHistoryIndexRef: { current: 0 }, inputHistoryDraftRef: { current: "" },
    username: "employee", setError: set("error"), setName: set("name"),
    setRunningTaskIds: set("running"), setStoppingTaskIds: set("stopping"), setAttachedQueueRunIds: set("attached"),
    setTaskPromptQueues: set("queues"),
    setCompletedTaskIds: () => {}, setUpdatedSharedTaskIds: () => {},
    setInput: () => {}, setEditingLatest: () => {}, setGoalMode: () => {}, updateTaskDraftAttachments: () => {},
    requestAnimationFrame: () => {}, scrollConversationToBottom: () => {}, finishProcess: (messages) => messages,
    isAbortError: (reason) => reason?.name === "AbortError", replayHistory: (turns) => turns,
    updateTaskMessages: (taskId, update) => {
      state.updateCalls += 1;
      state.messages[taskId] = typeof update === "function" ? update(state.messages[taskId] || []) : update;
    },
    storeHistoryPage: (taskId, history) => { state.pages[taskId] = history; },
    loadAndAttachQueuedPrompt: async () => false,
    finishGoalRun: async (...args) => { state.finishedGoals.push(args); },
    clearGoalRun: (...args) => { state.clearedGoals.push(args); },
    ...overrides,
  };
  const fetcher = async (path, init) => {
    state.requests.push({ path, method: init?.method || "GET" });
    const response = await respond(path, init, state);
    if (response) return response;
    if (path.endsWith("/active-run")) return jsonResponse(200, { active: true, runId: "run-1" });
    if (path.includes("/active-run/events")) return jsonResponse(404, { error: "active_run_not_found" });
    if (path.includes("/history")) return jsonResponse(200, { ...savedHistory, nextCursor: "older", hasMore: true });
    if (path === "/api/v1/chat/stream") return terminalResponse();
    throw new Error(`unexpected request: ${path}`);
  };
  scope.authenticatedFetch = fetcher;
  scope.runtimeFetch = fetcher;
  const api = new Function(...Object.keys(scope), `${handlerCode}\nreturn { consumeTaskRun, resumeActiveTaskRun, attachQueuedTaskRun, runPrompt, advanceTaskRecovery };`)(...Object.values(scope));
  return { state, scope, api };
}

const historyRequests = (state) => state.requests.filter(({ path }) => path.includes("/history"));

test("completed-run race refreshes history once without an error or goal continuation", async () => {
  const { state, scope, api } = pageHarness();
  scope.goalRunsRef.current.set("run-1", { text: "继续完成目标" });
  await api.resumeActiveTaskRun(testTask);
  assert.equal(state.error, "");
  assert.deepEqual(state.messages[testTask.id], savedMessages);
  assert.equal(state.pages[testTask.id].nextCursor, "older");
  assert.equal(historyRequests(state).length, 1);
  assert.equal(state.running.size, 0);
  assert.equal(state.stopping.size, 0);
  assert.equal(scope.abortControllersRef.current.size, 0);
  assert.equal(state.finishedGoals.length, 0, "a missing index is not a successful terminal event");
  assert.equal(state.requests.filter(({ method }) => method === "POST").length, 0);
});

test("history failure preserves the partial answer and reports a recovery instruction", async () => {
  const { state, api } = pageHarness(path => path.includes("/history") ? jsonResponse(503, {}) : undefined);
  await api.resumeActiveTaskRun(testTask);
  assert.deepEqual(state.messages[testTask.id], partialMessages);
  assert.equal(state.error, "任务记录暂未更新，请重新打开任务查看。");
  assert.equal(historyRequests(state).length, 1);
});

test("history failure does not replace another operation's error", async () => {
  const { state, api } = pageHarness((path, _init, current) => {
    if (!path.includes("/history")) return;
    current.error = "附件上传失败，请重试";
    return jsonResponse(503, {});
  });
  await api.resumeActiveTaskRun(testTask);
  assert.equal(state.error, "附件上传失败，请重试");
});

test("queued-run attachment uses the same quiet recovery and failure semantics", async () => {
  for (const status of [200, 503]) {
    const { state, api } = pageHarness(path => path.includes("/history") ? jsonResponse(status, savedHistory) : undefined);
    state.queues[testTask.id] = [{ id: "queued-1", source: "manual", status: "running", text: "等待执行" }];
    await api.attachQueuedTaskRun(testTask, { id: "queued-1", text: "等待执行" }, []);
    assert.equal(state.error, status === 200 ? "" : "任务记录暂未更新，请重新打开任务查看。");
    assert.equal(historyRequests(state).length, 1);
    assert.equal(state.attached.size, 0);
    assert.deepEqual(state.queues[testTask.id], []);
    assert.equal(state.requests.filter(({ method }) => method === "POST").length, 0);
  }
});

test("task_busy remains a real conflict even for a resumable observer", async () => {
  const { api } = pageHarness();
  await assert.rejects(api.consumeTaskRun(testTask, new AbortController(), async () => jsonResponse(409, { error: "task_busy" }), true), /已有成员正在运行这个任务/);
});

test("only a matching observation 404 is recoverable as missing history", async () => {
  const { api } = pageHarness();
  for (const [status, code, observing] of [[404, "task_not_found", true], [403, "active_run_not_found", true], [404, "active_run_not_found", false]]) {
    await assert.rejects(api.consumeTaskRun(testTask, new AbortController(), async () => jsonResponse(status, { error: code }), observing));
  }
});

test("authentication and Agent errors survive a successful native-history refresh", async () => {
  for (const [response, expected] of [[jsonResponse(401, {}), "登录已失效"], [terminalResponse("error", { code: "provider_error" }), "Agent 运行失败"]]) {
    const { state, api } = pageHarness(path => path.includes("/active-run/events") ? response : undefined);
    await api.resumeActiveTaskRun(testTask);
    assert.match(state.error, new RegExp(expected));
  }
});

test("a normal direct Turn completes without an extra history request", async () => {
  const { state, api } = pageHarness();
  await api.runPrompt("新的请求", testTask);
  assert.equal(state.error, "");
  assert.equal(historyRequests(state).length, 0);
  assert.equal(state.requests.filter(({ method }) => method === "POST").length, 1);
  assert.equal(state.finishedGoals.length, 1);
});

test("successful and aborted streams keep their existing completion behavior", async () => {
  for (const response of [terminalResponse(), terminalResponse("error", { code: "aborted" })]) {
    const { state, api } = pageHarness((path, _init, current) => {
      if (!path.includes("/active-run/events")) return;
      current.stopping.add(testTask.id);
      return response;
    });
    await api.resumeActiveTaskRun(testTask);
    assert.equal(state.error, "");
    assert.equal(state.running.size, 0);
    assert.equal(state.stopping.size, 0);
  }
});

test("a late recovery response cannot overwrite a newer Turn or its error", async () => {
  for (const status of [200, 503]) {
    let resolveHistory;
    let historyStarted;
    const started = new Promise(resolve => { historyStarted = resolve; });
    const { state, api } = pageHarness(path => {
      if (!path.includes("/history")) return;
      historyStarted();
      return new Promise(resolve => { resolveHistory = resolve; });
    });
    const recovery = api.resumeActiveTaskRun(testTask);
    await started;
    await api.runPrompt("新的请求", testTask);
    resolveHistory(jsonResponse(status, savedHistory));
    await recovery;
    assert.equal(state.messages[testTask.id].at(-2).text, "新的请求");
    assert.equal(state.error, "");
    assert.equal(state.finishedGoals.length, 1, "only the new Run can complete its goal");
  }
});

test("switching tasks during recovery cannot show the old task's failure", async () => {
  const { state, scope, api } = pageHarness(path => {
    if (!path.includes("/history")) return;
    scope.selectedTaskIdRef.current = "another-task";
    return jsonResponse(503, {});
  });
  await api.resumeActiveTaskRun(testTask);
  assert.equal(state.error, "");
});

test("a stale active-run probe cannot reconnect an old Run after a newer Turn", async () => {
  let resolveProbe;
  const { state, api } = pageHarness(path => path.endsWith("/active-run") ? new Promise(resolve => { resolveProbe = resolve; }) : undefined);
  const probe = api.resumeActiveTaskRun(testTask);
  await api.runPrompt("新执行", testTask);
  resolveProbe(jsonResponse(200, { active: true, runId: "old-run" }));
  await probe;
  assert.equal(state.requests.filter(({ path }) => path.includes("/active-run/events")).length, 0);
  assert.equal(historyRequests(state).length, 0);
  assert.equal(state.finishedGoals.length, 1);
});

test("a manual history reload supersedes an older recovery", async () => {
  let resolveHistory;
  let historyStarted;
  const started = new Promise(resolve => { historyStarted = resolve; });
  const { state, api } = pageHarness(path => {
    if (!path.includes("/history")) return;
    historyStarted();
    return new Promise(resolve => { resolveHistory = resolve; });
  });
  const restoring = api.resumeActiveTaskRun(testTask);
  await started;
  api.advanceTaskRecovery(testTask.id);
  state.messages[testTask.id] = [{ id: "reloaded", text: "手动重载的更新结果" }];
  resolveHistory(jsonResponse(200, savedHistory));
  await restoring;
  assert.equal(state.messages[testTask.id][0].id, "reloaded");
  assert.equal(state.pages[testTask.id], undefined);
});

test("an old subscription finalizer does not clear a replacement controller", async () => {
  let resolveEvents;
  let eventsStarted;
  const started = new Promise(resolve => { eventsStarted = resolve; });
  const { state, scope, api } = pageHarness(path => {
    if (!path.includes("/active-run/events")) return;
    eventsStarted();
    return new Promise(resolve => { resolveEvents = resolve; });
  });
  const restoring = api.resumeActiveTaskRun(testTask);
  await started;
  // An explicit stop acknowledgement can release the old controller before
  // its pending subscription finishes. A later Run owns the replacement.
  api.advanceTaskRecovery(testTask.id);
  const replacement = new AbortController();
  scope.abortControllersRef.current.set(testTask.id, replacement);
  state.stopping.add(testTask.id);
  resolveEvents(terminalResponse());
  await restoring;
  assert.equal(scope.abortControllersRef.current.get(testTask.id), replacement);
  assert.equal(state.running.has(testTask.id), true);
  assert.equal(state.stopping.has(testTask.id), true);
  assert.equal(historyRequests(state).length, 0);
  assert.equal(state.finishedGoals.length, 0);
});

test("a broken resumable stream keeps its cursor and drops duplicate events", async () => {
  const { state, api } = pageHarness();
  const cursors = [];
  const encoder = new TextEncoder();
  let reads = 0;
  const broken = new Response(new ReadableStream({
    pull(controller) {
      if (reads++ === 0) {
        controller.enqueue(encoder.encode('event: stream_capability\ndata: {"resumable":true}\n\nid: 1\nevent: text_delta\ndata: "第一段"\n\n'));
      } else controller.error(new TypeError("stream interrupted"));
    },
  }));
  const result = await api.consumeTaskRun(testTask, new AbortController(), async after => {
    cursors.push(after);
    return cursors.length === 1 ? broken : new Response('id: 1\nevent: text_delta\ndata: "第一段"\n\nid: 2\nevent: text_delta\ndata: "第二段"\n\nid: 3\nevent: done\ndata: {}\n\n');
  });
  assert.deepEqual(cursors, [0, 1]);
  assert.equal(result.status, "terminal");
  assert.equal(result.answerText, "第一段第二段");
  assert.equal(state.messages[testTask.id].at(-1).text, "已接收的部分回答第一段第二段");
});

test("consumeTaskRun coalesces text/thinking deltas per animation frame and flushes synchronously on boundary events", async () => {
  const frames = new Map();
  let nextFrameId = 1;
  let scheduledCount = 0;
  let cancelledCount = 0;
  const { state, api } = pageHarness(undefined, {
    requestAnimationFrame: (callback) => {
      scheduledCount += 1;
      const id = nextFrameId++;
      frames.set(id, callback);
      return id;
    },
    cancelAnimationFrame: (id) => {
      if (frames.delete(id)) cancelledCount += 1;
    },
  });
  state.messages[testTask.id] = [{ id: "a1", role: "assistant", text: "" }];

  const encoder = new TextEncoder();
  let releaseSecondChunk;
  const firstChunkDelivered = new Promise((resolve) => {
    const stream = new ReadableStream({
      async start(controller) {
        // Burst of 10 text_delta events in one chunk -> coalesced into a single rAF flush
        controller.enqueue(encoder.encode(
          Array.from({ length: 10 }, (_, idx) => `event: text_delta\ndata: "${idx}"\n\n`).join(""),
        ));
        resolve();
        await new Promise((next) => { releaseSecondChunk = next; });
        // Switch to thinking_delta, then tool_start boundary, then final text_delta + done
        controller.enqueue(encoder.encode([
          'event: thinking_start\ndata: {}\n\n',
          'event: thinking_delta\ndata: "先思考"\n\n',
          'event: thinking_delta\ndata: "再行动"\n\n',
          'event: thinking_end\ndata: {}\n\n',
          'event: tool_start\ndata: {"id":"t1","name":"read","summary":"a.ts"}\n\n',
          'event: text_delta\ndata: "收尾"\n\n',
          'event: text_delta\ndata: "完成"\n\n',
          'event: done\ndata: {}\n\n',
        ].join("")));
        controller.close();
      },
    });
    api._testResponse = new Response(stream);
  });

  const runPromise = api.consumeTaskRun(testTask, new AbortController(), async () => api._testResponse);
  await firstChunkDelivered;
  // Wait a microtask so reader.read() processes the first chunk.
  await new Promise((resolve) => setTimeout(resolve, 10));

  assert.equal(scheduledCount, 1, "10 consecutive text_delta events should schedule only one animation frame");
  assert.equal(state.updateCalls, 0, "deltas should stay buffered until the animation frame runs");

  // Run the single scheduled animation frame -> all 10 deltas apply in 1 state update.
  for (const [id, cb] of [...frames.entries()]) {
    frames.delete(id);
    cb();
  }
  assert.equal(state.updateCalls, 1);
  assert.equal(state.messages[testTask.id][0].text, "0123456789");

  // Release the rest of the stream without running any further animation frames:
  // thinking_end and done must flush pending thinking_delta / text_delta synchronously.
  releaseSecondChunk();
  const result = await runPromise;
  assert.equal(result.status, "terminal");
  assert.equal(result.answerText, "0123456789收尾完成");
  const assistant = state.messages[testTask.id][0];
  assert.equal(assistant.text, "0123456789收尾完成");
  assert.deepEqual(
    assistant.process.map((step) => step.type === "answer" ? `answer:${step.text}` : step.type === "thinking" ? `thinking:${step.text}:${step.active}` : `tool:${step.id}`),
    ["answer:0123456789", "thinking:先思考再行动:false", "tool:t1", "answer:收尾完成"],
  );
  assert.equal(frames.size, 0, "no dangling animation frame callbacks remain after stream finishes");
  assert.ok(cancelledCount >= 2, "boundary events cancel pending animation frames upon synchronous flush");
});

test("maps event_buffer_limit and journal_persist_failed to actionable user messages", () => {
  assert.equal(taskRunTerminalErrorMessage("event_buffer_limit"), "本轮处理步骤过多，已停止。请先检查已有文件，再分步继续未完成的部分。");
  assert.equal(taskRunTerminalErrorMessage("journal_persist_failed"), "任务记录保存失败，本次结果不明确，请先检查已有结果。");
});

test("process_folded marks notice, keeps streaming answerText intact, and syncs native history on completion", async () => {
  const { state, api } = pageHarness((path) => {
    if (path === "/api/v1/chat/stream") {
      return new Response([
        "id: 1\nevent: turn_started\ndata: {\"message\":\"改图\"}\n\n",
        "id: 2\nevent: text_delta\ndata: \"第一段\"\n\n",
        "id: 10\nevent: process_folded\ndata: {\"reason\":\"process_window\"}\n\n",
        "id: 11\nevent: text_delta\ndata: \"第二段\"\n\n",
        "id: 12\nevent: done\ndata: {\"reason\":\"complete\"}\n\n",
      ].join(""));
    }
    return undefined;
  }, {
    updateLastUser: (messages, update) => messages.map((item, index) => (index === messages.length - 2 && item.role === "user" ? update(item) : item)),
  });

  await api.runPrompt("改图", testTask, false, [], false, { id: "goal-1", text: "改图", attempt: 1 });
  assert.equal(state.error, "");
  assert.equal(historyRequests(state).length, 1, "expected native history refresh after process_folded turn completes");
  assert.equal(state.finishedGoals.length, 1);
  assert.equal(state.finishedGoals[0][2], "第一段第二段");
});
