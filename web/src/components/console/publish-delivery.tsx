"use client";

import { useState } from "react";

import { Library } from "lucide-react";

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
import { type DeduplicatedDelivery } from "@/lib/delivery-list";
import { useLocale } from "@/lib/locale";
import { RuntimeAPIError, runtimeMutate } from "@/lib/runtime-api";

import { materialError } from "./material-upload";

export function PublishDeliveryButton({
  project,
  taskId,
  file,
}: {
  project: string;
  taskId: number;
  file: DeduplicatedDelivery;
}) {
  const zh = useLocale().locale === "zh";
  const t = (cn: string, en: string) => (zh ? cn : en);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [name, setName] = useState(file.name.split("/").pop() ?? file.name);
  const [kind, setKind] = useState("");
  const [summary, setSummary] = useState("");

  async function publish() {
    if (busy || !name.trim()) return;
    setBusy(true);
    setError("");
    try {
      const saved = await runtimeMutate<{ name: string; version: number }>(`/api/v1/projects/${project}/artifacts`, {
        source_task: taskId,
        source_path: file.name,
        source_goal: file.goal_id,
        source_fact: file.fact_id,
        name: name.trim(),
        summary,
        kind,
      });
      setNote(`${t("已发布", "Published")} · ${saved.name} v${saved.version}`);
      setOpen(false);
      window.dispatchEvent(new Event("aegiss:published"));
    } catch (err) {
      setError(materialError(t, err instanceof RuntimeAPIError ? err.code : undefined));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <Button
        type="button"
        variant="outline"
        size="sm"
        className="h-7 gap-1 px-2 text-xs"
        onClick={() => {
          setError("");
          setName(file.name.split("/").pop() ?? file.name);
          setKind(file.name.toLowerCase().endsWith(".bgwkey") ? "wallet" : "");
          setOpen(true);
        }}
      >
        <Library className="size-3.5" />
        <span>{t("发布", "Publish")}</span>
      </Button>
      {note && (
        <span role="status" className="text-muted-foreground">
          {note}
        </span>
      )}
      <Dialog
        open={open}
        onOpenChange={(value) => {
          if (!busy) {
            setOpen(value);
            if (!value) setError("");
          }
        }}
      >
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t("发布到成果库", "Publish to library")}</DialogTitle>
            <DialogDescription>
              {t(
                "将这份交付快照发布到本领域成果库。同名发布会新增版本。上限 32 MiB，请先确认不含敏感信息。",
                "Publish this delivery snapshot to the domain library. Publishing the same name adds a version. Limit 32 MiB. Remove sensitive data first.",
              )}
            </DialogDescription>
          </DialogHeader>
          <form
            className="space-y-3 text-xs"
            onSubmit={(event) => {
              event.preventDefault();
              void publish();
            }}
          >
            <label htmlFor={`delivery-artifact-name-${file.fact_id}`} className="grid gap-1.5">
              <span>{t("成果名称", "Artifact name")}</span>
              <Input
                id={`delivery-artifact-name-${file.fact_id}`}
                aria-label={t("成果名称", "Artifact name")}
                value={name}
                onChange={(event) => setName(event.target.value)}
                required
                autoFocus
              />
            </label>
            <label className="grid gap-1.5">
              <span>{t("成果类型", "Artifact type")}</span>
              <select
                className="h-9 rounded-md border bg-background px-2"
                value={kind}
                onChange={(event) => setKind(event.target.value)}
              >
                <option value="">{t("自动识别（按文件名）", "Automatic (by filename)")}</option>
                <option value="material">{t("资料 · 供其他任务引用", "Material · reference from other tasks")}</option>
                <option value="file">{t("文件 / 程序 · 导入工作区", "File / program · import to workspace")}</option>
                <option value="wallet">
                  {t("钱包 · .bgwkey（仅暴露公开地址）", "Wallet · .bgwkey (public addresses only)")}
                </option>
              </select>
            </label>
            <label htmlFor={`delivery-artifact-summary-${file.fact_id}`} className="grid gap-1.5">
              <span>{t("摘要与适用范围", "Summary and applicability")}</span>
              <Input
                id={`delivery-artifact-summary-${file.fact_id}`}
                placeholder={t("摘要与适用范围", "Summary and applicability")}
                value={summary}
                onChange={(event) => setSummary(event.target.value)}
              />
            </label>
            {error && (
              <p role="alert" className="rounded-md bg-destructive/10 px-3 py-2 text-destructive">
                {error}
              </p>
            )}
            <DialogFooter>
              <Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => setOpen(false)}>
                {t("取消", "Cancel")}
              </Button>
              <Button type="submit" size="sm" disabled={busy || !name.trim()}>
                {t("确认发布", "Publish version")}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}
