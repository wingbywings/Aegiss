"use client";

import { Library } from "lucide-react";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { ArtifactLibrary } from "@/components/console/domain-library";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";

export default function ArtifactsPage() {
  const { projectId } = useConsoleContext();
  const { locale } = useLocale();
  if (!projectId) return <EmptyDomain />;
  return (
    <div className="space-y-4">
      <h1 className="flex items-center gap-2 text-xl font-semibold">
        <Library className="size-5" />
        {consoleCopy[locale].navArtifacts}
      </h1>
      <ArtifactLibrary project={projectId} />
    </div>
  );
}
