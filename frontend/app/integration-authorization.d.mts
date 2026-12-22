export type IntegrationScope = "platform" | "personal";

export type IntegrationFieldSpec = {
  name: string;
  label: string;
  type: "text" | "password";
  multiline?: boolean;
  placeholder: string;
  defaultValue?: string;
  optional?: boolean;
  minLength?: number;
  maxLength?: number;
  noWhitespace?: boolean;
  helpText?: string;
};

export type IntegrationAuthFieldWire = {
  key: string;
  label: string;
  placeholder?: string;
  type?: string;
  required?: boolean;
  helpText?: string;
};

export type IntegrationProviderSpec = {
  provider: string;
  displayName: string;
  eyebrow: string;
  skillIds: string[];
  summary: string;
  securityNote: string;
  fields: IntegrationFieldSpec[];
};

export type IntegrationStatusItem = {
  provider: string;
  displayName: string;
  eyebrow?: string;
  summary?: string;
  securityNote?: string;
  fields?: IntegrationAuthFieldWire[];
  skillIds: string[];
  state: "authorized" | "not_authorized" | "unavailable";
  effectiveSource: "personal" | "platform" | "env" | "none";
  workerDeployed: boolean;
  envConfigured: boolean;
  canConfigurePlatform: boolean;
  platformConfigured: boolean;
  platformHint?: string;
  platformUpdatedBy?: string;
  platformUpdatedAt?: string;
  personalConfigured: boolean;
  personalHint?: string;
  personalUpdatedAt?: string;
};

export const INTEGRATION_PROVIDER_SPECS: IntegrationProviderSpec[];
export const SKILL_TO_INTEGRATION_PROVIDER: Readonly<Record<string, string>>;
export function getIntegrationProviderSpec(provider: string): IntegrationProviderSpec | null;
export function resolveIntegrationProviderSpec(provider: string, integrationItems?: IntegrationStatusItem[] | null): IntegrationProviderSpec | null;
export function allIntegrationProviderSpecs(integrationItems?: IntegrationStatusItem[] | null): IntegrationProviderSpec[];
export function integrationProviderForSkill(skillId: string, integrationItems?: IntegrationStatusItem[] | null): string;
export function findIntegrationStatus(items: IntegrationStatusItem[] | null | undefined, provider: string): IntegrationStatusItem | null;
export function integrationEffectiveSourceLabel(source?: string): string;
export function integrationSkillStatusLabel(state?: string, effectiveSource?: string): string;
export function applyIntegrationStatuses<T extends { origin?: string; id: string }>(
  skills: T[],
  integrationItems: IntegrationStatusItem[] | null | undefined,
): Array<T & { authorizationKind?: string; integrationProvider?: string; authorizationState?: string; effectiveSource?: string }>;
export function initialIntegrationDraft(provider: string, integrationItems?: IntegrationStatusItem[] | null): Record<string, string>;
export function validateIntegrationDraft(provider: string, draft: Record<string, string>, integrationItems?: IntegrationStatusItem[] | null): string;
export function buildIntegrationSaveBody(provider: string, scope: IntegrationScope, draft: Record<string, string>, integrationItems?: IntegrationStatusItem[] | null): Record<string, string>;
export function integrationSaveErrorMessage(errorCode?: string): string;
