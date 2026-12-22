// The local store can encode an empty Go slice as null. A missing or malformed
// list is an unreadable snapshot and must never enable another create request.
function navigationList(value) {
  if (value === null) return [];
  if (!Array.isArray(value) || value.some(item => !item || typeof item.id !== "string" || !item.id)) {
    throw new Error("无法读取项目和任务");
  }
  return value;
}

export function readWorkspaceProjects(body) {
  return navigationList(body?.projects).map(project => ({ ...project, tasks: navigationList(project.tasks) }));
}

export function readSharedTasks(body) {
  return navigationList(body?.tasks).map(task => ({ ...task, shared: true, sharedAsCollaborator: true }));
}

/**
 * @param {string} username
 * @returns {string}
 */
export function preferredTaskStorageKey(username) {
  const identity = String(username || "").trim();
  return identity ? `tugantry:selected-task:${identity}` : "";
}

/**
 * @typedef {{ id: string }} VisibleTask
 * @param {Array<{ tasks?: VisibleTask[] }>} projects
 * @param {VisibleTask[]} sharedTasks
 * @param {string} preferredTaskID
 * @returns {VisibleTask | null}
 */
export function selectInitialTask(projects, sharedTasks, preferredTaskID) {
  const tasks = [
    ...(Array.isArray(projects) ? projects.flatMap((project) => Array.isArray(project?.tasks) ? project.tasks : []) : []),
    ...(Array.isArray(sharedTasks) ? sharedTasks : []),
  ];
  return tasks.find((task) => task?.id === preferredTaskID) || tasks[0] || null;
}

/**
 * Keep the first task view in its loading state until native history has
 * resolved. Agent mismatches deliberately do not load history.
 *
 * @param {{ engine?: string } | null} task
 * @param {string} runtimeEngine
 * @returns {boolean}
 */
export function shouldLoadInitialTaskHistory(task, runtimeEngine) {
  return Boolean(task && task.engine === runtimeEngine);
}

/** Choose a notification target only from the server-authorized visible list.
 * @param {Array<{tasks?: VisibleTask[]}>} projects
 * @param {VisibleTask[]} sharedTasks
 * @param {string} search
 * @returns {VisibleTask|null}
 */
export function notificationTarget(projects, sharedTasks, search) {
  const id = new URLSearchParams(search).get("task") || "";
  if (!/^[a-f0-9]{32}$/.test(id)) return null;
  return [...projects.flatMap(p => p.tasks || []), ...sharedTasks].find(t => t.id === id) || null;
}
