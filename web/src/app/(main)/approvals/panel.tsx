"use client";
import { useEffect, useState } from "react";

import { useSearchParams } from "next/navigation";

import { ApprovalHistory } from "@/components/console/approval-records";
import { useConsoleContext } from "@/components/console/console-shell";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import { type ApprovalRule, deleteApprovalRule, listApprovalRules, saveApprovalRule } from "@/lib/runtime-api";
import { canLeaveSettings, useDraftGuard } from "@/lib/settings-navigation";

import { ReviewSettings } from "./review-settings";

export function ApprovalsPanel() {
  const params = useSearchParams();
  const selected = params.get("tab");
  const tab = selected === "rules" || selected === "review" ? selected : "requests";
  const { locale } = useLocale();
  const copy = consoleCopy[locale].approvals;
  const { pendingApprovals } = useConsoleContext();
  return (
    <div className="space-y-4">
      <header>
        <h1 className="font-semibold text-xl">{copy.title}</h1>
        <p className="text-muted-foreground text-sm">{copy.subtitle}</p>
      </header>
      <Tabs
        activationMode="manual"
        value={tab}
        onValueChange={(v) => {
          if (!canLeaveSettings()) return;
          const url = new URL(location.href);
          url.searchParams.set("tab", v);
          url.searchParams.delete("field");
          history.pushState(null, "", url);
        }}
      >
        <TabsList className="max-w-full flex-wrap group-data-horizontal/tabs:h-auto">
          <TabsTrigger value="requests">
            {copy.tabRequests} ({pendingApprovals})
          </TabsTrigger>
          <TabsTrigger value="rules">{copy.tabRules}</TabsTrigger>
          <TabsTrigger value="review">{locale === "zh" ? "全局审查设置" : "Global review settings"}</TabsTrigger>
        </TabsList>
        <TabsContent className="mt-4" value="requests">
          <ApprovalHistory />
        </TabsContent>
        <TabsContent className="mt-4" value="rules">
          <RuleList />
        </TabsContent>
        <TabsContent className="mt-4" value="review">
          <ReviewSettings />
        </TabsContent>
      </Tabs>
    </div>
  );
}

