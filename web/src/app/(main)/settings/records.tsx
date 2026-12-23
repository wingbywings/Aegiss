"use client";
import { useState } from "react";

import { ChevronRight, RefreshCw } from "lucide-react";

import { useConsoleContext } from "@/components/console/console-shell";
import { ListPager, ModuleCard, moduleInsetClass } from "@/components/console/detail-layout";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import type { LLMRecord } from "@/lib/runtime-api";
import { cn } from "@/lib/utils";

import { usePanel, useText } from "./common";
import { selectClass } from "./credential-panel";
import { RecordingControl } from "./recording-control";

export function Records() {
  const t = useText();
  const { projectId, projects } = useConsoleContext();
  const [filters, filter] = useState(new URLSearchParams(projectId ? { project_id: projectId } : {}));
  const [page, go] = useState(0);
  const [id, select] = useState<number>();
  const { data, status, refresh } = usePanel<{ items: LLMRecord[]; total: number }>(
    "/api/v1/llm/records?page=" + page + "&page_size=40&" + filters,
  );
  const pages = Math.max(1, Math.ceil((data?.total ?? 0) / 40));
  return (
    <>
      <RecordingControl />
      <ModuleCard
        tone="indigo"
        title={t("调用记录", "Model calls")}
        actions={
          <Button size="sm" variant="outline" type="submit" form="records-filter">
            <RefreshCw />
            {t("筛选并刷新", "Filter & refresh")}
          </Button>
        }
      >
        <form
          id="records-filter"
          className="grid gap-3 sm:grid-cols-3 xl:grid-cols-4"
          onSubmit={(e) => {
            e.preventDefault();
            const q = new URLSearchParams();
            for (const [key, v] of new FormData(e.currentTarget)) {
              if (typeof v === "string" && v.trim())
                q.set(key, key === "from" || key === "to" ? new Date(v).toISOString() : v.trim());
            }
            filter(q);
            go(0);
            refresh();
          }}
        >
          <label className="grid gap-1.5">
            {t("领域", "Domain")}
            <select className={selectClass} name="project_id" defaultValue={projectId}>
              <option value="">{t("全部领域", "All domains")}</option>
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
          </label>
          {(["model", "run_id", "session", "from", "to"] as const).map((key, i) => (
            <label key={key} className="grid min-w-0 gap-1.5">
              {[t("模型", "Model"), t("运行编号", "Run ID"), t("会话", "Session"), t("从", "From"), t("至", "To")][i]}
              <Input
                className="h-9"
                type={i >= 3 ? "datetime-local" : i === 1 ? "number" : "text"}
                min={i === 1 ? 1 : undefined}
                name={key}
              />
            </label>
          ))}
          <label className="grid gap-1.5">
            {t("状态", "Status")}
            <select className={selectClass} name="status">
              <option value="">{t("全部", "All")}</option>
              <option value="error">{t("失败", "Errors")}</option>
              <option value="ok">{t("成功", "Success")}</option>
            </select>
          </label>
        </form>
        {status}
        {data && (
          <>
            {!data.items.length && (
              <p className="text-center text-muted-foreground text-sm">
                {t("没有符合条件的记录。", "No matching records.")}
              </p>
            )}
            <ul className={moduleInsetClass}>
              {data.items.map((r) => (
                <li key={r.id} className="border-b border-background/70 last:border-0 dark:border-white/10">
                  <button
                    type="button"
                    className="flex w-full flex-wrap items-center gap-x-2 gap-y-1 px-3 py-2 text-left text-xs transition-colors hover:bg-muted"
                    onClick={() => select(r.id)}
                  >
                    <span className="font-mono text-primary">#{r.id}</span>
                    <span className="font-medium">{r.profile_name}</span>
                    <span className="text-muted-foreground">{r.model}</span>
                    <span className="text-muted-foreground">{r.worker}</span>
                    <span className={r.status === "ok" ? "text-emerald-700 dark:text-emerald-400" : "text-destructive"}>
                      {r.status === "ok" ? t("成功", "OK") : r.status === "error" ? t("失败", "Error") : r.status}
                    </span>
                    <span className="tabular-nums text-muted-foreground">{r.latency_ms} ms</span>
                    <span className="tabular-nums text-muted-foreground">
                      {r.input_tokens} → {r.output_tokens} · {t("缓存读写", "Cache R/W")} {r.cache_read}/{r.cache_write}
                    </span>
                    <span className="ml-auto tabular-nums text-muted-foreground">
                      {new Date(r.ts).toLocaleString()}
                    </span>
                  </button>
                </li>
              ))}
            </ul>
            <ListPager
              page={page}
              pages={pages}
              total={data.total}
              onPage={go}
              hasPrev={page > 0}
              hasNext={(page + 1) * 40 < data.total}
            />
          </>
        )}
      </ModuleCard>
      <Dialog
        open={!!id}
        onOpenChange={(open) => {
          if (!open) select(undefined);
        }}
      >
        <DialogContent
          aria-describedby={undefined}
          className="max-sm:w-screen max-sm:max-w-full max-sm:h-dvh max-sm:rounded-none sm:max-h-[90dvh] overflow-y-auto sm:max-w-3xl"
        >
          <DialogTitle>
            {t("调用详情", "Call details")} #{id}
          </DialogTitle>
          {id && <RecordDetail id={id} />}
        </DialogContent>
      </Dialog>
    </>
  );
}
function RecordDetail({ id }: { id: number }) {
  const t = useText();
  const { data: r, status } = usePanel<LLMRecord>("/api/v1/llm/records/" + id);
  return (
    <>
      {status}
      {r && (
        <>
          <p className="break-all text-muted-foreground text-xs">
            {t("领域", "Domain")} #{r.project_id} · {r.session_id} · {r.model}
          </p>
          <div className="space-y-2">
            {(
              [
                ["error", t("错误", "Error")],
                ["request_body", t("请求", "Request")],
                ["response_body", t("响应", "Response")],
                ["raw_request", t("原始请求", "Raw request")],
                ["raw_response", t("原始响应", "Raw response")],
              ] as const
            ).map(
              ([key, label]) =>
                r[key] && (
                  <details key={key} className={cn("group p-3 text-xs", moduleInsetClass)}>
                    <summary className="flex cursor-pointer list-none items-center gap-1.5 font-medium [&::-webkit-details-marker]:hidden">
                      <ChevronRight className="size-3.5 shrink-0 text-muted-foreground transition-transform group-open:rotate-90" />
                      {label}
                    </summary>
                    <pre className="max-h-72 overflow-auto pt-2 whitespace-pre-wrap break-all">{r[key]}</pre>
                  </details>
                ),
            )}
          </div>
        </>
      )}
    </>
  );
}
