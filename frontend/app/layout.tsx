import type { Metadata, Viewport } from "next";
import { BrandProvider } from "./brand-provider";
import { resolveBrandConfig } from "./brand.mjs";
import "./globals.css";
import "katex/dist/katex.min.css";
import "./markdown.css";

export const dynamic = "force-dynamic";
export const revalidate = 0;

export function generateMetadata(): Metadata {
  const brand = resolveBrandConfig();
  return {
    title: brand.name,
    description: brand.description,
    applicationName: brand.name,
  };
}

export const viewport: Viewport = {
  width: "device-width",
  initialScale: 1,
  viewportFit: "cover",
  themeColor: "#ffffff",
  colorScheme: "light",
};

export default function RootLayout({ children }: Readonly<{ children: React.ReactNode }>) {
  const brand = resolveBrandConfig();
  return (
    <html lang="zh-CN">
      <body>
        <BrandProvider brand={brand}>{children}</BrandProvider>
      </body>
    </html>
  );
}
