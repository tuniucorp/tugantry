export const defaultSessionProbeIntervalMs = 30_000;
export const minimumSessionProbeDelayMs = 1_000;

export function sessionProbeDelay(expiresAt, now = Date.now()) {
  const expiry = Date.parse(expiresAt || "");
  if (!Number.isFinite(expiry)) return defaultSessionProbeIntervalMs;
  return Math.max(
    minimumSessionProbeDelayMs,
    Math.min(defaultSessionProbeIntervalMs, expiry - now + 250),
  );
}

export function isTuGantryAPIRequest(input, origin) {
  try {
    const value = typeof input === "string" || input instanceof URL ? input : input.url;
    const url = new URL(value, origin);
    return url.origin === origin && url.pathname.startsWith("/api/v1/");
  } catch {
    return false;
  }
}

export function authenticationRedirectPath(error) {
  if (error === "reauth_required") return "/api/v1/auth/reauth";
  if (error === "unauthenticated") return "/api/v1/auth/login";
  return "";
}
