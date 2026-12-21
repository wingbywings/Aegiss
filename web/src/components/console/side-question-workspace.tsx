"use client";

import { type FormEvent, useCallback, useEffect, useState } from "react";

import { moduleToneClass } from "@/components/console/detail-layout";
import { MessageInput } from "@/components/console/message-input";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import {
  askConversationSideQuestion,
  askExplorationSideQuestion,
  openSideQuestions,
  type SideQuestionExchange,
} from "@/lib/runtime-api";
import { cn } from "@/lib/utils";

import Markdown from "./markdown";

function mergeExchange(items: SideQuestionExchange[], next: SideQuestionExchange) {
  const prev = items.find((item) => item.id === next.id);
  if (prev && prev.sequence >= next.sequence) return items;
  return [...items.filter((item) => item.id !== next.id), next].sort((a, b) => a.ordinal - b.ordinal).slice(-50);
}

export const SIDE_QUESTION_DIALOG_CLASS = cn(
  "flex h-[min(85dvh,54rem)] max-h-[90dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-4xl lg:max-w-5xl",
  moduleToneClass("violet"),
);

export function SideQuestionWorkspace({
  mode,
  targetId,
  intentId = 0,
  role = "planner",
}: {
  mode: "exploration" | "conversation";
  targetId: number;
  intentId?: number;
  role?: string;
}) {
  const { locale } = useLocale();
  const copy = consoleCopy[locale].chat;
  const [items, setItems] = useState<SideQuestionExchange[]>([]);
  const [question, setQuestion] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [defaultModel, setDefaultModel] = useState<string>();
  const [reconnecting, setReconnecting] = useState(false);
  const latest = items.at(-1);
  const running = latest?.status === "running";
  const activeModel = running ? latest.context?.answer_model : undefined;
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
    const source = openSideQuestions(mode, targetId, intentId, role);
    source.addEventListener("snapshot", (event) => {
      const snapshot = JSON.parse(event.data);
      setItems(snapshot.items ?? []);
      setDefaultModel(snapshot.default_model);
      setReconnecting(false);
    });
    source.addEventListener("exchange", (event) => receive(JSON.parse(event.data)));
    source.onerror = () => setReconnecting(true);
    return () => source.close();
  }, [mode, targetId, intentId, role, receive]);

  async function handleAsk(e: FormEvent) {
    e.preventDefault();
    const q = question.trim();
    if (!q || !targetId || busy || running) return;
    setBusy(true);
    setError("");
    try {
      const result =
        mode === "exploration"
          ? await askExplorationSideQuestion(targetId, q, intentId, role)
          : await askConversationSideQuestion(targetId, q);
      receive(result);
      setQuestion("");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
      <div className="shrink-0 space-y-3 border-violet-200/70 border-b bg-background/45 px-5 py-3.5 dark:border-violet-400/20 dark:bg-background/25">
        <div aria-live="polite" className="min-w-0 wrap-anywhere text-muted-foreground text-xs">
          {activeModel ? copy.sideActiveModel : copy.sideDefaultModel} ·{" "}
          {activeModel ?? defaultModel ?? consoleCopy[locale].loading}
          {defaultModel === "" && !activeModel && copy.sideUnavailable}
        </div>
        {reconnecting && <p className="text-muted-foreground text-xs">{copy.sideReconnecting}</p>}
        <form onSubmit={handleAsk} className="flex items-end gap-2.5">
          <MessageInput
            value={question}
            onChange={(e) => setQuestion(e.target.value)}
            placeholder={copy.sidePlaceholder}
            disabled={busy}
            className="min-h-10 max-h-32 bg-background"
          />
          <Button type="submit" className="shrink-0" disabled={busy || running || !question.trim()}>
            {copy.askSide}
          </Button>
        </form>
        {error && (
          <p className="wrap-anywhere rounded-md bg-destructive/10 px-3 py-2 text-xs text-destructive">{error}</p>
        )}
      </div>
      <div className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain px-5 py-4">
        <div className="min-w-0 space-y-3">
          {items.length === 0 ? (
            <p className="py-10 text-center text-xs text-muted-foreground">{consoleCopy[locale].emptyState}</p>
          ) : (
            items.map((item) => (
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
                {item.context?.answer_model && item.status !== "running" && (
                  <p className="wrap-anywhere text-muted-foreground text-xs">
                    {copy.sideAnswerModel} · {item.context.answer_model}
                  </p>
                )}
                {item.error && (
                  <p className="wrap-anywhere rounded-md bg-destructive/10 px-3 py-2 text-xs text-destructive">
                    {item.error}
                  </p>
                )}
                {item.answer && (
                  <div className="min-w-0 border-t pt-2.5">
                    <Markdown text={item.answer} className="mx-0 max-w-none" />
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
