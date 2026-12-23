import assert from "node:assert/strict";
import { mkdtemp, mkdir, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test from "node:test";

import { NavigationStore } from "../navigation-store.mjs";

const projectID = "1".repeat(32);

test("object tasks retain type and exact ID through rename, archive and reopen", async () => {
 const root = await mkdtemp(join(tmpdir(), "task-objects-"));
 let store = await NavigationStore.open(root);
 const project = store.createProject("objects");
 const ids = [];
 for (const [kind,label] of Object.entries({member:"会员",order:"订单",product:"产品"})) {
  const task = store.createTask(project.id, "ignored", undefined, undefined, undefined, kind, "00123");
  assert.equal(task.name, label+"00123");
  ids.push([task.id,kind]);
  store.renameTask(task.id, "自定义名称");
  store.archiveTask(task.id);
  assert.equal(store.restoreTask(task.id).objectType, kind);
 }
 assert.throws(() => store.createTask(project.id,"bad",undefined,undefined,undefined,"order","../1"), /invalid_task_object/);
 store.close(); store = await NavigationStore.open(root);
 for (const [id,kind] of ids) {
  assert.equal(store.taskRow(id).objectType, kind);
  assert.equal(store.taskRow(id).objectId,"00123");
  assert.equal(store.taskRow(id).name,"自定义名称");
 }
 store.close();
});

test("owner settings update all personal tasks including archives but never company tasks", async () => {
 const root = await mkdtemp(join(tmpdir(), "openai-all-tasks-"));
 let store = await NavigationStore.open(root);
 const personal = store.createProject("personal", "codex", "gpt-5.6-sol");
 const archived = store.createTask(personal.id, "archived", "codex", "gpt-5.6-terra", "ultra");
 const company = store.createProject("company", "codex", "deepseek-flash");
 store.archiveTask(archived.id);
 store.applyPersonalModel("gpt-6.2-astra", "ultra");
 store.applyPersonalModel("gpt-6.2-astra", "ultra");
 assert.throws(() => store.applyPersonalModel("gpt-6-astra", "ultra"), /invalid_reasoning_effort/);
 assert.equal(store.taskRow(company.tasks[0].id).modelId, "deepseek-flash");
 store.close();
 store = await NavigationStore.open(root);
 for (const task of [store.taskRow(personal.tasks[0].id), store.restoreTask(archived.id)]) {
  assert.equal(task.modelId, "gpt-6.2-astra");
  assert.equal(task.reasoningEffort, "ultra");
 }
 store.close();
});
const taskID = "2".repeat(32);

test("personal OpenAI model and effort survive reopen and archive restore", async () => {
 const root = await mkdtemp(join(tmpdir(), "openai-settings-"));
 let store = await NavigationStore.open(root);
 const project = store.createProject("OpenAI", "codex", "gpt-5.6-terra", "ultra");
 const id = project.tasks[0].id;
 assert.throws(() => store.createTask(project.id, "invalid", "codex", "gpt-5.5", "ultra"), /invalid_reasoning_effort/);
 store.archiveTask(id);
 store.close();
 store = await NavigationStore.open(root);
 const task = store.restoreTask(id);
 assert.equal(task.modelId, "gpt-5.6-terra");
 assert.equal(task.reasoningEffort, "ultra");
 store.close();
});

test("navigation database imports backend seed and recovers PVC sessions idempotently", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-navigation-"));
  await mkdir(join(workspace, ".tugantry", "projects", "abcd", "tasks", "1234", "pi"), { recursive: true });
  await writeFile(join(workspace, ".tugantry", "projects", "abcd", "tasks", "1234", "pi", "session.jsonl"), "{}\n");
  await mkdir(join(workspace, ".tugantry", "projects", "beef", "tasks", "cafe", "pi"), { recursive: true });
  await writeFile(join(workspace, ".tugantry", "projects", "beef", "tasks", "cafe", "pi", "orphan.jsonl"), "{}\n");
  await mkdir(join(workspace, ".tugantry", "pi", "sessions"), { recursive: true });
  await writeFile(join(workspace, ".tugantry", "pi", "sessions", "legacy.jsonl"), "{}\n");

  const snapshot = { version: 1, projects: [{ id: projectID, key: "abcd", name: "原项目", createdAt: "2026-07-10T00:00:00Z", tasks: [{ id: taskID, key: "1234", projectId: projectID, projectKey: "abcd", name: "原任务", createdAt: "2026-07-10T00:00:01Z" }] }], archivedTasks: [] };
  const store = await NavigationStore.open(workspace);
  const first = await store.migrate(snapshot);
  const second = await store.migrate(snapshot);
  assert.equal(first.integrity, "ok");
  assert.deepEqual(second, first);
  const projects = store.list();
  assert.equal(projects.find((project) => project.id === projectID)?.name, "原项目");
  assert.equal(projects.find((project) => project.id === projectID)?.tasks[0].name, "原任务");
  assert.equal(projects.find((project) => project.id === projectID)?.tasks[0].modelId, "deepseek-flash");
  assert.equal(projects.find((project) => project.id === projectID)?.tasks[0].reasoningEffort, "high");
  assert.ok(projects.some((project) => project.key === "beef" && project.tasks.some((task) => task.key === "cafe")));
  assert.ok(projects.some((project) => project.name === "恢复的早期会话"));

  const renamed = store.renameTask(taskID, "恢复后的任务");
  assert.equal(renamed.name, "恢复后的任务");
  assert.equal(store.archiveTask(taskID).projectName, "原项目");
  assert.equal(store.archived().length, 1);
  assert.equal(store.restoreTask(taskID).name, "恢复后的任务");
  store.close();

  const reopened = await NavigationStore.open(workspace);
  assert.equal(reopened.taskRow(taskID).name, "恢复后的任务");
  reopened.close();
});

