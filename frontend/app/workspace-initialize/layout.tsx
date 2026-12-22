import type { Metadata } from "next";
import { resolveBrandConfig } from "../brand.mjs";

export const dynamic = "force-dynamic";
export const revalidate = 0;

export function generateMetadata(): Metadata {
  const brand = resolveBrandConfig();
  return {
    title: `工作空间初始化 · ${brand.name}`,
    robots: { index: false, follow: false },
  };
}

export default function WorkspaceInitializeLayout({ children }: { children: React.ReactNode }) {
  return children;
}
