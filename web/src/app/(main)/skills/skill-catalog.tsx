"use client";

import { type FormEvent, useCallback, useEffect, useState } from "react";

import { Check, FileCode2, Plus, Save, ShieldOff, Trash2, TriangleAlert } from "lucide-react";

import { useConsoleContext } from "@/components/console/console-shell";
import { EmptyState, ModuleCard, SearchField } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import {
  createInlineSkill,
  deleteSkill,
  getSkillContent,
  listSkills,
  listSkillUsage,
  RuntimeAPIError,
  reviewSkill,
  type SkillContentResponse,
  type SkillItem,
  type SkillUsageResponse,
  updateInlineSkill,
} from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";

import { AgentSkills, skillBindingsChannel } from "../settings/agent-skills";

const workerGrants = "/api/v1/role-models/worker/skills";
const initialContent = "# Instructions\n\nDescribe when and how to use this skill.";

const roleNames: Record<string, string> = {
  mainagent: "Main",
  goals: "Goals",
  planner: "Planner",
  worker: "Worker",
  auto: "Auto",
  assistant: "Assistant",
};

function bindingLabel({ roles = [], domain_agents: count }: SkillItem["bindings"], zh: boolean) {
  const agents = roles.map((role) => roleNames[role] ?? role);
  if (count) agents.push(zh ? `${count} 个领域 Agent` : `${count} domain agent${count > 1 ? "s" : ""}`);
  if (!agents.length) return "";
  return zh ? `已绑定 ${agents.join("、")}` : `Bound to ${agents.join(", ")}`;
}

function deletionError(err: unknown, zh: boolean) {
  const fallback = zh ? "删除失败，请刷新后重试。" : "Could not delete this skill. Refresh and try again.";
  if (!(err instanceof RuntimeAPIError)) return fallback;
  if (err.status === 404 || err.status === 412)
    return zh
      ? "技能已变更或删除，请关闭弹窗后重新核对。"
      : "This skill changed or was deleted. Close the dialog and check the list.";
  const messages: Record<string, string> = {
    skill_bound: zh ? "请先解除所有 Agent 绑定。" : "Remove all agent assignments first.",
    skill_required: zh
      ? `技能 ${err.reason} 仍依赖此版本，请先解除依赖。`
      : `Remove the dependency from skill ${err.reason} first.`,
    skill_pinned: zh
      ? `文件任务 #${err.reason} 或其运行、检查点仍引用此版本，请先解除引用。`
      : `File task #${err.reason}, a run or a checkpoint still references this version.`,
    skill_merged: zh ? "历史合并记录仍引用此版本。" : "Merged legacy records still reference this version.",
  };
  return messages[err.code ?? ""] ?? fallback;
}

