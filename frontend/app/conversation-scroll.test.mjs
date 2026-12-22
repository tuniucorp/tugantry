import { HistoryReadError } from "./history-client.mjs";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";
import ts from "typescript";

import { conversationBottomThreshold, isConversationNearBottom, preservedScrollTop, shouldFillConversationHistory } from "./conversation-scroll.mjs";

// 执行页面中的实际请求函数和 Effect，覆盖尺寸判断以外的异步状态。
const pageSource = readFileSync(new URL("./page.tsx", import.meta.url), "utf8");
const pageAST = ts.createSourceFile("page.tsx", pageSource, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
const home = pageAST.statements.find(node => ts.isFunctionDeclaration(node) && node.name?.text === "Home");
const historyFunctions = new Set(["beginHistoryRequest", "finishHistoryRequest", "loadOlderHistory"]);
const functionSources = home.body.statements.filter(node => ts.isFunctionDeclaration(node) && historyFunctions.has(node.name?.text)).map(node => node.getText(pageAST));
function effectSource(hook, marker) {
  const statement = home.body.statements.find(node => ts.isExpressionStatement(node) && ts.isCallExpression(node.expression)
    && node.expression.expression.getText(pageAST) === hook && node.expression.arguments[0]?.getText(pageAST).includes(marker));
  assert.ok(statement, `页面缺少 ${marker} Effect`);
  return statement.expression.arguments[0].getText(pageAST);
}
const historyCode = ts.transpileModule([
  ...functionSources,
  `function fillEffect() { return (${effectSource("useEffect", "shouldFillConversationHistory")})(); }`,
  `function anchorEffect() { return (${effectSource("useLayoutEffect", "preservedScrollTop")})(); }`,
].join("\n"), { compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS } }).outputText;

function historyFixture({ ignoreAbort = false } = {}) {
  const frames = new Map();
  const observers = new Set();
  const requests = [];
  let frameID = 0;
  let cleanup;
  const state = {
    AbortController, shouldFillConversationHistory, preservedScrollTop,
    selectedTask: { id: "A" }, selectedTaskIdRef: { current: "A" },
    historyLoading: false, running: false, taskWorkspaceVisible: true,
    taskHistoryPages: { A: { hasMore: true, nextCursor: "cursor-1", loadingOlder: false } },
    automaticHistoryCursorsRef: { current: { taskId: "", cursors: new Set() } },
    historyAbortControllerRef: { current: null }, pendingHistoryAnchorRef: { current: null },
    conversationRef: { current: { scrollHeight: 400, clientHeight: 400, scrollTop: 0 } },
    taskMessages: { A: [{ id: "newest" }] }, error: "",
    setTaskHistoryPages(update) { state.taskHistoryPages = update(state.taskHistoryPages); },
    updateTaskMessages(taskId, update) { state.taskMessages[taskId] = update(state.taskMessages[taskId] || []); },
    storeHistoryPage(taskId, page) { state.taskHistoryPages[taskId] = { ...page, loadingOlder: false }; },
    runtimeFetch() {}, setError(error) { state.error = typeof error === "function" ? error(state.error) : error; },
    isAbortError(reason) { return reason.name === "AbortError"; },
    HistoryReadError,
    fetchTaskHistory(taskId, _fetcher, signal, cursor) {
      return new Promise((resolve, reject) => {
        requests.push({ taskId, cursor, resolve, reject, signal });
        if (!ignoreAbort) signal.addEventListener("abort", () => reject(new DOMException("Aborted", "AbortError")), { once: true });
      });
    },
    requestAnimationFrame(callback) { frames.set(++frameID, callback); return frameID; },
    cancelAnimationFrame(id) { frames.delete(id); },
    ResizeObserver: class {
      constructor(callback) { this.callback = callback; }
      observe() { observers.add(this); }
      disconnect() { observers.delete(this); }
    },
  };
  vm.createContext(state);
  vm.runInContext(historyCode, state);
  return {
    state, requests,
    render() { cleanup?.(); cleanup = state.fillEffect(); },
    frame() { const pending = [...frames.values()]; frames.clear(); for (const callback of pending) callback(); },
    resize() { for (const observer of [...observers]) observer.callback(); },
    select(taskId) {
      state.historyAbortControllerRef.current?.abort();
      state.selectedTask = { id: taskId }; state.selectedTaskIdRef.current = taskId;
      state.taskHistoryPages[taskId] ||= { hasMore: false, nextCursor: "", loadingOlder: false };
    },
  };
}
const settleHistory = () => new Promise(resolve => setImmediate(resolve));
const historyPage = (nextCursor = "", messages = []) => ({ messages, hasMore: Boolean(nextCursor), nextCursor });

