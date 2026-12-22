export type WorkspaceStorageLevel = "ok" | "warning" | "critical" | "full";

export type WorkspaceStorageSummary = {
  available: true;
  usedBytes: number;
  availableBytes: number;
  totalBytes: number;
  minFreeBytes: number;
  usageRatio: number;
  level: WorkspaceStorageLevel;
};

export function workspaceDiskFullMessage(options?: { shared?: boolean }): string;

export function normalizeWorkspaceStorageSummary(raw: unknown): WorkspaceStorageSummary | null;

export function shouldShowStorageBanner(
  summary: WorkspaceStorageSummary | null | undefined,
  dismissedLevel?: string,
): boolean;

export function workspaceStorageBannerText(
  summary: WorkspaceStorageSummary,
  formatBytes?: (bytes: number) => string,
): string;