test("navigation database creates a default project only when seed and PVC are empty", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-navigation-empty-"));
  const store = await NavigationStore.open(workspace);
  await store.migrate({ version: 1, projects: [], archivedTasks: [] });
  const projects = store.list();
  assert.equal(projects.length, 1);
  assert.equal(projects[0].name, "项目 1");
  assert.equal(projects[0].tasks[0].name, "任务 1");
  store.close();
});

test("navigation database uses configured defaultModelId for bootstrap, project, task and recovery", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-navigation-custom-model-"));
  const store = await NavigationStore.open(workspace, {
    allowedModels: ["deepseek-chat", "deepseek-reasoner"],
    defaultModelId: "deepseek-chat",
  });
  await store.migrate({ version: 1, projects: [], archivedTasks: [] });
  const projects = store.list();
  assert.equal(projects.length, 1);
  assert.equal(projects[0].tasks[0].modelId, "deepseek-chat");
  const createdProject = store.createProject("自定义模型项目");
  assert.equal(createdProject.tasks[0].modelId, "deepseek-chat");
  const createdTask = store.createTask(createdProject.id, "任务 2");
  assert.equal(createdTask.modelId, "deepseek-chat");
  store.setAllowedModels(["deepseek-reasoner"], "deepseek-reasoner");
  const updatedTask = store.createTask(createdProject.id, "任务 3");
  assert.equal(updatedTask.modelId, "deepseek-reasoner");
  store.close();
});

test("new project uses the selected agent engine and model", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-navigation-engine-"));
  const store = await NavigationStore.open(workspace);
  await store.migrate({ version: 2, projects: [], archivedTasks: [] });
  const project = store.createProject("代码项目", "codex", "deepseek-flash");
  assert.equal(project.hasBBT2Repository, false);
  assert.equal(store.list().find((item) => item.id === project.id)?.hasBBT2Repository, false);
  assert.equal(store.setProjectSCMConnected(project.id, true, "gitea")?.repositoryProvider, "gitea");
  assert.equal(store.list().find((item) => item.id === project.id)?.hasBBT2Repository, false);
  assert.equal(store.list().find((item) => item.id === project.id)?.repositoryProvider, "gitea");
  assert.equal(project.tasks[0].engine, "codex");
  assert.equal(project.tasks[0].modelId, "deepseek-flash");
  assert.equal(store.setTaskModel(project.tasks[0].id, "deepseek-flash").modelId, "deepseek-flash");
  assert.equal(store.taskRow(project.tasks[0].id).modelId, "deepseek-flash");
  assert.equal(store.setTaskReasoning(project.tasks[0].id, "high").reasoningEffort, "high");
  assert.equal(store.taskRow(project.tasks[0].id).reasoningEffort, "high");
  assert.equal(store.setTaskReasoning(project.tasks[0].id, "max").reasoningEffort, "high");
  const openAITask = store.setTaskModel(project.tasks[0].id, "gpt-5.6-sol");
  assert.equal(openAITask.modelId, "gpt-5.6-sol");
  assert.equal(openAITask.reasoningEffort, "medium");
  assert.equal(store.setTaskModel(project.tasks[0].id, "deepseek-flash").modelId, "deepseek-flash");
  const piTask = store.createTask(project.id, "Pi 任务", "pi", "deepseek-flash");
  assert.throws(() => store.setTaskModel(piTask.id, "gpt-5.6-sol"), /invalid_model_id/);
  assert.throws(() => store.createTask(project.id, "无效个人模型任务", "pi", "gpt-5.6-sol"), /invalid_model_id/);
  assert.equal(store.setTaskReasoning(piTask.id, "high").reasoningEffort, "high");
  assert.equal(store.setTaskReasoning(piTask.id, "xhigh").reasoningEffort, "high");
  assert.throws(() => store.createTask(project.id, "设计任务", "open-design", "deepseek-flash"), /invalid_runtime_engine/);
  assert.throws(() => store.setTaskModel(project.tasks[0].id, "kimi-k3"), /invalid_model_id/);
  assert.equal(store.taskRow(project.tasks[0].id).modelId, "deepseek-flash");
  assert.throws(() => store.createProject("无效项目", "other"), /invalid_runtime_engine/);
  assert.throws(() => store.createProject("无效模型", "pi", "unreviewed-model"), /invalid_model_id/);
  assert.throws(() => store.createProject("错误引擎个人模型", "open-design", "gpt-5.6-sol"), /invalid_runtime_engine/);
  store.close();

  const reopened = await NavigationStore.open(workspace);
  assert.equal(reopened.list().find((item) => item.id === project.id)?.repositoryProvider, "gitea");
  reopened.close();
});

