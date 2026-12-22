export function changedSharedTaskIDs(
  previous: Record<string, number>,
  current: Record<string, number>,
): string[];

export function unreadSharedTaskIDs(
  changedTaskIDs: string[],
  selectedTaskID: string | null,
): string[];

export function reconcileSharedTaskFlags<
  Task extends { id: string; shared?: boolean },
  Project extends { tasks: Task[] },
>(
  projects: Project[],
  sharedTaskIDs: Iterable<string>,
): Project[];

export function canConfigureTaskRuntime(
  task: { sharedAsCollaborator?: boolean } | null | undefined,
): boolean;

export function taskHeaderSubtitle(
  task:
    | {
        sharedAsCollaborator?: boolean;
        ownerDisplayName?: string;
        ownerUsername?: string;
        projectName?: string;
        projectId?: string;
      }
    | null
    | undefined,
  projects: { id: string; name: string }[],
): string;

export function mergeTaskRuntimeUpdate<T>(task: T, update: Partial<T>): T;

export function applySharedTaskRuntimeUpdates<T extends { id: string; engine: string; modelId: string; reasoningEffort?: string }>(
  tasks: T[],
  updates: { taskId: string; engine: string; modelId: string; reasoningEffort?: string }[],
): T[];

export function reconcileSharedTaskList<T extends object>(
  current: T[],
  next: T[],
): T[];

export function reconcileTaskSharedFlag<T extends { id: string; shared?: boolean; ownerUsername?: string }>(
  current: T | null,
  sharedTaskVersions: Record<string, number>,
): T | null;
