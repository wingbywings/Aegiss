"use client";

import { useEffect, useState } from "react";

import { useSearchParams } from "next/navigation";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import {
  type ApprovalPage,
  type ApprovalRequest,
  approvalDetail,
  approvalExecution,
  decideApprovalRequest,
  type ExecutionFocus,
  getApprovals,
  pendingApprovalsByWorker,
} from "@/lib/runtime-api";

import { useConsoleContext } from "./console-shell";

const statusVariant = {
  pending: "destructive",
  approved: "default",
  denied: "secondary",
  expired: "secondary",
} as const;
export function ApprovalRecords({
  requests,
  onChanged,
}: {
  requests: ApprovalRequest[];
  onChanged: () => Promise<void>;
}) {
  const { locale } = useLocale();
  const copy = consoleCopy[locale].approvals;
  const [notes, setNotes] = useState<Record<number, string>>({});
  const [busyId, setBusyId] = useState<number | null>(null);
  const [error, setError] = useState("");

  async function decide(id: number, decision: "approve" | "deny") {
    setBusyId(id);
    setError("");
    try {
      await decideApprovalRequest(id, decision, notes[id] || "");
      await onChanged();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusyId(null);
    }
  }

  return (
    <div className="space-y-3">
      {error && <p className="rounded-md bg-destructive/10 px-3 py-2 text-destructive text-xs">{error}</p>}
      {requests.length === 0 ? (
        <p className="py-6 text-center text-muted-foreground text-sm">{consoleCopy[locale].emptyState}</p>
      ) : (
        requests.map((req) => (
          <div key={req.id} className="space-y-2.5 rounded-xl border bg-card p-4 text-sm">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-mono text-muted-foreground text-xs">#{req.id}</span>
                <Badge variant="outline">{req.tool}</Badge>
                <span className="text-muted-foreground text-xs">
                  {req.project_id
                    ? (locale === "zh" ? "领域" : "Domain") + " #" + req.project_id
                    : locale === "zh"
                      ? "无领域"
                      : "No domain"}
                </span>
                <span>
                  {req.decision_source === "turbo" ? (
                    <Badge
                      variant="secondary"
                      className="bg-amber-100 text-amber-900 dark:bg-amber-950 dark:text-amber-200"
                    >
                      {locale === "zh" ? "Turbo 自动放行" : "Turbo auto"}
                    </Badge>
                  ) : (
                    req.decision_source
                  )}
                </span>
                {req.exploration_id && (
                  <a
                    className="underline"
                    href={`/tasks/?project=${req.project_id}&id=${req.exploration_id}&tab=intercept&approval=${req.id}`}
                  >
                    {locale === "zh" ? "任务" : "Task"} #{req.exploration_id}
                  </a>
                )}
                {req.conversation_id && (
                  <a
                    className="underline"
                    href={`/chat/?project=${req.project_id ?? ""}&conversation=${req.conversation_id}&approval=${req.id}`}
                  >
                    {locale === "zh" ? "会话" : "Chat"} #{req.conversation_id}
                  </a>
                )}
                <span className="text-muted-foreground text-xs">@{req.worker}</span>
                <Badge variant={statusVariant[req.status]}>{req.status}</Badge>
              </div>
              <span className="text-muted-foreground text-xs">{new Date(req.created_at).toLocaleString()}</span>
            </div>
            {req.reason && <p className="text-muted-foreground text-xs">{req.reason}</p>}
            <pre className="max-h-40 overflow-auto whitespace-pre-wrap rounded-md bg-muted/45 p-2.5 font-mono text-xs">
              {typeof req.input === "string" ? req.input : JSON.stringify(req.input, null, 2)}
            </pre>
            <ApprovalAudit key={req.id + req.status} id={req.id} />
            {req.status === "pending" ? (
              <div className="flex flex-wrap items-center gap-2">
                <Input
                  value={notes[req.id] ?? ""}
                  onChange={(e) => setNotes((prev) => ({ ...prev, [req.id]: e.target.value }))}
                  placeholder={locale === "zh" ? "审批备注（可选）" : "Decision note (optional)"}
                  className="h-8 flex-1 text-xs"
                />
                <Button size="sm" disabled={busyId === req.id} onClick={() => decide(req.id, "approve")}>
                  {copy.approve}
                </Button>
                <Button
                  size="sm"
                  variant="destructive"
                  disabled={busyId === req.id}
                  onClick={() => decide(req.id, "deny")}
                >
                  {copy.deny}
                </Button>
              </div>
            ) : (
              req.decision_note && (
                <p className="text-muted-foreground text-xs">
                  {locale === "zh" ? "备注：" : "Note: "}
                  {req.decision_note}
                </p>
              )
            )}
          </div>
        ))
      )}
    </div>
  );
}

