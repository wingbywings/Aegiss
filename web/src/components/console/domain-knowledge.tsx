"use client";

import { type FormEvent, useCallback, useEffect, useId, useMemo, useRef, useState } from "react";

import dynamic from "next/dynamic";
import Link from "next/link";

import {
  ArrowLeft,
  ArrowRight,
  BookOpen,
  BookOpenText,
  ChevronRight,
  ExternalLink,
  FileText,
  Filter,
  List,
  LoaderCircle,
  Network,
  Plus,
  Quote,
  RefreshCw,
  Search,
  Settings,
  Sparkles,
  X,
} from "lucide-react";

import { ListPager, ModuleBlock, ModuleCard, usePagedItems } from "@/components/console/detail-layout";
import { KnowledgeAudit, useKnowledgeAudit } from "@/components/console/knowledge-audit";
import type { KnowledgeGraphProps } from "@/components/console/knowledge-graph";
import {
  type Alignment,
  AlignmentDialog,
  needsReview,
  readScope,
  ScopeFields,
  ScopeSummary,
} from "@/components/console/knowledge-scope";
import {
  categories,
  MemoryAgent,
  type MemoryDraft,
  memoryCallError,
  requestMemoryDraft,
} from "@/components/console/memory-agent";
import { MemoryBatchReview } from "@/components/console/memory-batch-review";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { consoleCopy } from "@/lib/console-i18n";
import { recallReasons } from "@/lib/knowledge-copy";
import { useLocale } from "@/lib/locale";
import { DEFAULT_MEMORY_PAGE_SIZE, describeMemoryDetails, MEMORY_PAGE_SIZES, memoryPageState } from "@/lib/memory-list";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

type TaskQuality = {
  task_status: string;
  revision: number;
  current_revision: number;
  revisions: number[];
  research_version?: number;
  recalled_versions: number;
  cited_versions: number;
  linked_versions: number;
  corrections: number;
  pending_corrections: number;
  rows: {
    id: number;
    subject: string;
    predicate: string;
    recalls: number;
    reported: number;
    cited: number;
    provisional: number;
    linked: number;
    pending_corrections: number;
  }[];
  feedback: {
    id: number;
    version_id: number;
    kind: string;
    fact_id?: number;
    conclusion: string;
    reason?: string;
    correction?: string;
    candidate_id?: number;
    operator?: string;
    recall_use_id?: number;
    attempt_id?: number;
    grounded: boolean;
    provisional: boolean;
  }[];
};

