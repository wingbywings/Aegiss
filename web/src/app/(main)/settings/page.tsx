"use client";
import { useState } from "react";

import Link from "next/link";
import { redirect, useSearchParams } from "next/navigation";

import { ArrowLeft } from "lucide-react";

import { useConsoleContext } from "@/components/console/console-shell";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import { allowPageUnload, canLeaveSettings } from "@/lib/settings-navigation";
import { outboundMCP, resolveSettings, settingsSections } from "@/lib/settings-sections";

import { card, usePanel, useText } from "./common";
import { selectClass } from "./credential-panel";
import { DomainList, DomainManager } from "./domain-manager";
import { Logs, Overview, Records, Sandbox, Updates } from "./maintenance";
import { ModelManager } from "./model-manager";
import { OutboundMCP } from "./outbound-mcp";
import { RecordingControl } from "./recording-control";
import { ModelPolicy } from "./retry";
import { RoleModels } from "./role-models";
import { fieldName, settingsGroups as groups, groupTitle, mcpServicesPath, type Setting } from "./settings-copy";
import { InstanceSettings } from "./settings-panel";
import { WebhookSettings } from "./webhook-settings";

function SearchResults({ query, go }: { query: string; go: (id: string, focus?: string) => void }) {
  const { data, status } = usePanel<{ fields: Setting[] }>("/api/v1/settings");
  const { locale } = useLocale();
  const t = useText(),
    term = query.trim().toLowerCase();
  const targets = new Map<string, string>();
  for (const { pages, navKey } of settingsSections) {
    for (const [id, zh, en] of pages)
      if ((zh + " " + en + " " + id).toLowerCase().includes(term)) targets.set(id, t(zh, en));
    if (navKey && (consoleCopy.zh[navKey] + " " + consoleCopy.en[navKey]).toLowerCase().includes(term))
      targets.set(pages[0][0], consoleCopy[locale][navKey]);
  }
  if (
    "全局角色模型 global role models main goals planner worker auto assistant memory agent 主会话 目标拆解 规划者 执行者 技术专家 通用助手 记忆管理助手 研究规划助手 research planning 全局工具 agent 工具 mcp 服务 mcp services".includes(
      term,
    )
  )
    targets.set("roles", t("全局角色模型", "Global role models"));
  if (
    "重试与熔断 连接失败 空响应 意图重试 熔断保护 冷却 规划请求 模型连接测试 请求时限 流式 超时 无事件巡检间隔 planner heartbeat retry retries circuit breaker empty response timeout planning requests aegiss_llm_call_timeout aegiss_planner_heartbeat".includes(
      term,
    )
  )
    targets.set("policy", t("调用与规划策略", "Calls & planning"));
  if ("领域 agent 工具 配置工具 domain agent tools configure tools".includes(term))
    targets.set("agents", t("领域 Agent", "Domain agents"));
  if ("发送快捷键 send shortcut".includes(term))
    targets.set("preferences", t("发送快捷键 · 本浏览器", "Send shortcut · this browser"));
  if ("审批管理 approvals".includes(term)) targets.set("/approvals/", t("审批管理", "Approvals"));
  if ("数据源 data sources mcp 服务 mcp services".includes(term))
    targets.set(mcpServicesPath, t("MCP 服务", "MCP services"));
  if ("对外服务 aegiss 对外 mcp 服务 aegiss mcp endpoint external mcp server".includes(term))
    targets.set("mcp-config", t(outboundMCP.name[0], outboundMCP.name[1]));
  for (const f of data?.fields || []) {
    const match = [f.key, fieldName(f, "zh"), fieldName(f, "en"), groupTitle(f.group, "zh"), groupTitle(f.group, "en")]
      .join(" ")
      .toLowerCase()
      .includes(term);
    if (!match) continue;
    const id =
      Object.keys(groups).find((id) => groups[id].includes(f.group)) ||
      (f.group.startsWith("LLM") || data?.fields.some((item) => item.group === f.group && item.kind === "provider")
        ? "llm"
        : "");
    if (id) targets.set(id + "#" + f.key, groupTitle(f.group, locale) + " · " + fieldName(f, locale) + " · " + f.key);
  }
  return (
    <div className={card}>
      {status}
      {data && !targets.size && <p>{t("未找到匹配设置。", "No matches.")}</p>}
      {[...targets].map(([key, label]) => {
        const [id, focus] = key.split("#");
        return (
          <button
            type="button"
            key={key}
            className="block w-full text-left py-1.5 hover:underline"
            onClick={() => go(id, focus)}
          >
            {label} →
          </button>
        );
      })}
    </div>
  );
}

