export const defaultSessionProbeIntervalMs: number;
export const minimumSessionProbeDelayMs: number;
export function sessionProbeDelay(expiresAt?: string, now?: number): number;
export function isTuGantryAPIRequest(input: RequestInfo | URL, origin: string): boolean;
export function authenticationRedirectPath(error?: string): string;
