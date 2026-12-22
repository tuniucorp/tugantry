import type { AttachmentPolicy } from "./composer-attachments.mjs";
export type AttachmentCapability = { state: string; reason?: string; policy: AttachmentPolicy; extensions?: string[] };
export const attachmentPolicyQueryTimeoutMs: number;
export function attachmentPolicyResponse(response: Pick<Response, "status" | "ok">, body: unknown): AttachmentCapability;
export function startAttachmentPolicyQuery(taskId: string, options: { fetch?: typeof fetch; onChange: (value: AttachmentCapability) => void; onUnauthorized?: () => void; timeoutMs?: number }): { finished: Promise<void>; cancel(): void };
export function attachmentPolicyNotice(capability?: AttachmentCapability): { message: string; retry: boolean; loading: boolean; blocked: boolean } | null;
