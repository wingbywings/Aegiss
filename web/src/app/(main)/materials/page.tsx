"use client";

import { FolderOpen } from "lucide-react";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { WorkspaceFileExplorer } from "@/components/console/workspace-file-explorer";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";

export default function MaterialsPage() {
  const { projectId } = useConsoleContext();
  const { locale } = useLocale();
  if (!projectId) return <EmptyDomain />;
  return (
    <div className="space-y-4">
      <h1 className="flex items-center gap-2 text-xl font-semibold">
        <FolderOpen className="size-5" />
        {consoleCopy[locale].navMaterials}
      </h1>
      <WorkspaceFileExplorer key={projectId} project={projectId} mode="project" targetId={Number(projectId)} />
    </div>
  );
}
