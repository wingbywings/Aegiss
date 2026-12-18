import type { ReactNode } from "react";

import type { Metadata } from "next";

import { fontVars } from "@/lib/fonts/registry";
import { LocaleProvider } from "@/lib/locale";

import "./globals.css";

export const metadata: Metadata = {
  title: "Aegiss",
  manifest: "/aegiss.webmanifest",
  icons: { icon: "/aegiss-icon-192.png", apple: "/aegiss-icon-192.png" },
  description: "Self-hosted ReAct workbench",
};

export default function StandaloneLayout({ children }: { children: ReactNode }) {
  return (
    <html lang="zh-CN" className={fontVars}>
      <body className="min-h-screen antialiased">
        <LocaleProvider>{children}</LocaleProvider>
      </body>
    </html>
  );
}
