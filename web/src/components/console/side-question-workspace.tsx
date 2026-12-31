"use client";

import { type FormEvent, useCallback, useEffect, useRef, useState } from "react";

import { CircleHelp, Ellipsis } from "lucide-react";

import { moduleToneClass } from "@/components/console/detail-layout";
import { MessageInput } from "@/components/console/message-input";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import {
  askConversationSideQuestion,
  askExplorationSideQuestion,
  openSideQuestions,
  type SideQuestionExchange,
} from "@/lib/runtime-api";
import type { SideLookup, SideSnapshot } from "@/lib/side-questions";
import { cn } from "@/lib/utils";

import Markdown from "./markdown";
import { EvidencePicker, lookupLabel, SideCitations } from "./side-evidence";

function mergeExchange(items: SideQuestionExchange[], next: SideQuestionExchange) {
  const prev = items.find((item) => item.id === next.id);
  if (prev && prev.sequence >= next.sequence) return items;
  return [...items.filter((item) => item.id !== next.id), next].sort((a, b) => a.ordinal - b.ordinal).slice(-50);
}

export const SIDE_QUESTION_DIALOG_CLASS = cn(
  "flex h-[min(85dvh,54rem)] max-h-[90dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-4xl lg:max-w-5xl",
  moduleToneClass("violet"),
);

