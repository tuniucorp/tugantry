import { isOpenAIModel, openAIModels, openAIReasoning } from "./openai-models.mjs";
import { companyModelIDs, defaultCompanyModel } from "./company-model-catalog.mjs";
import { randomBytes } from "node:crypto";
import { copyFile, mkdir, readdir } from "node:fs/promises";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";

const keyPattern = /^[a-f0-9]{4}$/;
const idPattern = /^[a-f0-9]{32}$/;
export const liteLLMModelIds = [...companyModelIDs, ...Object.keys(openAIModels)];
const retiredModelIds = new Set(["deepseek-v4-flash", "deepseek-v4-flash-vision-exp", "deepseek-v4-mini", "deepseek-v4-pro", "deepseek-v4-terminus", "kimi-k3", "claude-fable-5", "glm-5.2"]);
export const reasoningEffortsByEngine = {
  pi: ["high"],
  codex: ["high"],
};
export const reasoningEfforts = [...new Set(Object.values(reasoningEffortsByEngine).flat())];
const legacyReasoningEfforts = new Set(["low", "medium", "high", "xhigh", "max"]);

function now() { return new Date().toISOString(); }
function id() { return randomBytes(16).toString("hex"); }
function validName(value, kind) {
  const name = typeof value === "string" ? value.trim() : "";
  if (!name || [...name].length > 80) throw new Error(`invalid_${kind}_name`);
  return name;
}
function validEngine(value = "pi") {
  if (!['pi', 'codex'].includes(value)) throw new Error("invalid_runtime_engine");
  return value;
}
function validModelId(value = defaultCompanyModel, allowedModels = []) {
  if (typeof value !== "string" || !value.trim() || value.trim() !== value || value.length > 128 || retiredModelIds.has(value)) throw new Error("invalid_model_id");
  if (liteLLMModelIds.includes(value) || (Array.isArray(allowedModels) && allowedModels.includes(value))) return value;
  throw new Error("invalid_model_id");
}
function validAgentModel(engine, modelId, allowedModels = []) {
  engine = validEngine(engine);
  modelId = validModelId(modelId, allowedModels);
  if (isOpenAIModel(modelId) && engine !== "codex") throw new Error("invalid_model_id");
  return { engine, modelId };
}
function validReasoningEffort(value = "high", engine = "pi") {
  validEngine(engine);
  if (!legacyReasoningEfforts.has(value)) throw new Error("invalid_reasoning_effort");
  return "high";
}
function reasoningEffortForModel(modelId, effort) { return isOpenAIModel(modelId) ? openAIReasoning(modelId, effort || "medium") : "high"; }
async function directories(path) {
  try { return (await readdir(path, { withFileTypes: true })).filter((entry) => entry.isDirectory()).map((entry) => entry.name); }
  catch (error) { if (error?.code === "ENOENT") return []; throw error; }
}
async function files(path, suffix) {
  try { return (await readdir(path, { withFileTypes: true })).filter((entry) => entry.isFile() && entry.name.endsWith(suffix)).map((entry) => entry.name); }
  catch (error) { if (error?.code === "ENOENT") return []; throw error; }
}

export class NavigationStore {
  static async open(workspace, { allowedModels = [], defaultModelId = defaultCompanyModel } = {}) {
    const stateDir = join(workspace, ".tugantry", "state");
    await mkdir(stateDir, { recursive: true });
    return new NavigationStore(workspace, new DatabaseSync(join(stateDir, "navigation.db")), { allowedModels, defaultModelId });
  }

