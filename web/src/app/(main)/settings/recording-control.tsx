"use client";
import { useEffect, useState } from "react";

import { Circle } from "lucide-react";

import { ModuleCard } from "@/components/console/detail-layout";
import { Button } from "@/components/ui/button";
import { runtimeMutate } from "@/lib/runtime-api";
import { cn } from "@/lib/utils";

import { usePanel, useText } from "./common";
import { selectClass } from "./credential-panel";

type Recording = { enabled: boolean; until?: string; bytes: number };
export function RecordingControl({ compact = false }: { compact?: boolean }) {
  const t = useText();
  const url = "/api/v1/llm/recording";
  const { data, status, error, replace, refresh } = usePanel<Recording>(url);
  const [minutes, duration] = useState(15);
  const [busy, wait] = useState(false);
  const [failed, fail] = useState(false);
  useEffect(() => {
    if (!data?.until || !data.enabled) return;
    const timer = setTimeout(refresh, Math.max(1000, Date.parse(data.until) - Date.now() + 500));
    return () => clearTimeout(timer);
  }, [data, refresh]);
  async function toggle() {
    if (!data || busy) return;
    if (
      !data.enabled &&
      !confirm(
        t(
          "将录制全实例接入录制器的模型调用，包括请求、响应和原始报文，可能包含敏感内容。工作台管理员可查看。停止后历史数据仍保留。继续？",
          "Record instrumented calls across all domains, including requests, responses and raw bodies? Sensitive content may be visible to administrators. Stored records remain after stopping.",
        ),
      )
    )
      return;
    wait(true);
    fail(false);
    try {
      replace(await runtimeMutate<Recording>(url, { enabled: !data.enabled, minutes }, "PUT"));
      window.dispatchEvent(new Event("aegiss:recording"));
    } catch {
      fail(true);
      refresh();
    } finally {
      wait(false);
    }
  }
  useEffect(() => {
    window.addEventListener("focus", refresh);
    window.addEventListener("aegiss:recording", refresh);
    return () => {
      window.removeEventListener("aegiss:recording", refresh);
      window.removeEventListener("focus", refresh);
    };
  }, [refresh]);
  if (compact && !data?.enabled) return null;
  // The compact banner is shared with feature pages; keep it as the plain inline row.
  const body = (
    <>
      {status}
      {data && (
        <>
          <div className="flex flex-wrap gap-2 items-center">
            <strong className="flex items-center gap-1.5">
              {data.enabled && !compact && <Circle className="size-3.5 animate-pulse" aria-hidden="true" />}
              {data.enabled ? t("全实例调用录制中", "Instance recording active") : t("调用录制已关闭", "Recording off")}
            </strong>
            {data.enabled && data.until && new Date(data.until).toLocaleString()}
            {!data.enabled && (
              <select
                aria-label={t("录制时长", "Duration")}
                className={cn(selectClass, "h-8 w-auto px-2 text-xs")}
                value={minutes}
                onChange={(e) => duration(+e.target.value)}
              >
                {[15, 60, 240, 0].map((n) => (
                  <option key={n} value={n}>
                    {n ? n + " min" : t("手动停止", "Until stopped")}
                  </option>
                ))}
              </select>
            )}
            <Button
              size="sm"
              variant={data.enabled ? "destructive" : "outline"}
              disabled={busy || !!error}
              onClick={toggle}
            >
              {data.enabled ? t("停止录制", "Stop recording") : t("开启录制", "Start recording")}
            </Button>
          </div>
          {!compact && (
            <p className="text-muted-foreground text-xs">
              {t(
                "全实例 · 仅覆盖接入录制器的调用。持续保留，不自动清理。含索引占用",
                "Instance-wide · instrumented calls only. Retained until removed. Size including indexes",
              )}{" "}
              {(data.bytes / 1048576).toFixed(2)} MiB
            </p>
          )}
        </>
      )}
      {failed && <p role="alert">{t("切换失败，正在核对状态", "Change failed. Rechecking state.")}</p>}
    </>
  );
  return compact ? (
    <div className="flex flex-wrap items-center gap-3 text-destructive text-xs">{body}</div>
  ) : (
    <ModuleCard tone="rose">{body}</ModuleCard>
  );
}
