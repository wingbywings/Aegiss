"use client";

import { useEffect, useState } from "react";

import { ChevronDown, ListChecks } from "lucide-react";

import { type Scope, ScopeSummary } from "@/components/console/knowledge-scope";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useLocale } from "@/lib/locale";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

type Pair = { hi: number; lo: number };
type Details = {
  subject: string;
  kind: string;
  predicate: string;
  object: string | null;
  scope: Scope;
  starts_at: string | null;
  expires_at: string | null;
};
type Finding = Pair & {
  local_kind: "conflict" | "duplicate" | "ambiguous" | "wording" | null;
  ai_checked: boolean;
  hi_details: Details;
  lo_details: Details;
  kind: "none" | "conflict" | "duplicate" | "scope" | "evolution";
  reason: string;
  suggestion: string;
  confidence: number;
  hi_body: string;
  lo_body: string;
  hi_scope: string;
  lo_scope: string;
  remaining: number;
};
type Run = {
  id: number;
  origin: "manual" | "change" | "daily" | "weekly";
  target?: number;
  state: "queued" | "running" | "failed" | "cancelled" | "done";
  ai_enabled: boolean;
  local_findings: number | null;
  compared: number;
  created_at: string;
};
type Overview = {
  ai_enabled: boolean;
  manual: boolean;
  calls: number;
  daily_limit: number;
  token_limit: number;
  estimated_tokens: number;
  runs: Run[];
  findings: Finding[];
};