  constructor(workspace, db, { allowedModels = [], defaultModelId = defaultCompanyModel } = {}) {
    this.workspace = workspace;
    this.db = db;
    this.allowedModels = Array.isArray(allowedModels) ? allowedModels.filter(Boolean) : [];
    this.defaultModelId = typeof defaultModelId === "string" && defaultModelId.trim() ? defaultModelId.trim() : defaultCompanyModel;
    const isUpToDate = (() => {
      try {
        const version = db.prepare("SELECT value FROM metadata WHERE key='schema_version'").get()?.value;
        if (version !== "5") return false;
        const projectCols = new Set(db.prepare("PRAGMA table_info(projects)").all().map((column) => column.name));
        const taskCols = new Set(db.prepare("PRAGMA table_info(tasks)").all().map((column) => column.name));
        const archivedCols = new Set(db.prepare("PRAGMA table_info(archived_tasks)").all().map((column) => column.name));
        if (!projectCols.has("archived_at") || !projectCols.has("bbt2_connected") || !projectCols.has("repository_provider")) return false;
        if (!taskCols.has("engine") || !taskCols.has("model_id") || !taskCols.has("reasoning_effort")) return false;
        if (!archivedCols.has("archived_by_project") || !archivedCols.has("engine") || !archivedCols.has("model_id") || !archivedCols.has("reasoning_effort")) return false;
        const openAIModelsSql = "'gpt-6.2-astra','gpt-6-astra','gpt-5.6-sol','gpt-5.6-terra','gpt-5.6-luna','gpt-5.5','gpt-5.4-mini','gpt-5.3-codex-spark'";
        const allowedOpenAIEfforts = "'low','medium','high','xhigh','max','ultra'";
        const needsFix = db.prepare(`
          SELECT 1 FROM tasks WHERE model_id=''
            OR (model_id IN (${openAIModelsSql}) AND engine<>'codex')
            OR (model_id IN (${openAIModelsSql}) AND reasoning_effort NOT IN (${allowedOpenAIEfforts}))
            OR (model_id NOT IN (${openAIModelsSql}) AND reasoning_effort<>'high')
          UNION ALL
          SELECT 1 FROM archived_tasks WHERE model_id=''
            OR (model_id IN (${openAIModelsSql}) AND engine<>'codex')
            OR (model_id IN (${openAIModelsSql}) AND reasoning_effort NOT IN (${allowedOpenAIEfforts}))
            OR (model_id NOT IN (${openAIModelsSql}) AND reasoning_effort<>'high')
          LIMIT 1
        `).get();
        return !needsFix;
      } catch {
        return false;
      }
    })();
    if (isUpToDate) {
      db.exec("PRAGMA foreign_keys=ON;");
      return;
    }
    db.exec(`
      PRAGMA journal_mode=WAL;
      PRAGMA foreign_keys=ON;
      CREATE TABLE IF NOT EXISTS metadata (key TEXT PRIMARY KEY, value TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS task_objects (task_id TEXT PRIMARY KEY, object_type TEXT NOT NULL, object_id TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS projects (id TEXT PRIMARY KEY, project_key TEXT NOT NULL UNIQUE, name TEXT NOT NULL, created_at TEXT NOT NULL, archived_at TEXT, bbt2_connected INTEGER NOT NULL DEFAULT 0, repository_provider TEXT NOT NULL DEFAULT '');
      CREATE TABLE IF NOT EXISTS tasks (id TEXT PRIMARY KEY, task_key TEXT NOT NULL UNIQUE, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE, name TEXT NOT NULL, engine TEXT NOT NULL DEFAULT 'pi', model_id TEXT NOT NULL DEFAULT 'deepseek-flash', reasoning_effort TEXT NOT NULL DEFAULT 'high', created_at TEXT NOT NULL);
      CREATE TABLE IF NOT EXISTS archived_tasks (id TEXT PRIMARY KEY, task_key TEXT NOT NULL UNIQUE, project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE, name TEXT NOT NULL, engine TEXT NOT NULL DEFAULT 'pi', model_id TEXT NOT NULL DEFAULT 'deepseek-flash', reasoning_effort TEXT NOT NULL DEFAULT 'high', created_at TEXT NOT NULL, archived_at TEXT NOT NULL, archived_by_project INTEGER NOT NULL DEFAULT 0);
      CREATE INDEX IF NOT EXISTS tasks_project_idx ON tasks(project_id, created_at, id);
      CREATE INDEX IF NOT EXISTS archived_tasks_created_idx ON archived_tasks(archived_at DESC, id);
      INSERT INTO metadata(key,value) VALUES('schema_version','5') ON CONFLICT(key) DO UPDATE SET value=excluded.value;
    `);
    const projectColumns = new Set(db.prepare("PRAGMA table_info(projects)").all().map((column) => column.name));
    if (!projectColumns.has("archived_at")) db.exec("ALTER TABLE projects ADD COLUMN archived_at TEXT");
    if (!projectColumns.has("bbt2_connected")) db.exec("ALTER TABLE projects ADD COLUMN bbt2_connected INTEGER NOT NULL DEFAULT 0");
    if (!projectColumns.has("repository_provider")) db.exec("ALTER TABLE projects ADD COLUMN repository_provider TEXT NOT NULL DEFAULT ''");
    const archivedTaskColumns = new Set(db.prepare("PRAGMA table_info(archived_tasks)").all().map((column) => column.name));
    if (!archivedTaskColumns.has("archived_by_project")) db.exec("ALTER TABLE archived_tasks ADD COLUMN archived_by_project INTEGER NOT NULL DEFAULT 0");
    const taskColumns = new Set(db.prepare("PRAGMA table_info(tasks)").all().map((column) => column.name));
    if (!taskColumns.has("engine")) db.exec("ALTER TABLE tasks ADD COLUMN engine TEXT NOT NULL DEFAULT 'pi'");
    if (!archivedTaskColumns.has("engine")) db.exec("ALTER TABLE archived_tasks ADD COLUMN engine TEXT NOT NULL DEFAULT 'pi'");
    if (!taskColumns.has("model_id")) db.exec("ALTER TABLE tasks ADD COLUMN model_id TEXT NOT NULL DEFAULT 'deepseek-flash'");
    if (!archivedTaskColumns.has("model_id")) db.exec("ALTER TABLE archived_tasks ADD COLUMN model_id TEXT NOT NULL DEFAULT 'deepseek-flash'");
    if (!taskColumns.has("reasoning_effort")) db.exec("ALTER TABLE tasks ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT 'high'");
    if (!archivedTaskColumns.has("reasoning_effort")) db.exec("ALTER TABLE archived_tasks ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT 'high'");
    db.exec("UPDATE tasks SET model_id='deepseek-flash' WHERE model_id=''");
    db.exec("UPDATE tasks SET model_id='deepseek-flash' WHERE model_id IN ('gpt-6.2-astra','gpt-6-astra','gpt-5.6-sol','gpt-5.6-terra','gpt-5.6-luna','gpt-5.5','gpt-5.4-mini','gpt-5.3-codex-spark') AND engine<>'codex'");
    db.exec("UPDATE archived_tasks SET model_id='deepseek-flash' WHERE model_id=''");
    db.exec("UPDATE archived_tasks SET model_id='deepseek-flash' WHERE model_id IN ('gpt-6.2-astra','gpt-6-astra','gpt-5.6-sol','gpt-5.6-terra','gpt-5.6-luna','gpt-5.5','gpt-5.4-mini','gpt-5.3-codex-spark') AND engine<>'codex'");
    db.exec("UPDATE tasks SET reasoning_effort='medium' WHERE model_id IN ('gpt-6.2-astra','gpt-6-astra','gpt-5.6-sol','gpt-5.6-terra','gpt-5.6-luna','gpt-5.5','gpt-5.4-mini','gpt-5.3-codex-spark') AND reasoning_effort NOT IN ('low','medium','high','xhigh','max','ultra')");
    db.exec("UPDATE tasks SET reasoning_effort='high' WHERE model_id NOT IN ('gpt-6.2-astra','gpt-6-astra','gpt-5.6-sol','gpt-5.6-terra','gpt-5.6-luna','gpt-5.5','gpt-5.4-mini','gpt-5.3-codex-spark') AND reasoning_effort<>'high'");
    db.exec("UPDATE archived_tasks SET reasoning_effort='medium' WHERE model_id IN ('gpt-6.2-astra','gpt-6-astra','gpt-5.6-sol','gpt-5.6-terra','gpt-5.6-luna','gpt-5.5','gpt-5.4-mini','gpt-5.3-codex-spark') AND reasoning_effort NOT IN ('low','medium','high','xhigh','max','ultra')");
    db.exec("UPDATE archived_tasks SET reasoning_effort='high' WHERE model_id NOT IN ('gpt-6.2-astra','gpt-6-astra','gpt-5.6-sol','gpt-5.6-terra','gpt-5.6-luna','gpt-5.5','gpt-5.4-mini','gpt-5.3-codex-spark') AND reasoning_effort<>'high'");
  }

