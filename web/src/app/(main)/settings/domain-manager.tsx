"use client";

import { useEffect, useState } from "react";

import Link from "next/link";

import { ChevronRight, FolderPlus } from "lucide-react";

import { EmptyDomain, useConsoleContext } from "@/components/console/console-shell";
import { DeleteResource } from "@/components/console/delete-resource";
import { ModuleCard, ModuleRow, moduleInsetClass } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import { type ProjectSummary, RuntimeAPIError, runtimeMutate } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";
import { cn } from "@/lib/utils";

import { usePanel, useText } from "./common";
import { DomainAgents } from "./domain-agents";
import { DomainExtensions } from "./domain-extensions";
import { ProfileEditor } from "./domain-profile";
import { DomainTransfer } from "./domain-transfer";
import { MemoryAuditSettings } from "./memory-audit";
import { InstanceSettings } from "./settings-panel";

function DomainName({ project }: { project: ProjectSummary }) {
  const { updateProject } = useConsoleContext();
  const t = useText();
  const [name, setName] = useState(project.name);
  const [busy, wait] = useState(false);
  const [note, notice] = useState("");
  const changed = name.trim() !== project.name;
  useDraftGuard(changed, true);
  async function save() {
    if (!changed || !name.trim() || busy) return;
    wait(true);
    try {
      const updated = await runtimeMutate<ProjectSummary>(
        "/api/v1/projects/" + project.id,
        { name: name.trim() },
        "PATCH",
        project.revision,
      );
      updateProject(updated);
      setName(updated.name);
      notice(t("领域名称已更新", "Domain renamed"));
    } catch (e) {
      notice(
        e instanceof RuntimeAPIError && [409, 412].includes(e.status)
          ? t("领域设置已变更，请刷新后核对。", "Domain settings changed. Reload to review them.")
          : t("重命名失败，请重试。", "Could not rename the domain. Try again."),
      );
    } finally {
      wait(false);
    }
  }
  return (
    <ModuleCard tone="slate" title={<label htmlFor="domain-name">{t("领域名称", "Domain name")}</label>}>
      <form
        className="flex flex-wrap items-center gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        <Input
          id="domain-name"
          className="min-w-0 flex-1 basis-56"
          value={name}
          required
          maxLength={120}
          disabled={busy}
          onChange={(e) => {
            setName(e.target.value);
            notice("");
          }}
        />
        <Button variant="outline" size="sm" type="submit" disabled={busy || !changed || !name.trim()}>
          {t("重命名", "Rename")}
        </Button>
      </form>
      {note && <p role="status">{note}</p>}
    </ModuleCard>
  );
}

