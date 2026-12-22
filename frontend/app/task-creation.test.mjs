import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import vm from "node:vm";
import { createRequire } from "node:module";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import ts from "typescript";
import test from "node:test";

const source = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
const createTask = source.slice(source.indexOf("  async function createTask("), source.indexOf("  async function archiveTask("))
  .replace("project: WorkspaceProject, draft: TaskDraft", "project, draft")
  .replace("const task: WorkspaceTask", "const task");

function fixture(objectType, { ok = true, failRun = false, previousTask = "old-task", fetcher } = {}) {
  const task = { id: "new-task", projectId: "project", objectType, objectId: "00123", name: "renamed" };
  const calls = [], errors = [], creationErrors = [];
  const context = {
    creationBusyRef: { current: false }, creationNeedsCheck: false, creationNavigationRef: { current: 0 },
    runtimeFetch: fetcher || (async () => ({ ok, json: async () => task })),
    historyRequestRef: { current: 0 }, inputHistoryIndexRef: { current: -1 },
    inputHistoryDraftRef: { current: "" }, selectedTaskIdRef: { current: previousTask },
    requestAnimationFrame: () => {},
    runPrompt: async (...args) => { calls.push(args); if (failRun) throw new Error("unavailable"); },
    setTaskCreationError: error => creationErrors.push(error),
    setError: error => errors.push(error),
  };
  for (const name of ["setCreatingProject", "setCreatingTaskProjectId", "setNavigationNotice", "setTaskView", "setTaskCreationProject", "setTaskSearch", "setProjects", "setCollapsedProjects", "setSelectedTask", "updateTaskMessages", "storeHistoryPage", "setInput", "setEditingLatest", "setSidebarOpen", "setProfileView", "setHelpView", "setSettingsView"]) context[name] = () => {};
  vm.createContext(context);
  const submit = vm.runInContext(`(${createTask})`, context);
  return { context, submit, task, calls, errors, creationErrors };
}

test("task creation does not auto-run internal queries", async () => {
  const subject = fixture("");
  await subject.submit({ id: "project" }, { name: "任务 1", objectType: "", objectId: "" });
  assert.equal(subject.calls.length, 0);
});

test("quick creation keeps edits during the request, excludes the draft from the POST, and refuses a second click", async () => {
  let respond;
  const requests = [];
  const subject = fixture("", { previousTask: null, fetcher: (url, options) => {
    requests.push([url, JSON.parse(options.body)]);
    return new Promise(resolve => { respond = resolve; });
  } });
  const { context, submit, task } = subject;
  let input = "顾客行程";
  context.setInput = value => { input = value; };
  const project = { id: "project" };
  const draft = { name: "任务 1", objectType: "", objectId: "" };
  const pending = submit(project, draft);
  input += "\n请比较两个产品";
  await submit(project, draft);
  respond({ ok: true, json: async () => task });
  await pending;
  assert.deepEqual(requests, [["/api/v1/projects/project/tasks", draft]]);
  assert.equal(input, "顾客行程\n请比较两个产品");
  assert.equal(context.selectedTaskIdRef.current, task.id);
  assert.deepEqual(subject.calls, []);
});

test("late success lists the created task without changing the new navigation or input", async () => {
  let respond;
  const { context, submit, task } = fixture("", { previousTask: null, fetcher: () => new Promise(resolve => { respond = resolve; }) });
  let projects = [{ id: "project", tasks: [] }];
  context.setProjects = update => { projects = update(projects); };
  context.setInput = () => assert.fail("late creation cleared the input");
  context.setTaskView = () => assert.fail("late creation changed the view");
  const pending = submit(projects[0], { name: "任务 1", objectType: "", objectId: "" });
  context.creationNavigationRef.current++;
  context.selectedTaskIdRef.current = "other-task";
  respond({ ok: true, json: async () => task });
  await pending;
  assert.equal(projects[0].tasks[0].id, task.id);
  assert.equal(context.selectedTaskIdRef.current, "other-task");
});

test("an unconfirmed empty-workspace creation requires reconciliation before another POST", async () => {
  let writes = 0;
  const { context, submit } = fixture("", { previousTask: null, fetcher: async () => { writes++; throw new Error("lost response"); } });
  context.requestCreationCheck = () => { context.creationNeedsCheck = true; };
  await submit({ id: "project" }, { name: "任务 1", objectType: "", objectId: "" });
  await submit({ id: "project" }, { name: "任务 1", objectType: "", objectId: "" });
  assert.equal(writes, 1);
  assert.equal(context.selectedTaskIdRef.current, null);
});

test("unassigned task controls expose exactly the next action without a submit button", async () => {
  const source = await readFile(new URL("./unassigned-task-actions.tsx", import.meta.url), "utf8");
  const compiled = ts.transpileModule(source, { compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS } });
  const exports = {};
  new Function("exports", "require", compiled.outputText)(exports, createRequire(import.meta.url));
  const project = { id: "a", name: "项目甲", tasks: [] };
  const other = { id: "b", name: "项目乙", tasks: [] };
  const shared = { id: "s", name: "共享任务", ownerUsername: "bob", projectName: "共享项目" };
  for (const [projects, sharedTasks, needsCheck, label, disabled] of [
    [[], [], false, "新建项目", false],
    [[project], [], false, "新建任务", false],
    [[project, other], [], false, "新建任务", true],
    [[project], [shared], false, "选择任务", true],
    [[project], [], true, "核对任务列表", false],
  ]) {
    const html = renderToStaticMarkup(React.createElement(exports.UnassignedTaskActions, { projects, sharedTasks, needsCheck, busy: false }));
    const buttons = [...html.matchAll(/<button([^>]*)>([^<]+)<\/button>/g)];
    assert.equal(buttons.length, 1);
    assert.equal(buttons[0][2], label);
    assert.match(buttons[0][1], /type="button"/);
    assert.equal(buttons[0][1].includes("disabled"), disabled);
    if (sharedTasks.length) assert.ok(html.includes("bob共享 · 共享项目 · 共享任务"));
  }
});
