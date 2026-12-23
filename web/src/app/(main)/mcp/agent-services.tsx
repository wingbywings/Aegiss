"use client";

import { useEffect } from "react";

import { Cable, RefreshCw } from "lucide-react";

import { EmptyState, ListPager, ModuleCard, moduleInsetClass, usePagedItems } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { type MCPServer, mcpPath } from "@/lib/runtime-api";

import { usePanel, useText } from "../settings/common";
import { Services } from "./services";

type AgentCall = {
  id: number;
  tool: string;
  role: string;
  status: string;
  project_id?: number;
  exploration_id?: number;
  conversation_id?: number;
  created_at: string;
};

export function AgentServices() {
  const t = useText();
  const servers = usePanel<{ items: MCPServer[] }>(mcpPath());
  const pending = servers.data?.items.some((s) => s.discovery === "pending");
  const { refresh, at } = servers;
  useEffect(() => {
    if (!pending || !at) return;
    const timer = window.setTimeout(refresh, 1500);
    return () => window.clearTimeout(timer);
  }, [pending, at, refresh]);
  const calls = usePanel<{ items: AgentCall[] }>("/api/v1/mcp-calls");
  const items = calls.data?.items ?? [];
  const paged = usePagedItems(items, calls.at);
  return (
    <div className="space-y-4">
      {servers.status}
      {servers.data && <Services servers={servers.data.items} refresh={servers.refresh} />}
      <ModuleCard
        tone="slate"
        title={t("Agent 调用记录", "Agent calls")}
        actions={
          <Button size="sm" variant="outline" onClick={calls.refresh}>
            <RefreshCw />
            {t("刷新", "Refresh")}
          </Button>
        }
      >
        {calls.status}
        {calls.data && !items.length && (
          <EmptyState icon={Cable}>{t("暂无调用记录。", "No agent calls yet.")}</EmptyState>
        )}
        {!!items.length && (
          <>
            <ul className={moduleInsetClass}>
              {paged.items.map((c) => (
                <li
                  key={c.id}
                  className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-background/70 px-3 py-2 text-xs last:border-0 dark:border-white/10"
                >
                  <time className="font-mono text-muted-foreground" dateTime={c.created_at}>
                    {new Date(c.created_at).toLocaleString()}
                  </time>
                  {c.project_id ? (
                    <span className="text-muted-foreground">
                      {t("领域", "Domain")} #{c.project_id}
                    </span>
                  ) : null}
                  <span className="text-muted-foreground">
                    {c.exploration_id ? t("任务", "Task") : t("对话", "Chat")} #{c.exploration_id ?? c.conversation_id}
                  </span>
                  <span>@{c.role}</span>
                  <span className="wrap-anywhere font-mono font-medium">{c.tool}</span>
                  <Badge variant="outline">{c.status}</Badge>
                </li>
              ))}
            </ul>
            <ListPager page={paged.page} pages={paged.pages} total={paged.total} onPage={paged.setPage} />
          </>
        )}
      </ModuleCard>
    </div>
  );
}