export function useKnowledgeAudit(root: string | undefined) {
  const { locale } = useLocale();
  const [data, set] = useState<Overview>();
  const [open, expand] = useState(false);
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  const [offline, unavailable] = useState(false);
  const [pages, page] = useState<Pair[]>([]);
  const [version, bump] = useState(0);
  const path = root && `${root}/audit`;
  useEffect(() => {
    if (!path) {
      set(undefined);
      return;
    }
    const controller = new AbortController();
    const cursor = pages.at(-1);
    const url = path + (cursor ? `?before=${cursor.hi}&id=${cursor.lo}` : "");
    let timer: ReturnType<typeof setTimeout>;
    let active = false;
    async function load() {
      try {
        const value = await runtimeFetch<Overview>(url, {
          signal: controller.signal,
          cache: version ? "reload" : "no-store",
        });
        if (!controller.signal.aborted) {
          active = value.runs.some((r) => r.state === "queued" || r.state === "running");
          set(value);
          unavailable(false);
        }
      } catch {
        if (!controller.signal.aborted) unavailable(true);
      } finally {
        if (!controller.signal.aborted) timer = setTimeout(load, active ? 3500 : 30000);
      }
    }
    void load();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [path, version, pages]);
  async function act(target: number | Pair) {
    if (!path || busy) return;
    wait(true);
    fail("");
    expand(true);
    try {
      if (typeof target === "number") {
        await runtimeMutate(path, { target });
        page([]);
      } else {
        await runtimeMutate(`${path}/dismiss`, { hi: target.hi, lo: target.lo });
      }
    } catch (e) {
      const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
      fail(
        e instanceof RuntimeAPIError && e.status === 409
          ? t("巡检已在队列中或记忆已变更。", "Already queued or memory changed.")
          : t("操作失败，请检查巡检设置后重试。", "Check your settings and try again."),
      );
    } finally {
      bump((n) => n + 1);
      wait(false);
    }
  }
  const canRunManually = Boolean(path && data?.manual);
  return {
    open,
    expand,
    busy,
    data,
    canRunManually,
    error,
    offline,
    pages,
    page,
    act,
    refresh: () => bump((n) => n + 1),
  };
}

export function KnowledgeAudit({
  audit,
  inspect,
}: {
  audit: ReturnType<typeof useKnowledgeAudit>;
  inspect: (id: number) => void;
}) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const { open, expand, busy, data, error, offline, pages, page, act, refresh } = audit;
  const localKinds = {
    conflict: t("结构化冲突", "Structural conflict"),
    duplicate: t("相同结论", "Same statement"),
    ambiguous: t("实体待区分", "Ambiguous entity"),
    wording: t("类型或关系写法不同", "Different wording"),
  };
  const kinds = {
    none: t("未发现明确问题", "No clear issue"),
    conflict: t("疑似冲突", "Possible conflict"),
    duplicate: t("疑似重复", "Possible duplicate"),
    scope: t("条件差异", "Different scope"),
    evolution: t("时间演进", "Change over time"),
  };
  const states = {
    queued: t("排队中", "Queued"),
    running: t("巡检中", "Running"),
    cancelled: t("已取消", "Cancelled"),
    failed: t("失败，请检查助手模型", "Failed. Check the memory model"),
    done: t("已完成", "Done"),
  };
  const origins = {
    change: t("变更", "Change"),
    manual: t("手动", "Manual"),
    weekly: t("每周全量", "Weekly"),
    daily: t("每日增量", "Daily"),
  };
  const findings = data?.findings ?? [];
  const remaining = findings[0]?.remaining ?? 0;
  return (
    <section className="rounded-xl border border-amber-200/80 bg-amber-50/70 px-3 dark:border-amber-400/25 dark:bg-amber-500/10">
      <div className="flex flex-wrap items-center gap-2 py-2">
        <button
          type="button"
          className="mr-auto flex flex-wrap items-center gap-2 font-medium text-sm"
          aria-expanded={open}
          onClick={() => {
            expand(!open);
            if (!open) refresh();
          }}
        >
          <ListChecks className="size-4" />
          {t("记忆质量巡检", "Memory quality checks")}
          {data && (
            <span className="font-normal text-muted-foreground text-xs">
              {data.ai_enabled ? t("基础检查 + AI 深度检查", "Local + AI") : t("仅基础检查", "Local only")}
            </span>
          )}
          {remaining > 0 && (
            <Badge variant="secondary">
              {t("待处理", "Review")} · {remaining}
            </Badge>
          )}
          <ChevronDown className={open ? "size-4 rotate-180" : "size-4"} />
        </button>
        {audit.canRunManually && (
          <Button size="sm" variant="outline" disabled={busy} onClick={() => void act(0)}>
            {t("巡检整个领域", "Check domain")}
          </Button>
        )}
      </div>
      {offline && (
        <p role="alert" className="pb-2 text-destructive">
          {t("无法读取巡检状态", "Check status unavailable")}
        </p>
      )}
      {open && (
        <div className="space-y-3 border-t py-3">
          {error && (
            <p role="alert" className="text-destructive">
              {error}
            </p>
          )}
          <div className="flex flex-wrap items-center justify-between gap-2 text-muted-foreground text-xs">
            <p>
              {t(
                "同一对记忆只列一次。AI 建议和忽略提醒都不会改变召回。",
                "Each pair appears once. AI suggestions and dismissals leave recall unchanged.",
              )}
            </p>
            <Button size="xs" variant="ghost" onClick={refresh}>
              {t("刷新巡检", "Refresh checks")}
            </Button>
          </div>
          {data && (
            <>
              {data.ai_enabled && (
                <div className="flex flex-wrap items-center gap-2 text-xs">
                  {t("今日 AI 批次", "AI batches today")} · {data.calls} / {data.daily_limit}
                  <span>
                    {t("估算 Token", "Estimated tokens")} · {data.estimated_tokens.toLocaleString()}{" "}
                    {data.token_limit > 0 ? `/ ${data.token_limit.toLocaleString()}` : ""}
                  </span>
                  {(data.calls >= data.daily_limit ||
                    (data.token_limit > 0 && data.estimated_tokens >= data.token_limit)) && (
                    <span>
                      {t("AI 达到限额，明日继续。基础检查照常运行。", "AI resumes tomorrow. Local checks continue.")}
                    </span>
                  )}
                </div>
              )}
              {data.runs.map((r) => (
                <div key={r.id} className="flex flex-wrap gap-x-3 text-muted-foreground text-xs">
                  <span>
                    {origins[r.origin]} {r.target ? `#${r.target}` : ""}
                  </span>
                  <span className={r.state === "failed" ? "text-destructive" : "text-foreground"}>
                    {states[r.state]}
                  </span>
                  {r.local_findings !== null && (
                    <span>
                      {t("本地发现", "Local findings")} · {r.local_findings}
                    </span>
                  )}
                  {r.ai_enabled && (
                    <span>
                      {t("AI 已比较", "AI pairs checked")} · {r.compared}
                    </span>
                  )}
                  <time>{new Date(r.created_at).toLocaleString()}</time>
                </div>
              ))}
              <h3 className="font-medium">{t("待处理", "Review queue")}</h3>
              {!findings.length && (
                <p className="text-muted-foreground">{t("暂无待复核项", "No findings to review")}</p>
              )}
              {findings.map((f) => (
                <div key={`${f.hi}-${f.lo}`} className="wrap-anywhere space-y-3 rounded-lg border bg-card p-3">
                  <div className="flex flex-wrap items-center gap-2 text-xs">
                    {f.local_kind && (
                      <Badge variant={f.local_kind === "conflict" ? "destructive" : "outline"}>
                        {t("基础检查", "Local")} · {localKinds[f.local_kind]}
                      </Badge>
                    )}
                    {f.ai_checked && (
                      <>
                        <Badge variant={f.kind === "conflict" ? "destructive" : "secondary"}>
                          {f.local_kind === "conflict" ? t("AI 复核", "AI review") : t("AI 深度检查", "AI check")} ·{" "}
                          {kinds[f.kind]}
                        </Badge>
                        {t("模型置信度", "Model confidence")} {f.confidence}%
                      </>
                    )}
                  </div>
                  <div className="grid gap-2 sm:grid-cols-2">
                    {(["hi", "lo"] as const).map((side) => {
                      const { subject, kind, predicate, object, ...conditions } = f[`${side}_details`];
                      return (
                        <div key={side} className="min-w-0 space-y-1 rounded-md bg-muted/50 p-2">
                          <button
                            type="button"
                            className="text-xs underline"
                            onClick={() => {
                              inspect(f[side]);
                              expand(false);
                            }}
                          >
                            {t("查看与处理", "Review entry")} #{f[side]}
                          </button>
                          <p className="text-muted-foreground text-xs">
                            {subject} ({kind}) · {predicate} {object}
                          </p>
                          <p className="whitespace-pre-wrap">{f[`${side}_body`]}</p>
                          <ScopeSummary item={{ ...conditions, applies: f[`${side}_scope`] }} full />
                        </div>
                      );
                    })}
                  </div>
                  {f.reason && <p>{f.reason}</p>}
                  {f.suggestion && (
                    <p className="text-muted-foreground">
                      {t("建议", "Suggestion")} · {f.suggestion}
                    </p>
                  )}
                  {f.local_kind === "conflict" && (
                    <p className="text-muted-foreground text-xs">
                      {t(
                        "这两条已暂停召回。请核对原文和适用条件，修订或撤回有误的记忆。",
                        "Recall is paused for both entries. Check their conditions and revise or withdraw inaccurate memories.",
                      )}
                    </p>
                  )}
                  <div className="flex flex-wrap gap-2">
                    {f.local_kind === "conflict" && !f.ai_checked && data.ai_enabled && audit.canRunManually && (
                      <Button
                        size="sm"
                        disabled={
                          busy ||
                          data.runs.some(
                            (r) =>
                              (r.state === "queued" || r.state === "running") &&
                              (!r.target || r.target === f.hi || r.target === f.lo),
                          )
                        }
                        onClick={() => void act(f.hi)}
                      >
                        {t("巡检并复核冲突", "Check and reassess conflicts")} #{f.hi}
                      </Button>
                    )}
                    <Button variant="outline" size="sm" disabled={busy} onClick={() => void act(f)}>
                      {t("保留两条，不再提醒此版本组合", "Keep both and dismiss this pair")}
                    </Button>
                  </div>
                </div>
              ))}
              <div className="flex gap-2">
                {pages.length > 0 && (
                  <Button size="sm" variant="outline" onClick={() => page(pages.slice(0, -1))}>
                    {t("上一组", "Previous findings")}
                  </Button>
                )}
                {remaining > findings.length && (
                  <Button size="sm" variant="outline" onClick={() => page([...pages, findings[findings.length - 1]])}>
                    {t("下一组", "Next findings")}
                  </Button>
                )}
              </div>
            </>
          )}
        </div>
      )}
    </section>
  );
}
