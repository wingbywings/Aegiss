"use client";
import { useCallback, useEffect, useState } from "react";

import { RotateCw } from "lucide-react";

import { Button } from "@/components/ui/button";
import { useLocale } from "@/lib/locale";
import { RuntimeAPIError, runtimeFetch } from "@/lib/runtime-api";

export function useText() {
  const { locale } = useLocale();
  return (zh: string, en: string) => (locale === "zh" ? zh : en);
}

export function usePanel<T>(path: string, enabled = true) {
  const [result, set] = useState<{ path: string; data?: T; error?: string; at?: number }>({ path });
  const [version, bump] = useState(0);
  const refresh = useCallback(() => bump((n) => n + 1), []);
  const replace = useCallback((data: T) => set({ path, data, at: Date.now() }), [path]);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    runtimeFetch<T>(path, { signal: controller.signal, cache: version ? "reload" : "no-store" })
      .then((data) => {
        if (!controller.signal.aborted) replace(data);
      })
      .catch((e) => {
        if (!controller.signal.aborted)
          set((prev) => ({
            ...(prev.path === path ? prev : { path }),
            error: e instanceof RuntimeAPIError ? e.code || String(e.status) : "network",
          }));
      });
    return () => controller.abort();
  }, [path, version, replace, enabled]);
  const t = useText();
  const { data, error, at } = result.path === path ? result : {};
  const status = error ? (
    <div role="alert" className="flex flex-wrap items-center gap-2 text-destructive text-sm">
      <span className="wrap-anywhere min-w-0">
        {data
          ? t("刷新失败，显示上次成功值", "Refresh failed. Showing previous data")
          : t("读取失败，状态未知", "Unavailable · status unknown")}{" "}
        · {error}
      </span>
      <Button size="sm" variant="outline" onClick={refresh}>
        <RotateCw />
        {t("重试", "Retry")}
      </Button>
    </div>
  ) : !data ? (
    <p role="status" className="text-muted-foreground text-sm">
      {t("正在加载…", "Loading…")}
    </p>
  ) : null;
  return { data, error, at, status, refresh, replace };
}

export type Binding = { role: string; model: string; locked: boolean };
export async function modelImpact(zh: boolean, names?: string[], removing = false) {
  const refs = await runtimeFetch<Binding[]>("/api/v1/llm/bindings");
  const matched = refs.filter((b) => !names || names.includes(b.model));
  const rows = matched.map((b) => b.role + " → " + b.model + (b.locked ? (zh ? "（锁定）" : " (locked)") : ""));
  return {
    blocked: removing && matched.some((b) => b.locked),
    text: rows.length ? "\n" + (zh ? "相关全局角色" : "Related global roles") + "\n" + rows.join("\n") : "",
  };
}
