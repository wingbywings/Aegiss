"use client";

import { useState } from "react";

import { Cable, ChevronRight } from "lucide-react";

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
import { type MCPServer, RuntimeAPIError, runtimeMutate } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";
import { cn } from "@/lib/utils";

import { usePanel, useText } from "./common";
import { mcpServicesPath } from "./settings-copy";

type Service = Pick<MCPServer, "id" | "name" | "transport" | "tools" | "enabled" | "project_ids"> & {
  bound: boolean;
  allowed: string[] | null;
};
type Selection = { revision: number; items: Service[] };
type Grants = Record<number, string[] | null>;

export function AgentMCP({ title, path, onClose }: { title: string; path: string; onClose: () => void }) {
  const t = useText();
  const { data, status, refresh } = usePanel<Selection>(path);
  const [draft, edit] = useState<Grants>();
  const [query, search] = useState("");
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  const original: Grants = Object.fromEntries((data?.items ?? []).filter((s) => s.bound).map((s) => [s.id, s.allowed]));
  const current = draft ?? original;
  const dirty = JSON.stringify(current) !== JSON.stringify(original);
  useDraftGuard(dirty, false);
  const count = Object.keys(current).length;
  function assign(id: number, tools: string[] | null) {
    const next = { ...current };
    if (tools?.length === 0) delete next[id];
    else next[id] = tools;
    edit(next);
  }
  function close() {
    if (!busy && (!dirty || confirm(t("放弃未保存的 MCP 服务修改？", "Discard unsaved MCP changes?")))) onClose();
  }
  async function save() {
    if (!data || busy || !dirty) return;
    wait(true);
    fail("");
    try {
      const services = Object.entries(current).map(([id, tools]) => ({ id: Number(id), tools }));
      await runtimeMutate(path, { services }, "PUT", data.revision);
      onClose();
    } catch (e) {
      fail(
        e instanceof RuntimeAPIError && [409, 412, 422].includes(e.status)
          ? t("服务清单或授权已变更。请重新加载后核对。", "Services or permissions changed. Reload and review.")
          : t("保存失败，已保留修改。", "Could not save. Your changes are kept."),
      );
    } finally {
      wait(false);
    }
  }
  const term = query.trim().toLowerCase();
  const items =
    data?.items.filter((s) =>
      [s.name, s.transport, ...(s.tools ?? []).map((tool) => tool.name)].some((v) => v.toLowerCase().includes(term)),
    ) ?? [];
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
            {title} · {t("MCP 服务", "MCP services")}
          </DialogTitle>
          <DialogDescription>
            {t(
              "勾选服务即可使用其全部工具，包括今后新增的工具。展开服务可限定工具范围。",
              "Select a service for all current and future tools. Expand it to limit access.",
            )}
          </DialogDescription>
        </DialogHeader>
        {status}
        {data && !data.items.length && (
          <EmptyState icon={Cable}>
            {t("暂无 MCP 服务。", "No MCP services yet.")}{" "}
            <a className="underline" href={mcpServicesPath} target="_blank" rel="noreferrer">
              {t("新建 MCP 服务", "New MCP service")} ↗
            </a>{" "}
            <Button variant="outline" size="sm" onClick={refresh}>
              {t("刷新", "Refresh")}
            </Button>
          </EmptyState>
        )}
        {!!data?.items.length && (
          <>
            <div className="flex items-center gap-2">
              <SearchField
                className="sm:max-w-none sm:flex-1"
                aria-label={t("搜索服务或工具", "Search services or tools")}
                placeholder={t("搜索服务或工具", "Search services or tools")}
                value={query}
                onChange={(e) => search(e.target.value)}
              />
              <Button size="sm" variant="ghost" disabled={busy || !count} onClick={() => edit({})}>
                {t("清空选择", "Clear all")}
              </Button>
            </div>
            <fieldset disabled={busy} className="max-h-[45dvh] min-w-0 space-y-2 overflow-y-auto text-sm">
              {!items.length && (
                <p className="text-muted-foreground">{t("没有匹配的服务。", "No matching services.")}</p>
              )}
              {items.map((s) => {
                const allowed = current[s.id];
                const bound = allowed !== undefined;
                const catalog = new Map((s.tools ?? []).map((tool) => [tool.name, tool]));
                const names = [...new Set([...catalog.keys(), ...(allowed ?? [])])];
                let summary = t("选择工具", "Select tools");
                if (allowed === null) summary = t("全部工具", "All tools");
                else if (allowed) summary = t(`仅限 ${allowed.length} 个工具`, `Only ${allowed.length} tools`);
                return (
                  <div key={s.id} className={cn(moduleInsetClass, "space-y-1 p-3 shadow-xs")}>
                    <label className="flex min-h-6 items-center gap-2">
                      <input
                        type="checkbox"
                        className="size-4 shrink-0 accent-primary"
                        checked={bound}
                        disabled={!s.enabled && !s.bound}
                        aria-label={s.name}
                        onChange={() => assign(s.id, bound ? [] : s.allowed)}
                      />
                      <strong className="break-all">{s.name}</strong>
                      <span className="ml-auto font-mono text-muted-foreground text-xs">
                        {s.transport.toUpperCase()}
                      </span>
                      {!s.enabled && <span className="shrink-0 text-xs">{t("已停用", "Disabled")}</span>}
                    </label>
                    {!!s.project_ids?.length && (
                      <p className="ml-6 text-muted-foreground text-xs">
                        {t("仅限领域 ", "Domains only ")}
                        {s.project_ids.map((id) => "#" + id).join(", ")}
                      </p>
                    )}
                    <details className="group ml-6 text-xs">
                      <summary className="flex cursor-pointer list-none items-center gap-1.5 text-muted-foreground [&::-webkit-details-marker]:hidden">
                        <ChevronRight className="size-3.5 shrink-0 transition-transform group-open:rotate-90" />
                        {summary} ({names.length})
                      </summary>
                      {!names.length && (
                        <p className="mt-2 text-muted-foreground">
                          {t(
                            "尚无工具清单。可直接勾选整个服务，或先在服务管理页探测工具。",
                            "Select the entire service or discover tools on the MCP page first.",
                          )}
                        </p>
                      )}
                      {allowed && (
                        <Button size="sm" variant="link" disabled={!s.enabled} onClick={() => assign(s.id, null)}>
                          {t("改为全部工具", "Allow all tools")}
                        </Button>
                      )}
                      {names.map((name) => {
                        const tool = catalog.get(name);
                        const checked = bound && (!allowed || allowed.includes(name));
                        return (
                          <label key={name} className="mt-2 flex items-start gap-2">
                            <input
                              type="checkbox"
                              className="accent-primary"
                              checked={checked}
                              disabled={!s.enabled || (!tool && !checked)}
                              onChange={() =>
                                assign(
                                  s.id,
                                  checked ? (allowed ?? names).filter((v) => v !== name) : [...(allowed ?? []), name],
                                )
                              }
                            />
                            <span className="break-all">
                              {name}
                              <span className="block text-muted-foreground">
                                {tool ? tool.description : t("不在当前清单中", "Missing from latest catalog")}
                              </span>
                            </span>
                          </label>
                        );
                      })}
                    </details>
                  </div>
                );
              })}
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
          <span className="mr-auto text-muted-foreground text-xs">{t(`已选 ${count} 项`, `${count} selected`)}</span>
          <Button disabled={busy} variant="outline" onClick={close}>
            {t("取消", "Cancel")}
          </Button>
          <Button disabled={busy || !dirty} onClick={save}>
            {t("保存 MCP 服务", "Save MCP services")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
