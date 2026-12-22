type Authorization = { state: string; qrImage?: string; expiresAt?: string; error?: string; stage?: string; statusUnavailable?: boolean };
export function xiaohongshuFailureText(reason?: string, smsDispatch?: import("./xiaohongshu-sms-dispatch.mjs").SMSDispatch): string;
export function xiaohongshuStartFailure(status: number, code: unknown): Authorization;
export function xiaohongshuStatusUnavailable(current: Authorization | null): Authorization;
export function xiaohongshuProgressTitle(status: Authorization | null): string;
export function xiaohongshuProgressText(status: Authorization | null): string;