test("automatic history loading advances short pages and stops on overflow", async () => {
  const fixture = historyFixture();
  fixture.render(); fixture.frame(); fixture.resize();
  assert.equal(fixture.requests.length, 1, "同一游标只允许一个在途请求");
  fixture.requests[0].resolve(historyPage("cursor-2", [{ id: "older" }]));
  await settleHistory();
  fixture.render(); fixture.frame();
  assert.equal(fixture.requests[1].cursor, "cursor-2", "不足一屏时继续补页");
  fixture.state.conversationRef.current.scrollHeight = 1000;
  fixture.requests[1].resolve(historyPage("cursor-3", [{ id: "oldest" }]));
  await settleHistory();
  fixture.render(); fixture.frame();
  assert.equal(fixture.requests.length, 2, "已有滚动空间时停止自动补页");
});

test("automatic history loading stops at the last page and on a repeated cursor", async () => {
  for (const cursor of ["", "cursor-1"]) {
    const fixture = historyFixture();
    fixture.render(); fixture.frame();
    fixture.requests[0].resolve(historyPage(cursor)); await settleHistory();
    fixture.render(); fixture.frame(); fixture.resize();
    assert.equal(fixture.requests.length, 1, `游标 ${cursor || "已结束"} 不重复请求`);
  }
});

test("failed automatic loading waits for manual retry", async () => {
  const fixture = historyFixture();
  fixture.render(); fixture.frame();
  fixture.requests[0].reject(new Error("无法读取任务历史会话")); await settleHistory();
  fixture.render(); fixture.frame(); fixture.resize();
  assert.equal(fixture.requests.length, 1, "错误后不能自动重试");
  assert.equal(fixture.state.taskHistoryPages.A.loadingOlder, false);
  const manual = fixture.state.loadOlderHistory();
  assert.equal(fixture.requests.length, 2, "用户仍可手动重试");
  fixture.requests[1].resolve(historyPage()); await manual;
  assert.equal(fixture.state.error, "", "重试成功后清除历史读取错误");
});

test("switching away releases cancelled history and returning retries automatically", async () => {
  const fixture = historyFixture();
  fixture.render(); fixture.frame();
  fixture.select("B");
  await settleHistory();
  assert.equal(fixture.state.taskHistoryPages.A.loadingOlder, false, "取消后必须释放原任务状态");
  fixture.render(); fixture.frame();
  fixture.select("A"); fixture.render(); fixture.frame();
  assert.equal(fixture.requests.length, 2, "切回缓存任务后应恢复补页");
  fixture.requests[1].resolve(historyPage()); await settleHistory();
});

test("successful history loading preserves another operation's error", async () => {
  const fixture = historyFixture();
  fixture.state.error = "模型额度不足";
  const loading = fixture.state.loadOlderHistory();
  fixture.requests[0].resolve(historyPage()); await loading;
  assert.equal(fixture.state.error, "模型额度不足");
});

test("late completion of an aborted request cannot overwrite a replacement request", async () => {
  const fixture = historyFixture({ ignoreAbort: true });
  fixture.render(); fixture.frame();
  fixture.select("B"); fixture.select("A"); fixture.render(); fixture.frame();
  assert.equal(fixture.requests.length, 2, "取消应同步释放请求槽，无需等待旧请求结束");
  const replacement = fixture.state.historyAbortControllerRef.current;
  fixture.requests[0].resolve(historyPage("stale-cursor", [{ id: "stale-message" }])); await settleHistory();
  assert.equal(fixture.state.historyAbortControllerRef.current, replacement, "旧请求不能清理新请求槽");
  assert.equal(fixture.state.taskHistoryPages.A.loadingOlder, true, "旧请求不能清理新请求加载状态");
  assert.equal(fixture.state.taskMessages.A.some(message => message.id === "stale-message"), false, "已取消结果不能覆盖消息");
  fixture.requests[1].resolve(historyPage()); await settleHistory();
  assert.equal(fixture.state.taskHistoryPages.A.loadingOlder, false);
});

