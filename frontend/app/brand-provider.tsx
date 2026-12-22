"use client";

import { createContext, useContext, type ReactNode } from "react";
import { BRAND, type BrandConfig } from "./brand.mjs";

const BrandContext = createContext<BrandConfig>(BRAND);

/**
 * Provides runtime-resolved brand configuration from Server Components to all Client Components.
 */
export function BrandProvider({ brand, children }: { brand: BrandConfig; children: ReactNode }) {
  return <BrandContext.Provider value={brand}>{children}</BrandContext.Provider>;
}

/**
 * Returns the active brand configuration for the current SSR/client tree.
 */
export function useBrand(): BrandConfig {
  return useContext(BrandContext);
}