  setAllowedModels(allowedModels = [], defaultModelId) {
    this.allowedModels = Array.isArray(allowedModels) ? allowedModels.filter(Boolean) : [];
    if (typeof defaultModelId === "string" && defaultModelId.trim()) {
      this.defaultModelId = defaultModelId.trim();
    }
  }

  close() { this.db.close(); }

  transaction(action) {
    this.db.exec("BEGIN IMMEDIATE");
    try { const result = action(); this.db.exec("COMMIT"); return result; }
    catch (error) { this.db.exec("ROLLBACK"); throw error; }
  }

  newKey(kind) {
    for (let attempt = 0; attempt < 256; attempt++) {
      const key = randomBytes(2).toString("hex");
      const used = kind === "project"
        ? this.db.prepare("SELECT 1 FROM projects WHERE project_key=?").get(key)
        : this.db.prepare("SELECT 1 FROM tasks WHERE task_key=? UNION SELECT 1 FROM archived_tasks WHERE task_key=?").get(key, key);
      if (!used) return key;
    }
    throw new Error(`${kind}_key_space_exhausted`);
  }

  projectRow(projectID, archived = false) {
    const project = this.db.prepare(`SELECT id,project_key AS key,name,bbt2_connected AS hasBBT2Repository,repository_provider AS repositoryProvider,created_at AS createdAt,archived_at AS archivedAt FROM projects WHERE id=? AND archived_at IS ${archived ? "NOT " : ""}NULL`).get(projectID);
    return project ? { ...project, hasBBT2Repository: Boolean(project.hasBBT2Repository) } : project;
  }

