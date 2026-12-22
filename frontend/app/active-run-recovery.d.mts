type ActiveRunMessage = {
  id: string;
  role: "user" | "assistant";
  kind?: "agent" | "chat";
  text: string;
  process?: unknown[];
  createdAt: string;
  engine?: string;
  actorUsername?: string;
};

export type TaskRunStreamResult = {
  status: "terminal" | "history_required";
  answerText: string;
  historyRequired?: boolean;
};

export function isProcessFoldedEvent(eventType: unknown, data?: unknown): boolean;

export function markProcessFolded<T extends ActiveRunMessage>(messages: T[]): T[];

export function taskRunNeedsHistory(status: number, code: unknown, observing: boolean): boolean;

export function beginActiveRunReplay<T extends ActiveRunMessage>(
  messages: T[],
  active: {
    taskId: string;
    runId: string;
    message: string;
    startedAt: string;
    engine: string;
    actorUsername?: string;
    inputDigest?: string;
  },
): T[];

export function shouldClearStaleRunState(
  active: { active?: boolean; runId?: string } | null | undefined,
  hasLocalController: boolean,
): boolean;

export function isWorkspaceDiskFullCode(code: unknown): boolean;

export function taskRunTerminalErrorMessage(code: unknown, data?: unknown, options?: { shared?: boolean }): string | null;

export function taskRunTransportFailureMessage(
  resumable: boolean,
  reconnects: number,
  maximumReconnects?: number,
): string | null;
