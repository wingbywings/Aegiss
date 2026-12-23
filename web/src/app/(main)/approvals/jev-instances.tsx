"use client";

import { useEffect, useState } from "react";

import { Plus, ShieldCheck } from "lucide-react";

import { EmptyState, ModuleCard, ModuleRow } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import {
  deleteJevInstance,
  fetchJevModels,
  type JevDraft,
  type JevInstance,
  listJevInstances,
  RuntimeAPIError,
  saveJevInstance,
  testJevInstance,
} from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";

import { selectClass } from "../settings/credential-panel";

function draftFor(item?: JevInstance): JevDraft {
  return {
    id: item?.id ?? "",
    revision: item?.revision ?? 0,
    name: item?.name ?? "",
    model: item?.model ?? "jev-latest",
    base_url: item?.base_url ?? "https://api.typesafe.ai",
    api_key: "",
    proxy: "",
    clear_proxy: false,
  };
}

const problems: Record<string, [string, string]> = {
  jev_models_failed: ["拉取失败，请检查模型接口和网络。", "Could not fetch models. Check the endpoint and network."],
  invalid_jev_url: ["请使用 HTTPS 地址。本机回环地址可用 HTTP。", "Use HTTPS, or HTTP for a loopback address."],
  invalid_jev_key: ["请填写有效的 API Key。", "Enter a valid API key."],
  invalid_jev_proxy: [
    "请检查代理地址，支持 HTTP、HTTPS 和 SOCKS5。",
    "Check the proxy URL. HTTP, HTTPS and SOCKS5 are supported.",
  ],
  invalid_jev_name_model: ["请检查实例名称和模型名称。", "Check the instance and model names."],
  jev_key_required_for_route: [
    "修改服务地址或代理后，请重新填写 API Key。",
    "Re-enter the API key after changing the URL or proxy.",
  ],
  jev_duplicate: ["实例名称已存在。", "This instance name is taken."],
  jev_in_use: ["请先切换审批模型并保存全局设置。", "Switch reviewers and save global settings first."],
  jev_storage_unavailable: [
    "无法读写加密配置，请检查数据目录和实例密钥。",
    "Check the data directory and instance encryption key.",
  ],
  jev_missing: ["找不到该实例，请刷新页面。", "Instance missing. Refresh the page."],
  jev_changed: ["实例已被修改，请刷新后重试。", "Instance changed. Refresh and try again."],
  jev_auth_failed: [
    "认证失败，请检查 API Key 和模型权限。",
    "Authentication failed. Check the API key and model access.",
  ],
  jev_endpoint_missing: ["未找到接口，请检查服务地址和模型名称。", "Endpoint missing. Check the URL and model name."],
  jev_rate_limited: ["请求过于频繁，请稍后重试。", "Rate limited. Try again later."],
  jev_timeout: ["连接超时，请检查网络和代理。", "Connection timed out. Check the network and proxy."],
  jev_test_failed: [
    "未收到有效裁决，请检查地址、代理和模型名称。",
    "No valid verdict received. Check the URL, proxy and model.",
  ],
};

type Props = {
  items: JevInstance[];
  onUpdate: (items: JevInstance[]) => void;
  selected?: string;
  pending?: string;
};

