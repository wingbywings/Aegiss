"use client";

import { useState } from "react";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { useLocale } from "@/lib/locale";
import { type DependencyChoice, type Exploration, RuntimeAPIError, runtimeMutate } from "@/lib/runtime-api";

import { type ArtifactKind, dependencyError } from "./task-dependencies";

export type ImportSource = {
  kind: ArtifactKind;
  id: number;
  name: string;
  version: number;
  size: number;
  source_path: string;
  source_task?: number;
  imported_path?: string;
  import_missing?: boolean;
};
type Change = DependencyChoice & { dependency: boolean };
type Result = { revision: number; changed: boolean; files?: { path: string }[] };
type Props = {
  copyOnlyByDefault?: boolean;
  task: Exploration;
  sources: ImportSource[];
  close: () => void;
  saved: (receipt: string) => void;
};

export function ArtifactImport({ task, sources, close, saved, copyOnlyByDefault }: Props) {
  const editable = task.status === "open" || task.status === "paused";
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [rows, setRows] = useState<Change[]>(() =>
    sources.map((a) => {
      const d = task.dependencies?.find((d) => d.artifact_id === a.id);
      const dependency = editable && !copyOnlyByDefault;
      return {
        artifact_id: a.id,
        dependency,
        import: a.kind === "file",
        inherit: dependency && (d?.inherit ?? !!task.research_period),
        latest: dependency && (d?.latest ?? false),
      };
    }),
  );
  function change(id: number, patch: Partial<Change>) {
    setError("");
    setRows((old) => old.map((row) => (row.artifact_id === id ? { ...row, ...patch } : row)));
  }
  const copies = rows.reduce((n, r, i) => n + (r.import ? sources[i].size : 0), 0);
  const deps = new Map(task.dependencies?.map((d) => [d.artifact_id, d.import ? d.size : 0]));
  rows.forEach((r, i) => {
    if (r.dependency) deps.set(r.artifact_id, r.import ? sources[i].size : 0);
  });
  const limit =
    deps.size > 16 ||
    copies > 64 * 1024 * 1024 ||
    Array.from(deps.values()).reduce((a, b) => a + b, 0) > 64 * 1024 * 1024;
  const material = sources.every((a) => a.kind === "material");
  async function confirm() {
    setBusy(true);
    setError("");
    try {
      const r = await runtimeMutate<Result>(`/api/v1/explorations/${task.id}/artifacts/import`, {
        revision: task.revision,
        status: task.status,
        items: rows,
      });
      const paths = r.files?.map((f) => f.path) ?? [];
      saved(
        `R${r.revision} · ` +
          (r.changed
            ? editable
              ? t("已更新任务输入", "Task inputs updated")
              : t("已复制到工作区", "Copied to workspace")
            : t("所选内容已就绪，无需重复导入", "Already up to date")) +
          (paths.length ? ` · ${t("已导入", "Imported")} ${paths.join("、")}` : ""),
      );
    } catch (e) {
      setError(
        dependencyError(e, zh) ||
          (e instanceof RuntimeAPIError && e.code === "stale_revision"
            ? t(
                "任务状态或修订已变化，请关闭窗口并刷新任务。",
                "Task status or revision changed. Close and refresh the task.",
              )
            : t("操作失败，请刷新后重试。", "Could not apply changes. Refresh and retry.")),
      );
      setBusy(false);
    }
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) close();
      }}
    >
      <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>
            {material
              ? t("设置资料依赖", "Set material dependency")
              : editable
                ? t("导入文件与设置任务依赖", "Import files and set task dependencies")
                : t("导入工作区", "Import to workspace")}{" "}
            · #{task.id}
          </DialogTitle>
          <DialogDescription>
            {material
              ? t(
                  "将引用所选资料并列入任务依赖。Worker 可按权限从成果库读取，工作区不会生成副本。",
                  "Pin this material as a dependency for workers with library access. No workspace copy will be made.",
                )
              : t(
                  "文件将复制到工作区根目录，文件名前加 dep-成果编号-。已导入的副本会保留本地修改，同名冲突时整批取消。",
                  "Copies go to the workspace root with a dep-ID- prefix. Local edits are kept. A name conflict cancels the batch.",
                )}
          </DialogDescription>
        </DialogHeader>
        {editable && !material && (
          <p className="text-sm">
            {t(
              "设为依赖后，Worker 可以查看来源和版本。只导入文件会保留原有依赖设置。",
              "Dependencies tell workers the source and version. Importing only leaves existing dependencies unchanged.",
            )}
          </p>
        )}
        {editable && task.research_period ? (
          <p className="text-muted-foreground text-sm">
            {t(
              "继承设置从本次修改后提交的研究版本生效。已创建的期次和旧基准保持原样。",
              "Inheritance applies to versions submitted after this change. Existing periods and baselines stay unchanged.",
            )}
          </p>
        ) : null}
        <div className="space-y-2">
          {sources.map((a, i) => {
            const r = rows[i];
            const existing = task.dependencies?.find((d) => d.artifact_id === a.id);
            return (
              <fieldset
                key={a.id}
                disabled={busy}
                className="min-w-0 space-y-2 rounded-lg border p-3 text-sm [overflow-wrap:anywhere]"
              >
                <legend className="max-w-full px-1 font-medium">
                  {a.name} · v{a.version} · #{a.id}
                </legend>
                <p className="text-muted-foreground text-xs">
                  {a.source_task ? `${t("任务", "Task")} #${a.source_task} · ` : ""}
                  {a.source_path} · {a.size} B
                </p>
                <div className="flex flex-wrap items-center gap-3">
                  {a.kind === "file" && (
                    <>
                      <span>
                        {a.imported_path && !a.import_missing
                          ? t("复用工作区副本", "Reuse workspace copy")
                          : t("导入工作区", "Import to workspace")}
                      </span>
                      {editable && (
                        <label className="flex items-center gap-1">
                          <input
                            type="checkbox"
                            name="dependArtifact"
                            checked={r.dependency}
                            onChange={(e) =>
                              change(a.id, {
                                dependency: e.target.checked,
                                inherit: e.target.checked && (existing?.inherit ?? !!task.research_period),
                                latest: e.target.checked && !!existing?.latest,
                              })
                            }
                          />
                          {existing
                            ? t("更新依赖设置", "Update dependency settings")
                            : t("设为任务依赖", "Set as task dependency")}
                        </label>
                      )}
                    </>
                  )}
                  {task.research_period && r.dependency ? (
                    <label className="flex flex-wrap items-center gap-1">
                      {t("后续期次", "Future periods")}
                      <select
                        name="inheritArtifact"
                        className="rounded border bg-background p-1"
                        value={!r.inherit ? "none" : r.latest ? "latest" : "fixed"}
                        onChange={(e) =>
                          change(a.id, { inherit: e.target.value !== "none", latest: e.target.value === "latest" })
                        }
                      >
                        <option value="none">{t("不继承", "Do not inherit")}</option>
                        <option value="fixed">{t("继承固定版本", "Keep this version")}</option>
                        <option value="latest">{t("跟随同来源最新版本", "Latest from same source")}</option>
                      </select>
                    </label>
                  ) : null}
                </div>
                {r.inherit && (
                  <p className="text-muted-foreground text-xs">
                    {r.import
                      ? t("后续期次也会导入文件。", "Future periods will also copy the file.")
                      : t("后续期次只引用，无工作区副本。", "Future periods will pin the version without copying it.")}
                  </p>
                )}
              </fieldset>
            );
          })}
        </div>
        <p className="text-amber-700 text-sm dark:text-amber-400">
          {!editable
            ? t(
                "任务已结束，仅复制文件。不会重启任务、修改依赖或改变已提交的成果。",
                "This task has ended. Copying files will preserve its status, dependencies and results.",
              )
            : task.status === "paused"
              ? t(
                  "有变更时整批生成一次任务修订，任务保持暂停。",
                  "Changes create one revision and the task stays paused.",
                )
              : t(
                  "有变更时整批生成一次任务修订，停止当前执行并重新规划。",
                  "Changes create one revision, stop the current run and replan.",
                )}
        </p>
        {(error || limit) && (
          <p role="alert" className="text-destructive text-sm">
            {error ||
              t(
                "任务依赖最多 16 个，每批及依赖导入总量均不得超过 64 MiB。",
                "Up to 16 dependencies and 64 MiB of imports per batch and per dependency list.",
              )}
          </p>
        )}
        <DialogFooter>
          <Button disabled={busy} variant="outline" onClick={close}>
            {t("取消", "Cancel")}
          </Button>
          <Button disabled={busy || limit} onClick={confirm}>
            {busy ? t("正在应用…", "Applying…") : t("确认应用", "Apply changes")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
