"use client";

import { useEffect, useRef, useState } from "react";

import { Archive, Download, KeyRound, LoaderCircle, Trash2, Upload } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { type ProjectSummary, RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

import { useText } from "./common";

type Transfer = {
  id: string;
  project?: string;
  size: number;
  offset: number;
  name?: string;
  state: "packing" | "ready" | "uploading" | "checking" | "preview" | "imported" | "failed";
  tasks: number;
  turbo_tasks: number;
  restricted_tasks: number;
  turbo_triggers: number;
  chats: number;
  files: number;
  artifacts: number;
  knowledge: number;
  code?: string;
  warnings?: Record<string, number>;
};
const base = "/api/v1/transfers";
const partSize = 16 * 1024 * 1024;
function size(bytes: number) {
  return bytes >= 1024 ** 3
    ? (bytes / 1024 ** 3).toFixed(2) + " GiB"
    : bytes >= 1024 ** 2
      ? (bytes / 1024 ** 2).toFixed(2) + " MiB"
      : Math.ceil(bytes / 1024) + " KiB";
}

export function DomainTransfer({ project, compact = false }: { project?: ProjectSummary; compact?: boolean }) {
  const t = useText();
  const [open, show] = useState(false);
  const [job, setJob] = useState<Transfer>();
  const [history, setHistory] = useState<Transfer[]>([]);
  const [key, setKey] = useState("");
  const [name, setName] = useState("");
  const [file, setFile] = useState<File>();
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  const [saved, keep] = useState(false);
  const controller = useRef<AbortController | null>(null);
  const label = project ? t("导出领域", "Export domain") : t("导入领域", "Import domain");
  const state = job?.state;
  const id = job?.id;
  const running = state === "packing" || state === "checking";
  const labels = {
    packing: t("正在收集并加密必要文件", "Collecting and encrypting required files"),
    checking: t("正在解密并校验文件", "Decrypting and verifying files"),
    uploading: t("上传中", "Uploading"),
    ready: t("可下载", "Ready"),
    preview: t("等待确认", "Awaiting confirmation"),
    imported: t("已导入", "Imported"),
    failed: t("失败", "Failed"),
  };
  const messages: Record<string, string> = {
    active_work: t(
      "请先暂停运行中的任务并等待对话结束，然后重新导出。",
      "Pause active tasks and wait for chats to finish before exporting again.",
    ),
    invalid_package: t("密钥不匹配、文件损坏或包版本不兼容。", "Wrong key, damaged file or incompatible package."),
    changed: t("工作区已发生变化，请重试。", "Workspace changed. Try again."),
    space: t("可用磁盘空间不足，请清理后重试。", "Insufficient disk space. Free up space and retry."),
    limit: t("文件数量或大小超出迁移限制。", "Transfer size or file count exceeds the limit."),
    transfer_limit: t("请先清理不需要的迁移记录。", "Remove unused transfers first."),
    invalid_transfer_key: t("迁移密钥格式不正确。", "Invalid migration key."),
    domain_import_failed: t(
      "导入失败，请检查名称、磁盘空间及包版本。",
      "Import failed. Check the name, storage and package version.",
    ),
  };
  const fallback = t("操作失败，请检查连接和磁盘空间后重试。", "Check your connection and disk space and try again.");
  const pollError = t(
    "无法读取进度，请在迁移记录中重新打开。",
    "Cannot refresh progress. Reopen this job from transfer history.",
  );
  useEffect(() => {
    if (!open || !running || !id) return;
    let stopped = false;
    let timer: number;
    async function poll() {
      try {
        const j = await runtimeFetch<Transfer>(base + "/" + id);
        if (stopped) return;
        setJob(j);
        if (j.state === "preview") setName((j.name ?? "").slice(0, 110) + " (import)");
        if (j.state === "packing" || j.state === "checking") timer = window.setTimeout(poll, 1000);
      } catch {
        if (!stopped) fail(pollError);
      }
    }
    void poll();
    return () => {
      stopped = true;
      window.clearTimeout(timer);
    };
  }, [open, id, running, pollError]);
  useEffect(() => () => controller.current?.abort(), []);
  async function perform(action: () => Promise<void>) {
    wait(true);
    fail("");
    try {
      await action();
    } catch (err) {
      if (!(err instanceof DOMException && err.name === "AbortError"))
        fail(err instanceof RuntimeAPIError && err.code ? (messages[err.code] ?? fallback) : fallback);
    } finally {
      wait(false);
    }
  }
  function reset() {
    setJob(undefined);
    setKey("");
    setFile(undefined);
    setName("");
    keep(false);
    fail("");
  }
  function start() {
    show(true);
    reset();
    void perform(async () => {
      if (!project) {
        setHistory(await runtimeFetch<Transfer[]>(base));
        return;
      }
      const { key: secret, ...data } = await runtimeMutate<Transfer & { key: string }>(
        "/api/v1/projects/" + project.id + "/exports",
        {},
      );
      setKey(secret);
      setJob(data);
    });
  }
  function upload() {
    if (!file || !key.trim()) return;
    const ctrl = new AbortController();
    controller.current = ctrl;
    void perform(async () => {
      let j =
        job?.state === "uploading"
          ? await runtimeFetch<Transfer>(base + "/" + job.id)
          : await runtimeMutate<Transfer>("/api/v1/imports", { size: file.size });
      if (file.size !== j.size) throw Error();
      setJob(j);
      while (j.offset < file.size) {
        j = await runtimeFetch<Transfer>("/api/v1/imports/" + j.id + "/parts/" + j.offset, {
          method: "PUT",
          body: file.slice(j.offset, j.offset + partSize),
          signal: ctrl.signal,
        });
        setJob(j);
      }
      setJob(await runtimeMutate<Transfer>("/api/v1/imports/" + j.id + "/preview", { key: key.trim() }));
      setKey("");
      setFile(undefined);
    });
  }
  function saveKey() {
    const url = URL.createObjectURL(new Blob([key + "\n"], { type: "text/plain" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = "domain-" + job?.id.slice(0, 8) + ".key";
    a.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    keep(true);
  }
  function close(value: boolean) {
    if (!value && busy && state !== "uploading") return;
    if (!value && project && key && !saved && state !== "failed") {
      fail(
        t("请先保存迁移密钥，关闭后无法再查看。", "Save the migration key before closing. It will not be shown again."),
      );
      return;
    }
    if (!value) {
      controller.current?.abort();
      reset();
    }
    show(value);
  }
  function remove(j: Transfer) {
    void perform(async () => {
      await runtimeMutate(base + "/" + j.id, undefined, "DELETE");
      setHistory((list) => list.filter((x) => x.id !== j.id));
      if (job?.id === j.id) reset();
    });
  }
  return (
    <>
      <Button
        type="button"
        variant="outline"
        size={compact ? "icon-sm" : "sm"}
        title={label}
        aria-label={label}
        onClick={start}
      >
        {project ? <Download /> : <Upload />}
        {!compact && label}
      </Button>
      <Dialog open={open} onOpenChange={close}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>
              {label}
              {project && " · " + project.name}
            </DialogTitle>
            <DialogDescription>
              {project
                ? t(
                    "包含领域资料、任务依赖、交付快照和标记保留的文件。排除凭据、钱包和未选工作文件。",
                    "Includes materials, dependencies, deliveries and marked files. Excludes credentials, wallets and unselected workspace files.",
                  )
                : t(
                    "只新建领域。暂停的任务会转为已取消，自动触发和外部访问保持关闭。请仅导入可信来源的文件。",
                    "Creates a new domain. Paused tasks become cancelled. Automation and external access stay disabled. Only import trusted files.",
                  )}
            </DialogDescription>
          </DialogHeader>
          {project && key && state !== "failed" && (
            <div className="space-y-2 rounded-lg border bg-muted/40 p-3">
              <p className="text-xs">
                {t(
                  "请将密钥与迁移包分开保管。关闭后无法再次获取密钥。",
                  "Store the key separately. It cannot be retrieved after closing.",
                )}
              </p>
              <Button
                size="sm"
                onClick={() => {
                  saveKey();
                  fail("");
                }}
              >
                <KeyRound />
                {saved ? t("重新保存密钥", "Save key again") : t("保存迁移密钥", "Save migration key")}
              </Button>
            </div>
          )}
          {!project && (!job || state === "uploading") && (
            <>
              <label className="grid gap-1.5">
                {t("领域迁移包", "Domain package")}
                <Input
                  type="file"
                  accept=".aegiss-domain"
                  disabled={busy}
                  onChange={(e) => setFile(e.target.files?.[0])}
                />
              </label>
              <label className="grid gap-1.5">
                {t("迁移密钥文件", "Migration key file")}
                <Input
                  type="file"
                  accept=".key"
                  disabled={busy}
                  onChange={(e) => {
                    const f = e.target.files?.[0];
                    setKey("");
                    if (f && f.size <= 256) void f.text().then((v) => setKey(v.trim()));
                    else if (f) fail(messages.invalid_transfer_key);
                  }}
                />
              </label>
              <Input
                type="password"
                autoComplete="off"
                value={key}
                onChange={(e) => setKey(e.target.value)}
                placeholder={t("或粘贴密钥", "Or paste your key")}
              />
              <Button disabled={busy || !file || !key.trim() || (!!job && job.size !== file.size)} onClick={upload}>
                {job ? t("继续上传并校验", "Resume and verify") : t("上传并预检", "Upload and verify")}
              </Button>
            </>
          )}
          {job && (
            <div className="grid gap-3 rounded-lg border p-3">
              <p role="status" className="flex items-center gap-2 font-medium">
                {running ? <LoaderCircle className="size-4 animate-spin" /> : <Archive className="size-4" />}
                {labels[job.state]} · {size(running ? job.offset : job.size)}
              </p>
              {state === "uploading" && <progress className="w-full" value={job.offset} max={job.size} />}
              {state === "failed" && (
                <p role="alert" className="text-destructive">
                  {messages[job.code ?? ""] ?? fallback}
                </p>
              )}
              {(state === "ready" || state === "preview") && (
                <>
                  <p className="break-words text-xs">
                    {job.name} · {job.tasks} {t("任务", "tasks")} · {job.chats} {t("对话", "chats")} · {job.artifacts}{" "}
                    {t("成果", "artifacts")} · {job.knowledge} {t("知识", "knowledge records")} · {job.files}{" "}
                    {t("工作文件", "workspace files")}
                  </p>
                  {job.tasks > 0 && (
                    <p className="text-xs">
                      {t("Turbo 任务", "Turbo tasks")} {job.turbo_tasks} · {t("普通任务", "Standard tasks")}{" "}
                      {job.tasks - job.turbo_tasks - job.restricted_tasks} · {t("限制写入", "Restricted writes")}{" "}
                      {job.restricted_tasks}
                    </p>
                  )}
                  {state === "preview" && (job.turbo_tasks > 0 || job.turbo_triggers > 0) && (
                    <p className="rounded-md bg-amber-500/10 p-2 text-xs">
                      {t(
                        "将保留原有的 Turbo 设置。导入不会启动任务或启用触发器。重新运行前请核对权限。",
                        "Turbo settings will be preserved. Import will not start tasks or enable triggers. Review permissions before running.",
                      )}{" "}
                      {t("设为 Turbo 的触发器", "Triggers configured for Turbo")} {job.turbo_triggers}
                    </p>
                  )}
                  {!!job.warnings?.legacy_task_mode && (
                    <p role="alert" className="rounded-md bg-amber-500/10 p-2 text-xs">
                      {t(
                        "这个旧版包没有记录任务模式，导入后所有任务都会限制写入。要保留原模式，请升级源实例并重新导出。",
                        "This older package lacks task modes. All tasks will use restricted writes. Update the source instance and export again to preserve the original modes.",
                      )}
                    </p>
                  )}
                  {job.warnings && Object.keys(job.warnings).some((key) => key !== "legacy_task_mode") && (
                    <div className="rounded-md bg-amber-500/10 p-2 text-xs">
                      {t("排除或缺失项目", "Omissions")} · {t("受保护", "Protected")} {job.warnings.protected ?? 0} ·{" "}
                      {t("缺少文件或标记", "Missing files or pins")}{" "}
                      {(job.warnings.missing_required ?? 0) + (job.warnings.missing_selection ?? 0)} ·{" "}
                      {t("不可用引用", "Unavailable references")} {job.warnings.unavailable_reference ?? 0}
                      <p>
                        {t("继续任务前请核对文件和外部授权。", "Review files and permissions before continuing tasks.")}
                      </p>
                    </div>
                  )}
                </>
              )}
              {state === "ready" && (
                <Button asChild>
                  <a href={base + "/" + job.id + "/download"} download>
                    <Download />
                    {t("下载加密领域包", "Download encrypted package")}
                  </a>
                </Button>
              )}
              {state === "preview" && (
                <>
                  <label className="grid gap-1">
                    {t("新领域名称", "New domain name")}
                    <Input value={name} maxLength={120} onChange={(e) => setName(e.target.value)} />
                  </label>
                  <Button
                    disabled={!name.trim() || busy}
                    onClick={() =>
                      void perform(async () => {
                        const j = await runtimeMutate<Transfer>("/api/v1/imports/" + job.id + "/commit", {
                          name: name.trim(),
                        });
                        setJob(j);
                        location.assign("/settings/?tab=domains&project=" + j.project);
                      })
                    }
                  >
                    {t("确认导入到新领域", "Import as a new domain")}
                  </Button>
                </>
              )}
              {state === "imported" && (
                <a className="underline" href={"/settings/?tab=domains&project=" + job.project}>
                  {t("打开新领域", "Open new domain")}
                </a>
              )}
            </div>
          )}
          {busy && <p role="status">{t("正在处理…", "Working…")}</p>}
          {error && (
            <p role="alert" className="text-destructive">
              {error}
            </p>
          )}
          {!project && !job && history.length > 0 && (
            <div className="grid gap-2 border-t pt-3">
              <p className="text-xs text-muted-foreground">
                {t("本次登录的迁移记录 · 最长保留 24 小时", "Transfers in this session · up to 24 hours")}
              </p>
              {history.map((j) => (
                <div key={j.id} className="flex items-center gap-2">
                  <button
                    type="button"
                    disabled={busy}
                    className="min-w-0 flex-1 truncate text-left text-xs underline"
                    onClick={() => {
                      reset();
                      setJob(j);
                      setName((j.name ?? "").slice(0, 110) + " (import)");
                    }}
                  >
                    {j.name ?? j.id.slice(0, 8)} · {labels[j.state]} · {size(j.size)}
                  </button>
                  <Button
                    variant="ghost"
                    size="icon-xs"
                    disabled={busy}
                    aria-label={t("移除迁移记录", "Remove transfer")}
                    onClick={() => remove(j)}
                  >
                    <Trash2 />
                  </Button>
                </div>
              ))}
            </div>
          )}
          {job && !busy && state !== "imported" && (
            <Button variant="ghost" size="sm" onClick={() => remove(job)}>
              {t("取消并清理临时文件", "Cancel and clear temporary files")}
            </Button>
          )}
        </DialogContent>
      </Dialog>
    </>
  );
}