export function JevInstances({ items, onUpdate, selected, pending }: Props) {
  const { locale } = useLocale();
  const t = (cn: string, en: string) => (locale === "zh" ? cn : en);
  const [draft, setDraft] = useState<JevDraft>();
  const [busy, setBusy] = useState("load");
  const [models, setModels] = useState<string[]>([]);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const editing = items.find((i) => i.id === draft?.id);
  useDraftGuard(!!draft && JSON.stringify(draft) !== JSON.stringify(draftFor(editing)));
  useEffect(() => {
    let active = true;
    void listJevInstances()
      .then((res) => {
        if (active) onUpdate(res.items);
      })
      .catch(() => {
        if (active) setError("jev_storage_unavailable");
      })
      .finally(() => {
        if (active) setBusy("");
      });
    return () => {
      active = false;
    };
  }, [onUpdate]);

  function edit(next?: JevDraft) {
    if (
      !draft ||
      !next ||
      next.id !== draft.id ||
      next.base_url !== draft.base_url ||
      next.api_key !== draft.api_key ||
      next.proxy !== draft.proxy ||
      next.clear_proxy !== draft.clear_proxy
    )
      setModels([]);
    setError("");
    setNotice("");
    setDraft(next);
  }
  async function run(key: string, fn: () => Promise<void>) {
    setBusy(key);
    setNotice("");
    setError("");
    try {
      await fn();
    } catch (e) {
      setError((e instanceof RuntimeAPIError && e.code) || "unknown");
    } finally {
      setBusy("");
    }
  }
  function test(value: JevDraft) {
    return run(`test:${value.id}`, async () => {
      const result = await testJevInstance(value);
      setNotice(
        `${value.name} · ${t("连接成功", "Connected")} · ${result.latency_ms} ms · ${result.model} · ${result.reply}`,
      );
    });
  }
  function remove(item: JevInstance) {
    if (!window.confirm(t(`删除 Jev 实例「${item.name}」？`, `Delete Jev instance “${item.name}”?`))) return;
    void run("delete", async () => {
      onUpdate((await deleteJevInstance(item)).items);
      setNotice(t("实例已删除", "Instance deleted"));
    });
  }
  const problem = problems[error];
  return (
    <ModuleCard
      tone="violet"
      title={t("Jev 审批实例", "Jev reviewers")}
      description={t(
        "仅用于工具审批。新增后在下方「审批模型」中选择实例并保存全局设置。编辑已选实例会对下一次审查生效。",
        "For tool approvals only. Select a saved instance under Reviewer below and save global settings. Edits apply to the next review.",
      )}
      actions={
        <Button size="sm" variant="outline" disabled={!!busy} onClick={() => edit(draftFor())}>
          <Plus />
          {t("新增 Jev 实例", "Add Jev instance")}
        </Button>
      }
    >
      {!items.length && !busy && (
        <EmptyState icon={ShieldCheck}>{t("暂无 Jev 实例。", "No Jev instances yet.")}</EmptyState>
      )}
      {items.map((item) => (
        <ModuleRow key={item.id} className="flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <strong className="break-all">{item.name}</strong>
              {item.id === selected && <Badge>{t("已选用", "Selected")}</Badge>}
              <Badge variant="secondary">{item.model}</Badge>
            </div>
            <p className="wrap-anywhere text-muted-foreground text-xs">
              {item.base_url} · {t("密钥已加密", "Key encrypted")}
              {item.has_proxy && t(" · 已设置代理", " · Proxy set")}
            </p>
          </div>
          <div className="flex flex-wrap gap-1">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!!busy || !!draft}
              onClick={() => test(draftFor(item))}
            >
              {busy === `test:${item.id}` && !draft ? t("测试中…", "Testing…") : t("测试连接", "Test connection")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!!busy || !!draft}
              onClick={() => edit(draftFor(item))}
            >
              {t("编辑", "Edit")}
            </Button>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              className="text-destructive"
              disabled={!!busy || !!draft || item.id === selected || item.id === pending}
              onClick={() => remove(item)}
            >
              {t("删除", "Delete")}
            </Button>
          </div>
        </ModuleRow>
      ))}
      <Dialog
        open={!!draft}
        onOpenChange={(open) => {
          if (!open && !busy) edit();
        }}
      >
        <DialogContent className="sm:max-w-xl" aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>
              {editing ? t("编辑 Jev 实例", "Edit Jev instance") : t("新增 Jev 实例", "Add Jev instance")}
            </DialogTitle>
          </DialogHeader>
          {draft && (
            <form
              className="space-y-3"
              autoComplete="off"
              onSubmit={(e) => {
                e.preventDefault();
                void run("save", async () => {
                  onUpdate((await saveJevInstance(draft)).items);
                  setDraft(undefined);
                  setNotice(t("实例已保存", "Instance saved"));
                });
              }}
            >
              <fieldset disabled={!!busy} className="grid min-w-0 gap-3 sm:grid-cols-2">
                <label htmlFor="jev-name" className="grid gap-1.5">
                  {t("实例名称", "Instance name")}
                  <Input
                    id="jev-name"
                    required
                    maxLength={128}
                    value={draft.name}
                    onChange={(e) => edit({ ...draft, name: e.target.value })}
                  />
                </label>
                <label htmlFor="jev-model" className="grid gap-1.5">
                  {t("模型名称", "Model name")}
                  <Input
                    id="jev-model"
                    list="jev-model-options"
                    required
                    maxLength={256}
                    value={draft.model}
                    onChange={(e) => edit({ ...draft, model: e.target.value })}
                  />
                </label>
                <datalist id="jev-model-options">
                  {models.map((name) => (
                    <option key={name} value={name} />
                  ))}
                </datalist>
                <label htmlFor="jev-base" className="grid gap-1.5">
                  {t("服务地址", "Base URL")}
                  <Input
                    id="jev-base"
                    required
                    type="url"
                    value={draft.base_url}
                    onChange={(e) => edit({ ...draft, base_url: e.target.value })}
                  />
                </label>
                <label htmlFor="jev-key" className="grid gap-1.5">
                  API Key
                  <Input
                    id="jev-key"
                    type="password"
                    autoComplete="new-password"
                    required={!editing}
                    value={draft.api_key}
                    placeholder={editing ? t("留空保留已保存的密钥", "Leave blank to keep key") : ""}
                    onChange={(e) => edit({ ...draft, api_key: e.target.value })}
                  />
                </label>
                <label htmlFor="jev-proxy" className="grid gap-1.5">
                  {t("代理地址（可选）", "Proxy URL (optional)")}
                  <Input
                    id="jev-proxy"
                    type="password"
                    autoComplete="new-password"
                    disabled={draft.clear_proxy}
                    placeholder={
                      editing?.has_proxy
                        ? t("留空保留已保存的代理", "Leave blank to keep proxy")
                        : "socks5://127.0.0.1:1080"
                    }
                    value={draft.proxy}
                    onChange={(e) => edit({ ...draft, proxy: e.target.value })}
                  />
                </label>
                {editing?.has_proxy && (
                  <label className="flex min-h-9 items-center gap-2">
                    <input
                      type="checkbox"
                      checked={draft.clear_proxy}
                      onChange={(e) => edit({ ...draft, clear_proxy: e.target.checked, proxy: "" })}
                    />
                    {t("清除已保存的代理", "Remove proxy")}
                  </label>
                )}
              </fieldset>
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={!!busy}
                  onClick={() =>
                    run("models", async () => {
                      const data = await fetchJevModels(draft);
                      setModels(data.models);
                      setNotice(
                        data.models.length
                          ? t(`已获取 ${data.models.length} 个模型`, `${data.models.length} models available`)
                          : t("未发现模型，可手动填写。", "No models found. Enter a model manually."),
                      );
                    })
                  }
                >
                  {busy === "models" ? t("拉取中…", "Fetching…") : t("拉取模型", "Fetch models")}
                </Button>
                {models.length > 0 && (
                  <select
                    className={`${selectClass} max-w-full sm:max-w-56`}
                    aria-label={t("账号可用模型", "Available models")}
                    disabled={!!busy}
                    value={models.includes(draft.model) ? draft.model : ""}
                    onChange={(e) => edit({ ...draft, model: e.target.value })}
                  >
                    <option value="" disabled>
                      {t("选择账号模型，或在上方搜索", "Choose a model or search above")}
                    </option>
                    {models.map((name) => (
                      <option key={name}>{name}</option>
                    ))}
                  </select>
                )}
              </div>
              <p className="text-muted-foreground text-xs">
                {t(
                  "修改服务地址或代理时需重新填写密钥。测试会发送一次固定样例，可能产生费用。",
                  "Changing the URL or proxy requires the key again. A test sends one sample request and may incur charges.",
                )}
              </p>
              {notice && (
                <p role="status" className="break-all text-sm">
                  {notice}
                </p>
              )}
              {error && (
                <p role="alert" className="text-destructive">
                  {problem ? t(...problem) : t("操作失败，请稍后重试。", "Request failed. Try again later.")}
                </p>
              )}
              <DialogFooter className="flex-wrap">
                <Button disabled={!!busy} size="sm" type="button" variant="outline" onClick={() => test(draft)}>
                  {busy.startsWith("test:") ? t("测试中…", "Testing…") : t("测试连接", "Test connection")}
                </Button>
                <Button disabled={!!busy} size="sm" type="button" variant="ghost" onClick={() => edit()}>
                  {t("取消", "Cancel")}
                </Button>
                <Button disabled={!!busy} size="sm" type="submit">
                  {t("保存实例", "Save instance")}
                </Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>
      {!draft && notice && (
        <p role="status" className="break-all text-sm">
          {notice}
        </p>
      )}
      {!draft && error && (
        <p role="alert" className="text-destructive">
          {problem ? t(...problem) : t("操作失败，请稍后重试。", "Request failed. Try again later.")}
        </p>
      )}
    </ModuleCard>
  );
}
