"use client";

import { useEffect, useRef, useState } from "react";

import { ArrowUp, Bot, LoaderCircle } from "lucide-react";

import { type Scope, ScopeSummary } from "@/components/console/knowledge-scope";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { newIdempotencyKey } from "@/lib/idempotency-key";
import { useLocale } from "@/lib/locale";
import { RuntimeAPIError, runtimeFetch } from "@/lib/runtime-api";

export type MemoryDraft = {
  scope?: Scope;
  starts_at?: string | null;
  subject: string;
  aliases?: string[];
  object_aliases?: string[];
  distinct_names?: string[];
  object_distinct_names?: string[];
  kind: string;
  predicate: string;
  object?: string;
  object_kind?: string;
  applies: string;
  category: string;
  body: string;
  evidence: string;
  expires_at?: string | null;
};
export const categories: Record<string, [string, string]> = {
  fact: ["事实", "Fact"],
  convention: ["长期约定", "Convention"],
  preference: ["偏好", "Preference"],
  decision: ["决定", "Decision"],
  lesson: ["成功经验", "Lesson"],
  warning: ["失败反例", "Counterexample"],
  exception: ["一次性例外（不召回）", "One-off exception (never recalled)"],
};

type Turn = { id: string; user: string; reply: string };
type DraftResponse = { reply: string; draft: MemoryDraft | null };

export function memoryCallError(err: unknown, t: (zh: string, en: string) => string, fallback: [string, string]) {
  if (err instanceof RuntimeAPIError && err.code === "no_llm_configured") {
    return t(
      "助手暂无可用模型。可先手动填写，或在「全局角色模型」中检查记忆管理助手的设置。",
      "No model available. Enter details manually or check the memory agent in Global role models.",
    );
  }
  const text = t(fallback[0], fallback[1]);
  if (err instanceof RuntimeAPIError && err.reason) return `${text} ${t("原因：", "Reason:")} ${err.reason}`;
  return text;
}

export function requestMemoryDraft(
  path: string,
  locale: string,
  signal: AbortSignal,
  fields: Record<string, unknown> = {},
) {
  return runtimeFetch<DraftResponse>(path, {
    method: "POST",
    signal,
    headers: { "Content-Type": "application/json", "Idempotency-Key": newIdempotencyKey() },
    body: JSON.stringify({ locale, offset_minutes: -new Date().getTimezoneOffset(), ...fields }),
  });
}

type Props = {
  root: string;
  busy: boolean;
  onCancel: () => void;
  onEdit: (fields: Partial<MemoryDraft>) => void;
  onSave: (draft: MemoryDraft) => void;
};