  taskRow(taskID, archived = false) {
    const table = archived ? "archived_tasks" : "tasks";
    const suffix = archived ? ",t.archived_at AS archivedAt,p.name AS projectName,p.archived_at IS NOT NULL AS projectArchived,t.archived_by_project AS archivedByProject" : "";
    const archivedFilter = archived ? " AND t.archived_by_project=0" : " AND p.archived_at IS NULL";
    const task = this.db.prepare(`SELECT t.id,t.task_key AS key,t.project_id AS projectId,p.project_key AS projectKey,t.name,t.engine,t.model_id AS modelId,t.reasoning_effort AS reasoningEffort,t.created_at AS createdAt,COALESCE((SELECT object_type FROM task_objects WHERE task_id=t.id),'') AS objectType,COALESCE((SELECT object_id FROM task_objects WHERE task_id=t.id),'') AS objectId${suffix} FROM ${table} t JOIN projects p ON p.id=t.project_id WHERE t.id=?${archivedFilter}`).get(taskID);
    if (!task || !archived) return task;
    return { ...task, projectArchived: Boolean(task.projectArchived), archivedByProject: Boolean(task.archivedByProject) };
  }

  taskByKey(projectKey, taskKey, archived = false) {
    const table = archived ? "archived_tasks" : "tasks";
    return this.db.prepare(`SELECT t.id,t.task_key AS key,t.project_id AS projectId,p.project_key AS projectKey,t.name,t.engine,t.model_id AS modelId,t.reasoning_effort AS reasoningEffort,t.created_at AS createdAt,COALESCE((SELECT object_type FROM task_objects WHERE task_id=t.id),'') AS objectType,COALESCE((SELECT object_id FROM task_objects WHERE task_id=t.id),'') AS objectId FROM ${table} t JOIN projects p ON p.id=t.project_id WHERE p.project_key=? AND t.task_key=?`).get(projectKey, taskKey);
  }

  list() {
    const projects = this.db.prepare("SELECT id,project_key AS key,name,bbt2_connected AS hasBBT2Repository,repository_provider AS repositoryProvider,created_at AS createdAt FROM projects WHERE archived_at IS NULL ORDER BY created_at,id").all()
      .map((project) => ({ ...project, hasBBT2Repository: Boolean(project.hasBBT2Repository) }));
    const tasks = this.db.prepare("SELECT t.id,t.task_key AS key,t.project_id AS projectId,p.project_key AS projectKey,t.name,t.engine,t.model_id AS modelId,t.reasoning_effort AS reasoningEffort,t.created_at AS createdAt,COALESCE((SELECT object_type FROM task_objects WHERE task_id=t.id),'') AS objectType,COALESCE((SELECT object_id FROM task_objects WHERE task_id=t.id),'') AS objectId FROM tasks t JOIN projects p ON p.id=t.project_id WHERE p.archived_at IS NULL ORDER BY t.created_at,t.id").all();
    const grouped = new Map(projects.map((project) => [project.id, { ...project, tasks: [] }]));
    for (const task of tasks) grouped.get(task.projectId)?.tasks.push(task);
    return [...grouped.values()];
  }

  archived() {
    return this.db.prepare("SELECT t.id,t.task_key AS key,t.project_id AS projectId,p.project_key AS projectKey,t.name,t.engine,t.model_id AS modelId,t.reasoning_effort AS reasoningEffort,t.created_at AS createdAt,COALESCE((SELECT object_type FROM task_objects WHERE task_id=t.id),'') AS objectType,COALESCE((SELECT object_id FROM task_objects WHERE task_id=t.id),'') AS objectId,t.archived_at AS archivedAt,p.name AS projectName,p.archived_at IS NOT NULL AS projectArchived FROM archived_tasks t JOIN projects p ON p.id=t.project_id WHERE t.archived_by_project=0 ORDER BY t.archived_at DESC,t.id").all()
      .map((task) => ({ ...task, projectArchived: Boolean(task.projectArchived) }));
  }

