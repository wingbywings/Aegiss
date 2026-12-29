"use client";

import { type FormEvent, useState } from "react";

import Link from "next/link";

import { KeyRound, RefreshCw, ScrollText, Trash2 } from "lucide-react";

import { useConsoleContext } from "@/components/console/console-shell";
import {
  EmptyState,
  ListPager,
  ModuleCard,
  ModuleRow,
  TabRow,
  usePagedItems,
} from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { TabsContent } from "@/components/ui/tabs";
import { type APIToken, createAPIToken, deleteAPIToken, type MCPAuditEntry, revokeAPIToken } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";
import { outboundMCP } from "@/lib/settings-sections";
import { cn } from "@/lib/utils";

import { usePanel, useText } from "./common";
import { selectClass } from "./credential-panel";
import { settingsGroups } from "./settings-copy";
import { settingsPageIcon } from "./settings-icons";
import { InstanceSettings } from "./settings-panel";

export function OutboundMCP({ tab, focus, onChange }: { tab: string; focus: string; onChange: (id: string) => void }) {
  const t = useText();
  return (
    <TabRow
      variant="sub"
      label={t(outboundMCP.name[0], outboundMCP.name[1])}
      value={tab}
      onChange={onChange}
      items={outboundMCP.pages.map(([id, zh, en]) => ({ id, label: t(zh, en), icon: settingsPageIcon(id) }))}
    >
      <TabsContent value="mcp-config">
        <InstanceSettings key={focus} groups={settingsGroups["mcp-config"]} focus={focus} />
      </TabsContent>
      <TabsContent value="api-tokens">
        <APITokens />
      </TabsContent>
      <TabsContent value="mcp-audit">
        <MCPAuditLog />
      </TabsContent>
    </TabRow>
  );
}

