"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { LoaderCircle } from "lucide-react";

import { type Alignment, needsReview, ScopeSummary } from "@/components/console/knowledge-scope";
import { categories, type MemoryDraft, memoryCallError, requestMemoryDraft } from "@/components/console/memory-agent";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { useLocale } from "@/lib/locale";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

export type PendingCandidate = MemoryDraft & {
  id: number;
  state: string;
  source_task?: number;
  artifact_id?: number;
};

type Status = "queued" | "drafting" | "ready" | "failed" | "saving" | "saved" | "rejected" | "attention";
type Row = { candidate: PendingCandidate; status: Status; draft?: MemoryDraft; error?: string; selected: boolean };

type Props = {
  root: string;
  task: number;
  open: boolean;
  resolved: Record<number, "saved" | "rejected">;
  onClose: () => void;
  onEdit: (candidate: PendingCandidate, draft: MemoryDraft) => void;
  onChanged: () => void;
};

const PAGE = 40;
const LIMIT = 100;
const CONCURRENCY = 2;

export function MemoryBatchReview({ root, task, open, resolved, onClose, onEdit, onChanged }: Props) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const [rows, setRows] = useState<Row[]>();
  const [loadError, setLoadError] = useState(false);
  const [capped, setCapped] = useState(false);
  const [running, setRunning] = useState(false);
  const [saving, setSaving] = useState(false);
  const [notice, setNotice] = useState("");
  const [fatal, setFatal] = useState("");
  const controller = useRef<AbortController | null>(null);
  const rowsRef = useRef<Row[]>([]);
  rowsRef.current = rows ?? [];

  const patch = useCallback((id: number, next: Partial<Row>) => {
    setRows((current) => current?.map((row) => (row.candidate.id === id ? { ...row, ...next } : row)));
  }, []);

  useEffect(() => {
    const abort = new AbortController();
    (async () => {
      const all: PendingCandidate[] = [];
      let before = 0;
      for (;;) {
        const query = new URLSearchParams({
          q: "",
          status: "pending",
          mode: "hybrid",
          before: String(before),
          task: String(task),
          entity: "0",
          id: "0",
        });
        const page = await runtimeFetch<PendingCandidate[]>(`${root}?${query}`, {
          cache: "no-store",
          signal: abort.signal,
        });
        all.push(...page);
        if (page.length < PAGE) break;
        if (all.length >= LIMIT) {
          setCapped(true);
          break;
        }
        before = page[page.length - 1].id;
      }
      if (abort.signal.aborted) return;
      setRows(all.slice(0, LIMIT).map((candidate) => ({ candidate, status: "queued", selected: false })));
    })().catch(() => {
      if (!abort.signal.aborted) setLoadError(true);
    });
    return () => {
      abort.abort();
      controller.current?.abort();
    };
  }, [root, task]);

  async function draftOne(id: number, signal: AbortSignal) {
    patch(id, { status: "drafting", error: undefined });
    try {
      const result = await requestMemoryDraft(`${root}/${id}/draft`, locale, signal);
      if (signal.aborted) return;
      if (!result.draft) throw new Error("Missing candidate draft");
      patch(id, { status: "ready", draft: result.draft, selected: true });
    } catch (err) {
      if (signal.aborted) {
        patch(id, { status: "queued" });
        return;
      }
      if (err instanceof RuntimeAPIError && err.code === "no_llm_configured") {
        patch(id, { status: "queued" });
        setFatal(memoryCallError(err, t, ["", ""]));
        controller.current?.abort();
        return;
      }
      patch(id, {
        status: "failed",
        error:
          err instanceof RuntimeAPIError && err.status === 409
            ? t("候选已变更，请刷新后重新审阅。", "This candidate changed. Refresh and review again.")
            : memoryCallError(err, t, [
                "记忆管理助手未能填好这条候选。",
                "The memory agent could not prepare this candidate.",
              ]),
      });
    }
  }

  async function start(only?: number) {
    if (running) return;
    const abort = new AbortController();
    controller.current = abort;
    setFatal("");
    setNotice("");
    setRunning(true);
    const queue = only
      ? [only]
      : rowsRef.current
          .filter((row) => row.status === "queued" || row.status === "failed")
          .filter((row) => !resolved[row.candidate.id])
          .map((row) => row.candidate.id);
    const worker = async () => {
      for (;;) {
        const id = queue.shift();
        if (id === undefined || abort.signal.aborted) return;
        await draftOne(id, abort.signal);
      }
    };
    await Promise.all(Array.from({ length: Math.min(CONCURRENCY, queue.length) }, worker));
    if (controller.current === abort) controller.current = null;
    setRunning(false);
  }

  function stop() {
    controller.current?.abort();
  }

  const view = (row: Row): Status => resolved[row.candidate.id] ?? row.status;
  const list = rows ?? [];
  const ready = list.filter((row) => view(row) === "ready");
  const selected = ready.filter((row) => row.selected);
  const done = list.filter((row) => ["ready", "saved", "rejected", "attention"].includes(view(row))).length;
  const failedCount = list.filter((row) => view(row) === "failed").length;

  async function saveSelected() {
    if (saving || !selected.length) return;
    setSaving(true);
    setNotice("");
    let saved = 0;
    let attention = 0;
    let failed = 0;
    for (const { candidate, draft } of selected) {
      const id = candidate.id;
      if (!draft) continue;
      patch(id, { status: "saving" });
      const data = { ...draft, source_task: candidate.source_task ?? task, artifact_id: candidate.artifact_id ?? 0 };
      try {
        const check = await runtimeMutate<Alignment>(`${root}/align?id=${id}`, data);
        if (needsReview(draft, check)) {
          attention++;
          patch(id, { status: "attention", selected: false });
          continue;
        }
        await runtimeMutate(`${root}/${id}/review`, data);
        saved++;
        patch(id, { status: "saved", selected: false });
      } catch (err) {
        failed++;
        patch(id, {
          status: "failed",
          selected: false,
          error:
            err instanceof RuntimeAPIError && err.status === 409
              ? t("候选已变更，请刷新后重新审阅。", "This candidate changed. Refresh and review again.")
              : t("保存失败，请逐条核对。", "Could not save. Review this entry manually."),
        });
      }
    }
    setSaving(false);
    setNotice(
      t(
        `已保存 ${saved} 条，${attention} 条需逐条核对，${failed} 条失败。`,
        `Saved ${saved}. ${attention} need individual review. ${failed} failed.`,
      ),
    );
    onChanged();
  }

  function reject(row: Row) {
    if (!confirm(t("拒绝此候选？", "Reject this candidate?"))) return;
    const id = row.candidate.id;
    runtimeMutate(`${root}/${id}/reject`, {})
      .then(() => {
        patch(id, { status: "rejected", selected: false });
        onChanged();
      })
      .catch(() =>
        patch(id, { status: "failed", error: t("拒绝失败，请刷新后重试。", "Could not reject. Refresh and retry.") }),
      );
  }

  function label(row: Row, status: Status) {
    switch (status) {
      case "queued":
        return t("排队中", "Queued");
      case "drafting":
        return t("记忆管理助手正在填写…", "The memory agent is drafting…");
      case "saving":
        return t("保存中…", "Saving…");
      case "saved":
        return t("已保存", "Saved");
      case "rejected":
        return t("已拒绝", "Rejected");
      case "attention":
        return t(
          "存在相似、冲突或需确认的条件，请点击编辑逐条核对。",
          "Similar, conflicting or ambiguous entries exist. Select Edit to review individually.",
        );
      case "failed":
        return row.error ?? "";
      default:
        return "";
    }
  }

  const finished = (status: Status) => status === "saved" || status === "rejected";
  const busy = running || saving;

  return (
    <Dialog open={open} onOpenChange={(next) => !next && !saving && onClose()}>
      <DialogContent className="sm:max-w-3xl" aria-describedby={undefined}>
        <DialogHeader>
          <DialogTitle>{t("助手批量审阅候选", "Batch review with memory agent")}</DialogTitle>
        </DialogHeader>
        <p className="text-muted-foreground text-xs">
          {t(
            "保存即确认内容可供本领域使用，请先核对并脱敏。",
            "Saving verifies entries for domain use. Check them and remove sensitive details first.",
          )}
        </p>
        {rows === undefined && !loadError && (
          <p role="status" className="flex items-center gap-2">
            <LoaderCircle className="size-4 animate-spin" />
            {t("正在读取待审阅候选…", "Loading pending candidates…")}
          </p>
        )}
        {loadError && (
          <p role="alert" className="text-destructive">
            {t("无法读取待审阅候选。", "Could not load pending candidates.")}
          </p>
        )}
        {rows && !rows.length && (
          <p className="text-muted-foreground">{t("本任务暂无待审阅候选。", "No pending candidates for this task.")}</p>
        )}
        {!!rows?.length && (
          <p className="text-sm">
            {t(
              `共 ${rows.length} 条待审阅候选，优先使用已提炼的草稿，缺少草稿时会调用记忆管理助手。`,
              `${rows.length} pending candidates. Saved drafts are reused. Missing drafts require memory agent calls.`,
            )}
            {capped && ` ${t("仅处理前 100 条。", "Only the first 100 are processed.")}`}
          </p>
        )}
        {fatal && (
          <p role="alert" className="text-destructive">
            {fatal}
          </p>
        )}
        {notice && <p role="status">{notice}</p>}
        {!!rows?.length && (
          <div className="max-h-[60vh] space-y-3 overflow-y-auto pr-1">
            {rows.map((row) => {
              const status = view(row);
              const draft = row.draft;
              return (
                <article
                  key={row.candidate.id}
                  className="wrap-anywhere min-w-0 space-y-2 rounded-xl border p-3 text-sm"
                >
                  <div className="flex flex-wrap items-center gap-2 text-xs">
                    {status === "ready" && (
                      <input
                        type="checkbox"
                        aria-label={t(`选择候选 #${row.candidate.id}`, `Select candidate #${row.candidate.id}`)}
                        checked={row.selected}
                        disabled={busy}
                        onChange={(e) => patch(row.candidate.id, { selected: e.target.checked })}
                      />
                    )}
                    {draft && status !== "queued" ? (
                      <Badge variant="outline">{t(...(categories[draft.category] ?? categories.fact))}</Badge>
                    ) : null}
                    <span className="text-muted-foreground">#{row.candidate.id}</span>
                    {draft && (
                      <strong className="font-medium">
                        {[draft.subject, draft.predicate, draft.object].filter(Boolean).join(" · ")}
                      </strong>
                    )}
                  </div>
                  {draft ? (
                    <>
                      <p className="whitespace-pre-wrap">{draft.body}</p>
                      <p className="whitespace-pre-wrap text-muted-foreground text-xs">
                        {t("依据", "Evidence")} · {draft.evidence}
                      </p>
                      <ScopeSummary item={draft} />
                      <p className="whitespace-pre-wrap text-muted-foreground text-xs">
                        {t("原始候选", "Original candidate")} #{row.candidate.id} · {row.candidate.body}
                      </p>
                    </>
                  ) : (
                    <p className="whitespace-pre-wrap">{row.candidate.body}</p>
                  )}
                  {status !== "ready" && (
                    <p
                      role={status === "failed" ? "alert" : "status"}
                      className={`flex items-center gap-2 text-xs ${status === "failed" ? "text-destructive" : "text-muted-foreground"}`}
                    >
                      {(status === "drafting" || status === "saving") && (
                        <LoaderCircle className="size-3 animate-spin" />
                      )}
                      {label(row, status)}
                    </p>
                  )}
                  {!finished(status) && (
                    <div className="flex flex-wrap gap-2">
                      {(status === "ready" || status === "attention") && draft && (
                        <Button
                          size="sm"
                          variant="outline"
                          disabled={busy}
                          onClick={() => onEdit(row.candidate, draft)}
                        >
                          {t("编辑", "Edit")}
                        </Button>
                      )}
                      {status === "failed" && (
                        <>
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={busy}
                            onClick={() => void start(row.candidate.id)}
                          >
                            {t("重试", "Retry")}
                          </Button>
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={busy}
                            onClick={() => onEdit(row.candidate, row.candidate)}
                          >
                            {t("手动填写", "Enter manually")}
                          </Button>
                        </>
                      )}
                      {status !== "drafting" && status !== "saving" && (
                        <Button size="sm" variant="ghost" disabled={busy} onClick={() => reject(row)}>
                          {t("拒绝", "Reject")}
                        </Button>
                      )}
                    </div>
                  )}
                </article>
              );
            })}
          </div>
        )}
        <div className="flex flex-wrap items-center justify-end gap-2">
          {!!rows?.length && (
            <span className="mr-auto text-muted-foreground text-xs">
              {t(`已填写 ${done}/${rows.length}`, `Drafted ${done}/${rows.length}`)}
              {failedCount > 0 && (
                <span className="text-destructive"> · {t(`失败 ${failedCount} 条`, `${failedCount} failed`)}</span>
              )}
            </span>
          )}
          {!!ready.length && (
            <Button
              size="sm"
              variant="ghost"
              disabled={busy}
              onClick={() => {
                const all = selected.length !== ready.length;
                for (const row of ready) patch(row.candidate.id, { selected: all });
              }}
            >
              {selected.length === ready.length ? t("取消全选", "Clear selection") : t("全选", "Select all")}
            </Button>
          )}
          {running ? (
            <Button size="sm" variant="outline" disabled={saving} onClick={stop}>
              {t("停止", "Stop")}
            </Button>
          ) : (
            !!rows?.length && (
              <Button
                size="sm"
                variant="outline"
                disabled={saving || !list.some((row) => ["queued", "failed"].includes(view(row)))}
                onClick={() => void start()}
              >
                {t("开始批量填写", "Start drafting")}
              </Button>
            )
          )}
          <Button size="sm" disabled={busy || !selected.length} onClick={() => void saveSelected()}>
            {t(`保存选中（${selected.length}）`, `Save selected (${selected.length})`)}
          </Button>
          <Button size="sm" variant="ghost" disabled={saving} onClick={onClose}>
            {t("关闭", "Close")}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