export function SideTrigger({ busy, open }: { busy: boolean; open: () => void }) {
  const zh = useLocale().locale === "zh";
  const label = zh ? "只读追问" : "Read-only question";
  if (busy)
    return (
      <Button variant="outline" size="sm" onClick={open}>
        <CircleHelp />
        {label}
      </Button>
    );
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="outline" size="sm" aria-label={zh ? "更多会话操作" : "More conversation actions"}>
          <Ellipsis />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-auto">
        <DropdownMenuItem onSelect={open}>
          <CircleHelp />
          {label}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

type WorkspaceProps = {
  mode: "exploration" | "conversation";
  targetId: number;
  intentId?: number;
  role?: string;
  onDraft?: (text: string) => void;
  stateLabel?: (state: string, locale: string) => string;
};

export function SideQuestionWorkspace(props: WorkspaceProps) {
  const [selection, setSelection] = useState("");
  return <SideThread key={selection} {...props} selection={selection} select={setSelection} />;
}

function SideThread({
  mode,
  targetId,
  intentId = 0,
  role = "planner",
  onDraft,
  stateLabel,
  selection,
  select,
}: WorkspaceProps & { selection: string; select: (v: string) => void }) {
  const { locale } = useLocale();
  const copy = consoleCopy[locale].chat;
  const zh = locale === "zh";
  const t = (cn: string, en: string) => (zh ? cn : en);
  const [snapshot, setSnapshot] = useState<SideSnapshot | undefined>(undefined);
  const [attached, attach] = useState<SideLookup>();
  const [inspect, setInspect] = useState(false);
  const scope = snapshot?.scope;
  const sessionKey = useRef<string>("");
  const [refresh, reload] = useState(0);
  const archive = snapshot?.archived;
  const canInspect = mode === "exploration" && (intentId ? !!scope?.attempt_id : role === "planner");
  const hint = intentId
    ? t(
        "这次执行做了什么？有哪些事实和回执可以核对？",
        "What happened in this run? Which facts and receipts verify it?",
      )
    : t("还有哪些目标缺少证据？哪些执行受阻？", "Which goals lack evidence and which runs are blocked?");

  const [items, setItems] = useState<SideQuestionExchange[]>([]);
  const [question, setQuestion] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [defaultModel, setDefaultModel] = useState<string>();
  const [reconnecting, setReconnecting] = useState(false);
  const latest = items.at(-1);
  const running = latest?.status === "running";
  const activeModel = running ? latest.context?.answer_model : undefined;
  const listRef = useRef<HTMLDivElement>(null);
  const statusLabels: Record<string, string> = {
    running: copy.running,
    completed: locale === "zh" ? "已回答" : "Answered",
    failed: locale === "zh" ? "失败" : "Failed",
    cancelled: locale === "zh" ? "已取消" : "Cancelled",
  };

  const receive = useCallback((item: SideQuestionExchange) => {
    setItems((prev) => mergeExchange(prev, item));
  }, []);

  useEffect(() => {
    if (!targetId) return;
    if (refresh > 0) setReconnecting(true);
    let active = true;
    const source = openSideQuestions(mode, targetId, intentId, role, selection);
    source.addEventListener("snapshot", (event) => {
      if (!active) return;
      const snapshot = JSON.parse(event.data);
      const key = JSON.stringify([snapshot.scope?.revision, snapshot.scope?.attempt_id]);
      if (sessionKey.current && key !== sessionKey.current) {
        attach(undefined);
        setInspect(false);
        setError(zh ? "执行范围已变化，请核对后再提问。" : "Scope changed. Check the selected run before asking.");
      }
      sessionKey.current = key;
      setSnapshot(snapshot);
      setItems(snapshot.items ?? []);
      setDefaultModel(snapshot.default_model);
      setReconnecting(false);
    });
    source.addEventListener("exchange", (event) => {
      if (active) receive(JSON.parse(event.data));
    });
    source.onerror = () => {
      if (active) setReconnecting(true);
    };
    return () => {
      active = false;
      source.close();
    };
  }, [mode, targetId, intentId, role, receive, selection, refresh, zh]);

  useEffect(() => {
    if (running && latest) listRef.current?.scrollTo({ top: 0 });
  }, [running, latest]);

  async function handleAsk(e: FormEvent) {
    e.preventDefault();
    const q = question.trim();
    if (!q || !targetId || busy || running || !scope || archive) return;
    const key = sessionKey.current;
    setBusy(true);
    setError("");
    try {
      const result =
        mode === "exploration"
          ? await askExplorationSideQuestion(targetId, q, intentId, role, scope, attached ? [attached] : [], inspect)
          : await askConversationSideQuestion(targetId, q);
      if (key !== sessionKey.current) return;
      receive(result);
      setQuestion("");
      attach(undefined);
    } catch (err) {
      if (key !== sessionKey.current) return;
      const message = err instanceof Error ? err.message : String(err);
      setError(
        message === "side_scope_changed"
          ? t("执行范围已变化，请刷新记录。", "Scope changed. Refresh records.")
          : message,
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
      <div className="max-h-[56%] shrink-0 space-y-2 overflow-y-auto border-violet-200/70 border-b bg-background/45 px-5 py-3.5 dark:border-violet-400/20 dark:bg-background/25">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <Badge variant="secondary">{t("只读", "Read only")}</Badge>
          <span className="text-muted-foreground">
            {t("根据记录回答，不发送给原会话。", "Answers use saved records and stay outside the original thread.")}
          </span>
          {scope?.revision && !archive && (
            <span className="font-medium">
              {scope.historical ? t("历史 · ", "History · ") : ""}R{scope.revision}
              {scope.attempt_id ? t(" · 执行 #", " · Run #") + scope.attempt_id : ""}
            </span>
          )}
          {snapshot && (!!snapshot.attempts?.length || !!snapshot.archives?.length) && (
            <select
              className="ml-auto max-w-full rounded-md border bg-background px-2 py-1"
              value={selection}
              disabled={busy}
              aria-label={t("选择旁问范围", "Select question scope")}
              onChange={(e) => select(e.target.value)}
            >
              <option value="">{intentId ? t("最新执行", "Latest run") : t("当前修订", "Current revision")}</option>
              {snapshot.attempts?.map((a) => (
                <option key={a.id} value={`a${a.id}`}>
                  {t("执行 #", "Run #")}
                  {a.id} · {stateLabel?.(a.state, locale) ?? a.state}
                </option>
              ))}
              {snapshot.archives?.map((r) => (
                <option key={`r${r}`} value={`r${r}`}>
                  {r ? `R${r}` : t("升级前", "Legacy")} · {t("仅查看", "View only")}
                </option>
              ))}
            </select>
          )}
        </div>
        <div aria-live="polite" className="min-w-0 wrap-anywhere text-muted-foreground text-xs">
          {activeModel ? copy.sideActiveModel : copy.sideDefaultModel} ·{" "}
          {activeModel ?? defaultModel ?? consoleCopy[locale].loading}
          {defaultModel === "" && !activeModel && copy.sideUnavailable}
          {mode === "exploration" && !archive && (
            <button
              type="button"
              disabled={busy}
              className="ml-3 text-primary hover:underline"
              onClick={() => {
                setError("");
                reload((n) => n + 1);
              }}
            >
              {t("刷新记录", "Refresh records")}
            </button>
          )}
        </div>
        {reconnecting && <p className="text-muted-foreground text-xs">{copy.sideReconnecting}</p>}
        {archive ? (
          <p className="text-xs text-muted-foreground">
            {t("历史问答仅供查看，不会带入其他执行。", "Archived questions are excluded from other runs.")}
          </p>
        ) : (
          <>
            {scope && canInspect && (
              <EvidencePicker
                key={`${scope.revision}-${scope.attempt_id}-${refresh}`}
                targetId={targetId}
                intentId={intentId}
                role={role}
                scope={scope}
                attached={attached}
                attach={attach}
                inspect={inspect}
                setInspect={setInspect}
                disabled={busy || running}
              />
            )}
            <form onSubmit={handleAsk} className="flex items-end gap-2.5">
              <MessageInput
                value={question}
                onChange={(e) => setQuestion(e.target.value)}
                placeholder={copy.sidePlaceholder}
                disabled={busy}
                className="min-h-10 max-h-32 bg-background"
              />
              <Button type="submit" className="shrink-0" disabled={busy || running || !question.trim() || !scope}>
                {copy.askSide}
              </Button>
            </form>
            {canInspect && !question && !busy && (
              <button
                type="button"
                className="block text-left text-xs text-primary hover:underline"
                onClick={() => setQuestion(hint)}
              >
                {hint}
              </button>
            )}
          </>
        )}
        {error && (
          <p className="wrap-anywhere rounded-md bg-destructive/10 px-3 py-2 text-xs text-destructive">{error}</p>
        )}
      </div>
      <div ref={listRef} className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain px-5 py-4">
        <div className="min-w-0 space-y-3">
          {items.length === 0 ? (
            <p className="py-10 text-center text-xs text-muted-foreground">{consoleCopy[locale].emptyState}</p>
          ) : (
            [...items].reverse().map((item) => (
              <div
                key={item.id}
                className="min-w-0 space-y-2.5 overflow-hidden rounded-xl border border-background/70 bg-background/75 p-4 text-sm dark:border-white/10 dark:bg-background/40"
              >
                <div className="flex items-start justify-between gap-3">
                  <span className="min-w-0 flex-1 wrap-anywhere font-medium leading-relaxed">{item.question}</span>
                  <Badge className="shrink-0" variant={item.status === "failed" ? "destructive" : "secondary"}>
                    {statusLabels[item.status] ?? item.status}
                  </Badge>
                </div>
                <div className="flex flex-wrap gap-x-3 gap-y-1 text-xs text-muted-foreground">
                  {item.context?.historical && <span>{t("历史复盘", "Historical run")}</span>}
                  {item.snapshot_at && !item.snapshot_at.startsWith("0001") && (
                    <span>
                      {t("会话快照", "Snapshot")} · {new Date(item.snapshot_at).toLocaleString()}
                    </span>
                  )}
                  {item.context?.missing_snapshot && <span>{t("暂无会话快照", "No session snapshot")}</span>}
                  {item.context?.report_as_of && (
                    <span>
                      {t("数据截至", "As of")} · {new Date(item.context.report_as_of).toLocaleString()}
                    </span>
                  )}
                  {[item.context?.snapshot_summarized, item.context?.history_summarized, item.context?.truncated].some(
                    Boolean,
                  ) && <span>{t("上下文已压缩", "Context summarized")}</span>}
                  {[item.context?.read_failed, item.context?.lookup_failed].some(Boolean) && (
                    <span className="text-destructive">{t("部分记录读取失败", "Some records unavailable")}</span>
                  )}
                  {item.context?.sources?.map((q) => (
                    <button
                      type="button"
                      key={JSON.stringify(q)}
                      className="text-primary underline"
                      disabled={busy || archive}
                      onClick={() => {
                        attach(q);
                        setInspect(false);
                      }}
                    >
                      {t("再次引用", "Reuse")} · {lookupLabel(q, zh)}
                    </button>
                  ))}
                  {onDraft && !archive && (
                    <button
                      type="button"
                      className="ml-auto text-primary hover:underline"
                      onClick={() => onDraft(item.question)}
                    >
                      {mode === "conversation"
                        ? t("转为对话草稿", "Draft in chat")
                        : t("转为主会话草稿", "Draft in Main")}
                    </button>
                  )}
                </div>
                {item.context?.answer_model && (
                  <p className="wrap-anywhere text-muted-foreground text-xs">
                    {copy.sideAnswerModel} · {item.context.answer_model}
                  </p>
                )}
                {item.error && (
                  <p className="wrap-anywhere rounded-md bg-destructive/10 px-3 py-2 text-xs text-destructive">
                    {item.error}
                  </p>
                )}
                {(item.answer || item.status === "running") && (
                  <div className="min-w-0 border-t pt-2.5">
                    {item.answer ? (
                      <Markdown text={item.answer} className="mx-0 max-w-none" />
                    ) : (
                      <p className="text-muted-foreground text-xs">
                        {item.context?.phase === "answering"
                          ? t("正在生成回答…", "Generating answer…")
                          : t("正在准备上下文…", "Preparing context…")}
                      </p>
                    )}
                    {item.status === "running" && item.answer && (
                      <span className="bg-foreground/70 ml-0.5 inline-block h-4 w-1.5 animate-pulse align-text-bottom" />
                    )}
                    {canInspect && !archive && scope && item.status !== "running" && item.answer && (
                      <SideCitations
                        key={`${scope.revision}-${scope.attempt_id}-${refresh}`}
                        text={item.answer}
                        targetId={targetId}
                        intentId={intentId}
                        role={role}
                        scope={scope}
                      />
                    )}
                  </div>
                )}
              </div>
            ))
          )}
        </div>
      </div>
    </div>
  );
}