function TaskKnowledgeQuality({
  task,
  finished,
  inspect,
}: {
  task: number;
  finished?: boolean;
  inspect: (id: number) => void;
}) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const [data, setData] = useState<TaskQuality>();
  const [failed, setFailed] = useState(false);
  const [refreshKey, refresh] = useState(0);
  const [revision, setRevision] = useState(0);
  const pagedRows = usePagedItems(data?.rows ?? [], `${task}-${revision}-${data?.rows.length ?? 0}`, 8);
  // biome-ignore lint/correctness/useExhaustiveDependencies: reload immediately on manual refresh
  useEffect(() => {
    const abort = new AbortController();
    const load = () =>
      runtimeFetch<TaskQuality>(
        `/api/v1/explorations/${task}/knowledge-quality${revision ? `?revision=${revision}` : ""}`,
        {
          signal: abort.signal,
          cache: "no-store",
        },
      )
        .then((result) => {
          if (!abort.signal.aborted) {
            setData(result);
            setFailed(false);
          }
        })
        .catch(() => {
          if (!abort.signal.aborted) setFailed(true);
        });
    void load();
    const timer = setInterval(load, finished ? 30000 : 7000);
    return () => {
      abort.abort();
      clearInterval(timer);
    };
  }, [task, finished, refreshKey, revision]);
  if (!data && !failed) return null;
  return (
    <div className="space-y-3 rounded-lg border p-3 text-sm">
      <div className="flex items-center justify-between gap-2">
        <strong>{t("本任务的记忆使用", "Memory use in this task")}</strong>
        <div className="flex flex-wrap items-center gap-2">
          {data && data.revisions.length > 1 && (
            <select
              aria-label={t("任务修订", "Task revision")}
              className="bg-background h-8 rounded-md border px-2 text-xs"
              value={revision}
              onChange={(event) => setRevision(Number(event.target.value))}
            >
              <option value={0}>
                {t("当前修订", "Current revision")} #{data.current_revision}
              </option>
              {data.revisions
                .filter((rev) => rev !== data.current_revision)
                .map((rev) => (
                  <option key={rev} value={rev}>
                    {t("历史修订", "Historical revision")} #{rev}
                  </option>
                ))}
            </select>
          )}
          <Button size="sm" variant="outline" onClick={() => refresh((n) => n + 1)}>
            <RefreshCw />
            {t("刷新", "Refresh")}
          </Button>
        </div>
      </div>
      {failed && <p role="alert">{t("记忆使用记录读取失败，请重试。", "Could not load memory use. Retry.")}</p>}
      {data && (
        <>
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
            {[
              [t("召回版本", "Recalled versions"), data.recalled_versions],
              [t("有证据的引用", "Evidence-backed citations"), data.cited_versions],
              [t("进入研究结果", "Linked to research result"), data.linked_versions],
              [t("纠错／冲突", "Corrections / conflicts"), data.corrections],
            ].map(([label, count]) => (
              <div className="rounded border p-2" key={label}>
                <div className="text-muted-foreground text-xs">{label}</div>
                <div className="font-semibold text-xl">{count}</div>
              </div>
            ))}
          </div>
          <p className="text-muted-foreground text-xs">
            {t(
              `按修订 #${data.revision} 统计。引用须关联本次召回、已完成尝试和观察事实。进入结果表示事实及对应回执或来源检查被已校验研究版本引用。`,
              `Counts cover revision #${data.revision}. Evidence-backed citations link a recall to a completed attempt and observed fact. Linked citations reference facts and matching receipts or source checks in the validated research result.`,
            )}
            {data.research_version ? ` · ${t("研究版本", "Research version")} #${data.research_version}` : ""}
            {data.pending_corrections ? ` · ${t("待审纠错", "Pending corrections")} ${data.pending_corrections}` : ""}
          </p>
          {!!data.rows.length && (
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="text-muted-foreground">
                  <tr>
                    <th>{t("记忆", "Memory")}</th>
                    <th>{t("召回", "Recalls")}</th>
                    <th>{t("引用", "Cited")}</th>
                    <th>{t("进入结果", "Linked")}</th>
                    <th>{t("待审纠错", "Pending corrections")}</th>
                  </tr>
                </thead>
                <tbody>
                  {pagedRows.items.map((row) => (
                    <tr key={row.id} className="border-t">
                      <td className="py-2">
                        <button type="button" className="text-left underline" onClick={() => inspect(row.id)}>
                          {row.subject} · {row.predicate} #{row.id}
                        </button>
                      </td>
                      <td>{row.recalls}</td>
                      <td>
                        {row.cited}
                        {row.provisional ? ` (+${row.provisional} ${t("进行中", "running")})` : ""}
                        {row.reported > row.cited + row.provisional
                          ? ` (+${row.reported - row.cited - row.provisional} ${t("未关联", "unlinked")})`
                          : ""}
                      </td>
                      <td>{row.linked}</td>
                      <td>{row.pending_corrections}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
              <ListPager
                page={pagedRows.page}
                pages={pagedRows.pages}
                total={pagedRows.total}
                onPage={pagedRows.setPage}
              />
            </div>
          )}
          {!!data.feedback.length && (
            <details>
              <summary className="cursor-pointer font-medium">
                {t("引用和纠错明细", "Citation and correction details")}
              </summary>
              <div className="mt-2 space-y-2">
                {data.feedback.map((item) => (
                  <div key={item.id} className="space-y-1 rounded border p-2">
                    <div className="flex flex-wrap gap-2">
                      <Badge variant="outline">
                        {item.kind === "cited"
                          ? t("引用", "Citation")
                          : item.kind === "correction"
                            ? t("纠错", "Correction")
                            : item.kind === "conflict"
                              ? t("冲突", "Conflict")
                              : item.kind}
                      </Badge>
                      <button className="underline" type="button" onClick={() => inspect(item.version_id)}>
                        #{item.version_id}
                      </button>
                      {item.fact_id && (
                        <span>
                          {t("事实", "Fact")} #{item.fact_id}
                        </span>
                      )}
                      {item.operator && (
                        <span className="text-muted-foreground">
                          {item.operator === "operator" ? t("人工审阅", "Operator review") : item.operator}
                        </span>
                      )}
                      {item.recall_use_id && (
                        <span className="text-muted-foreground">
                          {t("召回记录", "Recall record")} #{item.recall_use_id}
                        </span>
                      )}
                      <span className="text-muted-foreground">
                        {item.grounded
                          ? t("有本期证据", "Grounded")
                          : item.provisional
                            ? t("尝试进行中", "Attempt running")
                            : t("未关联本期证据", "Unlinked evidence")}
                      </span>
                    </div>
                    <p>{item.conclusion || item.reason}</p>
                    {item.correction && (
                      <p>
                        {t("建议修订", "Proposed correction")} · {item.correction}
                      </p>
                    )}
                    {item.candidate_id && (
                      <button type="button" className="underline" onClick={() => inspect(item.candidate_id!)}>
                        {t("审阅纠错候选", "Review correction candidate")} #{item.candidate_id}
                      </button>
                    )}
                  </div>
                ))}
              </div>
            </details>
          )}
        </>
      )}
    </div>
  );
}

function KnowledgeFeedbackPanel({ project, version, task }: { project: string; version: number; task?: number }) {
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const [rows, setRows] =
    useState<{ id: number; kind: string; conclusion?: string; reason?: string; correction?: string }[]>();
  const [correction, setCorrection] = useState("");
  const [fact, setFact] = useState("");
  const factInputId = useId();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState(false);
  useEffect(() => {
    runtimeFetch<typeof rows>(`/api/v1/projects/${project}/knowledge/${version}/feedback`)
      .then(setRows)
      .catch(() => setRows([]));
  }, [project, version]);
  return (
    <div className="space-y-2 rounded-lg border p-3">
      <strong>{t("结论反馈", "Conclusion feedback")}</strong>
      <p className="text-muted-foreground">
        {t(
          "召回不等于被结论引用。过期、冲突和纠正会保留原版本并进入审阅。",
          "Recall is not a citation. Expiry, conflict and correction keep the original version for review.",
        )}
      </p>
      {(rows ?? []).map((row) => (
        <p key={row.id}>
          {row.kind} · {row.conclusion || row.correction || row.reason}
        </p>
      ))}
      <Textarea
        value={correction}
        onChange={(e) => setCorrection(e.target.value)}
        placeholder={t("提交纠正", "Submit a correction")}
      />
      {task && (
        <label className="block text-xs" htmlFor={factInputId}>
          {t("本任务的观察事实编号（可选）", "Current observed fact ID (optional)")}
          <Input
            id={factInputId}
            type="number"
            min={1}
            value={fact}
            onChange={(e) => setFact(e.target.value)}
            placeholder={t("关联已完成尝试的事实", "Link a completed attempt's fact")}
          />
        </label>
      )}
      {error && (
        <p role="alert">
          {t(
            "纠错失败，请核对事实是否属于本任务、已确认并含成功回执。",
            "Correction failed. Check that the fact belongs to this task and has completed evidence.",
          )}
        </p>
      )}
      <Button
        size="sm"
        variant="outline"
        disabled={saving || !correction.trim()}
        onClick={() => {
          setSaving(true);
          setError(false);
          runtimeMutate(`/api/v1/projects/${project}/knowledge/${version}/feedback`, {
            kind: "correction",
            correction,
            reason: "user correction",
            ...(task && fact ? { exploration_id: task, fact_id: Number(fact) } : {}),
          })
            .then(async () => {
              setCorrection("");
              setFact("");
              setRows(await runtimeFetch<typeof rows>(`/api/v1/projects/${project}/knowledge/${version}/feedback`));
            })
            .catch(() => setError(true))
            .finally(() => setSaving(false));
        }}
      >
        {t("提交纠正并生成待审候选", "Submit correction for review")}
      </Button>
    </div>
  );
}

type Props = { project: string; task?: number; finished?: boolean };
type RecallReason = {
  hints?: string[];
  role_match?: boolean;
  predicate_match?: boolean;
  focus_match?: boolean;
  focus_hints?: string[];
  kind: string;
  label?: string;
  semantic?: number;
  character?: number;
};
type RecallStatus = {
  audit_enabled?: boolean;
  degraded?: boolean;
  mode: "basic" | "hybrid";
  model?: string;
  indexed?: number;
  total?: number;
  enabled: boolean;
};
type Extraction = { state: string; added: number; legacy: number };
type Entry = MemoryDraft & {
  sources?: { kind: string; id: number; revision: number; section?: string; digest?: string }[];
  reason?: RecallReason;
  id: number;
  version: number;
  prior?: number;
  merged_into?: number;
  truncated?: boolean;
  subject_id?: number;
  object_id?: number;
  state: string;
  status: string;
  source_task?: number;
  source_node?: number;
  artifact_id?: number;
  created_at: string;
};
const KnowledgeGraph = dynamic<KnowledgeGraphProps<Entry>>(() => import("./knowledge-graph"), {
  ssr: false,
  loading: () => <div className="min-h-[460px] animate-pulse rounded-xl border bg-muted/30" />,
});

type Receipt = {
  reason?: RecallReason;
  id: number;
  exploration_id?: number;
  conversation_id?: number;
  role: string;
  channel: string;
  created_at: string;
};
type Choice = Record<string, [string, string]>;
const states: Choice = {
  active: ["有效", "Active"],
  pending: ["待审阅", "Pending"],
  conflict: ["冲突", "Conflicts"],
  scheduled: ["尚未生效", "Scheduled"],
  expired: ["已过期", "Expired"],
  private: ["一次性例外", "Exceptions"],
  invalid: ["来源失效", "Invalid source"],
  withdrawn: ["已撤回", "Withdrawn"],
  rejected: ["已拒绝", "Rejected"],
  superseded: ["旧版本", "Superseded"],
  all: ["全部记录", "All records"],
};
const modes: Choice = {
  hybrid: ["综合搜索", "Hybrid"],
  text: ["全文搜索", "Full text"],
  vector: ["本地向量", "Local vector"],
  graph: ["知识图", "Knowledge graph"],
  summary: ["记忆摘要", "Summary"],
};
const selectClass = "h-9 max-w-full rounded-lg border bg-background px-2 text-sm";

function canManageVerifiedEntry(item: Entry) {
  return item.state === "verified" && item.status !== "expired";
}

function entryBadgeClass(status: string, graph: boolean) {
  if (graph || status === "active") {
    return "border-emerald-200/80 bg-emerald-500/10 text-emerald-700 dark:border-emerald-500/30 dark:bg-emerald-500/15 dark:text-emerald-300";
  }
  if (status === "pending") {
    return "border-amber-200/80 bg-amber-500/10 text-amber-700 dark:border-amber-500/30 dark:bg-amber-500/15 dark:text-amber-300";
  }
  return undefined;
}

function localTime(value?: string | null) {
  if (!value) return "";
  const d = new Date(value);
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
}

export function DomainKnowledge(props: Props) {
  return <KnowledgePanel key={[props.project, props.task].join("/")} {...props} />;
}

export function MemoryGuideLink({ project, editing }: { project: string; editing?: boolean }) {
  const { locale } = useLocale();
  return (
    <Button asChild size="sm" variant="outline">
      <Link
        href={project ? `/knowledge/guide/?project=${project}` : "/knowledge/guide/"}
        target={editing ? "_blank" : undefined}
      >
        <BookOpenText />
        {locale === "zh" ? "记忆功能介绍" : "Memory guide"}
        {editing && <ExternalLink aria-label={locale === "zh" ? "在新标签页打开" : "Opens in a new tab"} />}
      </Link>
    </Button>
  );
}

function KnowledgePanel(props: Props) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const { project } = props;
  const root = `/api/v1/projects/${project}/knowledge`;
  const settingsURL = `/settings/?tab=memory&project=${project}`;
  const [recall, setRecall] = useState<RecallStatus | null>();
  const recallRequest = useRef<AbortController | null>(null);
  const refreshRecall = useCallback(() => {
    recallRequest.current?.abort();
    const controller = new AbortController();
    recallRequest.current = controller;
    runtimeFetch<RecallStatus>(`${root}/recall`, { signal: controller.signal, cache: "no-store" })
      .then((value) => {
        if (!controller.signal.aborted) setRecall(value);
      })
      .catch(() => {
        if (!controller.signal.aborted) setRecall((current) => current ?? null);
      });
  }, [root]);
  useEffect(() => {
    refreshRecall();
    const interval = setInterval(refreshRecall, 15000);
    const channel = typeof BroadcastChannel !== "undefined" ? new BroadcastChannel(`${root}/recall`) : null;
    channel?.addEventListener("message", refreshRecall);
    window.addEventListener("focus", refreshRecall);
    return () => {
      channel?.close();
      recallRequest.current?.abort();
      clearInterval(interval);
      window.removeEventListener("focus", refreshRecall);
    };
  }, [refreshRecall, root]);

  return (
    <section id="knowledge-panel" className="min-w-0 space-y-4 text-sm">
      {recall === undefined && <p role="status">{t("正在读取记忆设置…", "Loading memory settings…")}</p>}
      {recall === null && (
        <div role="alert" className="flex flex-wrap items-center gap-2">
          {t("无法读取记忆设置。", "Could not load memory settings.")}
          <Button size="sm" variant="outline" onClick={refreshRecall}>
            {t("重试", "Retry")}
          </Button>
        </div>
      )}
      {recall && !recall.enabled && (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-500/40 bg-amber-500/5 px-4 py-3">
          <div role="status" className="space-y-1">
            <p className="font-semibold">{t("当前领域的记忆功能已关闭", "Memory is off for this domain")}</p>
            <p className="text-muted-foreground">
              {t(
                "任务和对话不会召回已有记忆。请在「记忆设置」中开启记忆召回。",
                "Tasks and chats won’t recall saved memories. Select “Enable recall” in Memory settings.",
              )}
            </p>
          </div>
          <Button asChild size="sm" variant="outline">
            <Link href={settingsURL}>
              {t("前往记忆设置", "Open memory settings")}
              <ArrowRight />
            </Link>
          </Button>
        </div>
      )}
      {recall?.enabled && (
        <KnowledgeContent
          {...props}
          root={root}
          settingsURL={settingsURL}
          recall={recall}
          refreshRecall={refreshRecall}
        />
      )}
    </section>
  );
}

type ContentProps = Props & {
  root: string;
  settingsURL: string;
  recall: RecallStatus;
  refreshRecall: () => void;
};

function KnowledgeContent({ project, task, finished, root, settingsURL, recall, refreshRecall }: ContentProps) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  function why(reason?: RecallReason) {
    if (!reason || !recallReasons[reason.kind]) return null;
    const parts = [t(...recallReasons[reason.kind])];
    if (reason.label) parts.push(reason.label);
    if (reason.hints?.length) parts.push(`${t("场景匹配", "Scope match")} · ${reason.hints.join(" / ")}`);
    if (reason.focus_match) parts.push(t("当前子任务实体命中", "Current intent entity match"));
    if (reason.focus_hints?.length)
      parts.push(`${t("子任务操作匹配", "Intent operation match")} · ${reason.focus_hints.join(" / ")}`);
    if (reason.role_match) parts.push(t("角色偏好", "Role preference"));
    if (reason.predicate_match) parts.push(t("关系匹配", "Relation match"));
    if (reason.character != null) {
      if (reason.kind !== "character") parts.push(t(...recallReasons.character));
      parts.push(reason.character.toFixed(3));
    }
    if (reason.semantic != null) {
      if (reason.kind !== "semantic") parts.push(t(...recallReasons.semantic));
      parts.push(reason.semantic.toFixed(3));
    }
    return (
      <p className="text-muted-foreground text-xs">
        {t("召回原因", "Recall reason")} · {parts.join(" · ")}
      </p>
    );
  }
  const options = (data: Choice) =>
    Object.entries(data).map(([key, names]) => (
      <option key={key} value={key}>
        {t(...names)}
      </option>
    ));
  const [result, show] = useState<{ key: string; rows: Entry[] }>();
  const [status, state] = useState("active");
  const [mode, view] = useState("hybrid");
  const [expanded, expand] = useState(false);
  const [entity, focus] = useState<{ id: number; label: string }>();
  const [q, search] = useState("");
  const [pages, page] = useState<number[]>([]);
  const [pageSize, setPageSize] = useState<number>(DEFAULT_MEMORY_PAGE_SIZE);
  const [localPage, setLocalPage] = useState(0);
  const pendingPageTarget = useRef<"first" | "last" | null>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const [busy, wait] = useState(false);
  const [note, notice] = useState("");
  const [error, fail] = useState("");
  const [alignment, setAlignment] = useState<Alignment>();
  const [review, edit] = useState<Entry | null>();
  const [details, setDetails] = useState<Partial<MemoryDraft>>();
  const candidate = review?.state === "pending" ? review : undefined;
  const draft = candidate ? details : (review ?? details);
  const prefill = useRef<AbortController | null>(null);
  const [batch, setBatch] = useState<"open" | "hidden">();
  const [batchResolved, setBatchResolved] = useState<Record<number, "saved" | "rejected">>({});
  const batchEdit = useRef<number>(undefined);
  const [extraction, setExtraction] = useState<Extraction>();
  const extracting = extraction?.state === "queued" || extraction?.state === "running";
  useEffect(() => {
    if (!finished || !task) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    const check = async () => {
      try {
        const info = await runtimeFetch<Extraction>(`${root}/extract?task=${task}`, {
          signal: controller.signal,
          cache: "no-store",
        });
        if (controller.signal.aborted) return;
        setExtraction(info);
        if (info.state === "queued" || info.state === "running") {
          timer = setTimeout(check, 3000);
        } else if (extracting) {
          page([]);
        }
      } catch {
        if (!controller.signal.aborted && extracting) timer = setTimeout(check, 6000);
      }
    };
    void check();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [finished, task, root, extracting]);
  const [prefillError, setPrefillError] = useState("");
  useEffect(() => () => prefill.current?.abort(), []);
  const [uses, trace] = useState<{ id: number; rows: Receipt[]; more: boolean; evidence?: string }>();
  const [exact, pick] = useState<number>();
  const graph = mode === "graph";
  const params = useMemo(
    () =>
      new URLSearchParams({
        q,
        status,
        mode,
        before: String(pages.at(-1) ?? 0),
        task: String(task ?? 0),
        entity: String(entity?.id ?? 0),
        id: String(exact ?? 0),
      }),
    [q, status, mode, pages, task, entity, exact],
  );
  const query = params.toString();
  const items = result?.key === query ? result.rows : [];
  const batchLimit = mode === "summary" ? 10 : 40;
  const pageInfo = memoryPageState({
    itemCount: items.length,
    localPage,
    pageSize,
    batchIndex: pages.length,
    batchLimit,
  });
  const visibleItems = items.slice(
    pageInfo.clampedPage * pageInfo.effectivePageSize,
    (pageInfo.clampedPage + 1) * pageInfo.effectivePageSize,
  );
  const scrollToListTop = () => listRef.current?.scrollIntoView({ behavior: "smooth", block: "nearest" });
  const goToLocalPage = (next: number) => {
    setLocalPage(next);
    scrollToListTop();
  };
  const goFirst = () => {
    pendingPageTarget.current = "first";
    setLocalPage(0);
    page([]);
    scrollToListTop();
  };
  const goPrev = () => {
    if (pageInfo.clampedPage > 0) {
      goToLocalPage(pageInfo.clampedPage - 1);
    } else if (pages.length > 0) {
      pendingPageTarget.current = "last";
      page(pages.slice(0, -1));
      scrollToListTop();
    }
  };
  const goNext = () => {
    if (pageInfo.clampedPage + 1 < pageInfo.batchPages) {
      goToLocalPage(pageInfo.clampedPage + 1);
    } else if (pageInfo.hasMoreServer) {
      pendingPageTarget.current = "first";
      page([...pages, items[items.length - 1].id]);
      scrollToListTop();
    }
  };
  const auditEnabled = !task && recall.audit_enabled;
  const audit = useKnowledgeAudit(auditEnabled ? root : undefined);
  const refresh = (cursors: number[] = []) => {
    page([...cursors]);
    audit.refresh();
  };
  function refreshPending(item: Entry) {
    const emptiedPage = items.length === 1 && items[0].id === item.id;
    refresh(emptiedPage ? pages.slice(0, -1) : pages);
  }
  const isLiveView = mode !== "hybrid";
  useEffect(() => {
    const query = params.toString();
    const controller = new AbortController();
    const init = { signal: controller.signal, cache: "no-store" as const };
    const load = () =>
      runtimeFetch<Entry[]>(`${root}?${query}`, init)
        .then((rows) => {
          if (controller.signal.aborted) return;
          if (!rows.length) expand(false);
          const effectiveSize = Math.max(1, Math.min(pageSize, batchLimit));
          const targetPage =
            pendingPageTarget.current === "last" ? Math.max(0, Math.ceil(rows.length / effectiveSize) - 1) : 0;
          pendingPageTarget.current = null;
          setLocalPage(targetPage);
          show({ key: query, rows });
        })
        .catch(() => {
          if (!controller.signal.aborted) {
            expand(false);
            fail(locale === "zh" ? "无法读取领域记忆" : "Could not load memory");
          }
        });
    // Repeating a live hybrid query would bill an embedding on each refresh.
    const hybridQuery = mode === "hybrid" && status === "active" && !!q.trim();
    const timer = setTimeout(load, hybridQuery ? 350 : 120);
    const interval = hybridQuery ? undefined : setInterval(load, 30000);
    return () => {
      controller.abort();
      clearTimeout(timer);
      clearInterval(interval);
    };
  }, [root, q, status, mode, params, locale, pageSize, batchLimit]);
  function reset(m = "hybrid", s = "active") {
    search("");
    state(s);
    view(m);
    if (m !== "graph") expand(false);
    focus(undefined);
    pick(undefined);
    trace(undefined);
    refresh();
  }
  async function run(action: () => Promise<void>) {
    wait(true);
    fail("");
    notice("");
    try {
      await action();
    } catch (err) {
      fail(
        err instanceof RuntimeAPIError && err.status === 409
          ? t("记录已变更，请刷新后复核。", "Changed elsewhere. Refresh and review.")
          : t("操作失败，请检查来源、字段长度与当前状态。", "Check the source, field lengths and current state."),
      );
    } finally {
      wait(false);
    }
  }
  function cancelReview() {
    prefill.current?.abort();
    setDetails(undefined);
    edit(undefined);
    if (batchEdit.current !== undefined) {
      batchEdit.current = undefined;
      setBatch("open");
    }
  }
  async function startReview(item: Entry) {
    notice("");
    fail("");
    edit(item);
    if (item.state !== "pending") return;
    const controller = new AbortController();
    prefill.current?.abort();
    prefill.current = controller;
    setPrefillError("");
    try {
      const result = await requestMemoryDraft(`${root}/${item.id}/draft`, locale, controller.signal);
      if (controller.signal.aborted) return;
      if (!result.draft) throw new Error("Missing candidate draft");
      setDetails(result.draft);
    } catch (err) {
      if (controller.signal.aborted) return;
      if (err instanceof RuntimeAPIError && err.status === 409) {
        edit(undefined);
        refresh();
        fail(t("候选已变更，请重新选择。", "This candidate changed. Select another entry."));
        return;
      }
      setPrefillError(
        err instanceof RuntimeAPIError && err.code === "no_llm_configured"
          ? t("记忆管理助手暂无可用模型。", "No model is available for the memory agent.")
          : memoryCallError(err, t, [
              "记忆管理助手未能填好这条候选。",
              "The memory agent could not prepare this candidate.",
            ]),
      );
    }
  }
  function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    const aliases = (key: string) =>
      String(form.get(key) || "")
        .split(/[,，、\n]/)
        .map((s) => s.trim())
        .filter(Boolean);
    const expiry = String(form.get("expires_at") || "");
    const start = String(form.get("starts_at") || "");
    const scope = readScope(form);
    saveMemory({
      ...Object.fromEntries(form),
      scope,
      starts_at: start ? new Date(start).toISOString() : null,
      aliases: aliases("aliases"),
      object_aliases: aliases("object_aliases"),
      distinct_names: aliases("distinct_names"),
      object_distinct_names: aliases("object_distinct_names"),
      expires_at: expiry ? new Date(expiry).toISOString() : null,
      artifact_id: Number(form.get("artifact_id") || review?.artifact_id || 0),
    });
  }
  function saveMemory(fields: Partial<MemoryDraft> & { artifact_id?: number }, confirmed = false) {
    const data = { ...fields, source_task: review?.source_task ?? task ?? 0 };
    void run(async () => {
      if (!confirmed) {
        const check = await runtimeMutate<Alignment>(`${root}/align?id=${review?.id ?? 0}`, data);
        if (needsReview(fields, check)) {
          setAlignment(check);
          return;
        }
      }
      const result = await runtimeMutate<{ id: number }>(root + (review ? `/${review.id}/review` : ""), data);
      setDetails(undefined);
      edit(undefined);
      if (review && batchEdit.current === review.id) {
        const saved = review.id;
        batchEdit.current = undefined;
        setBatchResolved((m) => ({ ...m, [saved]: "saved" }));
        setBatch("open");
        refresh(pages);
      } else if (candidate && status === "pending") {
        refreshPending(candidate);
      } else {
        reset("hybrid", "all");
        // A revision keeps its original source, but does not inherit the previous version's uses.
        if (!task || !review || review.source_task === task) pick(result.id);
      }
      notice(`${t("已保存版本", "Saved version")} #${result.id}`);
    });
  }
  function decision(item: Entry, action: "reject" | "withdraw") {
    if (
      !confirm(
        action === "reject"
          ? t("拒绝此候选？", "Reject this candidate?")
          : t(
              "撤回后停止后续召回。保留历史记录和已读取的副本。",
              "Stop future recall? History and existing copies remain.",
            ),
      )
    )
      return;
    void run(async () => {
      await runtimeMutate(`${root}/${item.id}/${action}`, {});
      if (action === "reject") setBatchResolved((m) => ({ ...m, [item.id]: "rejected" }));
      if (review?.id === item.id) cancelReview();
      if (action === "reject" && status === "pending") {
        refreshPending(item);
      } else {
        reset();
      }
      notice(action === "reject" ? t("已拒绝", "Rejected") : t("已撤回", "Withdrawn"));
    });
  }
  function receipts(item: Entry, more = false) {
    void run(async () => {
      const rows = await runtimeFetch<Receipt[]>(`${root}/${item.id}/uses?before=${more ? uses?.rows.at(-1)?.id : 0}`);
      let evidence = more ? uses?.evidence : item.evidence;
      if (!evidence && rows.length) {
        const [version] = await runtimeFetch<Entry[]>(`${root}?status=all&id=${item.id}&task=${task ?? 0}`);
        evidence = version?.evidence;
      }
      trace({ id: item.id, evidence, rows: more ? [...(uses?.rows ?? []), ...rows] : rows, more: rows.length === 50 });
    });
  }
  function recallLabel(value: RecallStatus) {
    if (value.degraded) return t("基础模式 · 语义服务暂不可用", "Basic mode · Semantic service unavailable");
    return value.mode === "hybrid" ? t("混合模式", "Hybrid mode") : t("基础模式", "Basic mode");
  }
  function switchMode(next: string) {
    state("active");
    view(next);
    expand(false);
    focus(undefined);
    pick(undefined);
    trace(undefined);
    refresh();
  }
  function renderEntry(item: Entry) {
    const sourceNames: Record<string, string> = {
      research: t("研究版本", "Research version"),
      report: t("报告事实", "Report fact"),
      inferred: t("推断线索", "Inference"),
    };
    const hasActions =
      item.state === "pending" ||
      canManageVerifiedEntry(item) ||
      ((item.status === "active" || item.status === "conflict") && audit.canRunManually) ||
      (item.state !== "pending" && item.state !== "rejected");
    const hasLinks = Boolean(item.source_task) || Boolean(item.artifact_id);
    const detailInfo = describeMemoryDetails(item, mode === "summary");
    const summaryLabels = [
      detailInfo.hasEvidence ? t("依据", "Evidence") : "",
      detailInfo.conditionCount ? `${t("适用条件", "Conditions")} (${detailInfo.conditionCount})` : "",
      detailInfo.aliasCount ? `${t("别名", "Aliases")} (${detailInfo.aliasCount})` : "",
      detailInfo.sourceCount ? `${t("来源", "Sources")} (${detailInfo.sourceCount})` : "",
    ].filter(Boolean);
    const badgeClass = entryBadgeClass(item.status, graph);

    const actionsRow = (
      <div className="flex flex-wrap items-center gap-2 empty:hidden">
        {(item.state === "pending" || canManageVerifiedEntry(item)) && (
          <Button
            variant="outline"
            size="sm"
            disabled={busy || review !== undefined}
            onClick={() => void startReview(item)}
          >
            {item.state === "pending" ? t("审阅候选", "Review") : t("修订", "Revise")}
          </Button>
        )}
        {(item.status === "active" || item.status === "conflict") && audit.canRunManually && (
          <Button
            size="sm"
            variant="ghost"
            disabled={audit.busy}
            onClick={() => {
              if (graph) reset();
              void audit.act(item.id);
              document.getElementById("knowledge-panel")?.scrollIntoView();
            }}
          >
            {t("巡检此条", "Check entry")}
          </Button>
        )}
        {item.state === "pending" && (
          <Button size="sm" variant="ghost" disabled={busy} onClick={() => decision(item, "reject")}>
            {t("拒绝", "Reject")}
          </Button>
        )}
        {canManageVerifiedEntry(item) && (
          <Button size="sm" variant="ghost" disabled={busy} onClick={() => decision(item, "withdraw")}>
            {t("撤回记忆", "Withdraw")}
          </Button>
        )}
        {item.state !== "pending" && item.state !== "rejected" && (
          <Button
            size="sm"
            variant="ghost"
            disabled={busy}
            onClick={() => (uses?.id === item.id ? trace(undefined) : receipts(item))}
          >
            {t("使用记录", "Usage")}
          </Button>
        )}
      </div>
    );

    const linksRow = (
      <div className="flex flex-wrap items-center gap-3 text-muted-foreground text-xs empty:hidden">
        {item.source_task && (
          <Link
            className="underline underline-offset-2"
            href={`/tasks/?project=${project}&id=${item.source_task}&tab=graph`}
          >
            {t("来源任务", "Source task")} #{item.source_task}
            {item.source_node ? ` · ${t("证据节点", "Fact")} #${item.source_node}` : ""}
          </Link>
        )}
        {item.artifact_id && (
          <a
            className="underline underline-offset-2"
            href={`/api/v1/projects/${project}/artifacts/${item.artifact_id}`}
          >
            {t("成果版本", "Artifact")} #{item.artifact_id}
          </a>
        )}
      </div>
    );

    const usagePanel = uses?.id === item.id && (
      <div className="space-y-2 border-t pt-2 text-xs">
        {!uses.rows.length && t("尚无使用记录", "No usage yet")}
        {!!uses.rows.length && (
          <div className="space-y-2 rounded-lg bg-muted/40 p-3">
            <strong>{t("该版本的适用范围", "Scope of this version")}</strong>
            <ScopeSummary item={item} full />
            {uses.evidence && (
              <p className="whitespace-pre-wrap">
                {t("原有证据", "Original evidence")} · {uses.evidence}
              </p>
            )}
            <p className="text-muted-foreground">
              {t(
                "记录表示该版本已提供给模型参考，无法据此判断是否采纳。",
                "These records show delivery to the model. Adoption is unknown.",
              )}
            </p>
          </div>
        )}
        {uses.rows.map((u) => (
          <div key={u.id}>
            {u.exploration_id ? (
              <Link className="underline" href={`/tasks/?project=${project}&id=${u.exploration_id}&tab=memory`}>
                {t("任务", "Task")} #{u.exploration_id}
              </Link>
            ) : (
              `${t("独立对话", "Chat")} #${u.conversation_id}`
            )}
            {" · " +
              u.role +
              " · " +
              (u.channel === "context" ? t("自动召回", "Automatic") : t("主动查询", "Search")) +
              " · " +
              new Date(u.created_at).toLocaleString()}
            {why(u.reason) ?? t("该记录未保存召回依据", "Recall reason unavailable for this record")}
          </div>
        ))}
        {uses.more && (
          <Button size="sm" variant="outline" onClick={() => receipts(item, true)}>
            {t("更多记录", "More uses")}
          </Button>
        )}
        <KnowledgeFeedbackPanel project={project} version={item.id} task={task} />
      </div>
    );

    const headerRow = (
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <Badge
          className={
            graph ? "border-0 bg-emerald-100 text-emerald-800 dark:bg-emerald-950 dark:text-emerald-300" : badgeClass
          }
          variant={item.status === "conflict" ? "destructive" : "outline"}
        >
          {t(...states[item.status])}
        </Badge>
        <span className="font-medium text-foreground/80">{t(...categories[item.category])}</span>
        <span className="font-mono text-muted-foreground">
          #{item.id} v{item.version}
        </span>
        {item.prior && (
          <Button
            size="sm"
            variant="link"
            className="h-auto px-1 py-0 text-xs"
            onClick={() => {
              reset("hybrid", "all");
              pick(item.prior);
              scrollToListTop();
            }}
          >
            {t("查看前版", "Previous")} #{item.prior}
          </Button>
        )}
        {item.merged_into && (
          <Button
            size="sm"
            variant="link"
            className="h-auto px-1 py-0 text-xs"
            onClick={() => {
              reset("hybrid", "all");
              pick(item.merged_into);
              scrollToListTop();
            }}
          >
            {t("已并入", "Merged into")} #{item.merged_into}
          </Button>
        )}
        <time className="ml-auto text-muted-foreground">{new Date(item.created_at).toLocaleString()}</time>
      </div>
    );

    if (graph) {
      return (
        <article key={item.id} className="wrap-anywhere min-w-0 space-y-4">
          {headerRow}
          <dl className="relative ml-1 space-y-3 border-l pl-5">
            {[
              [t("主体实体", "Subject"), item.subject, "bg-blue-600"],
              [t("关系", "Relation"), item.predicate, "bg-violet-500"],
              [t("关联实体", "Related entity"), item.object, "bg-sky-400"],
            ].map(
              ([name, value, color]) =>
                value && (
                  <div key={name} className="relative">
                    <dt className="text-muted-foreground text-xs">
                      <span className={`absolute top-1 -left-[25px] size-2.5 rounded-full ring-4 ring-card ${color}`} />
                      {name}
                    </dt>
                    <dd className="mt-0.5 font-semibold">{value}</dd>
                  </div>
                ),
            )}
          </dl>
          <div className="space-y-1 rounded-lg bg-emerald-50 p-3 dark:bg-emerald-950">
            <h3 className="flex items-center gap-2 font-semibold text-emerald-700 dark:text-emerald-300">
              <Quote className="size-4 rotate-180 fill-current" />
              {t("结论", "Statement")}
            </h3>
            <p className="whitespace-pre-wrap">{item.body}</p>
          </div>
          <div className="space-y-2 border-t pt-3">
            <h3 className="flex items-center gap-2 font-medium">
              <Filter className="size-4" />
              {t("适用条件", "Conditions")}
            </h3>
            <ScopeSummary item={item} full />
          </div>
          <div className="space-y-2 border-t pt-3">
            <h3 className="flex items-center gap-2 font-medium">
              <FileText className="size-4" />
              {t("依据", "Evidence")}
            </h3>
            <p className="whitespace-pre-wrap">{item.evidence}</p>
          </div>
          {!!item.aliases?.length && (
            <p className="text-muted-foreground text-xs">
              {t("主体别名", "Subject aliases")} · {item.aliases.join(" / ")}
            </p>
          )}
          {!!item.object_aliases?.length && (
            <p className="text-muted-foreground text-xs">
              {t("关联实体别名", "Related entity aliases")} · {item.object_aliases.join(" / ")}
            </p>
          )}
          {q.trim() && why(item.reason)}
          <div className="flex flex-wrap gap-3 text-blue-600 text-sm empty:hidden dark:text-blue-400">
            {item.sources?.map((src) => (
              <span key={`${src.kind}-${src.id}-${src.section}`} title={src.digest}>
                {sourceNames[src.kind] ?? t("事实", "Fact")} #{src.id} {src.section}
              </span>
            ))}
            {linksRow}
          </div>
          {actionsRow}
          {usagePanel}
        </article>
      );
    }

    return (
      <article
        key={item.id}
        className="wrap-anywhere min-w-0 space-y-3 rounded-xl border border-background/70 bg-background/80 p-4 shadow-xs transition-colors dark:border-white/10 dark:bg-background/45"
      >
        {headerRow}
        <div className="space-y-2">
          <div className="flex flex-wrap items-center gap-1.5 text-sm">
            {item.subject && <span className="font-semibold text-foreground">{item.subject}</span>}
            {item.predicate && (
              <span className="rounded-md bg-violet-500/10 px-2 py-0.5 font-medium text-violet-700 text-xs dark:bg-violet-500/20 dark:text-violet-300">
                {item.predicate}
              </span>
            )}
            {item.object && <span className="font-semibold text-foreground">{item.object}</span>}
          </div>
          <p className="whitespace-pre-wrap rounded-lg border-teal-500/70 border-l-2 bg-muted/35 px-3.5 py-2.5 text-[15px] text-foreground leading-relaxed dark:bg-muted/25">
            {item.body}
            {item.truncated ? "…" : ""}
          </p>
          {q.trim() && why(item.reason)}
          {mode === "summary" && (
            <Button
              variant="link"
              size="sm"
              className="h-auto px-0 py-0"
              onClick={() => {
                reset();
                pick(item.id);
              }}
            >
              {t("查看依据", "Show evidence")}
            </Button>
          )}
        </div>
        {detailInfo.hasAny && (
          <details className="group rounded-lg border border-border/60 bg-muted/20 px-3 py-2 text-xs">
            <summary className="flex cursor-pointer list-none items-center gap-1.5 text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
              <ChevronRight className="size-3.5 shrink-0 transition-transform group-open:rotate-90" />
              <span>
                {t("详情：", "Details: ")}
                {summaryLabels.join(" · ")}
              </span>
            </summary>
            <div className="mt-3 space-y-3 border-border/60 border-t pt-2.5">
              {detailInfo.hasEvidence && (
                <div className="space-y-1">
                  <div className="font-medium text-muted-foreground">{t("依据", "Evidence")}</div>
                  <p className="whitespace-pre-wrap text-foreground/90 leading-relaxed">{item.evidence}</p>
                </div>
              )}
              {detailInfo.conditionCount > 0 && (
                <div className="space-y-1">
                  <div className="font-medium text-muted-foreground">{t("适用条件", "Conditions")}</div>
                  <ScopeSummary item={item} full />
                </div>
              )}
              {detailInfo.aliasCount > 0 && (
                <div className="space-y-1">
                  <div className="font-medium text-muted-foreground">{t("实体别名", "Aliases")}</div>
                  {!!item.aliases?.length && (
                    <p className="text-muted-foreground">
                      {t("主体别名", "Subject aliases")} · {item.aliases.join(" / ")}
                    </p>
                  )}
                  {!!item.object_aliases?.length && (
                    <p className="text-muted-foreground">
                      {t("关联实体别名", "Related entity aliases")} · {item.object_aliases.join(" / ")}
                    </p>
                  )}
                </div>
              )}
              {detailInfo.sourceCount > 0 && (
                <div className="space-y-1">
                  <div className="font-medium text-muted-foreground">{t("提取来源", "Sources")}</div>
                  <div className="flex flex-wrap gap-2 text-muted-foreground">
                    {item.sources?.map((src) => (
                      <span
                        key={`${src.kind}-${src.id}-${src.section}`}
                        title={src.digest}
                        className="rounded border bg-background/80 px-2 py-0.5"
                      >
                        {sourceNames[src.kind] ?? t("事实", "Fact")} #{src.id} {src.section}
                      </span>
                    ))}
                  </div>
                </div>
              )}
            </div>
          </details>
        )}
        {(hasActions || hasLinks) && (
          <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
            {actionsRow}
            {linksRow}
          </div>
        )}
        {usagePanel}
      </article>
    );
  }
  function editorTitle() {
    if (review === null) {
      return details ? t("编辑记忆详情", "Edit memory details") : t("记录记忆", "New memory");
    }
    return candidate ? t("审阅候选记忆", "Review candidate") : t("修订记忆", "Revise memory");
  }

  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        {task ? (
          <h2 className="mr-auto flex items-center gap-2 font-semibold">
            <BookOpen className="size-4" />
            {t("本任务相关记忆", "Memories for this task")}
          </h2>
        ) : (
          <h1 className="mr-auto flex items-center gap-2 font-semibold text-xl">
            <Network className="size-5 shrink-0" />
            {consoleCopy[locale].navKnowledge}
          </h1>
        )}
        {graph && (
          <Button asChild variant="outline" size="sm">
            <Link href={settingsURL}>
              <Settings />
              {t("记忆设置", "Memory settings")}
            </Link>
          </Button>
        )}
        {!task && <MemoryGuideLink project={project} editing={review !== undefined} />}
        <Button
          size="sm"
          variant="outline"
          onClick={() => {
            fail("");
            refreshRecall();
            refresh();
          }}
        >
          <RefreshCw />
          {t("刷新", "Refresh")}
        </Button>
        {task && finished && (
          <>
            <Button
              disabled={busy || extracting || review !== undefined || !!batch}
              size="sm"
              variant="outline"
              title={t(
                "记忆管理助手会读取任务事实、核验报告和研究数据，可能产生模型费用。",
                "The memory agent uses task facts, verified reports and research data. Model charges may apply.",
              )}
              onClick={() =>
                void run(async () => {
                  await runtimeMutate(`${root}/extract`, { task });
                  setExtraction({ state: "queued", added: 0, legacy: extraction?.legacy ?? 0 });
                  reset("hybrid", "pending");
                })
              }
            >
              {extracting ? t("助手提炼中…", "Extracting…") : t("从本任务提炼", "Extract from task")}
            </Button>
            {extraction?.state === "failed" && (
              <span role="alert">
                {t("提炼失败，请检查记忆管理助手配置后重试。", "Extraction failed. Check the memory agent and retry.")}
              </span>
            )}
            {extraction?.state === "done" && (
              <span className="text-muted-foreground text-sm" role="status">
                {t("上次新增候选", "Last added")} · {extraction.added}
              </span>
            )}
            {extraction?.state === "done" &&
              extraction.legacy > 0 &&
              status === "pending" &&
              items.some((item) => item.sources?.length) && (
                <Button
                  size="sm"
                  variant="outline"
                  disabled={busy || !!batch || review !== undefined}
                  onClick={() =>
                    void run(async () => {
                      if (
                        !confirm(
                          t(
                            "已核对新旧候选？只将旧版逐条复制的待审项移至历史，保留所有审阅决定。",
                            "Reviewed the new and old drafts? Move only untouched legacy copies to history. Review decisions will be preserved.",
                          ),
                        )
                      )
                        return;
                      await runtimeMutate(`${root}/archive-copies`, { task });
                      setExtraction({ ...extraction, legacy: 0 });
                      refresh();
                    })
                  }
                >
                  {t("归档旧候选", "Archive old copies")} · {extraction.legacy}
                </Button>
              )}
          </>
        )}
        {task && finished && (
          <Button
            disabled={busy || review !== undefined || batch !== undefined}
            size="sm"
            variant="outline"
            onClick={() => {
              notice("");
              fail("");
              setBatchResolved({});
              setBatch("open");
            }}
          >
            <Sparkles />
            {t("助手批量审阅", "Batch review")}
          </Button>
        )}
        <Button
          size="sm"
          disabled={busy || review !== undefined || batch !== undefined}
          onClick={() => {
            notice("");
            fail("");
            edit(null);
          }}
        >
          <Plus />
          {t("记录记忆", "New memory")}
        </Button>
      </div>
      {task && !graph && (
        <TaskKnowledgeQuality
          key={task}
          task={task}
          finished={finished}
          inspect={(id) => {
            reset("hybrid", "all");
            pick(id);
          }}
        />
      )}
      {!graph && (
        <ModuleCard
          tone="sky"
          title={t("召回说明", "Recall notes")}
          description={t(
            "只有已核实且适用的记忆会进入新上下文。冲突项暂停召回，失败反例只作提醒。任务仍需自行取证。",
            "Only verified, applicable entries reach new contexts. Conflicts pause recall. Counterexamples are cautions. Verify evidence in each task.",
          )}
        >
          <div className="flex flex-wrap gap-4">
            <Link className="underline" href={settingsURL}>
              {t("记忆设置", "Memory settings")}
            </Link>
            <span className="wrap-anywhere self-center text-muted-foreground text-xs">
              {recallLabel(recall)}
              {recall.model &&
                ` · ${recall.model} · ${t("语义索引", "Semantic index")} ${recall.indexed}/${recall.total}`}
            </span>
          </div>
          {auditEnabled && (
            <KnowledgeAudit
              audit={audit}
              inspect={(id) => {
                reset("hybrid", "all");
                pick(id);
              }}
            />
          )}
        </ModuleCard>
      )}
      {batch && task && (
        <MemoryBatchReview
          root={root}
          task={task}
          open={batch === "open"}
          resolved={batchResolved}
          onClose={() => {
            setBatch(undefined);
            batchEdit.current = undefined;
            reset("hybrid", "pending");
          }}
          onChanged={() => refresh(pages)}
          onEdit={(c, d) => {
            batchEdit.current = c.id;
            setBatch("hidden");
            notice("");
            fail("");
            edit(c as unknown as Entry);
            setDetails(d);
          }}
        />
      )}
      {alignment && (
        <AlignmentDialog
          result={alignment}
          back={() => setAlignment(undefined)}
          save={() => {
            setAlignment(undefined);
            saveMemory(alignment.form, true);
          }}
        />
      )}
      {review === undefined && error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
      {note && <p role="status">{note}</p>}
      <Dialog
        open={review !== undefined}
        onOpenChange={(open) => {
          if (!open && !busy) cancelReview();
        }}
      >
        <DialogContent className="sm:max-w-2xl" aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>{editorTitle()}</DialogTitle>
          </DialogHeader>
          {error && (
            <p role="alert" className="text-destructive">
              {error}
            </p>
          )}
          {review === null && (
            <div hidden={!!details}>
              <MemoryAgent
                root={root}
                busy={busy}
                onCancel={() => edit(undefined)}
                onEdit={setDetails}
                onSave={saveMemory}
              />
            </div>
          )}
          {candidate && !draft && (
            <div className="space-y-3 rounded-xl border bg-muted/20 p-4">
              {prefillError ? (
                <p role="alert" className="text-destructive">
                  {prefillError}
                </p>
              ) : (
                <p role="status" className="flex items-center gap-2">
                  <LoaderCircle className="size-4 animate-spin" />
                  {t(
                    "记忆管理助手正在根据候选和证据填写表单…",
                    "The memory agent is preparing the form from the candidate and evidence…",
                  )}
                </p>
              )}
              <div className="flex flex-wrap gap-2">
                {prefillError && (
                  <Button size="sm" onClick={() => void startReview(candidate)}>
                    {t("重试", "Retry")}
                  </Button>
                )}
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => {
                    prefill.current?.abort();
                    setDetails(candidate);
                  }}
                >
                  {t("手动填写", "Enter manually")}
                </Button>
                <Button size="sm" variant="ghost" onClick={cancelReview}>
                  {t("取消", "Cancel")}
                </Button>
              </div>
            </div>
          )}
          {draft && (
            <form key={review?.id ?? 0} className="grid min-w-0 gap-3 sm:grid-cols-2" onSubmit={save}>
              {candidate && (
                <div className="space-y-1 sm:col-span-2">
                  <strong>
                    {draft === candidate
                      ? t("手动审阅候选", "Manual review")
                      : t("记忆管理助手已预填，请核对后保存", "Prefilled by the memory agent. Review before saving.")}
                  </strong>
                  <p className="wrap-anywhere whitespace-pre-wrap text-muted-foreground text-xs">
                    {t("原始候选", "Original candidate")} #{candidate.id} · {candidate.body}
                  </p>
                </div>
              )}
              <p className="text-muted-foreground text-xs sm:col-span-2">
                {t(
                  "请先脱敏。保存即确认内容可供本领域使用。相同实体、关系和条件有不同结论时，先撤回错误项或修订。",
                  "Remove sensitive details. Saving verifies this entry for domain use. Resolve competing claims by correction or withdrawal.",
                )}
              </p>
              <label>
                {t("类别", "Category")}
                <select
                  className={`${selectClass} block w-full`}
                  name="category"
                  defaultValue={draft.category ?? "fact"}
                >
                  {options(categories)}
                </select>
              </label>
              <label htmlFor="knowledge-kind">
                {t("实体类型", "Entity type")}
                <Input id="knowledge-kind" name="kind" maxLength={32} defaultValue={draft.kind ?? "concept"} />
              </label>
              <label htmlFor="knowledge-subject">
                {t("主体实体", "Subject")}
                <Input
                  required
                  id="knowledge-subject"
                  name="subject"
                  maxLength={96}
                  defaultValue={draft.subject ?? ""}
                  placeholder={t("例如 报表服务", "e.g. Reports API")}
                />
              </label>
              <label htmlFor="knowledge-predicate">
                {t("属性或关系", "Property or relation")}
                <Input
                  required
                  id="knowledge-predicate"
                  name="predicate"
                  maxLength={96}
                  defaultValue={draft.predicate ?? ""}
                  placeholder={t("例如 默认格式、依赖", "e.g. format, depends on")}
                />
              </label>
              <label htmlFor="knowledge-object">
                {t("关联实体（可选）", "Related entity (optional)")}
                <Input id="knowledge-object" name="object" maxLength={96} defaultValue={draft.object ?? ""} />
              </label>
              <label htmlFor="knowledge-object_kind">
                {t("关联类型", "Related entity type")}
                <Input
                  id="knowledge-object_kind"
                  name="object_kind"
                  maxLength={32}
                  defaultValue={draft.object_kind ?? "concept"}
                />
              </label>
              <label htmlFor="knowledge-aliases">
                {t("主体别名", "Subject aliases")}
                <Input
                  id="knowledge-aliases"
                  name="aliases"
                  defaultValue={draft.aliases?.join(", ")}
                  placeholder={t("例如 营收统计、Sales Report", "e.g. Sales Report, Sales Summary")}
                />
              </label>
              <label htmlFor="knowledge-object-aliases">
                {t("关联实体别名", "Related entity aliases")}
                <Input
                  id="knowledge-object-aliases"
                  name="object_aliases"
                  defaultValue={draft.object_aliases?.join(", ")}
                />
              </label>
              <p className="text-muted-foreground text-xs sm:col-span-2">
                {t(
                  "用逗号分隔，每个实体最多 12 个别名。请核对含义，别名会用于本领域同一实体的其他适用记忆。",
                  "Separate up to 12 aliases per entity with commas. Check their meaning. Aliases apply to other eligible memories of the same entity in this domain.",
                )}
              </p>
              <label htmlFor="knowledge-distinct-names">
                {t("主体易混淆实体", "Distinct subject names")}
                <Input
                  id="knowledge-distinct-names"
                  name="distinct_names"
                  defaultValue={draft.distinct_names?.join(", ")}
                  placeholder={t("例如 Orca Security", "e.g. Orca Security")}
                />
              </label>
              <label htmlFor="knowledge-object-distinct-names">
                {t("关联易混淆实体", "Distinct related names")}
                <Input
                  id="knowledge-object-distinct-names"
                  name="object_distinct_names"
                  defaultValue={draft.object_distinct_names?.join(", ")}
                />
              </label>
              <p className="text-muted-foreground text-xs sm:col-span-2">
                {t(
                  "仅填写明确属于其他实体的名称，逗号分隔。仅提及其他实体时会避免误召回；同时提及两个实体时仍可比较。",
                  "List confirmed different entities, separated by commas. Mentioning only a distinct entity avoids a false match. Explicit comparisons remain possible.",
                )}
              </p>
              <label htmlFor="knowledge-body" className="sm:col-span-2">
                {t("结论", "Statement")}
                <Textarea required id="knowledge-body" name="body" maxLength={1600} defaultValue={draft.body} />
              </label>
              <label htmlFor="knowledge-evidence" className="sm:col-span-2">
                {t("证据或确认依据", "Evidence or confirmation")}
                <Textarea
                  required
                  id="knowledge-evidence"
                  name="evidence"
                  maxLength={800}
                  defaultValue={draft.evidence}
                />
              </label>
              <ScopeFields scope={draft.scope} />
              <label htmlFor="knowledge-applies">
                {t("适用关键词（留空不限）", "Required keyword (optional)")}
                <Input id="knowledge-applies" name="applies" maxLength={96} defaultValue={draft.applies} />
              </label>
              <label htmlFor="knowledge-starts_at">
                {t("生效时间（本地）", "Starts (local)")}
                <Input
                  type="datetime-local"
                  id="knowledge-starts_at"
                  name="starts_at"
                  defaultValue={localTime(draft.starts_at)}
                />
              </label>
              <label htmlFor="knowledge-expires_at">
                {t("过期时间（本地）", "Expires (local)")}
                <Input
                  type="datetime-local"
                  id="knowledge-expires_at"
                  name="expires_at"
                  defaultValue={localTime(draft.expires_at)}
                />
              </label>
              {!review && (
                <label htmlFor="knowledge-artifact_id">
                  {t("成果版本 ID（可选）", "Artifact ID (optional)")}
                  <Input id="knowledge-artifact_id" name="artifact_id" type="number" min="1" />
                </label>
              )}
              <div className="flex flex-wrap justify-end gap-2 sm:col-span-2">
                <Button
                  type="button"
                  disabled={busy}
                  variant="outline"
                  onClick={() => (review ? cancelReview() : setDetails(undefined))}
                >
                  {review ? t("取消", "Cancel") : t("返回对话", "Back to chat")}
                </Button>
                <Button disabled={busy} type="submit">
                  {t("确认并保存", "Verify and save")}
                </Button>
              </div>
            </form>
          )}
        </DialogContent>
      </Dialog>
      <ModuleCard tone="indigo" title={t("检索与筛选", "Search and filters")}>
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative min-w-44 flex-1">
            <Search className="absolute top-2.5 left-3 size-4 text-muted-foreground" />
            <Input
              className="h-9 pl-9"
              type="search"
              aria-label={t("搜索记忆", "Search memory")}
              placeholder={t("搜索实体、关系或结论", "Find entity, relation or statement")}
              value={q}
              onChange={(e) => {
                search(e.target.value);
                pick(undefined);
                refresh();
              }}
            />
          </div>
          {!graph && (
            <select
              aria-label={t("检索方式", "Search mode")}
              className={selectClass}
              value={mode}
              onChange={(e) => switchMode(e.target.value)}
            >
              {options(modes)}
            </select>
          )}
          <select
            aria-label={t("记忆状态", "Memory status")}
            className={selectClass}
            value={status}
            title={
              graph
                ? t(
                    "知识图仅展示有效记忆，选择其他状态将切换到列表",
                    "The graph shows active memories. Other statuses open the list.",
                  )
                : undefined
            }
            onChange={(e) => reset("hybrid", e.target.value)}
          >
            {options(states)}
          </select>
          <div className="flex rounded-lg border bg-background p-0.5">
            <Button
              size="sm"
              variant={graph ? "ghost" : "default"}
              aria-pressed={!graph}
              aria-label={graph ? t("返回列表", "Back to list") : t("列表", "List")}
              onClick={() => switchMode("hybrid")}
            >
              <List />
              {t("列表", "List")}
            </Button>
            <Button
              size="sm"
              variant={graph ? "default" : "ghost"}
              aria-pressed={graph}
              onClick={() => switchMode("graph")}
            >
              <Network />
              {t("知识图", "Graph")}
            </Button>
          </div>
        </div>
        {graph && entity && (
          <Button size="sm" variant="secondary" className="max-w-full" onClick={() => switchMode("graph")}>
            <span className="truncate">{entity.label}</span>
            <X />
            {t("清除聚焦", "Clear focus")}
          </Button>
        )}
        {!graph && !exact && isLiveView && (
          <div className="flex flex-wrap items-center gap-2 text-muted-foreground text-xs">
            {t(...modes[mode])}
            <Button size="sm" variant="outline" onClick={() => reset()}>
              <ArrowLeft className="size-3.5" />
              {t("返回列表", "Back to list")}
            </Button>
          </div>
        )}
      </ModuleCard>
      <div ref={listRef} className="scroll-mt-4">
        <ModuleCard
          tone={graph ? "violet" : "teal"}
          title={graph ? t("知识图", "Knowledge graph") : t("记忆列表", "Memory list")}
          actions={
            !graph ? (
              <div className="flex flex-wrap items-center gap-2 text-xs">
                {items.length > 0 && (
                  <span className="text-muted-foreground tabular-nums">
                    {t(
                      `第 ${pageInfo.globalStart}–${pageInfo.globalEnd} 条`,
                      `${pageInfo.globalStart}–${pageInfo.globalEnd}`,
                    )}
                  </span>
                )}
                {mode !== "summary" && (
                  <select
                    aria-label={t("每页条数", "Items per page")}
                    className="h-8 rounded-md border bg-background px-2 text-xs"
                    value={pageSize}
                    onChange={(e) => {
                      setPageSize(Number(e.target.value));
                      setLocalPage(0);
                    }}
                  >
                    {MEMORY_PAGE_SIZES.map((n) => (
                      <option key={n} value={n}>
                        {t(`每页 ${n} 条`, `${n} / page`)}
                      </option>
                    ))}
                  </select>
                )}
              </div>
            ) : undefined
          }
        >
          {!graph && exact && (
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-primary/30 bg-background/95 px-3.5 py-2.5 shadow-2xs dark:border-primary/40 dark:bg-background/80">
              <div className="flex flex-wrap items-center gap-2 text-sm">
                <span className="font-medium text-foreground">
                  {t(`正在查看指定记忆版本 #${exact}`, `Viewing memory version #${exact}`)}
                </span>
              </div>
              <Button size="sm" onClick={() => reset()}>
                <ArrowLeft className="size-4" />
                {t("返回列表", "Back to list")}
              </Button>
            </div>
          )}
          {result?.key !== query && !error && <p role="status">{t("加载中…", "Loading…")}</p>}
          {result?.key === query && items.length === 0 && (
            <p className="text-muted-foreground">
              {mode === "vector" && !q.trim()
                ? t("输入关键词，按本地字符向量相似度检索。", "Type a query to search by local character similarity.")
                : t("暂无匹配的记忆", "No matching memories")}
            </p>
          )}
          {graph && items.length > 0 ? (
            <KnowledgeGraph
              key={query}
              items={items}
              expanded={expanded}
              expand={expand}
              onExplore={(next) => {
                reset("graph");
                focus(next);
              }}
            >
              {renderEntry}
            </KnowledgeGraph>
          ) : (
            <div className="space-y-3">{visibleItems.map(renderEntry)}</div>
          )}
          {graph ? (
            <ListPager
              page={0}
              pages={1}
              total={items.length}
              hasPrev={pages.length > 0}
              hasNext={items.length === batchLimit}
              onPrev={() => page(pages.slice(0, -1))}
              onNext={() => {
                if (items.length === batchLimit) page([...pages, items[items.length - 1].id]);
              }}
            />
          ) : (
            items.length > 0 && (
              <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
                <span className="text-muted-foreground text-xs tabular-nums">
                  {pageInfo.hasMoreServer
                    ? t(
                        `第 ${pageInfo.globalStart}–${pageInfo.globalEnd} 条（已加载 ${pageInfo.knownTotal}+ 条） · 第 ${pageInfo.globalPage} 页`,
                        `Showing ${pageInfo.globalStart}–${pageInfo.globalEnd} (${pageInfo.knownTotal}+ loaded) · Page ${pageInfo.globalPage}`,
                      )
                    : t(
                        `第 ${pageInfo.globalStart}–${pageInfo.globalEnd} 条，共 ${pageInfo.knownTotal} 条 · 第 ${pageInfo.globalPage} / ${pageInfo.knownTotalPages} 页`,
                        `Showing ${pageInfo.globalStart}–${pageInfo.globalEnd} of ${pageInfo.knownTotal} · Page ${pageInfo.globalPage} of ${pageInfo.knownTotalPages}`,
                      )}
                </span>
                <div className="flex flex-wrap items-center gap-1.5">
                  {pages.length > 0 && (
                    <Button type="button" variant="outline" size="sm" onClick={goFirst}>
                      {t("首页", "First")}
                    </Button>
                  )}
                  <Button type="button" variant="outline" size="sm" disabled={!pageInfo.hasPrev} onClick={goPrev}>
                    {t("上一页", "Previous")}
                  </Button>
                  {pageInfo.batchPages > 1 &&
                    pageInfo.pageNumbers.map((num) => (
                      <Button
                        key={num.local}
                        type="button"
                        variant={num.local === pageInfo.clampedPage ? "default" : "outline"}
                        size="sm"
                        className="min-w-8 px-2 tabular-nums"
                        aria-current={num.local === pageInfo.clampedPage ? "page" : undefined}
                        onClick={() => goToLocalPage(num.local)}
                      >
                        {num.global}
                      </Button>
                    ))}
                  <Button type="button" variant="outline" size="sm" disabled={!pageInfo.hasNext} onClick={goNext}>
                    {t("下一页", "Next")}
                  </Button>
                </div>
              </div>
            )
          )}
        </ModuleCard>
      </div>
    </>
  );
}
