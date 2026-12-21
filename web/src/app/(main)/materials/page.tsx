"use client";

import { FolderOpen } from "lucide-react";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { ModuleCard } from "@/components/console/detail-layout";
import { WorkspaceFileExplorer } from "@/components/console/workspace-file-explorer";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";

export default function MaterialsPage() {
  const { projectId } = useConsoleContext();
  const { locale } = useLocale();
  if (!projectId) return <EmptyDomain />;
  return (
    <div className="space-y-4">
      <h1 className="flex items-center gap-2 font-semibold text-xl">
        <FolderOpen className="size-5" />
        {consoleCopy[locale].navMaterials}
      </h1>
      <ModuleCard tone="sky" title={consoleCopy[locale].navMaterials}>
        <WorkspaceFileExplorer key={projectId} project={projectId} mode="project" targetId={Number(projectId)} />
      </ModuleCard>
    </div>
  );
}
