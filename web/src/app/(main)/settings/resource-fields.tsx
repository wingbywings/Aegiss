"use client";
import { useState } from "react";

import { moduleInsetClass } from "@/components/console/detail-layout";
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
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";
import { cn } from "@/lib/utils";

import { useText } from "./common";
import { embeddingMessage, networkProxyMessage, type Setting, webSearchMessage } from "./settings-copy";

export function ResourcePath({ field, value, edit }: { field: Setting; value: string; edit: (v: string) => void }) {
  const [paths, set] = useState<string[]>();
  const [query, setQuery] = useState("");
  const t = useText();
  const term = query.trim().toLowerCase();
  const filtered = (paths ?? []).filter((p) => p.toLowerCase().includes(term));
  function close() {
    set(undefined);
    setQuery("");
  }
  return (
    <>
      <div className="flex gap-1">
        <Input
          id={field.key}
          list={`${field.key}-choices`}
          value={value}
          disabled={field.locked}
          onChange={(e) => edit(e.target.value)}
        />
        <Button
          type="button"
          variant="outline"
          disabled={field.locked}
          onClick={async () => {
            setQuery("");
            try {
              set((await runtimeFetch<{ items: string[] }>("/api/v1/settings/paths?kind=file")).items);
            } catch {
              set([]);
            }
          }}
        >
          {t("浏览", "Browse")}
        </Button>
      </div>
      <Dialog
        open={paths !== undefined}
        onOpenChange={(open) => {
          if (!open) close();
        }}
      >
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>{t("选择服务器路径", "Choose server path")}</DialogTitle>
            <DialogDescription>
              {paths?.length
                ? t("选择路径，最多显示 200 个", "Choose path · up to 200")
                : t("无可选路径，请检查资源根", "No paths. Check resource root.")}
            </DialogDescription>
          </DialogHeader>
          {paths && paths.length > 0 && (
            <div className="space-y-3">
              <Input
                type="search"
                aria-label={t("搜索路径", "Search paths")}
                placeholder={t("筛选路径…", "Filter paths…")}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
              <div className={cn("max-h-[45dvh] space-y-1 overflow-y-auto p-2 text-xs", moduleInsetClass)}>
                {!filtered.length ? (
                  <p className="py-4 text-center text-muted-foreground">{t("没有匹配的路径", "No matching paths")}</p>
                ) : (
                  filtered.map((p) => (
                    <button
                      key={p}
                      type="button"
                      onClick={() => {
                        edit(p);
                        close();
                      }}
                      className="block w-full break-all rounded px-2.5 py-1.5 text-left font-mono hover:bg-muted"
                    >
                      {p}
                    </button>
                  ))
                )}
              </div>
            </div>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={close}>
              {t("取消", "Cancel")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

export function ConnectionTest({ group }: { group: string }) {
  const [busy, wait] = useState(false);
  const [result, set] = useState("");
  const t = useText();
  const isWebSearch = group === "WEBSEARCH" || group.startsWith("WEBSEARCH_");
  const isNetwork = group === "NETWORK";
  return (
    <div className="flex flex-wrap items-center gap-2">
      <Button
        type="button"
        variant="outline"
        size="sm"
        disabled={busy}
        onClick={async () => {
          if (
            !isWebSearch &&
            !isNetwork &&
            !confirm(
              group +
                " · " +
                t("实例向量服务", "Instance embeddings") +
                "\n" +
                t(
                  "将使用已保存的连接和凭据，执行一次向量测试（可能计费），不保存返回内容。继续？",
                  "Run a potentially billable embedding test with saved credentials? Response data is discarded.",
                ),
            )
          )
            return;
          wait(true);
          set("");
          try {
            await runtimeMutate("/api/v1/settings/check", { group });
            set(t("测试通过", "Check passed"));
          } catch (problem) {
            set(
              problem instanceof RuntimeAPIError
                ? t(
                    ...(isWebSearch
                      ? webSearchMessage(problem.code)
                      : isNetwork
                        ? networkProxyMessage(problem.code)
                        : embeddingMessage(problem.code)),
                  )
                : t("测试失败，请检查配置与网络连接。", "Check failed. Verify configuration and network connectivity."),
            );
          } finally {
            wait(false);
          }
        }}
      >
        {busy ? t("检测中…", "Testing…") : t("测试已保存连接", "Test saved connection")}
      </Button>{" "}
      <span role="status" className="text-xs">
        {result}
      </span>
    </div>
  );
}