export function SkillCatalog() {
  const { projectId } = useConsoleContext();
  const { locale } = useLocale();
  const copy = consoleCopy[locale];
  const sCopy = copy.skills;
  const zh = locale === "zh";
  const states: Record<string, string> = {
    enabled: zh ? "已启用" : "Enabled",
    revoked: zh ? "已停用" : "Disabled",
    pending_review: zh ? "待审核" : "Pending review",
    blocked: zh ? "依赖不可用" : "Blocked",
    rejected: zh ? "已拒绝" : "Rejected",
  };

  const [skills, setSkills] = useState<SkillItem[]>([]);
  const [query, setQuery] = useState("");
  const [editWorker, setEditWorker] = useState(false);
  const unboundLabel = zh ? "未绑定任何 Agent" : "No agents assigned";
  const exportsLabel = zh ? " · 镜像支持截图、PDF 和多标签页" : " · Image supports screenshots, PDF and tabs";
  const upgradeLabel = zh ? " · 更新浏览器镜像以支持截图" : " · Update the browser image for screenshots";
  const term = query.trim().toLowerCase();
  const visible = skills
    .map((sk) => ({ sk, bound: bindingLabel(sk.bindings, zh) }))
    .filter(({ sk, bound }) =>
      [sk.manifest.name, sk.manifest.description, sk.state, states[sk.state], bound || unboundLabel].some((v) =>
        v?.toLowerCase().includes(term),
      ),
    );
  // Inline Skill create / edit state
  const [showNewSkill, setShowNewSkill] = useState(false);
  const [newName, setNewName] = useState("");
  const [newDesc, setNewDesc] = useState("");
  const [newContent, setNewContent] = useState(initialContent);
  const [pendingDelete, setPendingDelete] = useState<SkillItem | null>(null);
  const [selectedSkill, setSelectedSkill] = useState<SkillItem | null>(null);
  const [skillContent, setSkillContent] = useState<SkillContentResponse | null>(null);
  const [editorText, setEditorText] = useState("");
  const [usageData, setUsageData] = useState<SkillUsageResponse | null>(null);

  const editorDirty = Boolean(skillContent?.editable && editorText !== skillContent.content);
  const boundTo = pendingDelete
    ? bindingLabel((skills.find((sk) => sk.id === pendingDelete.id) ?? pendingDelete).bindings, zh)
    : "";

  useDraftGuard(Boolean(newName || newDesc || newContent !== initialContent || editorDirty), true);

  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const load = useCallback(async () => {
    try {
      setSkills(await listSkills(projectId));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [projectId]);

  useEffect(() => {
    setSelectedSkill(null);
    setSkillContent(null);
    setUsageData(null);
    void load();
    // Role and domain grants can be edited in a separate settings tab.
    const refreshBindings = () => void load();
    const channel = typeof BroadcastChannel !== "undefined" ? new BroadcastChannel(skillBindingsChannel) : null;
    if (channel) channel.onmessage = refreshBindings;
    window.addEventListener("focus", refreshBindings);
    return () => {
      channel?.close();
      window.removeEventListener("focus", refreshBindings);
    };
  }, [load]);

  function closeDetails() {
    if (busy || (editorDirty && !confirm(zh ? "放弃未保存的技能内容？" : "Discard unsaved skill content?"))) return;
    setSelectedSkill(null);
    setSkillContent(null);
    setUsageData(null);
    setEditorText("");
    setError("");
  }

  function closeDelete() {
    if (busy) return;
    setPendingDelete(null);
    setError("");
  }

  async function confirmDelete() {
    if (!pendingDelete || pendingDelete.builtin || boundTo || busy) return;
    setBusy(true);
    setError("");
    try {
      await deleteSkill(pendingDelete.id, pendingDelete.review_revision);
      setSkills((items) => items.filter((item) => item.id !== pendingDelete.id));
      setPendingDelete(null);
    } catch (err) {
      setError(deletionError(err, zh));
    } finally {
      await load();
      setBusy(false);
    }
  }

  async function inspectSkill(sk: SkillItem) {
    if (!sk.id) return;
    setBusy(true);
    setSelectedSkill(sk);
    setSkillContent(null);
    setUsageData(null);
    setError("");
    try {
      const [cnt, usg] = await Promise.all([
        getSkillContent(sk.id),
        listSkillUsage(sk.id).catch(() => ({ items: [], react_events: [] })),
      ]);
      setSkillContent(cnt);
      setEditorText(cnt.content ?? "");
      setUsageData(usg);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleCreateSkill(e: FormEvent) {
    e.preventDefault();
    if (!newName.trim() || !newDesc.trim()) return;
    setBusy(true);
    setError("");
    try {
      await createInlineSkill({
        name: newName.trim(),
        description: newDesc.trim(),
        content: newContent,
        enable: true,
      });
      setNewName("");
      setNewDesc("");
      setNewContent(initialContent);
      setShowNewSkill(false);
      setQuery("");
      await load();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleSaveSkillContent() {
    if (!selectedSkill || !skillContent?.editable) return;
    setBusy(true);
    setError("");
    try {
      const updated = await updateInlineSkill(selectedSkill.id, selectedSkill.review_revision, {
        name: skillContent.name,
        description: skillContent.description,
        version: skillContent.version,
        content: editorText,
      });
      await load();
      await inspectSkill(updated);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleReviewSkill(sk: SkillItem, decision: "enable" | "revoke") {
    if (!sk.id) return;
    setBusy(true);
    setError("");
    try {
      await reviewSkill(sk.id, sk.review_revision, sk.sha256, decision);
      await load();
    } catch (err) {
      if (err instanceof RuntimeAPIError && err.code === "wallet_sandbox_image_missing") {
        setError(
          zh
            ? `尚未检测到钱包沙箱镜像（${sk.wallet_sandbox_image || "aegiss-sandbox-wallet:local"}），请先执行：docker build -f Dockerfile.sandbox.wallet -t ${sk.wallet_sandbox_image || "aegiss-sandbox-wallet:local"} .`
            : `Wallet sandbox image not found (${sk.wallet_sandbox_image || "aegiss-sandbox-wallet:local"}). Build it first: docker build -f Dockerfile.sandbox.wallet -t ${sk.wallet_sandbox_image || "aegiss-sandbox-wallet:local"} .`,
        );
      } else if (err instanceof RuntimeAPIError && err.code === "wdk_sandbox_image_missing") {
        setError(
          zh
            ? `尚未检测到 WDK 钱包沙箱镜像（${sk.wdk_sandbox_image || "aegiss-sandbox-wdk:local"}），请先执行：docker build -f Dockerfile.sandbox.wdk -t ${sk.wdk_sandbox_image || "aegiss-sandbox-wdk:local"} .`
            : `WDK wallet sandbox image not found (${sk.wdk_sandbox_image || "aegiss-sandbox-wdk:local"}). Build it first: docker build -f Dockerfile.sandbox.wdk -t ${sk.wdk_sandbox_image || "aegiss-sandbox-wdk:local"} .`,
        );
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setBusy(false);
    }
  }

  function closeNewSkill() {
    if (busy) return;
    const dirty = Boolean(newName.trim() || newDesc.trim() || newContent !== initialContent);
    if (dirty && !confirm(zh ? "放弃未保存的新技能草稿？" : "Discard unsaved skill draft?")) return;
    setNewName("");
    setNewDesc("");
    setNewContent(initialContent);
    setError("");
    setShowNewSkill(false);
  }

  const skillList = (
    <ModuleCard
      tone="violet"
      title={
        <>
          {sCopy.tabSkills} ({skills.length})
        </>
      }
      description={
        <>
          {sCopy.subtitle}{" "}
          <a className="underline" href="/settings/?tab=roles" target="_blank" rel="noreferrer">
            {locale === "zh" ? "模型与角色" : "Models & roles"} ↗
          </a>
        </>
      }
      actions={
        <>
          <SearchField
            className="w-full sm:w-64"
            aria-label={zh ? "搜索技能" : "Search skills"}
            placeholder={zh ? "按名称、描述或状态搜索" : "Name, description or status"}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          <Button variant="outline" size="sm" disabled={busy} onClick={() => setEditWorker(true)}>
            {zh ? "Worker 技能授权" : "Worker skill access"}
          </Button>
          <Button
            size="sm"
            onClick={() => {
              setError("");
              setShowNewSkill(true);
            }}
          >
            <Plus />
            {sCopy.newSkillBtn}
          </Button>
        </>
      }
    >
      {editWorker && (
        <AgentSkills
          title="Worker"
          path={workerGrants}
          onClose={() => {
            setEditWorker(false);
            if (typeof BroadcastChannel === "undefined") void load();
          }}
        />
      )}
      <Dialog
        open={showNewSkill}
        onOpenChange={(open) => {
          if (!open) closeNewSkill();
        }}
      >
        <DialogContent className="sm:max-w-xl" aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>{sCopy.newSkillBtn}</DialogTitle>
          </DialogHeader>
          <form onSubmit={handleCreateSkill} className="space-y-3 text-xs">
            <div className="grid gap-2 sm:grid-cols-2">
              <Input
                value={newName}
                onChange={(e) => setNewName(e.target.value)}
                placeholder={sCopy.skillName}
                autoFocus
              />
              <Input value={newDesc} onChange={(e) => setNewDesc(e.target.value)} placeholder={sCopy.skillDesc} />
            </div>
            <Textarea
              rows={8}
              value={newContent}
              onChange={(e) => setNewContent(e.target.value)}
              placeholder={sCopy.skillContent}
              className="font-mono text-xs"
            />
            {error && <p className="rounded-md bg-destructive/10 px-3 py-2 text-destructive text-xs">{error}</p>}
            <DialogFooter>
              <Button type="button" variant="outline" size="sm" disabled={busy} onClick={closeNewSkill}>
                {copy.cancel}
              </Button>
              <Button type="submit" size="sm" disabled={busy || !newName.trim() || !newDesc.trim()}>
                {copy.create}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <div className="grid min-w-0 grid-cols-[repeat(auto-fit,minmax(min(100%,21rem),1fr))] gap-4">
        {visible.length === 0 ? (
          <EmptyState icon={FileCode2}>{copy.emptyState}</EmptyState>
        ) : (
          visible.map(({ sk, bound }, idx) => {
            const displayName = sk.manifest?.name || sk.name || sk.id;
            const displayDesc = sk.manifest?.description || sk.description;
            const displayState = sk.state || sk.review_state || sk.review_status || "";
            const totalCalls = (sk.usage?.calls ?? 0) + (sk.react_calls ?? 0);
            return (
              <article
                aria-label={displayName}
                key={sk.id || idx}
                className="relative flex min-w-0 flex-col gap-2.5 rounded-xl border border-background/70 bg-background/75 p-4 text-xs shadow-xs transition-colors hover:bg-background hover:border-primary/50 focus-within:border-primary/60 dark:border-white/10 dark:bg-background/40 dark:hover:bg-background/60 [&_a]:relative"
              >
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <button
                    type="button"
                    disabled={busy}
                    onClick={() => void inspectSkill(sk)}
                    aria-haspopup="dialog"
                    className="flex min-w-0 cursor-pointer items-center gap-1.5 text-left font-semibold text-sm after:absolute after:inset-0 after:rounded-xl hover:underline focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-ring"
                  >
                    <FileCode2 className="size-3.5 shrink-0 text-primary" />
                    <span className="break-all">{displayName}</span>
                  </button>
                  <div className="flex flex-wrap items-center gap-1">
                    <span className="text-muted-foreground">
                      v{sk.manifest.version} · #{sk.id}
                    </span>
                    {sk.builtin && <Badge variant="outline">{zh ? "内置" : "Built-in"}</Badge>}
                    {displayState && (
                      <Badge variant={displayState === "enabled" ? "default" : "secondary"}>
                        {states[displayState] ?? displayState}
                      </Badge>
                    )}
                  </div>
                </div>
                {!bound && (
                  <div className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border border-amber-500/50 bg-amber-500/10 px-2.5 py-2 text-amber-900 dark:text-amber-200">
                    <strong className="inline-flex items-center gap-1.5">
                      <TriangleAlert aria-hidden="true" className="size-4 shrink-0" />
                      {unboundLabel}
                    </strong>
                    {displayState === "enabled" ? (
                      <span className="flex flex-wrap gap-x-3 gap-y-1">
                        <a
                          className="underline underline-offset-2"
                          href="/settings/?tab=roles"
                          target="_blank"
                          rel="noreferrer"
                        >
                          {zh ? "绑定内置角色" : "Assign a built-in role"}
                        </a>
                        <a
                          className="underline underline-offset-2"
                          href={projectId ? `/settings/?tab=agents&project=${projectId}` : "/settings/?tab=agents"}
                          target="_blank"
                          rel="noreferrer"
                        >
                          {zh ? "绑定领域 Agent" : "Assign a domain agent"}
                        </a>
                      </span>
                    ) : (
                      <span>{zh ? "启用此版本后可绑定" : "Enable this version to assign it"}</span>
                    )}
                  </div>
                )}
                {(bound || sk.builtin) && (
                  <div className="flex flex-wrap items-center gap-2 text-muted-foreground">
                    {bound && <span>{bound}</span>}
                    {sk.builtin && (
                      <a download className="underline" href={`/api/v1/skills/${sk.id}/package`}>
                        {zh ? "下载技能包" : "Download package"}
                      </a>
                    )}
                  </div>
                )}
                {sk.dependency_issues?.map((issue) => (
                  <p key={issue.kind + issue.name + issue.reason} className="break-all text-destructive">
                    {issue.kind} · {issue.name} · {issue.reason}
                  </p>
                ))}
                {sk.builtin && sk.manifest.name === "tether-wdk" && (
                  <p className="text-muted-foreground text-xs">
                    {sk.wdk_sandbox_ready ? (
                      <span className="text-emerald-600 dark:text-emerald-400">
                        {zh
                          ? `WDK 钱包沙箱镜像就绪 (${sk.wdk_sandbox_image || "aegiss-sandbox-wdk:local"})`
                          : `WDK sandbox ready (${sk.wdk_sandbox_image || "aegiss-sandbox-wdk:local"})`}
                      </span>
                    ) : (
                      <span className="text-amber-600 dark:text-amber-400">
                        {zh
                          ? `未检测到 WDK 钱包沙箱镜像 (${sk.wdk_sandbox_image || "aegiss-sandbox-wdk:local"})，开启前请先构建镜像`
                          : `WDK sandbox image missing (${sk.wdk_sandbox_image || "aegiss-sandbox-wdk:local"}) — build before enabling`}
                      </span>
                    )}
                    {" · "}
                    <a className="underline" href="/settings/?tab=roles">
                      {zh ? "配置角色授权" : "Configure role access"}
                    </a>
                  </p>
                )}
                {sk.builtin && sk.manifest.name === "polymarket" && (
                  <p className="text-muted-foreground text-xs">
                    {sk.polymarket_sandbox_ready ? (
                      <span className="text-emerald-600 dark:text-emerald-400">
                        {zh
                          ? `Polymarket 交易沙箱镜像就绪 (${sk.polymarket_sandbox_image ?? "aegiss-sandbox-polymarket:local"})`
                          : `Polymarket trading sandbox ready (${sk.polymarket_sandbox_image ?? "aegiss-sandbox-polymarket:local"})`}
                      </span>
                    ) : (
                      <span className="text-amber-600 dark:text-amber-400">
                        {zh
                          ? `公开行情只读工具已可直接启用；如需使用持仓/交易工具请构建镜像 (${sk.polymarket_sandbox_image ?? "aegiss-sandbox-polymarket:local"})`
                          : `Public market read-only tool works immediately; build image (${sk.polymarket_sandbox_image ?? "aegiss-sandbox-polymarket:local"}) to use portfolio/trade tools`}
                      </span>
                    )}
                    {" · "}
                    <a className="underline" href="/settings/?tab=roles">
                      {zh ? "配置角色授权" : "Configure role access"}
                    </a>
                  </p>
                )}
                {sk.builtin && sk.manifest.name === "kalshi" && (
                  <p className="text-muted-foreground text-xs">
                    {sk.kalshi_credentials_ready ? (
                      <span className="text-emerald-600 dark:text-emerald-400">
                        {zh
                          ? `纯 Go 原生运行时（零额外镜像）· 当前领域已配置 ${sk.kalshi_credential_count ?? 1} 个 Kalshi 凭据`
                          : `Native Go runtime (no extra image) · ${sk.kalshi_credential_count ?? 1} Kalshi credential(s) configured`}
                      </span>
                    ) : (
                      <span className="text-amber-600 dark:text-amber-400">
                        {zh
                          ? "纯 Go 原生运行时（零额外镜像）· 公开行情可直接使用；如需持仓/交易请在领域凭据添加 kalshi.api_key"
                          : "Native Go runtime (no extra image) · Public market tool works immediately; add kalshi.api_key in Domain credentials for portfolio/trade"}
                      </span>
                    )}
                    {" · "}
                    <a className="underline" href="/settings/?tab=credentials">
                      {zh ? "配置领域凭据" : "Domain credentials"}
                    </a>
                    {" · "}
                    <a className="underline" href="/settings/?tab=roles">
                      {zh ? "配置角色授权" : "Configure role access"}
                    </a>
                  </p>
                )}
                {sk.builtin && sk.manifest.name === "bitget-wallet" && (
                  <p className="text-muted-foreground text-xs">
                    {sk.wallet_sandbox_ready ? (
                      <span className="text-emerald-600 dark:text-emerald-400">
                        {zh
                          ? `钱包沙箱镜像就绪 (${sk.wallet_sandbox_image || "aegiss-sandbox-wallet:local"})`
                          : `Wallet sandbox ready (${sk.wallet_sandbox_image || "aegiss-sandbox-wallet:local"})`}
                      </span>
                    ) : (
                      <span className="text-amber-600 dark:text-amber-400">
                        {zh
                          ? `未检测到钱包沙箱镜像 (${sk.wallet_sandbox_image || "aegiss-sandbox-wallet:local"})，开启前请先构建镜像`
                          : `Wallet sandbox image missing (${sk.wallet_sandbox_image || "aegiss-sandbox-wallet:local"}) — build before enabling`}
                      </span>
                    )}
                    {" · "}
                    <a className="underline" href="/settings/?tab=roles">
                      {zh ? "配置角色授权" : "Configure role access"}
                    </a>
                  </p>
                )}
                {sk.builtin && sk.browser_cli_mode && (
                  <p className="text-muted-foreground text-xs">
                    {(
                      {
                        public: zh ? "公开 HTTPS 模式" : "Public HTTPS mode",
                        fixed: zh ? "指定站点模式" : "Restricted to the configured site",
                        other_project: zh ? "浏览器已绑定其他领域" : "Browser assigned to another domain",
                        project_unavailable: zh ? "当前领域不可用或未选择领域" : "Domain unavailable or not selected",
                      } as Record<string, string>
                    )[sk.browser_cli_mode] ?? (zh ? "未检测到兼容的浏览器镜像" : "No compatible browser image")}
                    {sk.browser_exports && exportsLabel}
                    {!sk.browser_exports && ["public", "fixed"].includes(sk.browser_cli_mode) && upgradeLabel}
                    {" · "}
                    <a className="underline" href="/settings/?tab=roles">
                      {zh ? "配置 Worker 技能和工具授权" : "Configure Worker skill and tool access"}
                    </a>
                  </p>
                )}
                {displayDesc && <p className="line-clamp-2 text-muted-foreground">{displayDesc}</p>}
                <div className="mt-auto flex flex-wrap items-center justify-between gap-2 border-t pt-2 text-[11px] text-muted-foreground">
                  <span>
                    {sCopy.reactCalls}: <strong className="text-foreground">{sk.react_calls ?? 0}</strong> ·{" "}
                    {zh ? "总计" : "Total"} <strong className="text-foreground">{totalCalls}</strong>
                  </span>
                  <div className="relative flex items-center gap-1">
                    {displayState !== "enabled" && (
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={busy || displayState === "blocked"}
                        onClick={() => void handleReviewSkill(sk, "enable")}
                      >
                        <Check className="mr-1 size-3" />
                        {copy.enable}
                      </Button>
                    )}
                    {displayState === "enabled" && (
                      <Button
                        size="sm"
                        variant="ghost"
                        disabled={busy}
                        onClick={() => {
                          if (
                            confirm(
                              zh
                                ? "停用后，所有领域的角色都将无法使用此技能。确认停用？"
                                : "Disable this skill for every role across all domains?",
                            )
                          )
                            void handleReviewSkill(sk, "revoke");
                        }}
                      >
                        <ShieldOff className="mr-1 size-3" />
                        {copy.disable}
                      </Button>
                    )}
                    {!sk.builtin && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        className="text-destructive hover:text-destructive"
                        aria-haspopup="dialog"
                        disabled={busy}
                        onClick={() => {
                          setError("");
                          setPendingDelete(sk);
                        }}
                      >
                        <Trash2 aria-hidden="true" />
                        {copy.delete}
                      </Button>
                    )}
                  </div>
                </div>
              </article>
            );
          })
        )}
      </div>

      <Dialog
        open={!!selectedSkill}
        onOpenChange={(open) => {
          if (!open) closeDetails();
        }}
      >
        <DialogContent className="sm:max-w-3xl">
          <DialogHeader className="min-w-0 pr-8 text-left">
            <DialogTitle>{sCopy.editorTitle}</DialogTitle>
            <DialogDescription className="flex flex-wrap items-center gap-2 break-all">
              {selectedSkill?.manifest.name} · v{selectedSkill?.manifest.version} · #{selectedSkill?.id}
              {selectedSkill?.builtin && <Badge variant="outline">{sCopy.builtinReadonly}</Badge>}
            </DialogDescription>
          </DialogHeader>
          {error && (
            <p role="alert" className="text-destructive text-sm">
              {error}
            </p>
          )}
          {!skillContent && busy && <p className="text-muted-foreground">{copy.loading}</p>}
          {skillContent && (
            <div className="min-w-0 space-y-4 text-xs">
              <Textarea
                rows={16}
                aria-label="SKILL.md"
                readOnly={busy || !skillContent.editable}
                value={editorText}
                onChange={(e) => setEditorText(e.target.value)}
                className="field-sizing-fixed h-[42dvh] min-h-36 resize-y font-mono text-xs leading-relaxed md:text-sm"
              />
              <div className="space-y-1.5 border-t pt-2">
                <div className="font-semibold text-muted-foreground">{sCopy.usageTitle}</div>
                {(usageData?.react_events ?? []).slice(0, 5).map((ev) => (
                  <div
                    key={ev.used_at + ev.agent_role + ev.source}
                    className="flex items-center justify-between gap-2 rounded bg-muted/40 px-2 py-1"
                  >
                    <span className="font-mono">
                      @{ev.agent_role} ({ev.source})
                    </span>
                    <span className="text-muted-foreground">{new Date(ev.used_at).toLocaleString()}</span>
                  </div>
                ))}
                {(usageData?.items ?? []).slice(0, 5).map((u) => (
                  <div key={u.id} className="flex items-center justify-between gap-2 rounded bg-muted/40 px-2 py-1">
                    <span className="truncate font-mono">
                      #{u.task_id} @{u.agent_key}
                    </span>
                    <span className="text-muted-foreground">{new Date(u.used_at).toLocaleString()}</span>
                  </div>
                ))}
                {!(usageData?.react_events?.length || usageData?.items?.length) && (
                  <p className="text-muted-foreground">{copy.emptyState}</p>
                )}
              </div>
            </div>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={busy} onClick={closeDetails}>
              {zh ? "关闭详情" : "Close details"}
            </Button>
            {skillContent?.editable && (
              <Button disabled={busy || !editorDirty} onClick={() => void handleSaveSkillContent()}>
                <Save aria-hidden="true" />
                {copy.save}
              </Button>
            )}
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <Dialog
        open={!!pendingDelete}
        onOpenChange={(open) => {
          if (!open) closeDelete();
        }}
      >
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{zh ? "删除技能版本" : "Delete skill version"}</DialogTitle>
            <DialogDescription className="break-all">
              {pendingDelete?.manifest.name} · v{pendingDelete?.manifest.version} · #{pendingDelete?.id}
            </DialogDescription>
          </DialogHeader>
          {boundTo ? (
            <div className="space-y-2 text-sm">
              <p>{boundTo}</p>
              <p>
                {zh
                  ? "请先解除所有 Agent 绑定，再删除此版本。"
                  : "Remove all agent assignments before deleting this version."}
              </p>
              <div className="flex flex-wrap gap-4">
                <a className="underline" href="/settings/?tab=roles" target="_blank" rel="noreferrer">
                  {zh ? "管理内置角色" : "Manage built-in roles"}
                </a>
                <a
                  className="underline"
                  href={projectId ? `/settings/?tab=agents&project=${projectId}` : "/settings/?tab=agents"}
                  target="_blank"
                  rel="noreferrer"
                >
                  {zh ? "管理领域 Agent" : "Manage domain agents"}
                </a>
              </div>
            </div>
          ) : (
            <p>
              {zh
                ? "将永久删除此版本的技能包和审核记录。其他版本不受影响。此操作无法撤销。"
                : "Permanently delete this package and its reviews? Other versions are unaffected. This cannot be undone."}
            </p>
          )}
          {error && (
            <p role="alert" className="break-words text-destructive">
              {error}
            </p>
          )}
          <DialogFooter>
            <Button variant="outline" disabled={busy} onClick={closeDelete}>
              {copy.cancel}
            </Button>
            <Button variant="destructive" disabled={busy || !!boundTo} onClick={() => void confirmDelete()}>
              {zh ? "确认删除" : "Confirm deletion"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </ModuleCard>
  );
  return (
    <div className="space-y-4">
      {error && !selectedSkill && !showNewSkill && !pendingDelete && (
        <p role="alert" className="rounded-lg bg-destructive/10 px-3 py-2 text-destructive text-xs">
          {error}
        </p>
      )}
      {skillList}
    </div>
  );
}
