"use client";

import { useEffect, useState } from "react";

import { PackageOpen, X } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import { type DependencyChoice, RuntimeAPIError, runtimeFetch, type TaskDependency } from "@/lib/runtime-api";

export type ArtifactKind = "material" | "file" | "wallet";
export function artifactKindLabel(kind: ArtifactKind, zh: boolean) {
  if (kind === "wallet") return zh ? "钱包" : "Wallet";
  return kind === "material" ? (zh ? "资料" : "Material") : zh ? "文件 / 程序" : "File / program";
}

type Artifact = {
  kind: ArtifactKind;
  id: number;
  name: string;
  version: number;
  source_path: string;
  source_task?: number;
  size: number;
  withdrawn_at?: string;
  sha256: string;
};
export type Selected = DependencyChoice & { item: Artifact };

export function choices(items: Selected[]) {
  return items.map(({ artifact_id, inherit, latest, import: copy }) => ({
    artifact_id,
    inherit,
    latest,
    import: copy,
  }));
}

export function dependencyError(e: unknown, zh: boolean) {
  if (!(e instanceof RuntimeAPIError)) return "";
  switch (e.code) {
    case "artifact_kind_mismatch":
      return zh
        ? "资料只能引用，文件或程序需导入工作区。请刷新后重新选择。"
        : "Reference materials and import files or programs. Refresh and select again.";
    case "dependency_unavailable":
      return zh
        ? "依赖已撤回、不可用或校验失败，请重新选择成果。"
        : "Dependency unavailable, withdrawn or changed. Review the selected versions.";
    case "invalid_dependencies":
      return zh
        ? "最多选择 16 个不同成果，导入文件合计不能超过 64 MiB。"
        : "Select up to 16 distinct versions and import up to 64 MiB.";
    case "dependency_import_failed":
      return zh
        ? "导入失败，请检查同名文件和工作区写入权限。"
        : "Import failed. Check for file conflicts and workspace permissions.";
    default:
      return "";
  }
}

export function DependencyList({ items }: { items?: TaskDependency[] }) {
  const zh = useLocale().locale === "zh";
  if (!items?.length) return null;
  return (
    <details className="rounded-lg border p-3 text-sm" open>
      <summary className="cursor-pointer font-medium">
        {zh ? "任务依赖" : "Task dependencies"} · {items.length}
      </summary>
      {items.map((d) => (
        <div className="mt-2 wrap-anywhere" key={d.artifact_id}>
          <span>
            {d.name} · V{d.version} · #{d.artifact_id}
            {d.source_task && (zh ? " · 来源任务 #" : " · Source task #") + d.source_task}
          </span>
          <div className="text-muted-foreground text-xs">
            {d.workspace_path || (zh ? "仅引用" : "Reference only")}
            {d.inherit &&
              (d.latest
                ? zh
                  ? " · 后续取最新版"
                  : " · Follow latest"
                : zh
                  ? " · 后续固定此版本"
                  : " · Pinned for later periods")}
          </div>
          <code className="text-muted-foreground text-xs">SHA-256 {d.sha256}</code>
        </div>
      ))}
    </details>
  );
}

