export interface BrandConfig {
  name: string;
  eyebrow: string;
  tagline: string;
  description: string;
  logoSrc: string;
  assistantLabel: string;
}

export function resolveBrandConfig(): BrandConfig;
export const BRAND: BrandConfig;
export const APP_BRAND_NAME: string;
export const APP_BRAND_EYEBROW: string;
export const APP_BRAND_TAGLINE: string;
export const APP_BRAND_DESCRIPTION: string;
export const APP_BRAND_LOGO: string;
export const APP_ASSISTANT_LABEL: string;