function APITokens() {
  const { projects, projectId: activeProjectId } = useConsoleContext();
  const t = useText();
  const { data, status, refresh } = usePanel<{ items: APIToken[] }>("/api/v1/tokens");
  const [name, setName] = useState("");
  const [projectId, setProjectId] = useState("");
  const [scope, setScope] = useState("read");
  const [secret, showSecret] = useState("");
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  useDraftGuard(!!name.trim(), true);

  async function change(action: () => Promise<unknown>) {
    if (busy) return;
    wait(true);
    fail("");
    try {
      await action();
      refresh();
    } catch {
      fail(t("操作失败，请刷新后重试。", "Request failed. Refresh and retry."));
    } finally {
      wait(false);
    }
  }

  function issue(e: FormEvent) {
    e.preventDefault();
    if (!name.trim()) return;
    void change(async () => {
      const result = await createAPIToken({
        project_id: projectId ? Number(projectId) : null,
        name: name.trim(),
        scopes: scope.split(","),
      });
      showSecret(result.plaintext);
      setName("");
    });
  }

  function remove(token: APIToken) {
    if (
      !confirm(
        `${token.name} · ${t("删除令牌会同时删除关联的审计日志。如需保留记录，请改用吊销。确定删除？", "Deleting this token also deletes its audit log. Revoke it to retain the log. Delete anyway?")}`,
      )
    )
      return;
    void change(() => deleteAPIToken(token.id));
  }
  return (
    <ModuleCard
      tone="sky"
      title={t("API 令牌", "API tokens")}
      description={t(
        "令牌只能访问已允许外部 MCP 访问的领域。可在「领域管理 → 领域信息」中开启，并在此限制每个令牌的范围和操作权限。",
        "Enable external MCP access in Domain management → Domain profile. Each token can further restrict domains and actions.",
      )}
      actions={
        <Button size="sm" variant="outline" disabled={busy} onClick={refresh}>
          <RefreshCw />
          {t("刷新", "Refresh")}
        </Button>
      }
    >
      <div className="space-y-1.5 rounded-lg border bg-muted/40 p-3 text-muted-foreground text-xs">
        <p className="font-medium text-foreground">{t("两类对外接入令牌分工", "Two external access token types")}</p>
        <p>
          {t(
            "• 控制类 API 令牌（aegiss_mcp_...）：在此签发，用于外部客户端读取资料、创建或控制任务，需开启对应领域的「允许外部 MCP 客户端访问」。",
            "• Control-plane API tokens (aegiss_mcp_...): issued here to read domain resources, create, or control tasks; requires enabling external MCP access on the target domain.",
          )}
        </p>
        <p>
          {t(
            "• 事件源令牌（ext_...）：在「领域管理 → 领域信息 → 事件扩展」签发，同一个令牌同时支持 MCP（仅暴露 emit_event 单工具）与 HTTP 投递，无需开放整个领域的 MCP 访问权限。",
            "• Event extension tokens (ext_...): issued in Domain profile → Event extensions. One token works on both MCP (emit_event only) and HTTP without opening full-domain MCP access.",
          )}{" "}
          <Link
            className="text-primary underline"
            href={activeProjectId ? `/settings/?tab=domains&project=${activeProjectId}` : "/settings/?tab=domains"}
          >
            {t("前往事件扩展", "Go to event extensions")}
          </Link>
        </p>
      </div>
      <form onSubmit={issue} className="grid items-end gap-3 sm:grid-cols-2 xl:grid-cols-[1fr_1fr_1fr_auto]">
        <label htmlFor="token-name" className="grid min-w-0 gap-1.5">
          {t("令牌名称", "Token name")}
          <Input
            id="token-name"
            className="h-9"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t("例如，报表客户端", "e.g. Reporting client")}
            disabled={busy}
            required
          />
        </label>
        <label htmlFor="token-scope" className="grid min-w-0 gap-1.5">
          {t("令牌范围", "Token scope")}
          <select
            id="token-scope"
            className={selectClass}
            value={projectId}
            onChange={(e) => setProjectId(e.target.value)}
            disabled={busy}
          >
            <option value="">{t("全部领域", "All domains")}</option>
            {projects.map((p) => (
              <option value={p.id} key={p.id}>
                {p.name}
                {!p.mcp_visible && t("（对外 MCP 已关闭）", " (external MCP off)")}
              </option>
            ))}
          </select>
        </label>
        <label htmlFor="token-access" className="grid min-w-0 gap-1.5">
          {t("访问权限", "Access")}
          <select
            id="token-access"
            className={selectClass}
            value={scope}
            onChange={(e) => setScope(e.target.value)}
            disabled={busy}
          >
            <option value="read">{t("只读", "Read only")}</option>
            <option value="read,run_create">{t("读取和创建运行", "Read and create runs")}</option>
            <option value="read,run_control">{t("读取和控制运行", "Read and control runs")}</option>
            <option value="read,run_create,run_control">
              {t("读取、创建和控制运行", "Read, create and control runs")}
            </option>
            <option value="read,write">{t("全部读写权限", "Full read and write access")}</option>
          </select>
        </label>
        <Button type="submit" size="lg" disabled={busy || !name.trim()}>
          <KeyRound />
          {t("签发令牌", "Issue token")}
        </Button>
      </form>
      {secret && (
        <div
          role="status"
          className="space-y-2 rounded-lg border border-amber-500/50 bg-amber-500/10 p-3 text-sm dark:border-amber-400/40 dark:bg-amber-500/15"
        >
          <div className="flex items-center justify-between gap-2">
            <p>{t("令牌仅显示一次，请立即保存。", "This token is shown only once. Save it now.")}</p>
            <Button variant="outline" size="sm" onClick={() => showSecret("")}>
              {t("隐藏", "Hide")}
            </Button>
          </div>
          <code className="block select-all break-all">{secret}</code>
        </div>
      )}
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
      {status}
      {data && !data.items.length && (
        <EmptyState icon={KeyRound}>{t("暂无 API 令牌。", "No API tokens yet.")}</EmptyState>
      )}
      {data?.items.map((token) => (
        <ModuleRow key={token.id} className="flex flex-wrap items-center gap-3">
          <div className="mr-auto min-w-0 space-y-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <strong>{token.name}</strong>
              {token.token_prefix && <code className="text-muted-foreground text-xs">{token.token_prefix}…</code>}
              <Badge variant="outline">
                {token.project_id
                  ? (projects.find((p) => Number(p.id) === token.project_id)?.name ?? `#${token.project_id}`)
                  : t("全部领域", "All domains")}
              </Badge>
              {token.revoked_at && <Badge variant="destructive">{t("已吊销", "Revoked")}</Badge>}
            </div>
            <div className="flex flex-wrap gap-1">
              {token.scopes.map((s) => (
                <Badge key={s} variant="secondary">
                  {s}
                </Badge>
              ))}
            </div>
          </div>
          {!token.revoked_at && (
            <Button
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => void change(() => revokeAPIToken(token.id))}
            >
              {t("吊销", "Revoke")}
            </Button>
          )}
          <Button
            size="sm"
            variant="ghost"
            className="text-destructive"
            disabled={busy}
            aria-label={t("删除令牌 ", "Delete token ") + token.name}
            onClick={() => remove(token)}
          >
            <Trash2 />
            {t("删除", "Delete")}
          </Button>
        </ModuleRow>
      ))}
    </ModuleCard>
  );
}