function ApprovalAudit({ id }: { id: number }) {
  const { locale } = useLocale();
  const zh = locale === "zh";
  const [open, setOpen] = useState(false);
  const [item, setItem] = useState<ApprovalRequest>();
  const [error, setError] = useState("");
  const load = () => {
    setError("");
    void approvalDetail(id)
      .then(setItem)
      .catch((e) => setError(String(e)));
  };
  const audit = item?.audit;
  useEffect(() => {
    if (!open || audit?.execution_status !== "awaiting_result") return;
    const timer = setTimeout(() => {
      void approvalDetail(id)
        .then(setItem)
        .catch((e) => setError(String(e)));
    }, 2000);
    return () => clearTimeout(timer);
  }, [id, audit, open]);
  return (
    <details
      className="text-xs"
      onToggle={(e) => {
        setOpen(e.currentTarget.open);
        if (e.currentTarget.open) load();
      }}
    >
      <summary className="cursor-pointer text-muted-foreground">
        {zh ? "审计详情与执行结果" : "Audit and execution result"}
      </summary>
      {error && <p role="alert">{error}</p>}
      {item && (
        <div className="mt-2 space-y-2">
          <div className="flex flex-wrap items-center gap-2">
            <Badge variant="outline">{audit?.execution_status ?? (zh ? "旧记录" : "Legacy")}</Badge>
            {audit?.effective_action && <span>{audit.effective_action}</span>}
            {audit?.rule_name}
            <Button size="sm" variant="ghost" onClick={load}>
              {zh ? "刷新" : "Refresh"}
            </Button>
          </div>
          {item.judge_attempts?.map((row) => (
            <div className="flex flex-wrap gap-2 rounded border p-2 tabular-nums" key={row.attempt}>
              <strong>
                #{row.attempt} {row.model}
              </strong>
              <span>{row.failure ?? row.status}</span>
              <span>{row.phase}</span>
              <span>{row.latency_ms} ms</span>
              <span>
                ↑ {row.input_tokens} ↓ {row.output_tokens}
              </span>
              <span>{new Date(row.created_at).toLocaleString()}</span>
            </div>
          ))}
          {audit?.jev_verdict && (
            <div className="space-y-1">
              <strong>
                {zh ? "Jev 原始裁决" : "Jev verdict"} · {audit.jev_verdict.choice}
              </strong>
              <p>
                {zh ? "置信度" : "Confidence"} {audit.jev_verdict.confidence} ·{" "}
                {Object.entries(audit.jev_verdict.probabilities)
                  .map(([name, p]) => `${name} ${p}`)
                  .join(" · ")}
              </p>
            </div>
          )}
          {audit?.jev_request && (
            <details>
              <summary className="cursor-pointer font-medium">
                {zh ? "Jev 实际请求体" : "Jev request body"}
                {audit.phase !== "response" && (zh ? "（未确认响应）" : " (response unconfirmed)")}
              </summary>
              <pre className="max-h-80 overflow-auto whitespace-pre-wrap break-all">{audit.jev_request}</pre>
            </details>
          )}
          {audit?.output && (
            <pre className="max-h-72 overflow-auto whitespace-pre-wrap break-all rounded bg-muted p-3">
              {audit.output}
              {audit.output_truncated ? "…" : ""}
            </pre>
          )}
          {audit && (
            <pre className="max-h-96 overflow-auto whitespace-pre-wrap break-all">
              {JSON.stringify({ ...audit, output: undefined, jev_request: undefined }, null, 2)}
            </pre>
          )}
        </div>
      )}
    </details>
  );
}