  archivedProjects() {
    const projects = this.db.prepare("SELECT id,project_key AS key,name,bbt2_connected AS hasBBT2Repository,repository_provider AS repositoryProvider,created_at AS createdAt,archived_at AS archivedAt FROM projects WHERE archived_at IS NOT NULL ORDER BY archived_at DESC,id").all()
      .map((project) => ({ ...project, hasBBT2Repository: Boolean(project.hasBBT2Repository) }));
    const tasks = this.db.prepare("SELECT t.id,t.task_key AS key,t.project_id AS projectId,p.project_key AS projectKey,t.name,t.engine,t.model_id AS modelId,t.reasoning_effort AS reasoningEffort,t.created_at AS createdAt,COALESCE((SELECT object_type FROM task_objects WHERE task_id=t.id),'') AS objectType,COALESCE((SELECT object_id FROM task_objects WHERE task_id=t.id),'') AS objectId FROM archived_tasks t JOIN projects p ON p.id=t.project_id WHERE p.archived_at IS NOT NULL AND t.archived_by_project=1 ORDER BY t.created_at,t.id").all();
    const grouped = new Map(projects.map((project) => [project.id, { ...project, tasks: [] }]));
    for (const task of tasks) grouped.get(task.projectId)?.tasks.push(task);
    return [...grouped.values()];
  }

  createProject(name, engine = "pi", modelId = this.defaultModelId, reasoningEffort) {
    name = validName(name, "project"); const createdAt = now();
    ({ engine, modelId } = validAgentModel(engine, modelId, this.allowedModels));
    return this.transaction(() => {
      const project = { id: id(), key: this.newKey("project"), name, hasBBT2Repository: false, createdAt };
      const task = { id: id(), key: this.newKey("task"), projectId: project.id, projectKey: project.key, name: "任务 1", engine, modelId, reasoningEffort: reasoningEffortForModel(modelId, reasoningEffort), createdAt };
      this.db.prepare("INSERT INTO projects(id,project_key,name,created_at) VALUES(?,?,?,?)").run(project.id, project.key, project.name, project.createdAt);
      this.db.prepare("INSERT INTO tasks(id,task_key,project_id,name,engine,model_id,reasoning_effort,created_at) VALUES(?,?,?,?,?,?,?,?)").run(task.id, task.key, task.projectId, task.name, task.engine, task.modelId, task.reasoningEffort, task.createdAt);
      return { ...project, tasks: [task] };
    });
  }

  setProjectSCMConnected(projectID, connected = true, provider = "gitea") {
    if (!new Set(["gitea", ""]).has(provider)) throw new Error("invalid_repository_provider");
    const result = this.db.prepare("UPDATE projects SET bbt2_connected=?,repository_provider=? WHERE id=?").run(0, connected ? provider : "", projectID);
    return result.changes === 1 ? this.projectRow(projectID) || this.projectRow(projectID, true) : null;
  }

  createTask(projectID, name, engine = "pi", modelId = this.defaultModelId, reasoningEffort, objectType = "", objectId = "") {
    const labels = { member: "会员", order: "订单", product: "产品" };
    objectId = String(objectId).trim();
    if (objectType === "direct") objectType = "";
    if (objectType ? !Object.hasOwn(labels, objectType) || !/^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(objectId) : objectId !== "") throw new Error("invalid_task_object");
    if (objectType) name = labels[objectType] + objectId;
    name = validName(name, "task"); const project = this.projectRow(projectID);
    if (!project) return null;
    ({ engine, modelId } = validAgentModel(engine, modelId, this.allowedModels));
    const task = { id: id(), key: this.newKey("task"), projectId: project.id, projectKey: project.key, name, engine, modelId, reasoningEffort: reasoningEffortForModel(modelId, reasoningEffort), createdAt: now() };
    this.transaction(() => {
      this.db.prepare("INSERT INTO tasks(id,task_key,project_id,name,engine,model_id,reasoning_effort,created_at) VALUES(?,?,?,?,?,?,?,?)").run(task.id, task.key, task.projectId, task.name, task.engine, task.modelId, task.reasoningEffort, task.createdAt);
      if (objectType) this.db.prepare("INSERT INTO task_objects(task_id,object_type,object_id) VALUES(?,?,?)").run(task.id, objectType, objectId);
    });
    task.objectType = objectType; task.objectId = objectId;
    return task;
  }