test("navigation database preserves custom configured models across restarts", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-navigation-custom-model-"));
  let store = await NavigationStore.open(workspace, { allowedModels: ["deepseek-chat", "qwen2.5:72b"] });
  const project = store.createProject("custom", "pi", "deepseek-chat");
  const taskID = project.tasks[0].id;
  store.setTaskModel(taskID, "qwen2.5:72b");
  store.close();

  store = await NavigationStore.open(workspace, { allowedModels: ["qwen2.5:72b"] });
  assert.equal(store.taskRow(taskID).modelId, "qwen2.5:72b");
  store.close();
});

test("project archive restores only tasks archived with the project", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-navigation-project-archive-"));
  const store = await NavigationStore.open(workspace);
  await store.migrate({ version: 1, projects: [], archivedTasks: [] });
  const project = store.list()[0];
  const separatelyArchived = project.tasks[0];
  store.setProjectSCMConnected(project.id, true, "gitea");
  store.archiveTask(separatelyArchived.id);
  const activeTask = store.createTask(project.id, "随项目归档");
  const codexTask = store.createTask(project.id, "代码任务", "codex");
  assert.equal(store.taskRow(codexTask.id).engine, "codex");

  const archived = store.archiveProject(project.id);
  assert.equal(archived.id, project.id);
  assert.equal(archived.repositoryProvider, "gitea");
  assert.deepEqual(archived.tasks.map((task) => task.id).sort(), [activeTask.id, codexTask.id].sort());
  assert.equal(store.list().length, 0);
  assert.equal(store.archived().length, 1);
  assert.equal(store.archived()[0].id, separatelyArchived.id);
  assert.equal(store.archived()[0].projectArchived, true);
  assert.equal(typeof store.archived()[0].projectArchived, "boolean");
  assert.throws(() => store.restoreTask(separatelyArchived.id), /project_archived/);
  assert.equal(store.archivedProjects().length, 1);

  const staleSnapshot = { version: 1, projects: [{ id: project.id, key: project.key, name: project.name, createdAt: project.createdAt, tasks: [separatelyArchived, activeTask] }], archivedTasks: [] };
  const migrated = await store.migrate(staleSnapshot);
  assert.equal(migrated.projects, 1);
  assert.equal(migrated.tasks, 3);
  assert.equal(migrated.archivedTasks, 3);
  assert.equal(store.list().length, 0);
  assert.equal(store.archivedProjects().length, 1);

  const restored = store.restoreProject(project.id);
  assert.equal(restored.repositoryProvider, "gitea");
  assert.deepEqual(restored.tasks.map((task) => task.id).sort(), [activeTask.id, codexTask.id].sort());
  assert.equal(restored.tasks.find((task) => task.id === codexTask.id)?.engine, "codex");
  assert.equal(store.archived().length, 1);
  assert.equal(store.archived()[0].id, separatelyArchived.id);
  assert.equal(store.archived()[0].projectArchived, false);
  assert.equal(store.archivedProjects().length, 0);
  store.close();
});

test("permanently deletes archived tasks and cascades archived project records", async () => {
  const workspace = await mkdtemp(join(tmpdir(), "tugantry-navigation-delete-"));
  const store = await NavigationStore.open(workspace);
  await store.migrate({ version: 1, projects: [], archivedTasks: [] });

  const project = store.list()[0];
  const independent = project.tasks[0];
  store.archiveTask(independent.id);
  assert.equal(store.deleteArchivedTask(independent.id)?.id, independent.id);
  assert.equal(store.deleteArchivedTask(independent.id), null);
  assert.equal(store.archived().length, 0);

  const archivedWithProject = store.createTask(project.id, "随项目删除");
  store.archiveProject(project.id);
  assert.equal(store.deleteArchivedProject(project.id)?.id, project.id);
  assert.equal(store.deleteArchivedProject(project.id), null);
  assert.equal(store.archivedProjects().length, 0);
  assert.equal(store.taskByKey(project.key, archivedWithProject.key, true), undefined);
  store.close();
});
