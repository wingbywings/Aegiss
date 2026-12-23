"use client";

import { useSearchParams } from "next/navigation";

import { Cable, FileCode2, Sparkles } from "lucide-react";

import { PageHeader, TabRow } from "@/components/console/detail-layout";
import { TabsContent } from "@/components/ui/tabs";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import { canLeaveSettings } from "@/lib/settings-navigation";

import { AgentServices } from "../mcp/agent-services";
import { SkillCatalog } from "./skill-catalog";

export default function SkillsPage() {
  const { locale } = useLocale();
  const copy = consoleCopy[locale];
  const tab = useSearchParams().get("tab") === "mcp" ? "mcp" : "skills";

  function changeTab(next: string) {
    if (!canLeaveSettings()) return;
    const url = new URL(location.href);
    if (next === "skills") url.searchParams.delete("tab");
    else url.searchParams.set("tab", next);
    history.pushState(null, "", url);
  }

  return (
    <div className="space-y-4">
      <PageHeader icon={Sparkles} title={copy.navSkills} />
      <TabRow
        label={copy.navSkills}
        value={tab}
        onChange={changeTab}
        items={[
          { id: "skills", label: copy.skills.title, icon: FileCode2 },
          { id: "mcp", label: copy.mcpServices, icon: Cable },
        ]}
      >
        <TabsContent value="skills" className="min-w-0">
          <SkillCatalog />
        </TabsContent>
        <TabsContent value="mcp" className="min-w-0">
          <AgentServices />
        </TabsContent>
      </TabRow>
    </div>
  );
}