const ruleVariant = (action: string) => (action === "deny" ? "destructive" : "secondary");
const field = "block w-full rounded-md border bg-background px-2 h-9 text-sm";
function RuleList() {
  const { locale } = useLocale();
  const zh = locale === "zh";
  const t = (cn: string, en: string) => (zh ? cn : en);
  const copy = consoleCopy[locale].approvals;
  const [rules, setRules] = useState<ApprovalRule[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [filter, setFilter] = useState("");
  const [draft, setDraft] = useState<ApprovalRule>();
  const savedRule = rules.find((r) => r.id === draft?.id);
  useDraftGuard(
    !!draft && (draft.id ? JSON.stringify(savedRule) !== JSON.stringify(draft) : !!(draft.name || draft.arg_pattern)),
    true,
  );
  const [version, setVersion] = useState(0);
  // biome-ignore lint/correctness/useExhaustiveDependencies: refresh after a successful edit
  useEffect(() => {
    let active = true;
    void listApprovalRules()
      .then((items) => {
        if (active) setRules(items);
      })
      .catch((e) => {
        if (active) setError(String(e));
      });
    return () => {
      active = false;
    };
  }, [version]);
  function edit(patch: Partial<ApprovalRule>) {
    if (draft) setDraft({ ...draft, ...patch });
  }
  async function mutate(fn: () => Promise<unknown>, close = false) {
    setError("");
    setBusy(true);
    try {
      await fn();
      if (close) setDraft(undefined);
      setVersion((v) => v + 1);
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }
  function start(r?: ApprovalRule) {
    if (draft && !canLeaveSettings()) return;
    setError("");
    setDraft(
      r ?? {
        id: 0,
        name: "",
        tool_pattern: "Bash",
        tool_match: "glob",
        arg_pattern: "",
        match_type: "regex",
        action: "ask",
        message: "",
        priority: 0,
        enabled: true,
        timeout_enabled: true,
        timeout_seconds: 600,
        timeout_action: "deny",
      },
    );
  }
  const matches = rules.filter((r) =>
    [r.name, r.tool_pattern, r.arg_pattern, r.action].join(" ").toLowerCase().includes(filter.toLowerCase()),
  );
  return (
    <div className="space-y-3 text-sm">
      <div className="flex flex-wrap items-center gap-3">
        <Input
          type="search"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
          className="max-w-sm"
          placeholder={t("筛选名称、工具或参数", "Filter rules, tools or arguments")}
        />
        <span>
          {matches.length} / {rules.length}
        </span>
        <Button className="ml-auto" disabled={busy} onClick={() => start()}>
          {t("新增规则", "Add rule")}
        </Button>
      </div>
      <p className="text-muted-foreground text-xs">
        {t(
          "规则对所有领域生效。优先级高的先匹配，同级按 ID 升序。首条命中即生效。",
          "Rules apply across all domains and run from highest priority to lowest, then by ascending ID. First match wins.",
        )}
      </p>
      {!draft && error && (
        <p className="text-destructive" role="alert">
          {error}
        </p>
      )}
      <Dialog
        open={!!draft}
        onOpenChange={(open) => {
          if (!open && !busy) {
            setError("");
            setDraft(undefined);
          }
        }}
      >
        <DialogContent className="sm:max-w-2xl" aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>{draft?.id ? t("编辑规则", "Edit rule") : t("新增规则", "Add rule")}</DialogTitle>
          </DialogHeader>
          {draft && (
            <form
              className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3"
              onSubmit={(e) => {
                e.preventDefault();
                void mutate(() => saveApprovalRule(draft, draft.id), true);
              }}
            >
              <label htmlFor="approval-name">
                {copy.ruleName}
                <Input
                  id="approval-name"
                  required
                  value={draft.name}
                  onChange={(e) => edit({ name: e.target.value })}
                />
              </label>
              <label htmlFor="approval-priority">
                {t("优先级", "Priority")}
                <Input
                  id="approval-priority"
                  type="number"
                  min={-2147483648}
                  max={2147483748}
                  required
                  value={draft.priority}
                  onChange={(e) => edit({ priority: Number(e.target.value) })}
                />
              </label>
              <label>
                {t("工具匹配方式", "Tool matching")}
                <select
                  className={field}
                  value={draft.tool_match}
                  onChange={(e) => edit({ tool_match: e.target.value as ApprovalRule["tool_match"] })}
                >
                  <option value="glob">{t("通配符，逗号分隔", "Glob, comma-separated")}</option>
                  <option value="string">{t("包含字符串", "Contains")}</option>
                  <option value="regex">{t("正则表达式", "Regex")}</option>
                </select>
              </label>
              <label htmlFor="approval-tool_pattern" className="lg:col-span-2">
                {copy.toolPattern}
                <Input
                  id="approval-tool_pattern"
                  required
                  value={draft.tool_pattern}
                  onChange={(e) => edit({ tool_pattern: e.target.value })}
                />
              </label>
              <label>
                {t("参数匹配方式", "Argument matching")}
                <select
                  className={field}
                  value={draft.match_type}
                  onChange={(e) => edit({ match_type: e.target.value as ApprovalRule["match_type"] })}
                >
                  {draft.match_type === "legacy" && <option value="legacy">{t("兼容旧规则", "Legacy")}</option>}
                  <option value="regex">{t("正则表达式", "Regex")}</option>
                  <option value="string">{t("包含字符串", "Contains")}</option>
                </select>
              </label>
              <label htmlFor="approval-arg_pattern" className="lg:col-span-2">
                {t("参数模式，留空匹配全部", "Argument pattern, blank matches all")}
                <Input
                  id="approval-arg_pattern"
                  value={draft.arg_pattern ?? ""}
                  onChange={(e) => edit({ arg_pattern: e.target.value })}
                />
              </label>
              <label>
                {copy.action}
                <select
                  className={field}
                  value={draft.action}
                  onChange={(e) => edit({ action: e.target.value as ApprovalRule["action"] })}
                >
                  {["ask", "allow", "deny"].map((v) => (
                    <option key={v}>{v}</option>
                  ))}
                </select>
              </label>
              <label htmlFor="approval-message" className="lg:col-span-2">
                {t("自定义提示", "Decision message")}
                <Input
                  id="approval-message"
                  value={draft.message}
                  onChange={(e) => edit({ message: e.target.value })}
                />
              </label>
              {draft.action === "ask" && (
                <>
                  <label className="flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={draft.timeout_enabled}
                      onChange={(e) => edit({ timeout_enabled: e.target.checked })}
                    />
                    {t("启用审批超时", "Limit wait time")}
                  </label>
                  {draft.timeout_enabled && (
                    <>
                      <label htmlFor="approval-timeout_seconds">
                        {t("等待秒数", "Wait seconds")}
                        <Input
                          id="approval-timeout_seconds"
                          type="number"
                          min={1}
                          max={31536000}
                          required
                          value={draft.timeout_seconds}
                          onChange={(e) => edit({ timeout_seconds: Number(e.target.value) })}
                        />
                      </label>
                      <label>
                        {t("超时处理", "On timeout")}
                        <select
                          className={field}
                          value={draft.timeout_action}
                          onChange={(e) => edit({ timeout_action: e.target.value as "allow" | "deny" })}
                        >
                          <option>deny</option>
                          <option>allow</option>
                        </select>
                      </label>
                    </>
                  )}
                </>
              )}
              {error && (
                <p className="col-span-full text-destructive" role="alert">
                  {error}
                </p>
              )}
              <DialogFooter className="col-span-full items-center">
                <label className="mr-auto flex items-center gap-2">
                  <input
                    type="checkbox"
                    checked={draft.enabled}
                    onChange={(e) => edit({ enabled: e.target.checked })}
                  />
                  {t("启用", "Enabled")}
                </label>
                <Button
                  type="button"
                  variant="outline"
                  disabled={busy}
                  onClick={() => {
                    setError("");
                    setDraft(undefined);
                  }}
                >
                  {t("取消", "Cancel")}
                </Button>
                <Button type="submit" disabled={busy || !draft.name.trim()}>
                  {consoleCopy[locale].save}
                </Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>
      <div className="divide-y rounded-xl border bg-card">
        {matches.map((r) => (
          <div className="flex flex-wrap items-center gap-3 p-3" key={r.id}>
            <div className="min-w-48 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <Badge variant="outline">{r.priority}</Badge>
                <strong className="break-all">{r.name}</strong>
                <Badge variant={r.enabled ? ruleVariant(r.action) : "outline"}>{r.action}</Badge>
              </div>
              <p className="break-all text-muted-foreground text-xs">
                {r.tool_pattern} {r.arg_pattern && <code> · {r.arg_pattern}</code>}
              </p>
            </div>
            <div className="flex items-center gap-1">
              <Button size="sm" variant="ghost" disabled={busy} onClick={() => start(r)}>
                {t("编辑", "Edit")}
              </Button>
              <Button
                size="sm"
                variant="outline"
                disabled={busy || draft?.id === r.id}
                onClick={() => void mutate(() => saveApprovalRule({ ...r, enabled: !r.enabled }, r.id))}
              >
                {r.enabled ? t("停用", "Disable") : t("启用", "Enable")}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                className="text-destructive"
                disabled={busy || draft?.id === r.id}
                onClick={() => {
                  if (confirm(`${t("确认删除规则 ", "Delete rule ") + r.name}?`))
                    void mutate(() => deleteApprovalRule(r.id));
                }}
              >
                {t("删除", "Delete")}
              </Button>
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}