  renameProject(projectID, name) {
    name = validName(name, "project"); const result = this.db.prepare("UPDATE projects SET name=? WHERE id=? AND archived_at IS NULL").run(name, projectID);
    if (result.changes !== 1) return null;
    const project = this.projectRow(projectID); project.tasks = this.list().find((item) => item.id === projectID)?.tasks || [];
    return project;
  }

  archiveProject(projectID) {
    const project = this.projectRow(projectID); if (!project) return null; const archivedAt = now();
    return this.transaction(() => {
      this.db.prepare("INSERT INTO archived_tasks(id,task_key,project_id,name,engine,model_id,reasoning_effort,created_at,archived_at,archived_by_project) SELECT id,task_key,project_id,name,engine,model_id,reasoning_effort,created_at,?,1 FROM tasks WHERE project_id=?").run(archivedAt, projectID);
      this.db.prepare("DELETE FROM tasks WHERE project_id=?").run(projectID);
      this.db.prepare("UPDATE projects SET archived_at=? WHERE id=?").run(archivedAt, projectID);
      return this.archivedProjects().find((item) => item.id === projectID);
    });
  }

  restoreProject(projectID) {
    const project = this.projectRow(projectID, true); if (!project) return null;
    return this.transaction(() => {
      this.db.prepare("INSERT INTO tasks(id,task_key,project_id,name,engine,model_id,reasoning_effort,created_at) SELECT id,task_key,project_id,name,engine,model_id,reasoning_effort,created_at FROM archived_tasks WHERE project_id=? AND archived_by_project=1").run(projectID);
      this.db.prepare("DELETE FROM archived_tasks WHERE project_id=? AND archived_by_project=1").run(projectID);
      this.db.prepare("UPDATE projects SET archived_at=NULL WHERE id=?").run(projectID);
      return this.list().find((item) => item.id === projectID);
    });
  }

  deleteArchivedProject(projectID) {
    const project = this.projectRow(projectID, true); if (!project) return null;
    return this.transaction(() => {
      this.db.prepare("DELETE FROM task_objects WHERE task_id IN (SELECT id FROM archived_tasks WHERE project_id=?)").run(projectID);
      const result = this.db.prepare("DELETE FROM projects WHERE id=? AND archived_at IS NOT NULL").run(projectID);
      return result.changes === 1 ? project : null;
    });
  }

  renameTask(taskID, name) {
    name = validName(name, "task"); const result = this.db.prepare("UPDATE tasks SET name=? WHERE id=?").run(name, taskID);
    return result.changes === 1 ? this.taskRow(taskID) : null;
  }


  applyPersonalModel(model, effort) {
    if (!isOpenAIModel(model)) throw new Error("invalid_model_id");
    openAIReasoning(model, effort);
    this.db.exec("BEGIN IMMEDIATE");
    try {
      for (const table of ["tasks", "archived_tasks"]) {
        const update = this.db.prepare("UPDATE " + table + " SET model_id=?,reasoning_effort=? WHERE engine='codex' AND model_id=? AND (model_id<>? OR reasoning_effort<>?)");
        for (const old of Object.keys(openAIModels)) update.run(model, effort, old, model, effort);
      }
      this.db.exec("COMMIT");
    } catch (error) { this.db.exec("ROLLBACK"); throw error; }
  }

  setTaskModel(taskID, modelId) {
    const task = this.taskRow(taskID);
    if (!task) return null;
    ({ modelId } = validAgentModel(task.engine, modelId, this.allowedModels));
    const result = this.db.prepare("UPDATE tasks SET model_id=?,reasoning_effort=? WHERE id=?").run(modelId, reasoningEffortForModel(modelId), taskID);
    return result.changes === 1 ? this.taskRow(taskID) : null;
  }

  setTaskReasoning(taskID, reasoningEffort) {
    const task = this.taskRow(taskID);
    if (!task) return null;
    const result = this.db.prepare("UPDATE tasks SET reasoning_effort=? WHERE id=?").run(validReasoningEffort(reasoningEffort, task.engine), taskID);
    return result.changes === 1 ? this.taskRow(taskID) : null;
  }

