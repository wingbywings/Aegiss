"use client";

import { type FormEvent, useState } from "react";

import { Copy, RefreshCw } from "lucide-react";

import { ModuleCard } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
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
import { RuntimeAPIError, runtimeMutate } from "@/lib/runtime-api";

import { usePanel, useText } from "./common";

type Extension = {
  id: number;
  project_id: number;
  name: string;
  topic: string;
  revision: number;
  enabled: boolean;
  created_at: string;
};
type ExtensionEvent = {
  id: number;
  event_id: string;
  topic: string;
  extension_revision: number;
  observed_at: string;
  expires_at: string;
  created_at: string;
  payload: unknown;
  fire_count: number;
};
type Result = { extension: Extension; token?: string };
type Operation = { action: "rotate" | "revoke" | "delete"; item: Extension };

type ExtensionList = { extensions: Extension[] };

function extensionItems(data: ExtensionList = { extensions: [] }) {
  return data.extensions;
}

function extensionsURL(project: string) {
  return `/api/v1/projects/${encodeURIComponent(project)}/extensions`;
}

function RecentEventsDialog({ root, item, onClose }: { root: string; item: Extension; onClose: () => void }) {
  const t = useText();
  const eventsPanel = usePanel<{ events: ExtensionEvent[] }>(`${root}/${item.id}/events?limit=20`);
  const events = eventsPanel.data ? eventsPanel.data.events : [];
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
    >
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle className="flex flex-wrap items-center gap-2">
            <span>
              {t("最近投递事件", "Recent events")} · {item.name}
            </span>
            <Badge variant="secondary">{item.topic}</Badge>
          </DialogTitle>
          <DialogDescription>
            {t(
              "显示最近 20 条通过 MCP（emit_event）或 HTTP 成功接收的事件记录。",
              "Showing up to 20 recently accepted events received via MCP (emit_event) or HTTP.",
            )}
          </DialogDescription>
        </DialogHeader>
        <div className="flex justify-end">
          <Button variant="outline" size="sm" onClick={eventsPanel.refresh}>
            <RefreshCw className="size-4" />
            {t("刷新", "Refresh")}
          </Button>
        </div>
        {eventsPanel.status}
        {eventsPanel.data && events.length === 0 && (
          <p className="py-6 text-center text-muted-foreground text-sm">
            {t("暂未收到事件。", "No events received yet.")}
          </p>
        )}
        {events.length > 0 && (
          <ul className="max-h-96 divide-y overflow-y-auto text-xs">
            {events.map((ev) => (
              <li key={ev.id} className="space-y-1.5 py-2.5">
                <div className="flex flex-wrap items-center gap-2">
                  <code className="break-all font-medium">{ev.event_id}</code>
                  <Badge variant="outline">
                    {ev.fire_count > 0
                      ? t(`已入队触发 ${ev.fire_count} 次`, `Queued ${ev.fire_count}`)
                      : t("未触发", "No trigger")}
                  </Badge>
                  <span className="ml-auto text-muted-foreground">{new Date(ev.created_at).toLocaleString()}</span>
                </div>
                <p className="text-muted-foreground">
                  {t("观测时间", "Observed")}: {new Date(ev.observed_at).toLocaleString()} · {t("过期时间", "Expires")}:{" "}
                  {new Date(ev.expires_at).toLocaleString()}
                </p>
                <details>
                  <summary className="cursor-pointer font-medium">{t("查看载荷", "View payload")}</summary>
                  <pre className="mt-1 max-h-48 overflow-auto rounded-md bg-muted p-2 text-xs">
                    {JSON.stringify(ev.payload, null, 2)}
                  </pre>
                </details>
              </li>
            ))}
          </ul>
        )}
        <DialogFooter>
          <Button onClick={onClose}>{t("关闭", "Close")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function DomainExtensions({ project }: { project: string }) {
  const t = useText();
  const root = extensionsURL(project);
  const panel = usePanel<ExtensionList>(root);
  const [pending, setPending] = useState<Operation>();
  const [secret, setSecret] = useState<{ extension: Extension; token: string }>();
  const [snippetTab, setSnippetTab] = useState<"mcp" | "http">("mcp");
  const [viewingEvents, setViewingEvents] = useState<Extension>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [copyStatus, setCopyStatus] = useState("");
  const items = extensionItems(panel.data);
  const operationCopy: Record<
    Operation["action"],
    { title: string; description: string; confirm: string; destructive?: boolean }
  > = {
    rotate: {
      title: t("轮换令牌", "Rotate token"),
      description: t(
        "旧令牌立即失效，待触发事件会被跳过。请更新事件发送端。",
        "The previous token expires immediately and queued events are skipped. Update your sender.",
      ),
      confirm: t("确认", "Confirm"),
    },
    revoke: {
      title: t("撤销扩展", "Revoke extension"),
      description: t(
        "该扩展将停止接收事件，并暂停相关触发器。",
        "This extension will stop receiving events and its triggers will be paused.",
      ),
      confirm: t("确认", "Confirm"),
    },
    delete: {
      title: t("删除扩展", "Delete extension"),
      description: t(
        "将永久删除该扩展及其接收的事件，并暂停相关任务事件触发器（已启动的派生任务历史将保留）。此操作无法撤销。",
        "Permanently delete this extension and its received events, and pause linked task event triggers (existing derived task history is preserved). This cannot be undone.",
      ),
      confirm: t("确认删除", "Delete"),
      destructive: true,
    },
  };
  const dialogCopy = pending ? operationCopy[pending.action] : undefined;
  async function save(op?: Operation, form?: HTMLFormElement) {
    if (busy) return;
    setBusy(true);
    setError("");
    setCopyStatus("");
    try {
      if (op?.action === "delete") {
        await runtimeMutate<void>(`${root}/${op.item.id}`, undefined, "DELETE", op.item.revision);
        panel.replace({ extensions: items.filter((item) => item.id !== op.item.id) });
        setPending(undefined);
        return;
      }
      const fd = form && new FormData(form);
      const path = op ? `${root}/${op.item.id}/${op.action}` : root;
      const body = op
        ? { revision: op.item.revision }
        : { name: String(fd?.get("name")).trim(), topic: String(fd?.get("topic")).trim() };
      const { extension, token } = await runtimeMutate<Result>(path, body);
      panel.replace({ extensions: [extension, ...items.filter((item) => item.id !== extension.id)] });
      setPending(undefined);
      if (form) form.reset();
      if (token) {
        setSnippetTab("mcp");
        setSecret({ extension, token });
      }
    } catch (err) {
      if (err instanceof RuntimeAPIError && err.status === 404) {
        setPending(undefined);
        panel.refresh();
        setError(
          t("该扩展不存在或已被删除，列表已刷新。", "This extension no longer exists. The list has been refreshed."),
        );
      } else if (err instanceof RuntimeAPIError && err.status === 409) {
        setPending(undefined);
        panel.refresh();
        setError(
          t("扩展已更新或名称冲突，请核对后重试。", "An extension changed or the name is in use. Review and retry."),
        );
      } else {
        setPending(undefined);
        setError(
          t(
            "操作失败。请刷新扩展列表并检查名称和主题。",
            "Request failed. Refresh the extension list and check the name and topic.",
          ),
        );
      }
    } finally {
      setBusy(false);
    }
  }
  function register(ev: FormEvent<HTMLFormElement>) {
    ev.preventDefault();
    void save(undefined, ev.currentTarget);
  }
  return (
    <ModuleCard
      tone="sky"
      title={t("事件扩展", "Event extensions")}
      description={t(
        "同一个事件源令牌（ext_...）同时支持 MCP（POST /api/v1/mcp · 仅暴露 emit_event 单工具）与 HTTP（POST /api/v1/extensions/{id}/events）双协议投递；无需开启领域对外 MCP 访问开关，事件统一交由普通任务的「重复与历史 → 事件触发」驱动 Agent 处理。",
        "Each extension token (ext_...) supports both MCP (POST /api/v1/mcp · emit_event only) and HTTP (POST /api/v1/extensions/{id}/events) without enabling full-domain MCP access. Events trigger standard task Agent runs.",
      )}
      actions={
        <Button
          aria-label={t("刷新扩展", "Refresh extensions")}
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={panel.refresh}
        >
          <RefreshCw className="size-4" />
        </Button>
      }
    >
      {panel.status}
      {error && (
        <p className="text-destructive" role="alert">
          {error}
        </p>
      )}
      <form className="flex flex-wrap items-end gap-2" onSubmit={register}>
        <label className="grid min-w-36 flex-1 gap-1">
          {t("事件主题", "Event topic")}
          <Input
            required
            name="topic"
            maxLength={80}
            pattern="[a-z][a-z0-9_.\x2d]{0,79}"
            placeholder={t("例如 news.v1", "e.g. news.v1")}
            autoComplete="off"
            disabled={busy}
          />
        </label>
        <label className="grid min-w-36 flex-1 gap-1">
          {t("扩展名称", "Extension name")}
          <Input
            required
            name="name"
            maxLength={160}
            placeholder={t("例如 公告监控", "e.g. Announcement watch")}
            autoComplete="off"
            disabled={busy}
          />
        </label>
        <Button type="submit" disabled={busy || !panel.data}>
          {t("注册扩展", "Register extension")}
        </Button>
      </form>
      <p className="text-muted-foreground text-xs">
        {t(
          "主题以小写字母开头，可包含小写字母、数字、点、短横和下划线，最长 80 个字符。例如 news.v1、changes.v1。",
          "Topics start with a lowercase letter and allow lowercase letters, digits, dots, hyphens and underscores, up to 80 characters. Examples: news.v1, changes.v1.",
        )}
      </p>
      {items.length > 0 && (
        <details className="text-xs">
          <summary className="cursor-pointer font-medium">
            {t("接入与请求格式（MCP / HTTP 双协议）", "Integration & request format (MCP / HTTP)")}
          </summary>
          <div className="mt-2 space-y-2 text-muted-foreground">
            <div className="space-y-1">
              <p className="font-medium text-foreground">
                {t("MCP 协议（推荐 AI Agent）", "MCP (recommended for AI Agents)")}
              </p>
              <p className="font-mono">POST /api/v1/mcp · Authorization: Bearer &lt;ext_token&gt;</p>
              <p>
                {t(
                  "仅暴露 emit_event 单工具，参数包含 event_id、payload（≤ 16 KiB 对象）及可选的 topic、observed_at、expires_at（RFC 3339）。如需重试幂等重放，请显式传入固定时间戳。",
                  "Exposes only emit_event with event_id, payload (object up to 16 KiB), and optional topic, observed_at, expires_at (RFC 3339). Pass fixed timestamps when retry replay is needed.",
                )}
              </p>
            </div>
            <div className="space-y-1">
              <p className="font-medium text-foreground">
                {t("HTTP 协议（监控器 / 脚本）", "HTTP (monitors / scripts)")}
              </p>
              <p className="font-mono">
                POST /api/v1/extensions/&lt;id&gt;/events · Authorization: Bearer &lt;ext_token&gt;
              </p>
              <p>
                {t(
                  "每个事件需要唯一的 event_id、已注册的 topic 和 schema=1。observed_at 和 expires_at 使用 RFC 3339 时间，最长有效期 24 小时。payload 为不超过 16 KiB 的 JSON 对象。",
                  "Use a unique event_id, the registered topic and schema=1. Provide observed_at and expires_at in RFC 3339, at most 24 hours apart. payload must be a JSON object up to 16 KiB.",
                )}
              </p>
            </div>
          </div>
        </details>
      )}
      <ul className="divide-y">
        {items.map((item) => (
          <li key={item.id} className="flex flex-wrap items-center gap-2 py-3">
            <div className="min-w-0 flex-1 basis-64 space-y-1 break-all">
              <strong>{item.name}</strong> <Badge variant="secondary">{item.topic}</Badge>{" "}
              {!item.enabled && <Badge variant="outline">{t("已撤销", "Revoked")}</Badge>}
              <p className="font-mono text-muted-foreground text-xs">
                MCP: POST /api/v1/mcp (emit_event) · HTTP: POST /api/v1/extensions/{item.id}/events
              </p>
            </div>
            <Button variant="outline" size="sm" disabled={busy} onClick={() => setViewingEvents(item)}>
              {t("查看事件", "Events")}
            </Button>
            <Button variant="outline" size="sm" disabled={busy} onClick={() => setPending({ action: "rotate", item })}>
              {item.enabled ? t("轮换令牌", "Rotate token") : t("轮换并重新启用", "Rotate & re-enable")}
            </Button>
            {item.enabled && (
              <Button
                variant="outline"
                size="sm"
                disabled={busy}
                onClick={() => setPending({ action: "revoke", item })}
              >
                {t("撤销", "Revoke")}
              </Button>
            )}
            <Button
              variant="destructive"
              size="sm"
              disabled={busy}
              onClick={() => setPending({ action: "delete", item })}
            >
              {t("删除", "Delete")}
            </Button>
          </li>
        ))}
      </ul>
      <Dialog
        open={!!pending}
        onOpenChange={(v) => {
          if (!busy && !v) setPending(undefined);
        }}
      >
        {pending && dialogCopy && (
          <DialogContent>
            <DialogHeader>
              <DialogTitle>
                {dialogCopy.title} · {pending.item.name}
              </DialogTitle>
              <DialogDescription>{dialogCopy.description}</DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button variant="outline" disabled={busy} onClick={() => setPending(undefined)}>
                {t("取消", "Cancel")}
              </Button>
              <Button
                variant={dialogCopy.destructive ? "destructive" : "default"}
                disabled={busy}
                onClick={() => save(pending)}
              >
                {dialogCopy.confirm}
              </Button>
            </DialogFooter>
          </DialogContent>
        )}
      </Dialog>
      <Dialog
        open={!!secret}
        onOpenChange={(v) => {
          if (!v) setSecret(undefined);
        }}
      >
        {secret &&
          (() => {
            const origin = typeof window !== "undefined" ? window.location.origin : "";
            const mcpSnippet = JSON.stringify(
              {
                mcpServers: {
                  [`aegiss-event-${secret.extension.id}`]: {
                    url: `${origin}/api/v1/mcp`,
                    headers: { Authorization: `Bearer ${secret.token}` },
                  },
                },
              },
              null,
              2,
            );
            return (
              <DialogContent className="sm:max-w-xl">
                <DialogHeader>
                  <DialogTitle>
                    {secret.extension.name} · {t("访问令牌（MCP / HTTP 共用）", "Access token (MCP & HTTP)")}
                  </DialogTitle>
                  <DialogDescription>
                    {t(
                      "令牌仅显示一次。请在关闭前保存到发送端的密钥库。该令牌仅可向当前扩展投递事件，无法读取或操控领域数据。",
                      "This token is shown once. Save it to the sender’s secret store before closing. It can only emit events to this extension.",
                    )}
                  </DialogDescription>
                </DialogHeader>
                <div className="flex gap-2">
                  <Button
                    type="button"
                    size="sm"
                    variant={snippetTab === "mcp" ? "default" : "outline"}
                    onClick={() => {
                      setSnippetTab("mcp");
                      setCopyStatus("");
                    }}
                  >
                    MCP
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant={snippetTab === "http" ? "default" : "outline"}
                    onClick={() => {
                      setSnippetTab("http");
                      setCopyStatus("");
                    }}
                  >
                    HTTP
                  </Button>
                </div>
                {snippetTab === "mcp" ? (
                  <div className="min-w-0 space-y-2 break-all text-xs">
                    <p className="text-muted-foreground">
                      {t(
                        `仅暴露 emit_event 单工具（绑定主题 ${secret.extension.topic}），无需开启领域「允许外部 MCP 客户端访问」。`,
                        `Exposes only emit_event (topic ${secret.extension.topic}); full-domain MCP access is not required.`,
                      )}
                    </p>
                    <pre className="max-h-48 select-all overflow-auto rounded-md bg-muted p-3 font-mono text-xs">
                      {mcpSnippet}
                    </pre>
                  </div>
                ) : (
                  <div className="min-w-0 space-y-2 break-all">
                    <code className="text-xs">POST /api/v1/extensions/{secret.extension.id}/events</code>
                    <p className="font-mono text-xs">Authorization: Bearer &lt;token&gt;</p>
                    <code className="block select-all rounded-md bg-muted p-3 text-xs">{secret.token}</code>
                  </div>
                )}
                <span role="status" className="text-muted-foreground text-xs">
                  {copyStatus}
                </span>
                <DialogFooter>
                  {snippetTab === "mcp" && (
                    <Button
                      variant="outline"
                      onClick={async () => {
                        try {
                          await navigator.clipboard.writeText(mcpSnippet);
                          setCopyStatus(t("已复制 MCP 配置", "Copied MCP config"));
                        } catch {
                          setCopyStatus(t("请手动选择并复制配置", "Select and copy the config manually"));
                        }
                      }}
                    >
                      <Copy className="size-4" />
                      {t("复制 MCP 配置", "Copy MCP config")}
                    </Button>
                  )}
                  <Button
                    variant="outline"
                    onClick={async () => {
                      try {
                        await navigator.clipboard.writeText(secret.token);
                        setCopyStatus(t("已复制令牌", "Copied token"));
                      } catch {
                        setCopyStatus(t("请手动选择并复制令牌", "Select and copy the token manually"));
                      }
                    }}
                  >
                    <Copy className="size-4" />
                    {t("复制令牌", "Copy token")}
                  </Button>
                  <Button onClick={() => setSecret(undefined)}>{t("关闭", "Close")}</Button>
                </DialogFooter>
              </DialogContent>
            );
          })()}
      </Dialog>
      {viewingEvents && (
        <RecentEventsDialog root={root} item={viewingEvents} onClose={() => setViewingEvents(undefined)} />
      )}
    </ModuleCard>
  );
}

export function ExtensionPicker({ project, initial }: { project: string; initial?: number }) {
  const t = useText();
  const panel = usePanel<ExtensionList>(extensionsURL(project));
  const choices = extensionItems(panel.data).filter((item) => item.enabled);
  return (
    <div className="space-y-2">
      {panel.status}
      <label className="grid gap-1">
        {t("事件来源与主题", "Event source and topic")}
        <select
          className="h-9 w-full min-w-0 rounded-md border bg-background px-2"
          key={panel.at}
          required
          name="extension_id"
          defaultValue={choices.some((item) => item.id === initial) ? initial : ""}
        >
          <option value="">{t("选择已启用的扩展", "Choose an active extension")}</option>
          {choices.map((item) => (
            <option key={item.id} value={item.id} data-topic={item.topic}>
              {item.name} · {item.topic} · #{item.id}
            </option>
          ))}
        </select>
      </label>
      {choices.length === 0 && !panel.status && (
        <p className="text-muted-foreground text-xs">{t("尚无已启用的事件来源。", "No active event sources.")}</p>
      )}
    </div>
  );
}
