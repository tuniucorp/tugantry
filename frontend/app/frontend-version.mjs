const versionPattern = /^(development|[0-9a-f]{40})$/;

/**
 * @param {string} currentVersion
 * @param {string | undefined} serverVersion
 * @returns {boolean}
 */
export function shouldReloadForFrontendVersion(currentVersion, serverVersion) {
  if (!versionPattern.test(currentVersion) || !versionPattern.test(serverVersion || "")) return false;
  if (currentVersion === "development" || serverVersion === "development") return false;
  return currentVersion !== serverVersion;
}