test("prepending actual history deduplicates messages and preserves the viewport", async () => {
  const fixture = historyFixture();
  Object.assign(fixture.state.conversationRef.current, { scrollHeight: 1200, scrollTop: 80 });
  const loading = fixture.state.loadOlderHistory();
  fixture.requests[0].resolve(historyPage("", [{ id: "older" }, { id: "newest" }])); await loading;
  fixture.state.conversationRef.current.scrollHeight = 1800;
  fixture.state.anchorEffect();
  assert.equal(fixture.state.taskMessages.A.map(message => message.id).join(","), "older,newest");
  assert.equal(fixture.state.conversationRef.current.scrollTop, 680);
});

test("viewport changes trigger filling while running and hidden states do not", () => {
  const fixture = historyFixture();
  fixture.state.conversationRef.current.scrollHeight = 1000;
  fixture.render(); fixture.frame();
  assert.equal(fixture.requests.length, 0);
  fixture.state.conversationRef.current.clientHeight = 1200;
  fixture.resize();
  assert.equal(fixture.requests.length, 1, "视口扩大后重新检查");
  for (const patch of [{ running: true }, { historyLoading: true }, { taskWorkspaceVisible: false }]) {
    const blocked = historyFixture(); Object.assign(blocked.state, patch);
    blocked.render(); blocked.frame();
    assert.equal(blocked.requests.length, 0, JSON.stringify(patch));
  }
});

test("short history pages need loading without a scroll event", () => {
  assert.equal(shouldFillConversationHistory({ scrollHeight: 400, clientHeight: 400 }), true);
  assert.equal(shouldFillConversationHistory({ scrollHeight: 120, clientHeight: 400 }), true);
  assert.equal(shouldFillConversationHistory({ scrollHeight: 401, clientHeight: 400 }), true);
  assert.equal(shouldFillConversationHistory({ scrollHeight: 800, clientHeight: 400 }), false);
  assert.equal(shouldFillConversationHistory({ scrollHeight: 0, clientHeight: 0 }), false);
});

test("conversation follows output while the reader remains near the bottom", () => {
  assert.equal(isConversationNearBottom({ scrollHeight: 1000, clientHeight: 400, scrollTop: 600 }), true);
  assert.equal(isConversationNearBottom({
    scrollHeight: 1000,
    clientHeight: 400,
    scrollTop: 600 - conversationBottomThreshold,
  }), true);
});

test("conversation stops following after the reader scrolls above the bottom threshold", () => {
  assert.equal(isConversationNearBottom({
    scrollHeight: 1000,
    clientHeight: 400,
    scrollTop: 600 - conversationBottomThreshold - 1,
  }), false);
});

test("prepending history preserves the reader's viewport anchor", () => {
  assert.equal(preservedScrollTop({ scrollHeight: 1200, scrollTop: 80 }, 1800), 680);
  assert.equal(preservedScrollTop({ scrollHeight: 1200, scrollTop: 80 }, 1100), 80);
});

test("conversation exposes an accessible jump button only while the reader is away from the latest message", () => {
  const page = readFileSync(new URL("./page.tsx", import.meta.url), "utf8");
  const styles = readFileSync(new URL("./globals.css", import.meta.url), "utf8");

  assert.match(page, /setConversationAwayFromBottom\(!shouldFollow\)/);
  assert.match(page, /conversationAwayFromBottom && !historyLoading && messages\.length > 0/);
  assert.match(page, /aria-label="滚动到最新消息"/);
  assert.match(page, /conversation\.scrollTop = conversation\.scrollHeight/);
  assert.match(styles, /\.composer \.conversation-jump-button \{[^}]*left: 50%;[^}]*width: 46px;[^}]*min-width: 46px;[^}]*height: 46px;[^}]*justify-content: center;[^}]*padding: 0;[^}]*border-radius: 50%/s);
});
