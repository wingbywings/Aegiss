"use client";

import { useEffect, useRef, useState } from "react";

import { Copy, Eye, EyeOff, KeyRound, LockKeyhole, RefreshCw, Webhook } from "lucide-react";

import { useConsoleContext } from "@/components/console/console-shell";
import { ModuleBlock, ModuleCard } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import { RuntimeAPIError, runtimeMutate } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";
import { copyText } from "@/lib/utils";

import { usePanel, useText } from "./common";
import { selectClass } from "./credential-panel";
import { tokenValidationMessage } from "./settings-copy";

const endpoint = "/api/v1/settings";
type WebhookConfig = {
  revision: number;
  webhooks: Record<string, { set: boolean; locked: boolean }>;
};

export function WebhookSettings({ focus }: { focus: string }) {
  const { projects, projectId } = useConsoleContext();
  const { data, status, replace, refresh } = usePanel<WebhookConfig>(endpoint);
  const { locale } = useLocale();
  const t = useText();
  const [selected, select] = useState(projectId);
  const [token, setToken] = useState("");
  const [shown, show] = useState(false);
  const [busy, wait] = useState(false);
  const [message, notify] = useState("");
  const [error, fail] = useState("");
  const input = useRef<HTMLInputElement>(null);
  const project = projects.find((p) => String(p.id) === selected);
  const current = data?.webhooks?.[selected];
  const path = `/api/v1/webhooks/projects/${selected}`;
  const action = current?.set ? t("更换令牌", "Replace token") : t("保存并启用", "Save and enable");
  useDraftGuard(!!token, true);

  useEffect(() => {
    if (data && (focus === "AEGISS_WEBHOOK_PROJECT" || focus === "AEGISS_WEBHOOK_TOKEN")) {
      document.getElementById(focus)?.focus();
    }
  }, [data, focus]);

  function draft(value: string) {
    setToken(value);
    fail("");
    notify("");
    if (!value) show(false);
  }

  function discard() {
    if (token && !confirm(t("放弃尚未保存的 Webhook 令牌？", "Discard the unsaved Webhook token?"))) return false;
    draft("");
    return true;
  }

  async function copy(value: string, success: string) {
    notify((await copyText(value)) ? success : t("复制失败，请手动复制。", "Copy failed. Copy the value manually."));
  }

  async function save(revoke: boolean) {
    if (!project || !data || busy || current?.locked || (!revoke && !token)) return;
    const invalid = !revoke && tokenValidationMessage(token, locale === "zh");
    if (invalid) {
      fail(t("访问令牌 · ", "Access token · ") + invalid);
      input.current?.focus();
      return;
    }
    if (
      current?.set &&
      !confirm(
        project.name +
          " · " +
          (revoke
            ? t(
                "撤销后将停止接收该领域的 Webhook 事件。确认撤销？",
                "Stop accepting Webhook events for this domain and revoke its token?",
              )
            : t(
                "更换后旧令牌立即失效，请同步更新调用方。确认更换？",
                "Replace the token now? The old token will stop working immediately.",
              )),
      )
    )
      return;
    wait(true);
    fail("");
    notify("");
    try {
      const webhook = revoke ? { project_id: selected, revoke: true } : { project_id: selected, token };
      const result = await runtimeMutate<WebhookConfig>(endpoint, { revision: data.revision, webhook }, "PATCH");
      replace(result);
      draft("");
      notify(
        project.name + " · " + (revoke ? t("令牌已撤销。", "Token revoked.") : t("令牌已生效。", "Token applied.")),
      );
    } catch (err) {
      const code = err instanceof RuntimeAPIError ? err.code : "";
      if (code === "webhook_token_reused")
        fail(t("该令牌已在使用，请生成或输入其他令牌。", "Token already in use. Choose a different one."));
      else if (code === "settings_conflict" || code === "webhook_locked")
        fail(
          token
            ? t("设置已变化。请先复制新令牌，再重新加载。", "Settings changed. Copy your draft before reloading.")
            : t("设置已变化，请重新加载。", "Settings changed. Reload to continue."),
        );
      else if (code === "webhook_project_unavailable")
        fail(t("领域不可用，请刷新页面后重试。", "Domain unavailable. Refresh the page and try again."));
      else
        fail(
          t(
            "操作未确认，请重新加载并核对令牌状态。",
            "Could not confirm the change. Reload and check the token status.",
          ),
        );
    } finally {
      wait(false);
    }
  }

  if (!data) return status;
  if (!data.webhooks)
    return (
      <p role="alert">{t("请先升级服务端以按领域管理 Webhook。", "Update the server to manage Webhooks by domain.")}</p>
    );
  return (
    <ModuleCard
      tone="rose"
      className="space-y-5"
      icon={<Webhook className="size-4" aria-hidden="true" />}
      title={t("Webhook 事件", "Webhook events")}
      actions={
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => {
            if (discard()) refresh();
          }}
        >
          <RefreshCw />
          {t("重新加载", "Reload")}
        </Button>
      }
    >
      {status}
      {!projects.length ? (
        <p className="text-muted-foreground">
          {t("请先创建领域，再配置 Webhook。", "Create a domain to configure a Webhook.")}
        </p>
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-3">
            <label
              htmlFor="AEGISS_WEBHOOK_PROJECT"
              className="grid min-w-0 flex-1 basis-56 gap-1.5 text-sm sm:max-w-md"
            >
              {t("查看领域", "View domain")}
              <select
                className={selectClass}
                id="AEGISS_WEBHOOK_PROJECT"
                value={selected}
                disabled={busy}
                onChange={(e) => {
                  if (discard()) select(e.target.value);
                }}
              >
                {!project && <option value="">{t("选择领域", "Select a domain")}</option>}
                {projects.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name} · #{p.id}
                    {String(p.id) !== selected && data.webhooks[p.id]?.set ? t(" · 已启用", " · Enabled") : ""}
                  </option>
                ))}
              </select>
            </label>
            {project && (
              <Badge
                variant="outline"
                className={
                  current?.set ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400" : ""
                }
              >
                {current?.set ? t("已启用", "Enabled") : t("未启用", "Disabled")}
              </Badge>
            )}
          </div>
          {project && (
            <>
              <ModuleBlock title={t("事件接收地址", "Endpoint")}>
                <div className="flex flex-wrap items-center gap-2 rounded-md bg-muted px-3 py-2">
                  <code className="mr-auto min-w-0 select-all break-all">POST {path}</code>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      copy(new URL(path, location.origin).href, t("已复制完整地址。", "Endpoint URL copied."))
                    }
                  >
                    <Copy />
                    {t("复制地址", "Copy URL")}
                  </Button>
                </div>
                <p className="text-muted-foreground text-xs">
                  {t(
                    "请求头使用 Authorization: Bearer <令牌>。匹配的事件目标会创建 Run，不会创建 ReAct 任务。",
                    "Send Authorization: Bearer <token>. Matching event objectives start a Run without creating a ReAct task.",
                  )}
                </p>
              </ModuleBlock>
              <ModuleBlock
                title={
                  <span className="flex w-full flex-wrap items-center gap-2">
                    <span className="mr-auto">{t("访问令牌", "Access token")}</span>
                    {current?.locked ? (
                      <Badge variant="secondary">
                        <LockKeyhole />
                        {t("部署端管理", "Managed by host")}
                      </Badge>
                    ) : (
                      current?.set && (
                        <Button size="xs" variant="destructive" disabled={busy || !!token} onClick={() => save(true)}>
                          {t("撤销令牌", "Revoke token")}
                        </Button>
                      )
                    )}
                  </span>
                }
              >
                {current?.locked ? (
                  <p className="text-muted-foreground">
                    {t(
                      "此领域由环境变量配置。请在部署端更新令牌并重启服务。",
                      "This domain uses an environment token. Change it on the host and restart.",
                    )}
                  </p>
                ) : (
                  <fieldset disabled={busy} className="min-w-0 space-y-3">
                    <p className="text-muted-foreground">
                      {t(
                        "每个领域使用独立令牌。切换领域仅查看配置。",
                        "Each domain has its own token. Switching domains only changes this view.",
                      )}
                    </p>
                    <div className="flex flex-wrap items-center gap-2">
                      <div className="relative min-w-0 flex-1 basis-56">
                        <Input
                          key={selected}
                          ref={input}
                          id="AEGISS_WEBHOOK_TOKEN"
                          aria-label={t("访问令牌", "Access token")}
                          aria-describedby="webhook-token-hint"
                          autoComplete="new-password"
                          spellCheck={false}
                          className="h-9 pr-10 font-mono"
                          type={shown ? "text" : "password"}
                          value={token}
                          onChange={(e) => draft(e.target.value)}
                          placeholder={
                            current?.set
                              ? t("已设置，输入新令牌可更换", "Enter a replacement token")
                              : t("输入或生成随机令牌", "Enter or generate a token")
                          }
                        />
                        <Button
                          className="absolute top-0.5 right-1"
                          variant="ghost"
                          size="icon"
                          disabled={!token}
                          aria-label={shown ? t("隐藏令牌", "Hide token") : t("显示令牌", "Show token")}
                          onClick={() => show(!shown)}
                        >
                          {shown ? <EyeOff /> : <Eye />}
                        </Button>
                      </div>
                      <Button
                        variant="outline"
                        onClick={() => {
                          if (token && !discard()) return;
                          draft(
                            Array.from(crypto.getRandomValues(new Uint8Array(32)), (b) =>
                              b.toString(16).padStart(2, "0"),
                            ).join(""),
                          );
                        }}
                      >
                        <KeyRound />
                        {t("生成令牌", "Generate token")}
                      </Button>
                      {token && (
                        <Button variant="outline" onClick={() => copy(token, t("已复制新令牌。", "New token copied."))}>
                          <Copy />
                          {t("复制令牌", "Copy token")}
                        </Button>
                      )}
                    </div>
                    <p id="webhook-token-hint" className="text-xs text-muted-foreground">
                      {t(
                        "使用 32–8192 字节的随机令牌。请在保存前复制，保存后无法查看。",
                        "Use 32–8192 random bytes. Copy the token before saving. It cannot be viewed later.",
                      )}
                    </p>
                    {token && (
                      <div className="flex flex-wrap items-center justify-end gap-2">
                        <span className="mr-auto text-xs font-medium">
                          {project.name} · {t("新令牌待保存", "Unsaved token")}
                        </span>
                        <Button variant="outline" onClick={() => draft("")}>
                          {t("取消", "Cancel")}
                        </Button>
                        <Button onClick={() => save(false)}>{busy ? t("保存中…", "Saving…") : action}</Button>
                      </div>
                    )}
                  </fieldset>
                )}
              </ModuleBlock>
            </>
          )}
        </>
      )}
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
      {message && <p role="status">{message}</p>}
    </ModuleCard>
  );
}