export default function SettingsPage() {
  const params = useSearchParams();
  const { navKey, tab, section, sections } = resolveSettings(params.get("tab"));
  const external = section.id === outboundMCP.id;
  const focus = params.get("field") || "";
  const { projectId, projects } = useConsoleContext();
  const { locale } = useLocale();
  const title = consoleCopy[locale][navKey];
  const t = useText();
  const [query, setQuery] = useState("");
  const domains = section.id === "domains";
  const requestedProject = params.get("project");
  const domain = domains ? projects.find((p) => String(p.id) === requestedProject) : undefined;
  function go(id: string, field?: string) {
    if (id === "preferences") {
      setQuery("");
      window.dispatchEvent(new Event("aegiss:preferences"));
      return;
    }
    if (!canLeaveSettings()) return;
    setQuery("");
    const url = new URL(id.startsWith("/") ? id : location.href, location.href);
    if (!id.startsWith("/")) url.searchParams.set("tab", id);
    url.searchParams.delete("panel");
    if (field) url.searchParams.set("field", field);
    else url.searchParams.delete("field");
    const targetProject = resolveSettings(id).navKey === "navDomains" ? domain?.id : projectId;
    if (targetProject && id !== "/approvals/") url.searchParams.set("project", String(targetProject));
    else url.searchParams.delete("project");
    if (id.startsWith("/")) {
      allowPageUnload();
      location.assign(url);
      return;
    }
    history.pushState(null, "", url);
  }
  if (params.get("tab") === "resources") {
    const project = params.get("project");
    redirect(mcpServicesPath + (project ? "&project=" + encodeURIComponent(project) : ""));
  }
  if (params.get("tab") === "approvals" || params.get("tab") === "automation") {
    redirect(params.get("panel") === "rules" ? "/approvals/?tab=rules" : "/approvals/");
  }
  const header = (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <h1 className="text-xl font-semibold">{title}</h1>
        {!domains && <span className="text-xs text-muted-foreground">{t("全实例", "Instance")}</span>}
        <Input
          type="search"
          className="h-9 sm:w-72 sm:ml-auto"
          placeholder={t("搜索设置、环境变量…", "Search settings or variables…")}
          aria-label={t("搜索设置", "Search settings")}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
      </div>
      {tab !== "records" && <RecordingControl compact />}
      {query.trim() && <SearchResults query={query} go={go} />}
    </>
  );
  if (domains && !domain) {
    const page = section.pages.find(([id]) => id === tab);
    return (
      <div className="mx-auto max-w-6xl space-y-4">
        {header}
        <DomainList tab={tab} target={page && tab !== "domains" ? t(page[1], page[2]) : undefined} />
      </div>
    );
  }
  return (
    <div className="mx-auto max-w-6xl space-y-4">
      {header}
      {domain && (
        <div className="flex flex-wrap items-center gap-3">
          <Button asChild size="sm" variant="outline">
            <Link href="/settings/?tab=domains">
              <ArrowLeft />
              {t("返回领域列表", "Back to domains")}
            </Link>
          </Button>
          <h2 className="min-w-0 font-semibold text-lg [overflow-wrap:anywhere]">{domain.name}</h2>
          <span className="text-muted-foreground text-xs">#{domain.id}</span>
        </div>
      )}
      {section.navKey === "navModels" ? (
        <Tabs
          activationMode="manual"
          value={tab}
          onValueChange={(id) => {
            if (id !== tab) go(id);
          }}
        >
          <TabsList
            aria-label={title}
            className="max-w-full flex-wrap group-data-horizontal/tabs:h-auto [&>button]:min-h-8"
          >
            {section.pages.map(([id, z, e]) => (
              <TabsTrigger key={id} value={id}>
                {t(z, e)}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
      ) : (
        <div className="md:hidden">
          <select
            aria-label={t("配置分类", "Settings section")}
            className={selectClass}
            value={external ? outboundMCP.pages[0][0] : tab}
            onChange={(e) => go(e.target.value)}
          >
            {sections.map((s) =>
              s.id === outboundMCP.id ? (
                <option key={s.id} value={outboundMCP.pages[0][0]}>
                  {t(outboundMCP.name[0], outboundMCP.name[1])}
                </option>
              ) : (
                <optgroup key={s.id} label={s.name ? t(s.name[0], s.name[1]) : title}>
                  {s.pages.map(([id, z, e]) => (
                    <option key={id} value={id}>
                      {t(z, e)}
                    </option>
                  ))}
                </optgroup>
              ),
            )}
          </select>
        </div>
      )}
      <div className="hidden md:block space-y-3">
        {sections.length > 1 && (
          <Tabs
            activationMode="manual"
            value={section.id}
            onValueChange={(id) => {
              const next = sections.find((s) => s.id === id);
              if (next) go(next.pages[0][0]);
            }}
          >
            <TabsList className="max-w-full flex-wrap group-data-horizontal/tabs:h-auto [&>button]:min-h-8">
              {sections.map((s) => (
                <TabsTrigger key={s.id} value={s.id} className="px-4">
                  {s.name ? t(s.name[0], s.name[1]) : title}
                </TabsTrigger>
              ))}
            </TabsList>
          </Tabs>
        )}
        {!external && section.navKey !== "navModels" && (
          <nav className="flex flex-wrap gap-1">
            {section.pages.map(([id, z, e]) => (
              <Button
                size="sm"
                variant={id === tab ? "secondary" : "ghost"}
                aria-current={id === tab ? "page" : undefined}
                key={id}
                onClick={() => {
                  if (id !== tab) go(id);
                }}
              >
                {t(z, e)}
              </Button>
            ))}
          </nav>
        )}
      </div>
      {external ? (
        <OutboundMCP tab={tab} focus={focus} onChange={go} />
      ) : (
        <div key={tab + focus} className="min-w-0 space-y-4">
          {tab === "llm" && <ModelManager focus={focus} />}
          {tab === "roles" && <RoleModels />}
          {domain && requestedProject === projectId && <DomainManager tab={tab} project={domain} />}
          {tab === "policy" && <ModelPolicy />}
          {tab === "integration" ? (
            <WebhookSettings key={projectId} focus={focus} />
          ) : (
            groups[tab] && <InstanceSettings groups={groups[tab]} focus={focus} />
          )}
          {tab === "sandbox" && <Sandbox />}
          {tab === "logs" && <Logs />}
          {tab === "records" && <Records key={projectId} />}
          {tab === "diag" && <Overview />}
          {tab === "update" && <Updates />}
        </div>
      )}
    </div>
  );
}
