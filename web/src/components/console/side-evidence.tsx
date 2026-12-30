"use client";

import { useRef, useState } from "react";

import { ChevronDown, Search, X } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import { previewSideEvidence, type SideEvidence } from "@/lib/runtime-api";
import { type SideLookup, type SideScope, sideCitations, sideLookup } from "@/lib/side-questions";

export function lookupLabel(q: SideLookup, zh: boolean) {
  const names = {
    trace: zh ? "步骤" : "Step",
    receipts: zh ? "回执" : "Receipt",
    facts: zh ? "事实" : "Fact",
    artifacts: zh ? "交付快照" : "Delivery",
    excerpt: zh ? "交付正文" : "Excerpt",
    node: zh ? "节点" : "Node",
  };
  let label = names[q.kind];
  if (q.id) label += ` #${q.id}`;
  if (q.query) label += ` · ${q.query}`;
  if (q.offset) label += ` +${q.offset}`;
  if (q.before) label += ` <${q.before}`;
  return label;
}

export function EvidencePicker({
  targetId,
  intentId,
  role,
  scope,
  attached,
  attach,
  inspect,
  setInspect,
  disabled,
}: {
  targetId: number;
  intentId: number;
  role: string;
  scope: SideScope;
  attached?: SideLookup;
  attach: (q?: SideLookup) => void;
  inspect: boolean;
  setInspect: (on: boolean) => void;
  disabled: boolean;
}) {
  const zh = useLocale().locale === "zh";
  const t = (cn: string, en: string) => (zh ? cn : en);
  const [kind, setKind] = useState<SideLookup["kind"]>(intentId ? "trace" : "node");
  const panel = useRef<HTMLDetailsElement>(null);
  const [text, setText] = useState("");
  const [evidence, setEvidence] = useState<SideEvidence | undefined>(undefined);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const query = sideLookup(kind, text);
  const page = evidence?.lookups?.[0];
  const records = page?.records ?? [];
  const rows = Array.isArray(records) ? records : [records];
  const last = rows.at(-1);
  let next: SideLookup | undefined;
  if (page?.source.kind === "excerpt" && last?.more) {
    next = { ...page.source, offset: Number(last.end) };
  } else if (page && !page.source.id && last?.id && rows.length === (page.source.kind === "trace" ? 8 : 6)) {
    next = { ...page.source, before: Number(last.id) };
  }
  const placeholder = {
    trace: t("步骤编号或关键词，留空查最近", "Step ID, keyword, or blank for latest"),
    excerpt: t("交付对应的事实编号", "Delivery fact ID"),
    node: t("节点编号", "Node ID"),
    artifacts: t("事实编号，留空查最近", "Fact ID or blank for latest"),
    receipts: t("回执编号，留空查最近", "Receipt ID or blank for latest"),
    facts: t("事实编号，留空查最近", "Fact ID or blank for latest"),
  }[kind];
  async function load(q: SideLookup) {
    setFailed(false);
    setBusy(true);
    try {
      setEvidence(await previewSideEvidence(targetId, intentId, role, scope, [q]));
    } catch {
      setEvidence(undefined);
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }
  const kinds: SideLookup["kind"][] = intentId ? ["trace", "receipts", "facts", "artifacts", "excerpt"] : ["node"];
  return (
    <fieldset disabled={disabled || busy} className="min-w-0 space-y-2 text-xs">
      <div className="flex flex-wrap items-center gap-3">
        <label
          className="inline-flex items-center gap-1.5"
          title={t("最多一次模型检索，最多查询三项记录", "One model selection pass, up to three lookups")}
        >
          <input
            type="checkbox"
            checked={inspect}
            onChange={(e) => {
              setInspect(e.target.checked);
              attach();
            }}
          />
          {t("自动补查记录", "Look up supporting records")}
        </label>
        {attached && (
          <button
            type="button"
            className="inline-flex max-w-full items-center gap-1 rounded-md bg-primary/10 px-2 py-1 text-primary"
            onClick={() => attach()}
          >
            <span className="truncate">
              {t("本次引用", "Attached")} · {lookupLabel(attached, zh)}
            </span>
            <X size={13} />
          </button>
        )}
      </div>
      <details ref={panel} className="group">
        <summary className="inline-flex cursor-pointer items-center gap-1 font-medium text-primary">
          <ChevronDown size={14} className="group-open:rotate-180" />
          {t("查阅并引用记录", "Browse and attach records")}
        </summary>
        <div className="mt-2 flex flex-wrap gap-1.5">
          <select
            aria-label={t("记录类型", "Record type")}
            value={kind}
            className="rounded-md border bg-background px-2"
            onChange={(e) => {
              setKind(e.target.value as SideLookup["kind"]);
              setText("");
              setEvidence(undefined);
              setFailed(false);
            }}
          >
            {kinds.map((k) => (
              <option key={k} value={k}>
                {lookupLabel({ kind: k }, zh)}
              </option>
            ))}
          </select>
          <Input
            className="h-8 min-w-28 flex-1 text-xs"
            value={text}
            maxLength={80}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.nativeEvent.isComposing && query) void load(query);
            }}
            placeholder={placeholder}
          />
          <Button size="sm" type="button" variant="outline" disabled={!query} onClick={() => query && void load(query)}>
            <Search />
            {busy ? t("查询中", "Reading") : t("查询", "Search")}
          </Button>
        </div>
        {failed && (
          <p className="mt-2 text-destructive">
            {t("无法读取，请检查执行范围并重试。", "Unable to read. Check the selected run.")}
          </p>
        )}
        {page && (
          <div className="mt-2 max-h-48 space-y-1 overflow-y-auto rounded-md border bg-background/80 p-2">
            <p className="text-muted-foreground">
              {lookupLabel(page.source, zh)} · {new Date(evidence.as_of).toLocaleString()}
            </p>
            {!rows.length && (
              <p>
                {t(
                  "无可读记录。正文仅支持已归档且校验通过的文本。",
                  "No readable record. Excerpts require verified archived text.",
                )}
              </p>
            )}
            {rows.map((row) => {
              const id = Number(row.id) || page.source.id;
              const src = id && page.source.kind !== "excerpt" ? { kind: page.source.kind, id } : page.source;
              const label = String(row.name || row.summary || row.tool || row.kind || "");
              const summary = String(row.excerpt || row.evidence || row.detail || row.file || "");
              const select = (q: SideLookup) => {
                setInspect(false);
                attach(q);
                if (panel.current) panel.current.open = false;
              };
              return (
                <div key={id ?? "excerpt"} className="space-y-1 border-t py-1.5">
                  <div className="flex flex-wrap items-center gap-2">
                    <strong className="min-w-0 flex-1 wrap-anywhere">
                      {lookupLabel(src, zh)} · {label} {String(row.state ?? "")}
                    </strong>
                    {src.kind === "artifacts" && id && (
                      <button
                        type="button"
                        className="text-primary underline"
                        onClick={() => void load({ kind: "excerpt", id })}
                      >
                        {t("查看正文", "Read excerpt")}
                      </button>
                    )}
                    <button type="button" className="text-primary underline" onClick={() => select(src)}>
                      {t("引用", "Attach")}
                    </button>
                  </div>
                  {summary && <p className="wrap-anywhere whitespace-pre-wrap">{summary}</p>}
                  <details>
                    <summary className="cursor-pointer text-muted-foreground">
                      {t("字段详情", "Record details")}
                    </summary>
                    <pre className="wrap-anywhere whitespace-pre-wrap">{JSON.stringify(row, null, 2)}</pre>
                  </details>
                </div>
              );
            })}
            {next && (
              <button className="text-primary underline" type="button" onClick={() => void load(next)}>
                {t("下一页", "Next page")}
              </button>
            )}
          </div>
        )}
      </details>
    </fieldset>
  );
}

