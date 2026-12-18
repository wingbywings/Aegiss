import { type ReactNode, Suspense } from "react";

import { ConsoleShell } from "@/components/console/console-shell";

export default function MainConsoleLayout({ children }: { children: ReactNode }) {
  return (
    <Suspense fallback={<div className="p-6 text-sm text-muted-foreground">Loading…</div>}>
      <ConsoleShell>{children}</ConsoleShell>
    </Suspense>
  );
}
