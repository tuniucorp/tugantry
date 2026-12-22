export type SkillImportPolicy = { available: boolean; version?: number; limits?: { zipBytes: number; contentBytes: number; documentBytes: number }; fields?: string[] };
export function skillSize(bytes: number): string;
export function skillPolicyText(policy: SkillImportPolicy | null): string;
export function skillTransferMessage(failure: unknown, policy?: SkillImportPolicy | null): string;
export class SkillTransferFailure extends Error { constructor(failure: unknown, policy?: SkillImportPolicy | null); }