function MCPAuditLog() {
  const t = useText();
  const { projects } = useConsoleContext();
  const [filter, select] = useState("");
  const { data, status, refresh, at } = usePanel<{ items: MCPAuditEntry[] }>(
    `/api/v1/mcp/audit${filter ? `?project_id=${filter}` : ""}`,
  );
  const items = data?.items ?? [];
  const paged = usePagedItems(items, `${filter}-${at}`);
  return (
    <ModuleCard
      tone="slate"
      title={t("MCP 审计日志", "MCP audit log")}
      description={t(
        "显示外部客户端使用 API 令牌调用 MCP 工具的最近 100 条记录。选择「全部领域」可查看未关联领域的调用。",
        "The latest 100 MCP tool calls made with API tokens. Select All domains to include calls without a domain.",
      )}
      actions={
        <>
          <select
            aria-label={t("筛选领域", "Filter by domain")}
            value={filter}
            onChange={(e) => select(e.target.value)}
            className={cn(selectClass, "max-w-full sm:w-52")}
          >
            <option value="">{t("全部领域", "All domains")}</option>
            {projects.map((p) => (
              <option value={p.id} key={p.id}>
                {p.name}
              </option>
            ))}
          </select>
          <Button size="sm" variant="outline" onClick={refresh}>
            <RefreshCw />
            {t("刷新", "Refresh")}
          </Button>
        </>
      }
    >
      {status}
      {data && !items.length && (
        <EmptyState icon={ScrollText}>{t("暂无审计记录。", "No audit entries yet.")}</EmptyState>
      )}
      <div className="space-y-2">
        {paged.items.map((a) => (
          <ModuleRow key={a.id} className="space-y-1 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant={a.ok ? "secondary" : "destructive"}>{a.ok ? t("成功", "OK") : t("失败", "Error")}</Badge>
              <strong className="font-mono">{a.tool}</strong>
              {a.token_name && <Badge variant="outline">{a.token_name}</Badge>}
              {a.project_id && (
                <span>{projects.find((p) => Number(p.id) === a.project_id)?.name ?? `#${a.project_id}`}</span>
              )}
              {a.duration_ms !== undefined && <span className="text-muted-foreground">{a.duration_ms} ms</span>}
              <time className="ml-auto text-muted-foreground" dateTime={a.created_at}>
                {new Date(a.created_at).toLocaleString()}
              </time>
            </div>
            {a.result && (
              <p className="truncate text-muted-foreground" title={a.result}>
                {a.result}
              </p>
            )}
          </ModuleRow>
        ))}
      </div>
      <ListPager page={paged.page} pages={paged.pages} total={paged.total} onPage={paged.setPage} />
    </ModuleCard>
  );
}
