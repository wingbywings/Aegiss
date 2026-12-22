"use client";

import type { MemoryDraft } from "@/components/console/memory-agent";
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
import { useLocale } from "@/lib/locale";

const groups = {
  task_types: ["任务类型", "Task types"],
  scenarios: ["业务场景", "Business scenarios"],
  operations: ["操作类型", "Operations"],
  require_all: ["必须全部出现", "Require all"],
  require_any: ["至少出现一项", "Require any"],
  exclude: ["出现任一项即排除", "Exclude if any"],
} as const;
export type Scope = Partial<Record<keyof typeof groups, string[]>>;
const keys = Object.keys(groups) as (keyof Scope)[];
export function readScope(form: FormData): Scope {
  const scope: Scope = {};
  for (const key of keys) {
    const values = String(form.get(key) ?? "")
      .split(/[,，、\n]/)
      .map((v) => v.trim())
      .filter(Boolean);
    if (values.length) scope[key] = values;
    form.delete(key);
  }
  return scope;
}

export function ScopeFields({ scope }: { scope?: Scope }) {
  const zh = useLocale().locale === "zh";
  return (
    <details className="rounded-lg border bg-background p-3 sm:col-span-2" open={keys.some((k) => scope?.[k]?.length)}>
      <summary className="cursor-pointer font-medium">
        {zh ? "适用范围与排序（可选）" : "Scope and ranking (optional)"}
      </summary>
      <p className="mt-2 text-muted-foreground text-xs">
        {zh
          ? "每栏最多 12 项，用逗号分隔。可自由使用业务术语。"
          : "Use up to 12 comma-separated terms per field. Custom terms are welcome."}
      </p>
      {[keys.slice(0, 3), keys.slice(3)].map((group, i) => (
        <fieldset key={group[0]} className="mt-3 grid min-w-0 gap-2 sm:grid-cols-3">
          <legend className="mb-2 text-xs">
            {i === 0
              ? zh
                ? "匹配时优先，不限制其他场景"
                : "Boost matching contexts without restricting others"
              : zh
                ? "按任务或对话原文筛选，留空不限"
                : "Match against the original context. Leave blank for no restriction."}
          </legend>
          {group.map((k) => (
            <label key={k} htmlFor={`scope-${k}`}>
              {groups[k][zh ? 0 : 1]}
              <Input id={`scope-${k}`} name={k} defaultValue={scope?.[k]?.join(", ")} />
            </label>
          ))}
        </fieldset>
      ))}
    </details>
  );
}

export function ScopeSummary({ item, full = false }: { item: Partial<MemoryDraft>; full?: boolean }) {
  const zh = useLocale().locale === "zh";
  const parts = keys.flatMap((k) =>
    item.scope?.[k]?.length ? [groups[k][zh ? 0 : 1] + " · " + item.scope[k]?.join(" / ")] : [],
  );
  if (item.distinct_names?.length)
    parts.push((zh ? "主体易混淆实体" : "Distinct subject names") + " · " + item.distinct_names.join(" / "));
  if (item.object_distinct_names?.length)
    parts.push((zh ? "关联易混淆实体" : "Distinct related names") + " · " + item.object_distinct_names.join(" / "));
  if (item.starts_at) parts.push((zh ? "生效" : "Starts") + " · " + new Date(item.starts_at).toLocaleString());
  if (full) {
    if (item.applies) parts.push((zh ? "适用关键词" : "Required keyword") + " · " + item.applies);
    if (item.expires_at) parts.push((zh ? "过期" : "Expires") + " · " + new Date(item.expires_at).toLocaleString());
    if (!parts.length) parts.push(zh ? "未设置额外条件" : "No extra conditions");
  }
  return parts.length ? (
    <div className="flex flex-wrap gap-x-4 gap-y-1 wrap-anywhere text-muted-foreground text-xs">
      {parts.map((p) => (
        <span key={p}>{p}</span>
      ))}
    </div>
  ) : null;
}

const issues = {
  duplicate: ["相同结论", "Same statement"],
  conflict: ["可能冲突", "Possible conflict"],
  ambiguous: ["实体待区分", "Ambiguous entity"],
  scope: ["适用范围不同", "Different scope"],
  related: ["相关记忆", "Related memory"],
  wording: ["类型或关系写法不同", "Different wording"],
} as const;

type Match = Partial<MemoryDraft> & {
  id: number;
  subject: string;
  kind: string;
  predicate: string;
  body: string;
  result: keyof typeof issues;
};
export type Alignment = { form: MemoryDraft & { artifact_id?: number }; matches: Match[] };
export function needsReview(before: Partial<MemoryDraft>, result: Alignment) {
  return (
    (["subject", "predicate", "object", "kind", "object_kind"] as const).some(
      (k) => before[k] && result.form[k] && before[k] !== result.form[k],
    ) || result.matches.some((m) => m.result !== "related" && m.result !== "scope")
  );
}

function relation(item: Partial<MemoryDraft>) {
  return [
    item.subject,
    item.kind && "(" + item.kind + ")",
    item.predicate,
    item.object,
    item.object && item.object_kind && "(" + item.object_kind + ")",
  ]
    .filter(Boolean)
    .join(" ");
}

export function AlignmentDialog({ result, back, save }: { result: Alignment; back: () => void; save: () => void }) {
  const zh = useLocale().locale === "zh";
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v) back();
      }}
    >
      <DialogContent className="wrap-anywhere sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{zh ? "核对已有知识" : "Review existing knowledge"}</DialogTitle>
          <DialogDescription>
            {zh
              ? "核对将要保存的实体和关系。相同结论会保留各自来源，冲突结论在条件重叠时暂停召回。"
              : "Check the proposed names and relation. Identical claims keep separate sources. Conflicting claims are withheld where conditions overlap."}
          </DialogDescription>
        </DialogHeader>
        <div className="space-y-1 rounded-lg bg-muted p-3">
          <strong>
            {zh ? "将保存" : "To save"} · {relation(result.form)}
          </strong>
          <p>{result.form.body}</p>
          <ScopeSummary item={result.form} full />
        </div>
        {result.matches.map((m) => (
          <div key={m.id} className="space-y-1 border-t pt-2">
            <strong>
              {issues[m.result][zh ? 0 : 1]} #{m.id}
            </strong>
            <p className="text-muted-foreground text-xs">{relation(m)}</p>
            <p>{m.body}</p>
            <ScopeSummary item={m} full />
          </div>
        ))}
        <DialogFooter>
          <Button variant="outline" onClick={back}>
            {zh ? "返回修改" : "Back to edit"}
          </Button>
          <Button onClick={save}>{zh ? "按以上内容保存" : "Save as shown"}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
