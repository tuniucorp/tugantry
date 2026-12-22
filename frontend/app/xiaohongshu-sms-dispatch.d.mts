export type SMSDispatch = {
  state: "pending" | "accepted" | "rejected" | "unknown";
  phase: "init" | "send";
  reason?: "daily_limit" | "upstream_rejected" | "http_error" | "network_error" | "response_unavailable";
  upstreamCode?: number;
  message?: string;
};
export function normalizeSMSDispatch(value: unknown): SMSDispatch | null;
export function smsDispatchNotice(value: unknown): { title: string; text: string };
