/**
 * @param {Record<string, number>} previous
 * @param {Record<string, number>} current
 * @returns {string[]}
 */
export function changedSharedTaskIDs(previous, current) {
  return Object.entries(current)
    .filter(([taskID, version]) => Object.prototype.hasOwnProperty.call(previous, taskID) && previous[taskID] !== version)
    .map(([taskID]) => taskID);
}

/**
 * A selected task is refreshed in place and is therefore already read.
 * @param {string[]} changedTaskIDs
 * @param {string|null} selectedTaskID
 * @returns {string[]}
 */
export function unreadSharedTaskIDs(changedTaskIDs, selectedTaskID) {
  return changedTaskIDs.filter((taskID) => taskID !== selectedTaskID);
}

/**
 * Reconcile the owner's navigation with the Backend's authoritative shared
 * task set. A DingTalk-bound task is shared even before the first group member
 * has mentioned the bot.
 * @param {Array<{tasks: Array<{id: string, shared?: boolean}>}>} projects
 * @param {Iterable<string>} sharedTaskIDs
 * @returns {Array<{tasks: Array<{id: string, shared?: boolean}>}>}
 */
export function reconcileSharedTaskFlags(projects, sharedTaskIDs) {
  const shared = new Set(sharedTaskIDs);
  let projectsChanged = false;
  const next = projects.map((project) => {
    let tasksChanged = false;
    const tasks = project.tasks.map((task) => {
      const value = shared.has(task.id);
      if (Boolean(task.shared) === value) return task;
      tasksChanged = true;
      return { ...task, shared: value };
    });
    if (!tasksChanged) return project;
    projectsChanged = true;
    return { ...project, tasks };
  });
  return projectsChanged ? next : projects;
}

/**
 * A task owner keeps runtime configuration rights after inviting members.
 * Only a task received through the shared-task list is collaborator-owned.
 * @param {{ sharedAsCollaborator?: boolean }|null|undefined} task
 * @returns {boolean}
 */
export function canConfigureTaskRuntime(task) {
  return Boolean(task) && !task.sharedAsCollaborator;
}

/**
 * The header subtitle names the owner and project only for a task received
 * through the shared-task list. An owner's own shared task carries no owner
 * metadata, so it keeps showing its project name instead of undefined fields.
 * @param {{ sharedAsCollaborator?: boolean, ownerDisplayName?: string, ownerUsername?: string, projectName?: string, projectId?: string }|null|undefined} task
 * @param {Array<{ id: string, name: string }>} projects
 * @returns {string}
 */
export function taskHeaderSubtitle(task, projects) {
  if (task?.sharedAsCollaborator) {
    const owner = task.ownerDisplayName || task.ownerUsername || "共享任务";
    return `${owner} 共享 · ${task.projectName || "共享项目"}`;
  }
  return projects.find((project) => project.id === task?.projectId)?.name || "项目 1";
}

/**
 * Runtime update responses do not carry frontend-only sharing metadata.
 * @template T
 * @param {T} task
 * @param {Partial<T>} update
 * @returns {T}
 */
export function mergeTaskRuntimeUpdate(task, update) {
  return { ...task, ...update };
}

/**
 * Applies trusted runtime fields returned by the shared-task update endpoint.
 * @template {{ id: string, engine: string, modelId: string, reasoningEffort?: string }} T
 * @param {T[]} tasks
 * @param {{ taskId: string, engine: string, modelId: string, reasoningEffort?: string }[]} updates
 * @returns {T[]}
 */
export function applySharedTaskRuntimeUpdates(tasks, updates) {
  const byID = new Map(updates.map((update) => [update.taskId, update]));
  let changed = false;
  const next = tasks.map((task) => {
    const update = byID.get(task.id);
    if (!update || (task.engine === update.engine && task.modelId === update.modelId && (task.reasoningEffort || "high") === (update.reasoningEffort || "high"))) return task;
    changed = true;
    return { ...task, engine: update.engine, modelId: update.modelId, reasoningEffort: update.reasoningEffort || "high" };
  });
  return changed ? next : tasks;
}

/**
 * Preserves the existing shared-task array reference when polling returns the
 * exact same entries so idle polling does not trigger unnecessary re-renders.
 * @template {Record<string, unknown>} T
 * @param {T[]} current
 * @param {T[]} next
 * @returns {T[]}
 */
export function reconcileSharedTaskList(current, next) {
  if (current.length !== next.length) return next;
  for (let i = 0; i < current.length; i++) {
    const a = current[i];
    const b = next[i];
    const keysA = Object.keys(a);
    const keysB = Object.keys(b);
    if (keysA.length !== keysB.length) return next;
    for (const key of keysA) {
      if (!Object.prototype.hasOwnProperty.call(b, key) || a[key] !== b[key]) return next;
    }
  }
  return current;
}

/**
 * Updates the owner-side `shared` flag on a single task reference only when its
 * boolean value actually changes.
 * @template {{ id: string, shared?: boolean, ownerUsername?: string }} T
 * @param {T | null} current
 * @param {Record<string, number>} sharedTaskVersions
 * @returns {T | null}
 */
export function reconcileTaskSharedFlag(current, sharedTaskVersions) {
  if (!current || current.ownerUsername) return current;
  const shared = Object.prototype.hasOwnProperty.call(sharedTaskVersions, current.id);
  return Boolean(current.shared) === shared ? current : { ...current, shared };
}