export function DependencyPicker({
  project,
  research = false,
  value,
  onChange,
  disabled,
}: {
  project: string;
  research?: boolean;
  value: Selected[];
  onChange: (items: Selected[]) => void;
  disabled?: boolean;
}) {
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [before, setBefore] = useState(0);
  const [rows, setRows] = useState<Artifact[]>([]);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const [more, setMore] = useState(0);
  const [retry, setRetry] = useState(0);
  // biome-ignore lint/correctness/useExhaustiveDependencies: explicit retry
  useEffect(() => {
    if (!open) return;
    const ctrl = new AbortController();
    setBusy(true);
    setFailed(false);
    const timer = setTimeout(async () => {
      try {
        const res = await runtimeFetch<{ items: Artifact[] }>(
          `/api/v1/projects/${project}/artifacts?q=${encodeURIComponent(query.trim())}&before=${before}`,
          { signal: ctrl.signal },
        );
        if (ctrl.signal.aborted) return;
        const active = res.items.filter((i) => !i.withdrawn_at);
        setRows((prev) => (before ? [...prev, ...active] : active));
        setMore(res.items.length === 50 ? res.items[49].id : 0);
      } catch {
        if (!ctrl.signal.aborted) setFailed(true);
      } finally {
        if (!ctrl.signal.aborted) setBusy(false);
      }
    }, 180);
    return () => {
      ctrl.abort();
      clearTimeout(timer);
    };
  }, [open, query, project, before, retry]);
  const patch = (id: number, fields: Partial<DependencyChoice>) =>
    onChange(value.map((v) => (v.artifact_id === id ? { ...v, ...fields } : v)));
  const remove = (id: number) => onChange(value.filter((v) => v.artifact_id !== id));
  const bytes = value.reduce((sum, d) => sum + (d.import ? d.item.size : 0), 0);
  return (
    <fieldset className="min-w-0 space-y-3 rounded-xl border p-3 text-sm" disabled={disabled}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="flex items-center gap-2 font-medium">
          <PackageOpen className="size-4" />
          {t("复用已有成果", "Reuse published files")}
          {value.length > 0 && ` · ${value.length}`}
        </span>
        <Button
          size="sm"
          variant="outline"
          type="button"
          aria-expanded={open}
          onClick={() => {
            setBefore(0);
            setOpen(!open);
          }}
        >
          {open ? t("收起列表", "Close list") : t("选择已有成果", "Choose published files")}
        </Button>
      </div>
      {open && (
        <div className="space-y-2">
          <Input
            type="search"
            aria-label={t("搜索已有成果", "Search published files")}
            placeholder={t("在当前领域中搜索名称或内容", "Search this domain by name or content")}
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setRows([]);
              setBefore(0);
              setMore(0);
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter") e.preventDefault();
            }}
          />
          <div className="max-h-52 divide-y overflow-y-auto">
            {rows.map((item) => {
              const selected = value.some((d) => d.artifact_id === item.id);
              return (
                <label key={item.id} className="flex cursor-pointer items-center gap-3 py-2">
                  <input
                    type="checkbox"
                    name="dependencyArtifact"
                    value={item.id}
                    checked={selected}
                    disabled={
                      !selected &&
                      (value.length >= 16 || (item.kind === "file" && bytes + item.size > 64 * 1024 * 1024))
                    }
                    onChange={() =>
                      selected
                        ? remove(item.id)
                        : onChange([
                            ...value,
                            {
                              artifact_id: item.id,
                              item,
                              import: item.kind === "file",
                              inherit: research,
                              latest: false,
                            },
                          ])
                    }
                  />
                  <span className="min-w-0 wrap-anywhere">
                    {item.name} · V{item.version} · {artifactKindLabel(item.kind, zh)}
                    <span className="block text-xs text-muted-foreground">
                      {item.source_task ? t("任务 #", "Task #") + item.source_task : t("领域资料", "Domain file")} ·{" "}
                      {item.source_path} · {Math.ceil(item.size / 1024)} KiB
                    </span>
                  </span>
                </label>
              );
            })}
          </div>
          {busy ? (
            <p role="status">{t("正在加载…", "Loading…")}</p>
          ) : failed ? (
            <Button variant="outline" type="button" onClick={() => setRetry((r) => r + 1)}>
              {t("加载失败，重试", "Load failed, retry")}
            </Button>
          ) : more ? (
            <Button size="sm" type="button" variant="ghost" onClick={() => setBefore(more)}>
              {t("加载更多", "Load more")}
            </Button>
          ) : (
            !rows.length && (
              <p className="text-muted-foreground">
                {t("没有可选成果，请先在成果库发布。", "No matches. Publish a file first.")}
              </p>
            )
          )}
        </div>
      )}
      {value.map((d) => (
        <div key={d.artifact_id} className="space-y-2 rounded-lg bg-muted/50 p-3">
          <div className="flex items-center justify-between gap-2">
            <span className="min-w-0 wrap-anywhere font-medium">
              {d.item.name} · V{d.item.version} · #{d.artifact_id}
            </span>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              aria-label={t("移除 ", "Remove ") + d.item.name}
              onClick={() => remove(d.artifact_id)}
            >
              <X className="size-4" />
            </Button>
          </div>
          <div className="flex flex-wrap items-center gap-3 text-xs">
            <span>{d.import ? t("导入工作区", "Import into workspace") : t("引用资料", "Reference material")}</span>
            {research && (
              <label className="flex items-center gap-1.5">
                {t("后续期次", "Later periods")}
                <select
                  name="inheritArtifact"
                  className="rounded-md border bg-background p-1.5"
                  value={!d.inherit ? "none" : d.latest ? "latest" : "fixed"}
                  onChange={(e) =>
                    patch(d.artifact_id, { inherit: e.target.value !== "none", latest: e.target.value === "latest" })
                  }
                >
                  <option value="fixed">{t("固定此版本", "Pin version")}</option>
                  <option value="latest">{t("跟随同来源最新版", "Latest from same source")}</option>
                  <option value="none">{t("不继承", "Do not inherit")}</option>
                </select>
              </label>
            )}
          </div>
        </div>
      ))}
      {(open || value.length > 0) && (
        <p className="text-xs text-muted-foreground">
          {t(
            "资料按版本引用，文件和程序导入工作区。最多 16 项，导入合计 64 MiB。压缩包不会自动解压或执行。",
            "Materials are referenced. Files and programs are copied. Up to 16 items and 64 MiB of imports. Archives are never extracted or run automatically.",
          )}
        </p>
      )}
    </fieldset>
  );
}
