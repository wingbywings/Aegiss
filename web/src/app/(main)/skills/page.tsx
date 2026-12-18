"use client";

import { useSearchParams } from "next/navigation";

import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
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
      <h1 className="text-xl font-semibold">{copy.navSkills}</h1>
      <Tabs activationMode="manual" value={tab} onValueChange={changeTab} className="gap-4">
        <TabsList aria-label={copy.navSkills}>
          <TabsTrigger value="skills">{copy.skills.title}</TabsTrigger>
          <TabsTrigger value="mcp">{copy.mcpServices}</TabsTrigger>
        </TabsList>
        <TabsContent value="skills" className="min-w-0">
          <SkillCatalog />
        </TabsContent>
        <TabsContent value="mcp" className="min-w-0">
          <AgentServices />
        </TabsContent>
      </Tabs>
    </div>
  );
}
