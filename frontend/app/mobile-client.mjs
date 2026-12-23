export function normalizeMobileSettings(raw) {
  const obj = raw && typeof raw === "object" ? raw : {};
  const adminRaw = obj.adminConfig && typeof obj.adminConfig === "object" ? obj.adminConfig : null;
  const enabled = obj.enabled === true;
  return {
    enabled,
    configSource: typeof obj.configSource === "string" ? obj.configSource : "unconfigured",
    canConfigure: obj.canConfigure === true,
    apkUrl: typeof obj.apkUrl === "string" ? obj.apkUrl : "",
    installPageUrl: typeof obj.installPageUrl === "string" ? obj.installPageUrl : "",
    version: typeof obj.version === "string" ? obj.version : "",
    versionCode: typeof obj.versionCode === "number" && Number.isFinite(obj.versionCode) ? obj.versionCode : 0,
    minAndroidVersion: typeof obj.minAndroidVersion === "string" && obj.minAndroidVersion ? obj.minAndroidVersion : "10",
    sha256: typeof obj.sha256 === "string" ? obj.sha256 : "",
    sizeBytes: typeof obj.sizeBytes === "number" && Number.isFinite(obj.sizeBytes) ? obj.sizeBytes : 0,
    signingMode: typeof obj.signingMode === "string" ? obj.signingMode : "",
    serverUrl: typeof obj.serverUrl === "string" ? obj.serverUrl : "",
    ssoOrigin: typeof obj.ssoOrigin === "string" ? obj.ssoOrigin : "",
    deepLinkUrl: typeof obj.deepLinkUrl === "string" ? obj.deepLinkUrl : "",
    caCertificateUrl: typeof obj.caCertificateUrl === "string" ? obj.caCertificateUrl : "",
    adminConfig: adminRaw
      ? {
          enabled: adminRaw.enabled === true,
          apkDownloadUrl: typeof adminRaw.apkDownloadUrl === "string" ? adminRaw.apkDownloadUrl : "",
          version: typeof adminRaw.version === "string" ? adminRaw.version : "",
          updatedBy: typeof adminRaw.updatedBy === "string" ? adminRaw.updatedBy : "",
          updatedAt: typeof adminRaw.updatedAt === "string" ? adminRaw.updatedAt : "",
        }
      : null,
  };
}

export function formatApkBytes(sizeBytes) {
  if (typeof sizeBytes !== "number" || !Number.isFinite(sizeBytes) || sizeBytes <= 0) return "";
  if (sizeBytes < 1024 * 1024) return `${Math.max(1, Math.round(sizeBytes / 1024))} KB`;
  return `${(sizeBytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function mobileSigningLabel(signingMode) {
  if (signingMode === "organization_keystore") return "组织密钥正式签名";
  if (signingMode === "ad_hoc_ci") return "开源临时签名";
  return "";
}

export function buildMobileConnectUri(serverUrl, ssoOrigin = "") {
  const origin = normalizeHttpsOriginLike(serverUrl);
  if (!origin) return "";
  const sso = normalizeHttpsOriginLike(ssoOrigin);
  const query = new URLSearchParams({ server: origin });
  if (sso && sso !== origin) query.set("sso", sso);
  return `tugantry://connect?${query.toString()}`;
}

export function validMobileDownloadInput(raw) {
  const trimmed = String(raw || "").trim();
  if (!trimmed) return true;
  if (trimmed.length > 1024 || /[\s\u0000-\u001f\u007f]/.test(trimmed)) return false;
  if (trimmed.startsWith("/downloads/")) {
    return !trimmed.startsWith("//") && !trimmed.includes("\\") && !trimmed.includes("..") && !/[?#]/.test(trimmed) && trimmed.length > "/downloads/".length;
  }
  try {
    const parsed = new URL(trimmed);
    if (!parsed.host || parsed.username || parsed.password || parsed.hash) return false;
    if (parsed.protocol === "https:") return true;
    const host = parsed.hostname.toLowerCase();
    return parsed.protocol === "http:" && (host === "127.0.0.1" || host === "localhost");
  } catch {
    return false;
  }
}

function normalizeHttpsOriginLike(raw) {
  const trimmed = String(raw || "").trim();
  if (!trimmed) return "";
  try {
    const parsed = new URL(trimmed);
    if (parsed.protocol !== "https:" || !parsed.hostname) return "";
    const host = parsed.hostname.toLowerCase();
    const port = parsed.port && parsed.port !== "443" ? `:${parsed.port}` : "";
    return `https://${host}${port}`;
  } catch {
    return "";
  }
}