export function PendingApprovals({
  project = "",
  task,
  onChanged,
}: {
  project?: string;
  task?: number;
  onChanged?: () => Promise<void> | void;
}) {
  const { eventTick, refreshGlobal } = useConsoleContext();
  const { locale } = useLocale();
  const zh = locale === "zh";
  const [data, setData] = useState<ApprovalPage>();
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  // biome-ignore lint/correctness/useExhaustiveDependencies: reload pending queue on global events and decisions
  useEffect(() => {
    const ac = new AbortController();
    void getApprovals(
      {
        status: "pending",
        page: "1",
        size: "50",
        project_id: project,
        exploration_id: task ? String(task) : "",
      },
      ac.signal,
    )
      .then((v) => {
        if (ac.signal.aborted) return;
        setError("");
        setData(v);
      })
      .catch((e) => {
        if (!ac.signal.aborted) setError(String(e));
      });
    return () => ac.abort();
  }, [project, task, eventTick, revision]);

  if (error) {
    return (
      <p role="alert" className="text-destructive text-sm">
        {error}
      </p>
    );
  }
  if (!data) {
    return <p className="py-4 text-center text-muted-foreground text-sm">{consoleCopy[locale].loading}</p>;
  }
  if (data.items.length === 0) {
    return (
      <p className="py-4 text-center text-muted-foreground text-sm">
        {zh ? "当前任务暂无待处理审批。" : "No pending approvals for this task."}
      </p>
    );
  }
  return (
    <div className="space-y-3">
      <ApprovalRecords
        requests={data.items}
        onChanged={async () => {
          setRevision((n) => n + 1);
          await refreshGlobal();
          await onChanged?.();
        }}
      />
      {data.total > data.items.length && (
        <p className="text-right text-muted-foreground text-xs">
          {zh
            ? `共 ${data.total} 条待审批，当前显示最新 ${data.items.length} 条`
            : `Showing latest ${data.items.length} of ${data.total} pending approvals`}
        </p>
      )}
    </div>
  );
}

export function ApprovalHistory({
  project = "",
  task,
  onChanged,
}: {
  project?: string;
  task?: number;
  onChanged?: () => Promise<void> | void;
}) {
  const { eventTick, refreshGlobal } = useConsoleContext();
  const { locale } = useLocale();
  const zh = locale === "zh";
  const [data, setData] = useState<ApprovalPage>();
  const [page, setPage] = useState(1);
  const [workers, setWorkers] = useState<Record<string, number>>({});
  const [filter, setFilter] = useState({ status: "", source: "", q: "", from: "", to: "" });
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  const size = 20;
  // biome-ignore lint/correctness/useExhaustiveDependencies: refresh worker totals on decisions
  useEffect(() => {
    const ac = new AbortController();
    setWorkers({});
    void pendingApprovalsByWorker(project, task, ac.signal)
      .then((r) => {
        if (!ac.signal.aborted) setWorkers(r.workers);
      })
      .catch(() => {
        if (!ac.signal.aborted) setWorkers({});
      });
    return () => ac.abort();
  }, [project, task, eventTick, revision]);
  function change(patch: Partial<typeof filter>) {
    setFilter({ ...filter, ...patch });
    setPage(1);
  }
  // biome-ignore lint/correctness/useExhaustiveDependencies: reload after global events and decisions
  useEffect(() => {
    const ac = new AbortController();
    if (filter.from && filter.to && filter.from > filter.to) {
      setError(zh ? "起始日期不能晚于结束日期。" : "Start date must precede the end date.");
      setData(undefined);
      return;
    }
    const timer = setTimeout(
      () => {
        void getApprovals(
          {
            ...filter,
            page: String(page),
            size: String(size),
            project_id: project,
            exploration_id: task ? String(task) : "",
          },
          ac.signal,
        )
          .then((v) => {
            if (ac.signal.aborted) return;
            setError("");
            setError("");
            setData(v);
            if (!v.items.length && page > 1) setPage(Math.max(1, Math.ceil(v.total / size)));
          })
          .catch((e) => {
            if (!ac.signal.aborted) setError(String(e));
          });
      },
      filter.q ? 200 : 0,
    );
    return () => {
      clearTimeout(timer);
      ac.abort();
    };
  }, [filter, project, task, page, eventTick, revision, zh]);
  const cls = "h-9 rounded-md border bg-background px-2";
  return (
    <div className="space-y-3 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <Input
          className="min-w-44 flex-1"
          type="search"
          placeholder={zh ? "搜索工具、规则、参数或备注" : "Search tools, rules, arguments or notes"}
          value={filter.q}
          onChange={(e) => change({ q: e.target.value })}
        />
        <select
          aria-label={zh ? "状态" : "Status"}
          className={cls}
          value={filter.status}
          onChange={(e) => change({ status: e.target.value })}
        >
          <option value="">{zh ? "全部状态" : "All statuses"}</option>
          {["pending", "approved", "denied", "expired"].map((v) => (
            <option key={v}>{v}</option>
          ))}
        </select>
        <select
          aria-label={zh ? "来源" : "Source"}
          className={cls}
          value={filter.source}
          onChange={(e) => change({ source: e.target.value })}
        >
          <option value="">{zh ? "全部来源" : "All sources"}</option>
          {["rule", "manual", "model", "turbo", "timeout", "canceled"].map((v) => (
            <option key={v} value={v}>
              {v === "turbo" ? (zh ? "Turbo 自动放行" : "Turbo auto") : v}
            </option>
          ))}
        </select>
        <label className="flex items-center gap-1 text-xs">
          {zh ? "起始日期 UTC" : "From UTC"}
          <input className={cls} type="date" value={filter.from} onChange={(e) => change({ from: e.target.value })} />
        </label>
        <label className="flex items-center gap-1 text-xs">
          {zh ? "结束日期 UTC" : "To UTC"}
          <input className={cls} type="date" value={filter.to} onChange={(e) => change({ to: e.target.value })} />
        </label>
        <Button variant="ghost" onClick={() => change({ status: "", source: "", q: "", from: "", to: "" })}>
          {zh ? "重置筛选" : "Reset filters"}
        </Button>
        <Button variant="outline" onClick={() => change({ status: "pending", source: "", q: "", from: "", to: "" })}>
          {zh ? "待审批" : "Pending"} {data?.pending ?? 0}
        </Button>
      </div>
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
      {Object.keys(workers).length > 0 && (
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span>{zh ? "待审批分布" : "Pending by agent"}</span>
          {Object.entries(workers).map(([worker, count]) => (
            <Badge variant="outline" key={worker}>
              {worker || "—"} · {count}
            </Badge>
          ))}
        </div>
      )}
      {data && (
        <>
          <ApprovalRecords
            requests={data.items}
            onChanged={async () => {
              setRevision((n) => n + 1);
              await refreshGlobal();
              await onChanged?.();
            }}
          />
          <div className="flex items-center justify-end gap-3">
            <span>
              {data.total} {zh ? "条记录" : "records"}
            </span>
            <Button variant="outline" size="sm" disabled={page <= 1} onClick={() => setPage(page - 1)}>
              {zh ? "上一页" : "Previous"}
            </Button>
            {page} / {Math.max(1, Math.ceil(data.total / size))}
            <Button variant="outline" size="sm" disabled={page * size >= data.total} onClick={() => setPage(page + 1)}>
              {zh ? "下一页" : "Next"}
            </Button>
          </div>
        </>
      )}
    </div>
  );
}

