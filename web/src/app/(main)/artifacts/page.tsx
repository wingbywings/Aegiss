"use client";

import { Library } from "lucide-react";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { ModuleCard } from "@/components/console/detail-layout";
import { ArtifactLibrary } from "@/components/console/domain-library";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";

export default function ArtifactsPage() {
  const { projectId } = useConsoleContext();
  const { locale } = useLocale();
  if (!projectId) return <EmptyDomain />;
  return (
    <div className="space-y-4">
      <h1 className="flex items-center gap-2 font-semibold text-xl">
        <Library className="size-5" />
        {consoleCopy[locale].navArtifacts}
      </h1>
      <ModuleCard
        tone="violet"
        title={consoleCopy[locale].navArtifacts}
        description={
          locale === "zh"
            ? "从领域资料或任务文件中选择文件发布。只有已发布的版本可供 Agent 检索。"
            : "Publish files from domain materials or a task. Agents can search published versions only."
        }
      >
        <ArtifactLibrary project={projectId} />
      </ModuleCard>
    </div>
  );
}
