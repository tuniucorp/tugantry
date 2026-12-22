export type InitializationState = {
  phase: "loading" | "login" | "eligible" | "initializing" | "ready" | "blocked" | "error" | "unknown";
  account?: string;
  attemptId?: string;
  message?: string;
  loginPath?: string;
};
export type InitializationFlow = { check(): Promise<void>; initialize(attemptId: string): Promise<void>; dispose(): void };
export function createInitializationFlow(request: typeof fetch, onChange: (state: InitializationState) => void, brandName?: string): InitializationFlow;
