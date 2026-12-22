export type ConfirmationContinuation = { taskId: string; message: string };

export function trustedConfirmationContinuation(value: unknown): ConfirmationContinuation | null;
