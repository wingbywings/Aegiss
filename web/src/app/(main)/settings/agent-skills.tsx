"use client";

import { useState } from "react";

import { FileCode2 } from "lucide-react";

import { EmptyState, moduleInsetClass, SearchField } from "@/components/console/detail-layout";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { RuntimeAPIError, runtimeMutate } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";
import { cn } from "@/lib/utils";

import { usePanel, useText } from "./common";

export const skillBindingsChannel = "aegiss.skill-bindings";

type Choice = { id: string; name: string; version: string; description: string; enabled: boolean; bound: boolean };
type Selection = { revision: number; items: Choice[] };

export function AgentSkills({ title, path, onClose }: { title: string; path: string; onClose: () => void }) {
  const t = useText();
  const { data, status, refresh } = usePanel<Selection>(path);
  const [draft, edit] = useState<Set<string>>();
  const [query, search] = useState("");
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  const items = data?.items ?? [];
  const selected = draft ?? new Set(items.filter((item) => item.bound).map((item) => item.id));
  const dirty = items.some((item) => item.bound !== selected.has(item.id));
  useDraftGuard(dirty, false);
  const term = query.trim().toLowerCase();
  const matches = items.filter((item) => [item.name, item.description].some((v) => v.toLowerCase().includes(term)));

  function close() {
    if (!busy && (!dirty || confirm(t("放弃未保存的技能修改？", "Discard unsaved skill changes?")))) onClose();
  }

  async function save() {
    if (!data || busy || !dirty) return;
    wait(true);
    fail("");
    try {
      await runtimeMutate(path, { skills: [...selected] }, "PUT", data.revision);
      if (typeof BroadcastChannel !== "undefined") {
        const channel = new BroadcastChannel(skillBindingsChannel);
        channel.postMessage("updated");
        channel.close();
      }
      onClose();
    } catch (e) {
      fail(
        e instanceof RuntimeAPIError && [409, 412, 422].includes(e.status)
          ? t("技能或授权已变更，请重新加载后核对。", "Skills or permissions changed. Reload and review.")
          : t("保存失败，已保留修改。", "Could not save. Your changes are kept."),
      );
    } finally {
      wait(false);
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) close();
      }}
    >
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle className="break-words">
            {title} · {t("技能", "Skills")}
          </DialogTitle>
          <DialogDescription>
            {t(
              "勾选此角色可用的技能。未勾选时，角色无法调用任何技能。",
              "Select the skills this role can use. Leave all unchecked to grant no access.",
            )}
          </DialogDescription>
        </DialogHeader>
        {status}
        {data && !items.length && (
          <EmptyState icon={FileCode2}>
            {t("暂无已启用的技能。", "No enabled skills yet.")}{" "}
            <a href="/skills/" target="_blank" rel="noreferrer" className="underline">
              {t("管理技能", "Manage skills")} ↗
            </a>
            <Button variant="outline" size="sm" onClick={refresh}>
              {t("刷新", "Refresh")}
            </Button>
          </EmptyState>
        )}
        {!!items.length && (
          <>
            <div className="flex items-center gap-2">
              <SearchField
                className="sm:max-w-none sm:flex-1"
                aria-label={t("搜索技能", "Search skills")}
                placeholder={t("搜索技能名称或描述", "Search by name or description")}
                value={query}
                onChange={(e) => search(e.target.value)}
              />
              <Button size="sm" variant="ghost" disabled={busy || !selected.size} onClick={() => edit(new Set())}>
                {t("清空选择", "Clear all")}
              </Button>
            </div>
            <fieldset disabled={busy} className="max-h-[45dvh] min-w-0 space-y-2 overflow-y-auto text-sm">
              {!matches.length && (
                <p className="text-muted-foreground">{t("没有匹配的技能。", "No matching skills.")}</p>
              )}
              {matches.map((item) => (
                <label
                  key={item.id}
                  className={cn(
                    moduleInsetClass,
                    "flex items-start gap-3 p-3 shadow-xs transition-colors hover:bg-muted/50 has-checked:border-primary/50 has-checked:bg-primary/5",
                  )}
                >
                  <input
                    type="checkbox"
                    className="mt-0.5 size-4 shrink-0 accent-primary"
                    aria-label={item.name}
                    checked={selected.has(item.id)}
                    onChange={(e) => {
                      const next = new Set(selected);
                      if (e.target.checked) next.add(item.id);
                      else next.delete(item.id);
                      edit(next);
                    }}
                  />
                  <span className="min-w-0 break-words">
                    <strong className="break-all">{item.name}</strong>{" "}
                    <span className="text-muted-foreground text-xs">
                      v{item.version} · #{item.id}
                    </span>
                    {!item.enabled && <span className="ml-2 text-xs">{t("已停用", "Disabled")}</span>}
                    <span className="mt-1 block text-muted-foreground text-xs">{item.description}</span>
                  </span>
                </label>
              ))}
            </fieldset>
          </>
        )}
        {error && (
          <div role="alert" className="text-destructive text-sm">
            {error}
            <Button
              variant="link"
              onClick={() => {
                edit(undefined);
                fail("");
                refresh();
              }}
            >
              {t("放弃修改并重新加载", "Discard and reload")}
            </Button>
          </div>
        )}
        <DialogFooter className="items-center">
          <span className="mr-auto text-muted-foreground text-xs">
            {t(`已选 ${selected.size} 项`, `${selected.size} selected`)}
          </span>
          <Button disabled={busy} variant="outline" onClick={close}>
            {t("取消", "Cancel")}
          </Button>
          <Button disabled={busy || !dirty} onClick={save}>
            {t("保存技能", "Save skills")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
