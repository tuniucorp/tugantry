export function readWorkspaceProjects<P extends { id: string; tasks: { id: string }[] }>(body: unknown): P[];
export function readSharedTasks<T extends { id: string }>(body: unknown): T[];

export function preferredTaskStorageKey(username: string): string;

export function selectInitialTask<T extends { id: string }>(
  projects: Array<{ tasks?: T[] }>,
  sharedTasks: T[],
  preferredTaskID: string,
): T | null;

export function shouldLoadInitialTaskHistory(
  task: { engine?: string } | null,
  runtimeEngine: string,
): boolean;

export function notificationTarget<T extends { id: string }>(
  projects: Array<{ tasks?: T[] }>, sharedTasks: T[], search: string,
): T | null;