  archiveTask(taskID) {
    return this.transaction(() => {
      const task = this.taskRow(taskID); if (!task) return null; const archivedAt = now();
      this.db.prepare("INSERT INTO archived_tasks(id,task_key,project_id,name,engine,model_id,reasoning_effort,created_at,archived_at) VALUES(?,?,?,?,?,?,?,?,?)").run(task.id, task.key, task.projectId, task.name, task.engine, task.modelId, task.reasoningEffort, task.createdAt, archivedAt);
      this.db.prepare("DELETE FROM tasks WHERE id=?").run(taskID);
      return this.taskRow(taskID, true);
    });
  }

  restoreTask(taskID) {
    return this.transaction(() => {
      const task = this.taskRow(taskID, true); if (!task) return null;
			if (task.projectArchived) throw new Error("project_archived");
      this.db.prepare("INSERT INTO tasks(id,task_key,project_id,name,engine,model_id,reasoning_effort,created_at) VALUES(?,?,?,?,?,?,?,?)").run(task.id, task.key, task.projectId, task.name, task.engine, task.modelId, task.reasoningEffort, task.createdAt);
      this.db.prepare("DELETE FROM archived_tasks WHERE id=?").run(taskID);
      return this.taskRow(taskID);
    });
  }

  deleteArchivedTask(taskID) {
    const task = this.taskRow(taskID, true); if (!task) return null;
    return this.transaction(() => {
      const result = this.db.prepare("DELETE FROM archived_tasks WHERE id=? AND archived_by_project=0").run(taskID);
      if (result.changes !== 1) return null;
      this.db.prepare("DELETE FROM task_objects WHERE task_id=?").run(taskID);
      return task;
    });
  }

  importSnapshot(snapshot = {}) {
    this.transaction(() => {
      for (const project of Array.isArray(snapshot.projects) ? snapshot.projects : []) {
        if (!idPattern.test(project.id) || !keyPattern.test(project.key)) continue;
        this.db.prepare("INSERT OR IGNORE INTO projects(id,project_key,name,created_at) VALUES(?,?,?,?)").run(project.id, project.key, validName(project.name, "project"), project.createdAt || now());
        for (const task of Array.isArray(project.tasks) ? project.tasks : []) this.importTask(task, project.id, false);
      }
      for (const task of Array.isArray(snapshot.archivedTasks) ? snapshot.archivedTasks : []) this.importTask(task, task.projectId, true);
    });
  }

  importTask(task, projectID, archived) {
    if (!idPattern.test(task?.id) || !keyPattern.test(task?.key) || !idPattern.test(projectID) || !this.projectRow(projectID)) return;
    const table = archived ? "archived_tasks" : "tasks";
    if (this.db.prepare("SELECT 1 FROM tasks WHERE id=? OR task_key=? UNION SELECT 1 FROM archived_tasks WHERE id=? OR task_key=?").get(task.id, task.key, task.id, task.key)) return;
    const { engine, modelId } = validAgentModel(task.engine, task.modelId || this.defaultModelId, this.allowedModels);
    if (task.objectType && (!['member', 'order', 'product'].includes(task.objectType) || !/^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(task.objectId || ''))) throw new Error('invalid_task_object');
    if (archived) this.db.prepare(`INSERT INTO ${table}(id,task_key,project_id,name,engine,model_id,reasoning_effort,created_at,archived_at) VALUES(?,?,?,?,?,?,?,?,?)`).run(task.id, task.key, projectID, validName(task.name, "task"), engine, modelId, reasoningEffortForModel(modelId, task.reasoningEffort), task.createdAt || now(), task.archivedAt || now());
    else this.db.prepare(`INSERT INTO ${table}(id,task_key,project_id,name,engine,model_id,reasoning_effort,created_at) VALUES(?,?,?,?,?,?,?,?)`).run(task.id, task.key, projectID, validName(task.name, "task"), engine, modelId, reasoningEffortForModel(modelId, task.reasoningEffort), task.createdAt || now());
    if (task.objectType) this.db.prepare('INSERT INTO task_objects(task_id,object_type,object_id) VALUES(?,?,?)').run(task.id, task.objectType, task.objectId);
  }