export function MemoryAgent({ root, busy, onCancel, onEdit, onSave }: Props) {
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const [turns, setTurns] = useState<Turn[]>([]);
  const [message, setMessage] = useState("");
  const [pending, setPending] = useState("");
  const [error, setError] = useState("");
  const [previous, setPrevious] = useState<MemoryDraft>();
  const [ready, setReady] = useState(false);
  const request = useRef<AbortController | null>(null);
  const log = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLTextAreaElement>(null);
  const draft = ready ? previous : undefined;
  const locked = busy || !!pending;

  useEffect(() => {
    return () => request.current?.abort();
  }, []);
  useEffect(() => {
    if (log.current) log.current.scrollTop = log.current.scrollHeight;
    if (!pending) input.current?.focus();
  }, [pending]);

  async function send() {
    const user = message.trim();
    if (!user || locked || request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setPending(user);
    setMessage("");
    setError("");
    try {
      const result = await requestMemoryDraft(`${root}/draft`, locale, controller.signal, {
        history: turns.slice(-8).map(({ user, reply }) => ({ user, reply })),
        previous,
        message: user,
      });
      setTurns([...turns, { id: newIdempotencyKey(), user, reply: result.reply }]);
      if (result.draft) setPrevious(result.draft);
      setReady(!!result.draft);
    } catch (err) {
      if (controller.signal.aborted) return;
      setMessage(user);
      setError(
        memoryCallError(err, t, [
          "未能整理这条记忆。请重试，或手动填写。",
          "Could not prepare this memory. Retry or enter details manually.",
        ]),
      );
    } finally {
      request.current = null;
      setPending("");
    }
  }

  return (
    <section
      aria-label={t("记忆管理助手", "Memory agent")}
      className="min-w-0 space-y-3 rounded-xl border bg-muted/20 p-4"
    >
      <div className="flex items-center gap-2">
        <Bot className="size-5" />
        <h3 className="mr-auto font-semibold">{t("记忆管理助手", "Memory agent")}</h3>
        <Button size="sm" variant="ghost" disabled={busy} onClick={onCancel}>
          {t("取消", "Cancel")}
        </Button>
      </div>
      <div
        ref={log}
        role="log"
        className="wrap-anywhere max-h-56 space-y-3 overflow-y-auto whitespace-pre-wrap leading-relaxed"
      >
        {!turns.length && !pending && (
          <p>
            {t(
              "想让我记住什么？用一句话告诉我就好，稍后可以继续补充。",
              "What should I remember? Start with one sentence and add details as we go.",
            )}
          </p>
        )}
        {turns.map((turn) => (
          <div key={turn.id} className="space-y-2">
            <p className="ml-auto w-fit max-w-[90%] rounded-xl bg-muted px-3 py-2">{turn.user}</p>
            <p>{turn.reply}</p>
          </div>
        ))}
        {pending && (
          <>
            <p className="ml-auto w-fit max-w-[90%] rounded-xl bg-muted px-3 py-2">{pending}</p>
            <p className="flex items-center gap-2 text-muted-foreground">
              <LoaderCircle className="size-4 animate-spin" />
              {t("正在整理…", "Preparing draft…")}
            </p>
          </>
        )}
      </div>
      {draft && !pending && (
        <div className="wrap-anywhere space-y-2 rounded-lg border bg-background p-3">
          <div className="flex flex-wrap items-center gap-2">
            <strong>{t("记忆草稿", "Memory draft")}</strong>
            <Badge variant="outline">{t(...categories[draft.category])}</Badge>
            <span className="text-muted-foreground text-xs">
              {[draft.subject, draft.predicate, draft.object].filter(Boolean).join(" · ")}
            </span>
          </div>
          {!!draft.aliases?.length && (
            <p className="text-xs">
              {t("主体别名", "Subject aliases")} · {draft.aliases.join(" / ")}
            </p>
          )}
          {!!draft.object_aliases?.length && (
            <p className="text-xs">
              {t("关联实体别名", "Related entity aliases")} · {draft.object_aliases.join(" / ")}
            </p>
          )}
          <p className="whitespace-pre-wrap">{draft.body}</p>
          <p className="whitespace-pre-wrap text-muted-foreground text-xs">
            {t("依据", "Evidence")} · {draft.evidence}
          </p>
          <ScopeSummary item={draft} />
          {draft.applies && (
            <p>
              {t("适用关键词", "Required keyword")} · {draft.applies}
            </p>
          )}
          {draft.expires_at && (
            <p>
              {t("过期时间", "Expires")} · {new Date(draft.expires_at).toLocaleString()}
            </p>
          )}
          <div className="flex flex-wrap items-center justify-end gap-2">
            <Button variant="outline" size="sm" disabled={locked} onClick={() => onEdit(draft)}>
              {t("编辑详情", "Edit details")}
            </Button>
            <Button size="sm" disabled={locked || !!message.trim()} onClick={() => onSave(draft)}>
              {t("确认并保存", "Verify and save")}
            </Button>
          </div>
        </div>
      )}
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
      <form
        className="flex items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          void send();
        }}
      >
        <Textarea
          ref={input}
          aria-label={t("记忆内容", "Memory message")}
          placeholder={
            turns.length
              ? t("补充细节或告诉我哪里需要改…", "Add a detail or tell me what to change…")
              : t("例如，以后周报默认用中文写，先列结论。", "For example, start weekly reports with the conclusions.")
          }
          className="max-h-36 min-w-0 bg-background"
          maxLength={2000}
          value={message}
          disabled={locked}
          onChange={(e) => setMessage(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing && e.keyCode !== 229) {
              e.preventDefault();
              void send();
            }
          }}
        />
        <Button type="submit" disabled={locked || !message.trim()}>
          <ArrowUp />
          {t("发送", "Send")}
        </Button>
      </form>
      <div className="flex flex-wrap items-center justify-between gap-2 text-muted-foreground text-xs">
        <p>
          {t(
            "发送前请先脱敏。只有确认保存后，记忆才会写入当前领域。",
            "Remove sensitive details before sending. Only confirmed memories are saved to this domain.",
          )}
        </p>
        {!draft && (
          <Button
            variant="link"
            size="sm"
            disabled={locked}
            onClick={() =>
              onEdit({
                body: (message || turns[0]?.user || "").slice(0, 1600),
                evidence: t("用户手动确认", "User confirmation"),
              })
            }
          >
            {t("手动填写", "Enter manually")}
          </Button>
        )}
      </div>
    </section>
  );
}