// Fetch the immutable run/tool pair even if the source transcript is paginated.
export function ApprovalFocus({ task, conversation }: { task?: number; conversation?: number }) {
  const zh = useLocale().locale === "zh";
  const id = Number(useSearchParams().get("approval"));
  const [row, setRow] = useState<ExecutionFocus>();
  const [missing, setMissing] = useState(false);
  const [hidden, hide] = useState(0);
  useEffect(() => {
    if (!id || hidden === id) return;
    const ac = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    setMissing(false);
    setRow(undefined);
    async function load() {
      try {
        const result = await approvalExecution(id, ac.signal);
        if (ac.signal.aborted) return;
        if ((task && result.exploration_id !== task) || (conversation && result.conversation_id !== conversation))
          return;
        setRow(result);
        if (result.status === "awaiting_result" || result.status === "not_started") timer = setTimeout(load, 2000);
      } catch {
        if (!ac.signal.aborted) setMissing(true);
      }
    }
    void load();
    return () => {
      ac.abort();
      clearTimeout(timer);
    };
  }, [id, task, conversation, hidden]);
  if (!id || id === hidden) return null;
  if (missing)
    return (
      <p role="status" className="text-muted-foreground text-sm">
        {zh ? "没有可精确关联的执行记录，或来源已删除。" : "Exact execution unavailable or source deleted."}
      </p>
    );
  if (
    !row ||
    row.id !== id ||
    (task && row.exploration_id !== task) ||
    (conversation && row.conversation_id !== conversation)
  )
    return null;
  return (
    <section
      className="mb-4 max-h-80 space-y-2 overflow-auto rounded-xl border border-primary/40 bg-card p-3 text-xs"
      aria-label={zh ? "审批执行现场" : "Approval execution"}
    >
      <div className="flex flex-wrap items-center gap-2">
        <strong>
          {zh ? "审批" : "Approval"} #{row.id} · {row.tool}
        </strong>
        <Badge variant="secondary">{row.status}</Badge>
        <span>
          {row.worker} · {row.tool_use_id}
        </span>
        <Button className="ml-auto" size="sm" variant="ghost" onClick={() => hide(id)}>
          {zh ? "关闭" : "Close"}
        </Button>
      </div>
      <pre className="whitespace-pre-wrap break-all rounded bg-muted p-2">{JSON.stringify(row.input, null, 2)}</pre>
      {row.output && (
        <pre className="whitespace-pre-wrap break-all rounded bg-muted p-2">
          {row.output}
          {row.truncated ? "…" : ""}
        </pre>
      )}
    </section>
  );
}
