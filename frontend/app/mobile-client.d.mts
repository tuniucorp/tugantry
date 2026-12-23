export interface MobileAdminConfig {
  enabled: boolean;
  apkDownloadUrl: string;
  version: string;
  updatedBy: string;
  updatedAt: string;
}

export interface MobileClientSettings {
  enabled: boolean;
  configSource: string;
  canConfigure: boolean;
  apkUrl: string;
  installPageUrl: string;
  version: string;
  versionCode: number;
  minAndroidVersion: string;
  sha256: string;
  sizeBytes: number;
  signingMode: string;
  serverUrl: string;
  ssoOrigin: string;
  deepLinkUrl: string;
  caCertificateUrl: string;
  adminConfig: MobileAdminConfig | null;
}

export function normalizeMobileSettings(raw: unknown): MobileClientSettings;
export function formatApkBytes(sizeBytes: number): string;
export function mobileSigningLabel(signingMode: string): string;
export function buildMobileConnectUri(serverUrl: string, ssoOrigin?: string): string;
export function validMobileDownloadInput(raw: string): boolean;
