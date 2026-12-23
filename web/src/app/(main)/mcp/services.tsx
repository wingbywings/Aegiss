"use client";
import { useState } from "react";

import { Cable, ChevronRight, Pencil, Plus, Radar, Trash2 } from "lucide-react";

import { useConsoleContext } from "@/components/console/console-shell";
import { EmptyState, ModuleCard } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  deleteMCPServer,
  discoverMCPServer,
  type MCPServer,
  mcpPath,
  RuntimeAPIError,
  runtimeMutate,
} from "@/lib/runtime-api";

import { useText } from "../settings/common";
import { MCPDialog } from "./editor";

export function Services({ servers, refresh }: { servers: MCPServer[]; refresh: () => void }) {
  const t = useText();
  const { projects } = useConsoleContext();
  const [editor, edit] = useState<MCPServer | null>();
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  const [notice, report] = useState("");
  async function change(action: () => Promise<unknown>, success: string) {
    wait(true);
    fail("");
    report("");
    try {
      await action();
      report(success);
      refresh();
    } catch (e) {
      if (e instanceof RuntimeAPIError && e.code === "discovery_failed") {
        fail(
          t(
            "连接失败，请检查服务地址、凭据或本地运行环境。",
            "Discovery failed. Check the URL, credentials or local runtime.",
          ),
        );
      } else if (e instanceof RuntimeAPIError && e.status === 409) {
        fail(t("配置已更新。请刷新后重试。", "Name conflict or changed settings. Refresh and retry."));
      } else fail(t("操作失败，请刷新后重试。", "Request failed. Refresh and retry."));
    } finally {
      wait(false);
    }
  }
  const [discovery, found] = useState<{ id: number; count: number }>();
  return (
    <ModuleCard
      tone="sky"
      title={
        <>
          {t("全局 MCP 服务", "Global MCP services")} ({servers.length})
        </>
      }
      description={
        <>
          {t("启用后自动探测工具，不自动授权。请在", "Enabled services discover tools automatically. Use ")}
          <a className="underline" href="/settings/?tab=roles">
            {t("「模型与角色」", "Models & roles")}
          </a>
          {t("中为每个角色选择 MCP 服务。", " for each role.")}
        </>
      }
      actions={
        <Button size="sm" disabled={busy} onClick={() => edit(null)}>
          <Plus />
          {t("新建 MCP 服务", "New MCP service")}
        </Button>
      }
    >
      {editor !== undefined && (
        <MCPDialog
          server={editor ?? undefined}
          close={() => edit(undefined)}
          saved={() => {
            edit(undefined);
            report(t("已保存。", "Saved."));
            fail("");
            refresh();
          }}
        />
      )}
      {error && (
        <p role="alert" className="text-destructive text-sm">
          {error}
        </p>
      )}
      {notice && (
        <p role="status" className="text-muted-foreground text-sm">
          {notice}
        </p>
      )}
      {!servers.length && <EmptyState icon={Cable}>{t("暂无 MCP 服务。", "No MCP services yet.")}</EmptyState>}
      {servers.map((s) => {
        const enabled = s.enabled;
        const tools = s.tools ?? [];
        const discovered = discovery?.id === s.id;
        const status = enabled ? t("已启用", "Enabled") : t("已停用", "Disabled");
        return (
          <article
            key={s.id}
            className="space-y-2 rounded-lg border border-background/70 bg-background/75 p-3 shadow-xs dark:border-white/10 dark:bg-background/40"
          >
            <div className="flex flex-wrap items-center gap-2">
              <strong className="break-all">{s.name}</strong>
              <Badge variant="outline">{s.transport === "http" ? "HTTP" : s.transport}</Badge>
              <Badge variant={s.enabled ? "default" : "outline"}>{status}</Badge>
              <div className="ml-auto flex flex-wrap items-center gap-1.5">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={busy || !s.enabled}
                  onClick={() =>
                    void change(
                      async () => {
                        const result = await discoverMCPServer(s.id);
                        found({ id: s.id, count: result.tools.length });
                      },
                      t("已刷新工具清单。", "Tool catalog refreshed."),
                    )
                  }
                >
                  <Radar />
                  {t("探测工具", "Discover tools")}
                </Button>
                <Button size="sm" variant="outline" disabled={busy} onClick={() => edit(s)}>
                  <Pencil />
                  {t("编辑", "Edit")}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={busy}
                  onClick={() => {
                    void change(
                      () => runtimeMutate(mcpPath(s.id), { enabled: !enabled }, "PATCH"),
                      t("全局开关已更新。", "Global status updated."),
                    );
                  }}
                >
                  {enabled ? t("停用", "Disable") : t("启用", "Enable")}
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  className="text-destructive"
                  disabled={busy}
                  onClick={() => {
                    if (
                      confirm(
                        s.name +
                          " · " +
                          t(
                            "删除此服务并解除所有 Agent 绑定？",
                            "Delete this service and revoke access for all agents?",
                          ),
                      )
                    )
                      void change(() => deleteMCPServer(s.id), t("已移除。", "Removed."));
                  }}
                >
                  <Trash2 />
                  {t("删除", "Delete")}
                </Button>
              </div>
            </div>
            <p className="wrap-break-word text-muted-foreground text-xs">
              {s.project_ids?.length
                ? s.project_ids.map((id) => projects.find((p) => Number(p.id) === id)?.name ?? "#" + id).join(" · ")
                : t("所有领域及全局对话", "All domains and global chats")}
              {s.save_snapshots && t(" · 自动保存文本快照", " · Automatic text snapshots")}
            </p>
            {enabled && s.discovery && (
              <p className="text-muted-foreground text-xs" role="status">
                {
                  {
                    pending: t("正在自动探测工具…", "Discovering tools…"),
                    failed: t(
                      "自动探测失败，请检查配置后手动重试。",
                      "Discovery failed. Check the configuration and retry.",
                    ),
                    empty: t("服务未返回工具。", "No tools returned."),
                    ready: t("工具清单已更新。", "Tool catalog updated."),
                  }[s.discovery]
                }
              </p>
            )}
            {s.url && <p className="break-all text-muted-foreground text-xs">{s.url}</p>}
            {(tools.length > 0 || discovered) && (
              <details className="group text-xs" open={discovered}>
                <summary className="flex cursor-pointer list-none items-center gap-1.5 text-muted-foreground [&::-webkit-details-marker]:hidden">
                  <ChevronRight className="size-3.5 shrink-0 transition-transform group-open:rotate-90" />
                  {t("工具清单", "Tools")} ({tools.length})
                </summary>
                <div className="mt-2 flex flex-wrap gap-1 pl-5">
                  {tools.map((tool) => (
                    <Badge variant="secondary" key={tool.name} title={tool.description}>
                      {tool.name}
                    </Badge>
                  ))}
                </div>
                {discovered && !discovery.count && t("连接成功，未返回工具。", "Connected. No tools returned.")}
              </details>
            )}
          </article>
        );
      })}
    </ModuleCard>
  );
}
