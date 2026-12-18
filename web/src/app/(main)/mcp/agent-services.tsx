"use client";

import { useEffect } from "react";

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
  return (
    <div className="space-y-4">
      {servers.status}
      {servers.data && <Services servers={servers.data.items} refresh={servers.refresh} />}
      <details className="rounded-xl border p-3 text-xs">
        <summary className="cursor-pointer">{t("Agent 调用记录", "Agent calls")}</summary>
        <Button size="sm" variant="ghost" onClick={calls.refresh}>
          {t("刷新", "Refresh")}
        </Button>
        {calls.status}
        {calls.data?.items.length === 0 && (
          <p className="text-muted-foreground">{t("暂无调用记录。", "No agent calls yet.")}</p>
        )}
        {calls.data?.items.map((c) => (
          <div key={c.id} className="break-all border-t py-2">
            {new Date(c.created_at).toLocaleString()} ·{" "}
            {c.project_id ? `${t("领域", "Domain")} #${c.project_id} · ` : ""}
            {c.exploration_id ? t("任务", "Task") : t("对话", "Chat")} #{c.exploration_id ?? c.conversation_id} ·{" "}
            {c.role} · {c.tool} · {c.status}
          </div>
        ))}
      </details>
    </div>
  );
}
