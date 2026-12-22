export type SMSChallenge = { challengeId: string; ready: boolean; submitted: boolean; retry: boolean };
export type SMSSubmission = { challengeId: string; submissionId: string; state: string };
export function startXiaohongshuObservation(options: {
  authorizationId: string;
  expiresAt?: string;
  fetcher: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
  onImage: (image: string | null) => void;
  onError: () => void;
  onChallenge?: (value: SMSChallenge | null) => void;
  onSubmission?: (value: SMSSubmission | null) => void;
  onDispatch?: (value: import("./xiaohongshu-sms-dispatch.mjs").SMSDispatch | null) => void;
  onSize?: (value: { width: number; height: number }) => void;
  onRegion?: (value: "sms" | "unknown" | null) => void;
}): () => void;
export function submitXiaohongshuSMS(options: {
  authorizationId: string; challengeId: string; submissionId: string; code: string; expiresAt?: string;
  fetcher: (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;
  signal: AbortSignal;
}): Promise<SMSSubmission>;