function MCPVisibility({ project }: { project: ProjectSummary }) {
  const { updateProject } = useConsoleContext();
  const t = useText();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function change(visible: boolean) {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      updateProject(
        await runtimeMutate<ProjectSummary>(
          "/api/v1/projects/" + project.id,
          { mcp_visible: visible },
          "PATCH",
          project.revision,
        ),
      );
    } catch (e) {
      setError(
        e instanceof RuntimeAPIError && [409, 412].includes(e.status)
          ? t("领域设置已变更，请刷新后核对。", "Domain settings changed. Reload to review them.")
          : t("保存失败，请重试。", "Could not save. Try again."),
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <ModuleCard
      tone="violet"
      title={<label htmlFor="mcp-visible">{t("允许外部 MCP 客户端访问", "Allow external MCP clients")}</label>}
      actions={
        <Switch
          id="mcp-visible"
          aria-describedby="mcp-visible-help"
          checked={project.mcp_visible}
          disabled={busy}
          onCheckedChange={change}
        />
      }
    >
      <p id="mcp-visible-help" className="text-muted-foreground text-xs leading-relaxed">
        {t(
          "开启后，外部客户端可按令牌权限查看和操作本领域。关闭后，所有令牌均无法通过 MCP 访问本领域。本领域的 Agent 仍可使用已授权的 MCP 服务。",
          "When enabled, external clients can access this domain within their token permissions. Turning this off blocks MCP access for all tokens. Agents can still use their authorized MCP servers.",
        )}
      </p>
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
    </ModuleCard>
  );
}

type KnowledgeSettings = { recall: boolean; extract: boolean; revision: number };
type Dependencies = { ready: true; model: string } | { ready: false; code: string };

function MemorySettings({ project }: { project: string }) {
  const t = useText();
  const base = `/api/v1/projects/${project}/knowledge`;
  const path = `${base}/settings`;
  const { data, status, replace, refresh } = usePanel<KnowledgeSettings>(path);
  const [blocked, setBlocked] = useState(false);
  const showDependencies = !!data?.recall || blocked;
  const dependencies = usePanel<Dependencies>(`${base}/dependencies`, showDependencies);
  const [busy, setBusy] = useState(false);
  const [error, fail] = useState(false);
  useEffect(() => {
    if (typeof BroadcastChannel === "undefined") return;
    const channel = new BroadcastChannel(`${base}/recall`);
    channel.onmessage = () => {
      setBlocked(false);
      refresh();
    };
    return () => channel.close();
  }, [base, refresh]);
  const issues: Record<string, string> = {
    memory_role_missing: t(
      "缺少记忆管理助手角色，请检查全局角色配置和数据库迁移。",
      "The memory agent role is missing. Check global roles and database migrations.",
    ),
    memory_locked_model_unavailable: t(
      "记忆管理助手锁定的模型不可用，请更换模型或允许回退。",
      "The memory agent’s locked model is unavailable. Choose another model or allow fallback.",
    ),
    no_llm_configured: t(
      "记忆管理助手没有可用模型，请检查模型配置、密钥和自动回退设置。",
      "No model is available for the memory agent. Check model settings, credentials and fallback options.",
    ),
  };
  function dependencyFailed(e: unknown) {
    if (e instanceof RuntimeAPIError && e.code === "memory_disabled") {
      refresh();
      return true;
    }
    if (!(e instanceof RuntimeAPIError && e.code && Object.hasOwn(issues, e.code))) return false;
    setBlocked(!data?.recall);
    dependencies.replace({ ready: false, code: e.code });
    return true;
  }
  function notifyRecallChange() {
    if (typeof BroadcastChannel === "undefined") return;
    const channel = new BroadcastChannel(`${base}/recall`);
    channel.postMessage("changed");
    channel.close();
  }
  async function change(key: "recall" | "extract") {
    if (!data || busy) return;
    setBusy(true);
    fail(false);
    try {
      replace(await runtimeMutate<KnowledgeSettings>(path, { ...data, [key]: !data[key] }, "PUT"));
      setBlocked(false);
      if (key === "recall") notifyRecallChange();
      dependencies.refresh();
    } catch (e) {
      if (dependencyFailed(e)) return;
      fail(true);
      refresh();
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      <ModuleCard tone="emerald" title={t("记忆设置", "Memory settings")}>
        {showDependencies && dependencies.status}
        {showDependencies && dependencies.data && !dependencies.error && (
          <ModuleRow className="flex flex-wrap items-center gap-2">
            {dependencies.data.ready ? (
              <span className="text-muted-foreground">
                {t("记忆管理助手 · 首选模型", "Memory agent · Preferred model")} · {dependencies.data.model}
              </span>
            ) : (
              <>
                <span role="alert" className="text-destructive">
                  {t("暂时无法开启新的记忆功能。", "Cannot enable additional memory features. ")}
                  {issues[dependencies.data.code]}
                </span>
                <a className="underline" href="/settings/?tab=roles" target="_blank" rel="noreferrer">
                  {t("角色模型", "Role models")}
                </a>
                <a className="underline" href="/settings/?tab=llm" target="_blank" rel="noreferrer">
                  {t("模型管理", "Model catalog")}
                </a>
              </>
            )}
            <Button size="xs" variant="outline" className="ml-auto" onClick={dependencies.refresh}>
              {t("重新检查", "Recheck")}
            </Button>
          </ModuleRow>
        )}
        {status}
        {data && (
          <>
            <label
              htmlFor="memory-recall"
              className="flex cursor-pointer items-center justify-between gap-3 rounded-lg border border-background/70 bg-background/75 px-4 py-3.5 has-disabled:cursor-wait dark:border-white/10 dark:bg-background/40"
            >
              <span className="flex flex-wrap items-center gap-2">
                <span id="memory-recall-label" className="font-semibold text-base">
                  {t("开启记忆召回能力", "Enable recall")}
                </span>
                <Badge id="memory-recall-scope" className="bg-blue-600 text-white">
                  {t("总开关", "Master switch")}
                </Badge>
              </span>
              <span className="flex shrink-0 items-center gap-3 pr-1">
                <span className="hidden font-medium text-sm sm:inline">
                  {data.recall ? t("已开启", "On") : t("已关闭", "Off")}
                </span>
                <Switch
                  id="memory-recall"
                  aria-labelledby="memory-recall-label"
                  aria-describedby="memory-recall-scope"
                  className="scale-125 data-checked:bg-blue-600 data-unchecked:bg-muted-foreground/50 dark:data-checked:*:bg-white dark:data-unchecked:bg-muted-foreground/50"
                  checked={data.recall}
                  disabled={busy}
                  onCheckedChange={() => void change("recall")}
                />
              </span>
            </label>
            {data.recall && (
              <>
                <p className="text-muted-foreground text-xs">
                  {t(
                    "关闭总开关会暂停自动提炼并取消未完成的巡检。重新开启后，按已保存的设置继续。",
                    "Turning off recall pauses automatic extraction and cancels unfinished checks. Saved settings apply again when recall resumes.",
                  )}
                </p>
                <label className="flex min-h-9 items-center gap-2">
                  <input
                    type="checkbox"
                    checked={data.extract}
                    disabled={busy}
                    onChange={() => void change("extract")}
                  />
                  {t("任务结束后自动生成待审候选", "Suggest candidates on completion")}
                </label>
                <p className="text-muted-foreground text-xs">
                  {t(
                    "记忆管理助手将读取本领域的任务事实、经核验的报告和研究数据，可能产生模型费用。候选经人工确认后才会召回。",
                    "The memory agent reads task facts, verified reports and research data in this domain. Model charges may apply. Recall requires your approval.",
                  )}
                </p>
              </>
            )}
          </>
        )}
        {error && (
          <p role="alert">
            {t("保存失败，请核对最新设置后重试。", "Save failed. Review the current settings and retry.")}
          </p>
        )}
      </ModuleCard>
      {data?.recall && (
        <MemoryAuditSettings
          project={project}
          dependencyFailed={dependencyFailed}
          onSaved={() => {
            notifyRecallChange();
            dependencies.refresh();
          }}
        />
      )}
    </>
  );
}

export function DomainList({ tab, target }: { tab: string; target?: string }) {
  const { projects, projectId, openNewProject } = useConsoleContext();
  const { locale } = useLocale();
  const copy = consoleCopy[locale];
  const t = useText();
  if (!projects.length) return <EmptyDomain />;
  return (
    <ModuleCard
      tone="violet"
      title={
        <>
          {t("领域列表", "Domains")} · {projects.length}
        </>
      }
      actions={
        <>
          {tab === "domains" && <DomainTransfer />}
          <Button size="sm" onClick={openNewProject}>
            <FolderPlus />
            {copy.newProject}
          </Button>
        </>
      }
    >
      {target && (
        <p className="text-muted-foreground">
          {t(`请选择领域以查看「${target}」。`, `Select a domain to view ${target}.`)}
        </p>
      )}
      <ul className="space-y-2">
        {projects.map((p) => (
          <li key={p.id} className="flex items-center gap-2">
            <Link
              href={`/settings/?tab=${tab}&project=${p.id}`}
              className={cn(
                moduleInsetClass,
                "flex min-w-0 flex-1 items-center gap-3 p-3 transition-colors hover:bg-muted focus-visible:bg-muted",
              )}
            >
              <span className="min-w-0 flex-1">
                <span className="block font-medium [overflow-wrap:anywhere]">{p.name}</span>
                <span className="text-muted-foreground text-xs">
                  #{p.id} ·{" "}
                  {p.mcp_visible ? t("对外 MCP 已开启", "External MCP on") : t("对外 MCP 已关闭", "External MCP off")}
                </span>
              </span>
              {String(p.id) === projectId && <Badge variant="secondary">{t("当前领域", "Current")}</Badge>}
              <ChevronRight className="size-4 shrink-0 text-muted-foreground" />
            </Link>
            {tab === "domains" && (
              <>
                <DomainTransfer project={p} compact />
                <DeleteResource compact project={p} />
              </>
            )}
          </li>
        ))}
      </ul>
    </ModuleCard>
  );
}

export function DomainManager({ tab, project }: { tab: string; project: ProjectSummary }) {
  const projectId = String(project.id);
  const t = useText();
  return (
    <div className="min-w-0 space-y-4" key={projectId}>
      {tab === "domains" && (
        <>
          <div className="flex flex-wrap justify-end gap-2">
            <DomainTransfer />
            <DomainTransfer project={project} />
          </div>
          <DomainName project={project} />
          <MCPVisibility project={project} />
          <ProfileEditor project={projectId} />
          <DomainExtensions project={projectId} />
          <ModuleCard
            tone="rose"
            title={t("删除领域", "Delete domain")}
            description={t(
              "删除后无法恢复。领域内有进行中的任务时需先终止任务。",
              "Deletion cannot be undone. Stop running tasks in this domain first.",
            )}
          >
            <DeleteResource project={project} />
          </ModuleCard>
        </>
      )}
      {tab === "agents" && <DomainAgents project={projectId} />}
      {tab === "credentials" && <InstanceSettings credentials />}
      {tab === "memory" && <MemorySettings project={projectId} />}
    </div>
  );
}
