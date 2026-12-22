const BRAND_GLOBAL_KEY = "__TUGANTRY_BRAND__";

function readEnv(key, fallback) {
  const value = typeof process !== "undefined" && process.env ? process.env[key] : "";
  const trimmed = typeof value === "string" ? value.trim() : "";
  return trimmed || fallback;
}

function readString(value, fallback) {
  return typeof value === "string" && value.trim() ? value.trim() : fallback;
}

export function resolveBrandConfig() {
  const injected = typeof globalThis !== "undefined" ? globalThis[BRAND_GLOBAL_KEY] : null;
  if (injected && typeof injected === "object" && typeof injected.name === "string" && injected.name.trim()) {
    const name = injected.name.trim();
    const eyebrow = readString(injected.eyebrow, name.toUpperCase());
    const tagline = readString(injected.tagline, "企业级 AI 智能体工作台");
    const description = readString(injected.description, `${name} - ${tagline}`);
    const logoSrc = readString(injected.logoSrc, "/brand-logo.png");
    const assistantLabel = readString(injected.assistantLabel, "Agent");
    return { name, eyebrow, tagline, description, logoSrc, assistantLabel };
  }
  const name = readEnv("APP_BRAND_NAME", readEnv("NEXT_PUBLIC_APP_BRAND_NAME", "TuGantry"));
  const eyebrow = readEnv("APP_BRAND_EYEBROW", readEnv("NEXT_PUBLIC_APP_BRAND_EYEBROW", name.toUpperCase()));
  const tagline = readEnv("APP_BRAND_TAGLINE", readEnv("NEXT_PUBLIC_APP_BRAND_TAGLINE", "企业级 AI 智能体工作台"));
  const description = readEnv("APP_BRAND_DESCRIPTION", readEnv("NEXT_PUBLIC_APP_BRAND_DESCRIPTION", `${name} - ${tagline}`));
  const logoSrc = readEnv("APP_BRAND_LOGO", readEnv("NEXT_PUBLIC_APP_BRAND_LOGO", "/brand-logo.png"));
  const assistantLabel = readEnv("APP_ASSISTANT_LABEL", readEnv("NEXT_PUBLIC_APP_ASSISTANT_LABEL", "Agent"));
  return { name, eyebrow, tagline, description, logoSrc, assistantLabel };
}

export const BRAND = resolveBrandConfig();
export const APP_BRAND_NAME = BRAND.name;
export const APP_BRAND_EYEBROW = BRAND.eyebrow;
export const APP_BRAND_TAGLINE = BRAND.tagline;
export const APP_BRAND_DESCRIPTION = BRAND.description;
export const APP_BRAND_LOGO = BRAND.logoSrc;
export const APP_ASSISTANT_LABEL = BRAND.assistantLabel;
