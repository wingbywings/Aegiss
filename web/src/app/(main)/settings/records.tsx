"use client";
import { useState } from "react";

import { useConsoleContext } from "@/components/console/console-shell";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import type { LLMRecord } from "@/lib/runtime-api";

import { card, usePanel, useText } from "./common";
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
  return (
    <>
      <RecordingControl />
      <section className={card}>
        <form
          className="grid gap-3 sm:grid-cols-3 xl:grid-cols-4 text-xs"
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
          <label>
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
            <label key={key} className="min-w-0">
              {[t("模型", "Model"), t("运行编号", "Run ID"), t("会话", "Session"), t("从", "From"), t("至", "To")][i]}
              <Input
                type={i >= 3 ? "datetime-local" : i === 1 ? "number" : "text"}
                min={i === 1 ? 1 : undefined}
                name={key}
              />
            </label>
          ))}
          <label>
            {t("状态", "Status")}
            <select className={selectClass} name="status">
              <option value="">{t("全部", "All")}</option>
              <option value="error">{t("失败", "Errors")}</option>
              <option value="ok">{t("成功", "Success")}</option>
            </select>
          </label>
          <Button className="self-end">{t("筛选并刷新", "Filter & refresh")}</Button>
        </form>
        {status}
        {data && (
          <>
            <div className="flex items-center flex-wrap gap-2">
              <span className="mr-auto">
                {data.total} · {page + 1} / {Math.max(1, Math.ceil(data.total / 40))}
              </span>
              <Button variant="outline" disabled={!page} onClick={() => go(page - 1)}>
                {t("上一页", "Previous")}
              </Button>
              <Button variant="outline" disabled={(page + 1) * 40 >= data.total} onClick={() => go(page + 1)}>
                {t("下一页", "Next")}
              </Button>
            </div>
            {!data.items.length && <p>{t("没有符合条件的记录。", "No matching records.")}</p>}
            {data.items.map((r) => (
              <button
                key={r.id}
                type="button"
                className="flex w-full text-left gap-2 flex-wrap border-t pt-3 text-xs hover:underline"
                onClick={() => select(r.id)}
              >
                <b>
                  #{r.id} {r.profile_name} · {r.model}
                </b>{" "}
                {r.worker} ·{" "}
                {r.status === "ok" ? t("成功", "OK") : r.status === "error" ? t("失败", "Error") : r.status} ·{" "}
                {r.latency_ms} ms · {r.input_tokens} → {r.output_tokens} · {t("缓存读写", "Cache R/W")} {r.cache_read}/
                {r.cache_write} <span className="ml-auto">{new Date(r.ts).toLocaleString()}</span>
              </button>
            ))}
          </>
        )}
      </section>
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
          <p className="break-all">
            #{r.project_id} · {r.session_id} · {r.model}
          </p>
          {(["error", "request_body", "response_body", "raw_request", "raw_response"] as const).map(
            (key, i) =>
              r[key] && (
                <details key={key}>
                  <summary>
                    {
                      [
                        t("错误", "Error"),
                        t("请求", "Request"),
                        t("响应", "Response"),
                        t("原始请求", "Raw request"),
                        t("原始响应", "Raw response"),
                      ][i]
                    }
                  </summary>
                  <pre className="text-xs overflow-auto max-h-72 whitespace-pre-wrap break-all">{r[key]}</pre>
                </details>
              ),
          )}
        </>
      )}
    </>
  );
}
