import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import ts from "typescript";
import { createRandomHexId } from "./random-id.mjs";

// Exercise the real textarea and submit handlers, including submission routing.
const source = ts.createSourceFile("page.tsx", readFileSync(new URL("./page.tsx", import.meta.url), "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
const handlers = [];
const submitHandlers = [];
function visit(node) {
  if (ts.isJsxSelfClosingElement(node) && node.tagName.getText(source) === "textarea") {
    const attributes = node.attributes.properties;
    if (attributes.some(attribute => ts.isJsxAttribute(attribute) && attribute.name.getText(source) === "ref" && attribute.initializer?.expression?.getText(source) === "inputRef")) {
      const keyDown = attributes.find(attribute => ts.isJsxAttribute(attribute) && attribute.name.getText(source) === "onKeyDown");
      handlers.push(keyDown.initializer.expression.getText(source));
    }
  }
  if (ts.isFunctionDeclaration(node) && node.name?.text === "submit") submitHandlers.push(node.getText(source));
  ts.forEachChild(node, visit);
}
visit(source);
assert.equal(handlers.length, 1);
assert.equal(submitHandlers.length, 1);
const compiled = ts.transpileModule(`${submitHandlers[0]}\nconst handleKeyDown = ${handlers[0]};`, { compilerOptions: { target: ts.ScriptTarget.ES2022 } }).outputText;

function composer({ input = "ni h", mentionMenuVisible = false, historyIndex = -1, mode = "direct", crypto = { randomUUID: () => "test-goal-id" } } = {}) {
  const actions = [];
  const requests = [];
  const selectedTask = mode === "unassigned" ? null : { id: "task-a", shared: mode === "member" };
  const scope = {
    input, mentionMenuVisible, selectedTask, username: "employee", queueSubmissions: { blocked: () => false },
    editingLatest: mode === "replace", goalMode: mode === "goal", historyLoading: false,
    draftAttachments: [], attachmentsUploading: false, attachmentsFailed: false,
    pendingSubmitFocusTaskRef: { current: null },
    runningTaskIds: new Set(mode === "queue" ? [selectedTask.id] : []),
    abortControllersRef: { current: new Map() },
    taskPromptQueues: mode === "waiting" ? { [selectedTask.id]: [{ source: "manual" }] } : {},
    crypto,
    createRandomHexId: () => createRandomHexId(scope.crypto),
    createRandomHexId: () => createRandomHexId(scope.crypto),
    mentionOptions: [{ username: "member-a" }, { username: "member-b" }], activeMentionSelection: 0,
    messages: [{ role: "user", text: "previous request" }],
    inputHistoryIndexRef: { current: historyIndex }, inputHistoryDraftRef: { current: "draft" },
    setInput: text => { scope.input = text; actions.push(["input", text]); },
    selectMention: username => actions.push(["mention", username]),
    setMentionSelection: update => actions.push(["selection", update(0)]),
    setMentionDismissed: dismissed => actions.push(["dismiss", dismissed]),
    setGoalMode: enabled => { scope.goalMode = enabled; },
    setError: message => actions.push(["error", message]),
    runPrompt: async (message, task, replaceLatest, attachments, preserveComposer, goal) => {
      requests.push({ route: "run", message, taskId: task.id, replaceLatest, goal: goal?.text });
    },
    queueTaskPrompt: async (task, message) => { requests.push({ route: "queue", message, taskId: task.id }); },
    sendMemberMessage: async (message, task) => { requests.push({ route: "member", message, taskId: task.id }); },
  };
  const bindHandlers = () => new Function(...Object.keys(scope), `${compiled}\nreturn { handleKeyDown, submit };`)(...Object.values(scope));
  return {
    actions, requests,
    setText(text) { scope.input = text; },
    async send() { await bindHandlers().submit({ preventDefault() {} }); },
    async keyDown(key, nativeEvent = {}, shiftKey = false) {
      let prevented = false;
      let submission;
      bindHandlers().handleKeyDown({
        key, shiftKey, nativeEvent,
        preventDefault: () => { prevented = true; },
        currentTarget: { selectionStart: 0, form: { requestSubmit: () => {
          actions.push(["submit", scope.input]);
          submission = bindHandlers().submit({ preventDefault() {} });
        } } },
      });
      await submission;
      return { prevented };
    },
  };
}

for (const nativeEvent of [
  { isComposing: true, keyCode: 13 },
  { isComposing: false, keyCode: 229 },
  { isComposing: true, keyCode: 229 },
]) {
  test(`IME owns confirmation, navigation and Escape (${JSON.stringify(nativeEvent)})`, async () => {
    for (const mentionMenuVisible of [false, true]) {
      for (const key of ["Enter", "ArrowUp", "ArrowDown", "Escape"]) {
        const field = composer({ mentionMenuVisible, historyIndex: 0 });
        assert.deepEqual(await field.keyDown(key, nativeEvent), { prevented: false }, key);
        assert.deepEqual(field.actions, [], key);
        assert.deepEqual(field.requests, [], key);
      }
    }
    const field = composer();
    assert.deepEqual(await field.keyDown("Enter", nativeEvent, true), { prevented: false });
    assert.deepEqual(field.requests, []);
  });
}

test("Enter sends committed Chinese text and Shift+Enter remains a newline", async () => {
  const field = composer({ input: "你好" });
  assert.deepEqual(await field.keyDown("Enter", { isComposing: false, keyCode: 13 }, true), { prevented: false });
  assert.deepEqual(field.actions, []);
  assert.deepEqual(field.requests, []);
  assert.deepEqual(await field.keyDown("Enter", { isComposing: false, keyCode: 13 }), { prevented: true });
  assert.deepEqual(field.actions, [["submit", "你好"]]);
  assert.deepEqual(field.requests, [{ route: "run", message: "你好", taskId: "task-a", replaceLatest: false, goal: undefined }]);
});

test("mention selection and recent request navigation still work outside IME", async () => {
  const mention = composer({ mentionMenuVisible: true });
  assert.deepEqual(await mention.keyDown("Enter", { isComposing: false, keyCode: 13 }), { prevented: true });
  assert.deepEqual(mention.actions, [["mention", "member-a"]]);
  assert.deepEqual(mention.requests, []);
  const history = composer();
  await history.keyDown("ArrowUp", { isComposing: false, keyCode: 38 });
  await history.keyDown("ArrowDown", { isComposing: false, keyCode: 40 });
  assert.deepEqual(history.actions, [["input", "previous request"], ["input", "ni h"]]);
  assert.deepEqual(history.requests, []);
});

for (const mode of ["direct", "queue", "waiting", "goal", "replace", "member"]) {
  test(`composition cannot submit in ${mode} mode; the next Enter submits committed text once`, async () => {
    const field = composer({ input: mode === "member" ? "@member-a ni h" : "ni h", mode });
    await field.keyDown("Enter", { isComposing: true, keyCode: 13 });
    await field.keyDown("Enter", { isComposing: false, keyCode: 229 });
    assert.deepEqual(field.actions, []);
    assert.deepEqual(field.requests, []);
    const text = mode === "member" ? "@member-a 你好，确认最后一个字" : "你好，确认最后一个字";
    field.setText(text);
    await field.keyDown("Enter", { isComposing: false, keyCode: 13 });
    assert.equal(field.requests.length, 1);
    assert.equal(field.requests[0].message, text);
    assert.equal(field.requests[0].route, mode === "member" ? "member" : ["queue", "waiting"].includes(mode) ? "queue" : "run");
    if (field.requests[0].route === "run") {
      assert.equal(field.requests[0].replaceLatest, mode === "replace");
      assert.equal(field.requests[0].goal, mode === "goal" ? text : undefined);
    }
  });
}

test("ordinary English and mixed text submit without IME metadata", async () => {
  for (const text of ["hello", "你好 world 123", "第一行\n第二行"]) {
    const field = composer({ input: text });
    await field.keyDown("Enter");
    assert.equal(field.requests.length, 1);
    assert.equal(field.requests[0].message, text);
  }
});

test("IME protection leaves the send button usable after text is committed", async () => {
  const field = composer();
  await field.keyDown("Enter", { isComposing: false, keyCode: 229 });
  assert.deepEqual(field.requests, []);
  field.setText("按钮发送中文");
  await field.send();
  assert.equal(field.requests.length, 1);
  assert.equal(field.requests[0].message, "按钮发送中文");
});

test("Enter in the unassigned composer stays in the textarea and cannot start a task or a run", async () => {
  const field = composer({ mode: "unassigned", input: "对比两条线路" });
  for (const native of [{}, { isComposing: true }, { keyCode: 229 }]) {
    assert.deepEqual(await field.keyDown("Enter", native), { prevented: false });
  }
  await field.send();
  assert.deepEqual(field.actions, []);
  assert.deepEqual(field.requests, []);
});

test("goal submission still succeeds on plain HTTP origins without crypto.randomUUID", async () => {
  const field = composer({
    mode: "goal",
    input: "完成部署验证",
    crypto: { getRandomValues: (target) => globalThis.crypto.getRandomValues(target) },
  });
  await field.keyDown("Enter");
  assert.equal(field.requests.length, 1);
  assert.equal(field.requests[0].route, "run");
  assert.equal(field.requests[0].goal, "完成部署验证");
});
