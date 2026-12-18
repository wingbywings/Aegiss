"use client";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { DomainKnowledge, MemoryGuideLink } from "@/components/console/domain-knowledge";

export default function KnowledgePage() {
  const { projectId } = useConsoleContext();
  if (!projectId) {
    return (
      <div className="space-y-4">
        <MemoryGuideLink project={projectId} />
        <EmptyDomain />
      </div>
    );
  }
  return <DomainKnowledge project={projectId} />;
}
