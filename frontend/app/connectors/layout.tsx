import type { ReactNode } from "react";

export const dynamic = "force-dynamic";
export const revalidate = 0;

export default function ConnectorLayout({ children }: { children: ReactNode }) {
  return children;
}