export function SideCitations({
  text,
  targetId,
  intentId,
  role,
  scope,
}: {
  text: string;
  targetId: number;
  intentId: number;
  role: string;
  scope: SideScope;
}) {
  const zh = useLocale().locale === "zh";
  const citations = sideCitations(text, !!intentId);
  const [selected, setSelected] = useState<SideLookup | undefined>(undefined);
  const [body, setBody] = useState("");
  if (!citations.length) return null;
  async function show(q: SideLookup) {
    if (q.kind === selected?.kind && q.id === selected.id) {
      setSelected(undefined);
      return;
    }
    setSelected(q);
    setBody("");
    try {
      const result = await previewSideEvidence(targetId, intentId, role, scope, [q]);
      const data = result.lookups?.[0]?.records;
      const missing = zh ? "未找到该记录" : "Record not found";
      setBody(data && (!Array.isArray(data) || data.length) ? JSON.stringify(data, null, 2) : missing);
    } catch {
      setBody(zh ? "读取失败" : "Read failed");
    }
  }
  return (
    <div className="space-y-2 text-xs">
      <div className="flex flex-wrap gap-2">
        {citations.map((q) => (
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!!selected && !body}
            key={q.kind + q.id}
            onClick={() => void show(q)}
          >
            {zh ? "核对" : "Check"} · {lookupLabel(q, zh)}
          </Button>
        ))}
      </div>
      {selected && (
        <pre className="max-h-44 overflow-y-auto whitespace-pre-wrap wrap-anywhere rounded-md bg-muted/60 p-2">
          {body || (zh ? "读取中…" : "Loading…")}
        </pre>
      )}
    </div>
  );
}