  async recoverFromWorkspace() {
    const projectKeys = new Set([
      ...(await directories(join(this.workspace, "projects"))).filter((key) => keyPattern.test(key)),
      ...(await directories(join(this.workspace, ".tugantry", "projects"))).filter((key) => keyPattern.test(key)),
    ]);
    for (const projectKey of [...projectKeys].sort()) {
      let project = this.db.prepare("SELECT id FROM projects WHERE project_key=?").get(projectKey);
      if (!project) {
        project = { id: id() };
        this.db.prepare("INSERT INTO projects(id,project_key,name,created_at) VALUES(?,?,?,?)").run(project.id, projectKey, `恢复项目 ${projectKey}`, now());
      }
      const active = (await directories(join(this.workspace, ".tugantry", "projects", projectKey, "tasks"))).filter((key) => keyPattern.test(key));
      const archived = (await directories(join(this.workspace, ".tugantry", "projects", projectKey, "archive", "tasks"))).filter((key) => keyPattern.test(key));
      for (const taskKey of active) this.recoverTask(project.id, taskKey, false);
      for (const taskKey of archived) this.recoverTask(project.id, taskKey, true);
    }
    await this.recoverLegacySessions();
    if (this.db.prepare("SELECT count(*) AS count FROM projects").get().count === 0) this.createProject("项目 1");
  }

  recoverTask(projectID, taskKey, archived) {
    const exists = this.db.prepare("SELECT 1 FROM tasks WHERE task_key=? UNION SELECT 1 FROM archived_tasks WHERE task_key=?").get(taskKey, taskKey);
    if (exists) return;
    const taskID = id(); const createdAt = now();
    if (archived) this.db.prepare("INSERT INTO archived_tasks(id,task_key,project_id,name,engine,model_id,created_at,archived_at) VALUES(?,?,?,?,?,?,?,?)").run(taskID, taskKey, projectID, `恢复任务 ${taskKey}`, "pi", this.defaultModelId, createdAt, createdAt);
    else this.db.prepare("INSERT INTO tasks(id,task_key,project_id,name,engine,model_id,created_at) VALUES(?,?,?,?,?,?,?)").run(taskID, taskKey, projectID, `恢复任务 ${taskKey}`, "pi", this.defaultModelId, createdAt);
  }

  async recoverLegacySessions() {
    const legacyDir = join(this.workspace, ".tugantry", "pi", "sessions");
    const sessions = await files(legacyDir, ".jsonl");
    if (!sessions.length) return;
    let marker = this.db.prepare("SELECT value FROM metadata WHERE key='legacy_sessions_task'").get()?.value;
    if (!marker) {
      const projectKey = this.newKey("project"); const projectID = id(); const taskKey = this.newKey("task"); const taskID = id(); const createdAt = now();
      this.transaction(() => {
        this.db.prepare("INSERT INTO projects(id,project_key,name,created_at) VALUES(?,?,?,?)").run(projectID, projectKey, "恢复的早期会话", createdAt);
        this.db.prepare("INSERT INTO tasks(id,task_key,project_id,name,engine,model_id,created_at) VALUES(?,?,?,?,?,?,?)").run(taskID, taskKey, projectID, "恢复任务 1", "pi", this.defaultModelId, createdAt);
        this.db.prepare("INSERT INTO metadata(key,value) VALUES('legacy_sessions_task',?)").run(`${projectKey}/${taskKey}`);
      });
      marker = `${projectKey}/${taskKey}`;
    }
    const [projectKey, taskKey] = marker.split("/");
    if (!keyPattern.test(projectKey) || !keyPattern.test(taskKey)) throw new Error("invalid_legacy_migration_marker");
    const destination = join(this.workspace, ".tugantry", "projects", projectKey, "tasks", taskKey, "pi");
    await mkdir(destination, { recursive: true });
    for (const session of sessions) await copyFile(join(legacyDir, session), join(destination, session));
  }

  async migrate(snapshot) {
    this.importSnapshot(snapshot);
    await this.recoverFromWorkspace();
    const integrity = Object.values(this.db.prepare("PRAGMA integrity_check").get() || {})[0];
    if (integrity !== "ok") throw new Error("navigation_integrity_check_failed");
    this.db.prepare("INSERT INTO metadata(key,value) VALUES('migration_version','1') ON CONFLICT(key) DO UPDATE SET value=excluded.value").run();
    this.db.prepare("INSERT INTO metadata(key,value) VALUES('migration_completed_at',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value").run(now());
    const projects = this.db.prepare("SELECT count(*) AS count FROM projects").get().count;
    const activeTasks = this.db.prepare("SELECT count(*) AS count FROM tasks").get().count;
    const archivedTasks = this.db.prepare("SELECT count(*) AS count FROM archived_tasks").get().count;
    // Keep the migration protocol at v3 for rolling compatibility with the
    // previous Backend. The private SQLite schema version is tracked
    // separately in metadata and is currently v4.
    return { schemaVersion: 3, integrity, projects, tasks: activeTasks + archivedTasks, archivedTasks };
  }
}
