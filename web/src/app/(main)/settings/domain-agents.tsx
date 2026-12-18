"use client";

import { useState } from "react";

import Link from "next/link";

import { Bot, Plus } from "lucide-react";

import { Button } from "@/components/ui/button";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import type { ChatAgent, ModelCatalog } from "@/lib/runtime-api";

import { AgentEditor } from "../chat/agent-editor";
import { AgentMCP } from "./agent-mcp";
import { AgentSkills } from "./agent-skills";
import { AgentTools } from "./agent-tools";
import { card, usePanel, useText } from "./common";

export function DomainAgents({ project }: { project: string }) {
  const { locale } = useLocale();
  const c = consoleCopy[locale].chat;
  const t = useText();
  const agents = usePanel<{ items: ChatAgent[] }>("/api/v1/projects/" + project + "/chat-agents");
  const catalog = usePanel<ModelCatalog>("/api/v1/llm/profiles");
  const profiles = catalog.data?.items.filter((p) => catalog.data?.usable?.includes(p.id) ?? true) ?? [];
  const [tools, showTools] = useState<ChatAgent>();
  const [mcp, showMCP] = useState<ChatAgent>();
  const [skills, showSkills] = useState<ChatAgent>();
  const [editing, edit] = useState<ChatAgent | null>();
  const items = agents.data?.items ?? [];
  return (
    <section className={card}>
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="mr-auto font-semibold">{t("领域 Agent", "Domain agents")}</h2>
        <Button size="sm" onClick={() => edit(null)} disabled={!agents.data}>
          <Plus />
          {c.newAgent}
        </Button>
      </div>
      <p className="text-muted-foreground text-xs">
        {c.agentInfo}{" "}
        <Link className="underline" href="/settings/?tab=roles">
          {t("配置全局 Agent", "Manage global agents")} →
        </Link>
      </p>
      {agents.status}
      {catalog.status}
      {agents.data && !items.length && (
        <p className="rounded-lg border border-dashed p-6 text-center text-muted-foreground">
          {t("此领域还没有自定义 Agent。", "This domain has no custom agents yet.")}
        </p>
      )}
      {items.map((agent) => (
        <div key={agent.key} className="flex flex-wrap items-center gap-2 border-t pt-3">
          <Bot className="size-4" />
          <div className="min-w-0 mr-auto">
            <strong>{agent.name}</strong> <span className="text-muted-foreground">@{agent.key}</span>
            <p className="text-muted-foreground text-xs">
              {c.defaultModel} ·{" "}
              {agent.llm_profile_id
                ? (profiles.find((p) => p.id === agent.llm_profile_id)?.name ?? "#" + agent.llm_profile_id)
                : c.modelDefaultOption}
            </p>
          </div>
          <Button
            size="sm"
            variant="outline"
            aria-label={agent.name + t(" 配置工具", " Configure tools")}
            onClick={() => showTools(agent)}
          >
            {t("配置工具", "Configure tools")}
          </Button>
          <Button
            size="sm"
            variant="outline"
            aria-label={agent.name + t(" MCP 服务", " MCP services")}
            onClick={() => showMCP(agent)}
          >
            {t("MCP 服务", "MCP services")}
          </Button>
          <Button
            size="sm"
            variant="outline"
            aria-label={agent.name + t(" 技能", " Skills")}
            onClick={() => showSkills(agent)}
          >
            {t("技能", "Skills")}
          </Button>
          <Button size="sm" variant="outline" onClick={() => edit(agent)}>
            {c.editAgent}
          </Button>
          <Button size="sm" asChild>
            <Link href={"/chat/?project=" + project + "&agent=" + encodeURIComponent(agent.key)}>
              {t("去对话", "Go to chat")}
            </Link>
          </Button>
        </div>
      ))}
      {tools && <AgentTools project={project} agent={tools} onClose={() => showTools(undefined)} />}
      {mcp && (
        <AgentMCP
          path={"/api/v1/projects/" + project + "/chat-agents/" + encodeURIComponent(mcp.key) + "/mcp"}
          title={mcp.name}
          onClose={() => showMCP(undefined)}
        />
      )}
      {skills && (
        <AgentSkills
          path={"/api/v1/projects/" + project + "/chat-agents/" + encodeURIComponent(skills.key) + "/skills"}
          title={skills.name}
          onClose={() => showSkills(undefined)}
        />
      )}
      {editing !== undefined && (
        <AgentEditor
          project={project}
          agent={editing}
          profiles={profiles}
          onClose={() => edit(undefined)}
          onChange={(saved) => {
            const rest = items.filter((a) => a.key !== editing?.key);
            agents.replace({ items: saved ? [...rest, saved].sort((a, b) => a.name.localeCompare(b.name)) : rest });
            edit(undefined);
          }}
        />
      )}
    </section>
  );
}
