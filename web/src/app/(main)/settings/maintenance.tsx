"use client";
import { useEffect, useRef, useState } from "react";

import { ChevronRight, RefreshCw, SlidersHorizontal } from "lucide-react";

import { ModuleBlock, ModuleCard, ModuleRow, moduleInsetClass, SearchField } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
  applySystemUpdate,
  checkSystemUpdate,
  getSystemMetrics,
  runtimeMutate,
  type SandboxStatus,
  type ServerLog,
  type SystemMetrics,
  type SystemUpdateStatus,
  updateSandboxConfig,
} from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";
import { cn } from "@/lib/utils";

import { usePanel, useText } from "./common";
import { selectClass } from "./credential-panel";

export { Records } from "./records";

export function Overview() {
  const t = useText();
  const { data: m, status, at, refresh } = usePanel<SystemMetrics>("/api/v1/system/metrics");
  const connections = usePanel<{ warnings?: string[] }>("/api/v1/settings");
  return (
    <ModuleCard
      tone="sky"
      title={t("运行概览", "Runtime overview")}
      actions={
        <>
          {at && <span className="text-muted-foreground text-xs">{new Date(at).toLocaleString()}</span>}
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              refresh();
              connections.refresh();
            }}
          >
            <RefreshCw />
            {t("刷新", "Refresh")}
          </Button>
        </>
      }
    >
      {status}
      {connections.status}
      {!!connections.data?.warnings?.length && (
        <p role="alert" className="text-destructive">
          {t("初始化异常", "Initialization failed")} · {[...new Set(connections.data.warnings)].join(", ")}
        </p>
      )}
      {m && (
        <>
          <div className="grid gap-3 sm:grid-cols-2 xl:grid-cols-4">
            {[
              [
                t("服务版本", "Version"),
                m.version,
                `${Math.floor(m.uptime_seconds / 3600)}h ${Math.floor((m.uptime_seconds % 3600) / 60)}m`,
              ],
              [
                t("活动任务", "Active tasks"),
                m.runtime.active_explorations,
                `${t("对话", "Chats")} ${m.runtime.active_conversations} · Main ${m.runtime.active_main_agents}`,
              ],
              [
                t("数据库连接", "DB connections"),
                `${m.db.in_use} / ${m.db.max_open_connections}`,
                t("空闲", "Idle") +
                  " " +
                  m.db.idle +
                  (m.db.max_open_connections > 0 && m.db.in_use >= m.db.max_open_connections
                    ? t(" · 已满", " · full")
                    : ""),
              ],
              [
                t("任务沙箱", "Sandbox"),
                m.runtime.sandbox_mode,
                m.runtime.sandbox_enabled
                  ? t("启用", "Enabled")
                  : m.runtime.sandbox_mode === "local"
                    ? t("本机", "Local")
                    : t("状态未知", "Unknown"),
              ],
            ].map(([label, value, hint]) => (
              <ModuleBlock key={label} title={label}>
                <p className="wrap-anywhere font-semibold text-xl">{value}</p>
                <p className="text-muted-foreground text-xs">{hint}</p>
              </ModuleBlock>
            ))}
          </div>
          <details className="group">
            <summary className="flex cursor-pointer list-none items-center gap-1.5 font-medium [&::-webkit-details-marker]:hidden">
              <ChevronRight className="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-90" />
              {t("技术详情", "Technical details")}
            </summary>
            <p className="my-2">
              {m.go_version} · {m.goos}/{m.goarch} · CPU {m.num_cpu} · {t("协程", "Goroutines")} {m.goroutines} ·{" "}
              {t("堆", "Heap")} {(m.memory.live_heap_bytes / 1048576).toFixed(1)} MiB · GC {m.memory.num_gc} ·{" "}
              {t("连接等待", "DB waits")} {m.db.wait_count} / {m.db.wait_duration_ms}ms
            </p>
            <pre className={`${moduleInsetClass} max-h-72 overflow-auto p-3 text-xs`}>{JSON.stringify(m, null, 2)}</pre>
          </details>
        </>
      )}
    </ModuleCard>
  );
}

export function Sandbox() {
  const t = useText();
  const [stats, showStats] = useState(false);
  const {
    data: sb,
    status,
    replace,
    refresh,
    error,
  } = usePanel<SandboxStatus>(`/api/v1/sandbox/status${stats ? "?stats=1" : ""}`);
  const [draft, set] = useState<{ image?: string; network?: string }>({});
  const [overridesOpen, setOverridesOpen] = useState(false);
  const [message, note] = useState("");
  const [busy, wait] = useState(false);
  const dirty = Object.keys(draft).length > 0;
  useDraftGuard(dirty);
  if (!sb) return status;
  function closeOverrides() {
    if (busy) return;
    if (dirty && !confirm(t("放弃未保存的覆盖设置？", "Discard unsaved override changes?"))) return;
    set({});
    setOverridesOpen(false);
  }
  async function save(reset = false) {
    if (
      !sb ||
      busy ||
      !confirm(
        t(
          "影响整个实例新建的任务容器，已有容器不会自动重建。继续？",
          "Affects new task containers across the instance. Existing containers will not be recreated. Continue?",
        ),
      )
    )
      return;
    wait(true);
    note("");
    try {
      replace(await updateSandboxConfig(reset ? { image: "", network: "" } : draft));
      set({});
      setOverridesOpen(false);
      note(t("已保存，将用于新容器。", "Saved for new containers."));
    } catch {
      note(t("未能保存，请检查配置后重试。", "Could not save. Check settings and retry."));
    } finally {
      wait(false);
    }
  }
  return (
    <ModuleCard
      tone="amber"
      title={t("ReAct 任务沙箱", "Task sandbox")}
      actions={
        <>
          <Badge variant="outline">{sb.mode === "local" ? t("本机", "Local") : "Docker"}</Badge>
          <Badge variant={sb.available ? "secondary" : "destructive"}>
            {sb.available ? t("可用", "Available") : t("不可用", "Unavailable")}
          </Badge>
          <Button size="sm" variant="outline" disabled={busy || dirty} onClick={refresh}>
            <RefreshCw />
            {t("刷新", "Refresh")}
          </Button>
        </>
      }
    >
      {status}
      {sb.docker_proxy_needs_upgrade && (
        <p role="alert" className="text-destructive">
          {t("需升级宿主机 Docker 代理", "Host Docker proxy upgrade required")}
        </p>
      )}
      {sb.mode === "local" && (!sb.available || sb.error) && (
        <p role="alert" className="text-destructive">
          {t(
            "本地命令隔离不可用：Linux 需安装 bubblewrap；若运行在 Docker 内，请启用 AEGISS_SANDBOX_MODE=docker 并配置 docker-proxy 与宿主机绝对路径 AEGISS_HOST_DATA_DIR。",
            "Local command isolation unavailable: Linux requires bubblewrap; inside Docker, set AEGISS_SANDBOX_MODE=docker with docker-proxy and an absolute AEGISS_HOST_DATA_DIR.",
          )}
          {sb.error ? ` (${sb.error})` : ""}
        </p>
      )}
      {sb.mode !== "local" && sb.error && (
        <p role="alert" className="text-destructive">
          {t(
            "无法连接 Docker 沙箱，请检查服务与 docker-proxy。",
            "Docker sandbox unavailable. Check daemon and docker-proxy.",
          )}{" "}
          {sb.error}
        </p>
      )}
      {sb.enabled && (
        <>
          <div className="flex flex-wrap items-center gap-3">
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={busy || !!error || !sb.available}
              onClick={() => {
                note("");
                setOverridesOpen(true);
              }}
            >
              <SlidersHorizontal />
              {t("高级 · 新建容器的运行设置", "Advanced · new containers")}
            </Button>
            <span className="text-muted-foreground text-xs">
              {t("容器", "Containers")} · {sb.containers?.length ?? 0}　{sb.cpus} CPU · {sb.memory_mb} MiB
            </span>
            <label className="ml-auto flex min-h-8 cursor-pointer items-center gap-2 text-xs">
              <input
                type="checkbox"
                checked={stats}
                disabled={busy || dirty}
                onChange={(e) => showStats(e.target.checked)}
              />
              {t("获取运行中容器的资源用量", "Include resource usage for running containers")}
            </label>
          </div>
          <Dialog
            open={overridesOpen}
            onOpenChange={(open) => {
              if (!open) closeOverrides();
            }}
          >
            <DialogContent className="sm:max-w-lg" aria-describedby={undefined}>
              <DialogHeader>
                <DialogTitle>{t("高级 · 新建容器的运行设置", "Advanced · new containers")}</DialogTitle>
              </DialogHeader>
              <fieldset disabled={busy || !!error || !sb.available} className="space-y-3">
                {(["image", "network"] as const).map((k) => (
                  <label key={k} className="grid gap-1.5">
                    {k === "image" ? t("沙箱镜像", "Sandbox image") : t("Docker 网络名称", "Docker network name")}
                    <Input
                      value={draft[k] ?? sb[k] ?? ""}
                      onChange={(e) => {
                        const next = { ...draft, [k]: e.target.value };
                        if (e.target.value === sb[k]) delete next[k];
                        set(next);
                        note("");
                      }}
                    />
                  </label>
                ))}
                {message && <p role="status">{message}</p>}
              </fieldset>
              <DialogFooter className="flex-wrap">
                <Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => save(true)}>
                  {t("恢复镜像和网络的部署默认值", "Reset image and network to deployment defaults")}
                </Button>
                {dirty && (
                  <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={() => set({})}>
                    {t("撤销", "Undo")}
                  </Button>
                )}
                <Button type="button" variant="outline" size="sm" disabled={busy} onClick={closeOverrides}>
                  {t("关闭", "Close")}
                </Button>
                {dirty && (
                  <Button
                    type="button"
                    size="sm"
                    disabled={busy || Object.values(draft).some((v) => !v.trim() || /\s/.test(v))}
                    onClick={() => save()}
                  >
                    {t("保存覆盖", "Save overrides")}
                  </Button>
                )}
              </DialogFooter>
            </DialogContent>
          </Dialog>
          {!overridesOpen && message && <p role="status">{message}</p>}
          {!!sb.containers?.length && (
            <div className="space-y-2">
              {sb.containers.map((c) => (
                <ModuleRow
                  key={c.container_id ? c.container_id : c.name}
                  className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs"
                >
                  <strong className="font-mono">{c.name ? c.name : c.short_id}</strong>
                  <Badge variant="outline">{c.state}</Badge>
                  <span className="wrap-anywhere text-muted-foreground">
                    {c.image} · {c.scope} #{c.owner_id}
                  </span>
                  <span className="text-muted-foreground">
                    {t("活跃", "Active")} {c.active_runs ?? 0}
                  </span>
                  {stats && c.state === "running" && (
                    <span className="tabular-nums">
                      {c.mem_usage_bytes === undefined && c.cpu_percent === undefined
                        ? t("暂无采样", "No sample")
                        : "CPU " +
                          (c.cpu_percent ?? 0).toFixed(1) +
                          "% · " +
                          ((c.mem_usage_bytes ?? 0) / 1048576).toFixed(1) +
                          " MiB"}
                    </span>
                  )}
                  {c.scope === "task" && c.owner_id && /^\d+$/.test(c.owner_id) && (
                    <a className="ml-auto underline" href={`/tasks/?id=${c.owner_id}`}>
                      {t("查看任务", "Open task")}
                    </a>
                  )}
                </ModuleRow>
              ))}
            </div>
          )}
        </>
      )}
    </ModuleCard>
  );
}

export function Logs() {
  const t = useText();
  const { data, status, refresh } = usePanel<{ items: ServerLog[] }>("/api/v1/logs?limit=200");
  const [stream, set] = useState<ServerLog[]>([]);
  const [connected, connect] = useState(false);
  const [level, choose] = useState("");
  const [tag, setTag] = useState("");
  const [query, search] = useState("");
  const [follow, toggle] = useState(true);
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const s = new EventSource("/api/v1/logs/stream");
    s.onopen = () => {
      connect(true);
      refresh();
    };
    s.onerror = () => connect(false);
    s.addEventListener("log", (e) => {
      try {
        const item = JSON.parse(e.data) as ServerLog;
        set((rows) => [...rows.slice(-199), item]);
      } catch {
        /* Ignore malformed events. */
      }
    });
    return () => s.close();
  }, [refresh]);
  const rows = [...new Map([...(data?.items ?? []), ...stream].map((r) => [r.seq, r])).values()]
    .sort((a, b) => a.seq - b.seq)
    .slice(-200);
  const [copyResult, setCopyResult] = useState("");
  const filtered = rows
    .map((l) => ({
      ...l,
      text: l.text
        .replace(/(bearer\s+|(?:token|password|secret|api[_-]?key)["']?\s*[=:]\s*["']?)[^"'\s,}]+/gi, "$1••••")
        .replace(/((?:https?|socks5h?|postgres(?:ql)?):\/\/)[^/\s@]+@/gi, "$1••••@"),
    }))
    .filter(
      (l) =>
        (!level || l.level === level) && (!tag || l.tag === tag) && l.text.toLowerCase().includes(query.toLowerCase()),
    );
  const seq = filtered.at(-1)?.seq;
  useEffect(() => {
    if (seq !== undefined && follow && ref.current) ref.current.scrollTop = ref.current.scrollHeight;
  }, [seq, follow]);
  return (
    <ModuleCard
      tone="slate"
      title={t("实时日志", "Live logs")}
      description={
        <>
          {connected ? t("实时连接", "Connected") : t("正在连接或重连…", "Connecting or retrying…")} ·{" "}
          {t("最近 200 条", "Latest 200 entries")}
        </>
      }
    >
      {status}
      <div className="flex flex-wrap items-center gap-2">
        <SearchField
          className="sm:w-48 sm:max-w-none"
          aria-label={t("搜索日志", "Search logs")}
          placeholder={t("搜索日志", "Search logs")}
          value={query}
          onChange={(e) => search(e.target.value)}
        />
        {(["level", "tag"] as const).map((k) => (
          <select
            key={k}
            className={cn(selectClass, "w-auto max-w-44 px-2")}
            aria-label={k}
            value={k === "level" ? level : tag}
            onChange={(e) => (k === "level" ? choose : setTag)(e.target.value)}
          >
            <option value="">{k === "level" ? t("全部级别", "All levels") : t("全部标签", "All tags")}</option>
            {[...new Set(rows.map((r) => r[k]).filter(Boolean))].map((x) => (
              <option key={x}>{x}</option>
            ))}
          </select>
        ))}
        <Button size="sm" variant="outline" onClick={() => toggle(!follow)}>
          {follow ? t("暂停跟随", "Pause scroll") : t("回到底部", "Jump to bottom")}
        </Button>
        <Button
          size="sm"
          variant="outline"
          disabled={!filtered.length}
          onClick={async () => {
            if (
              !confirm(
                t(
                  "会遮盖常见密钥和代理账号。其他正文仍可能敏感，分享前请复核。继续复制？",
                  "Common keys and proxy logins are masked. Review other content before sharing. Copy?",
                ),
              )
            )
              return;
            try {
              await navigator.clipboard.writeText(
                filtered.map((l) => [l.ts, l.level, l.tag, l.text].join(" ")).join("\n"),
              );
              setCopyResult(t("已复制筛选结果", "Filtered logs copied"));
            } catch {
              setCopyResult(t("无法访问剪贴板", "Clipboard unavailable"));
            }
          }}
        >
          {t("复制筛选结果", "Copy filtered logs")}
        </Button>
      </div>
      {copyResult && <p role="status">{copyResult}</p>}
      <div ref={ref} className={`${moduleInsetClass} max-h-[60vh] space-y-1.5 overflow-auto p-3 font-mono text-xs`}>
        {filtered.map((l) => (
          <div key={l.seq}>
            <span className="text-muted-foreground">{new Date(l.ts).toLocaleTimeString()}</span>{" "}
            <span className={l.level === "error" ? "text-destructive" : undefined}>[{l.level}]</span>{" "}
            <span className="text-muted-foreground">{l.tag}</span> {l.text}
          </div>
        ))}
      </div>
    </ModuleCard>
  );
}

export function Updates() {
  const t = useText();
  const { data: u, refresh, replace, status, error } = usePanel<SystemUpdateStatus>("/api/v1/system/update/status");
  const [proxy, set] = useState("");
  const [busy, wait] = useState(false);
  const [note, say] = useState("");
  const [target, track] = useState(() => sessionStorage.getItem("aegiss-update-target") ?? "");
  const [expired, expire] = useState(false);
  const verified = !!target && u?.current_version?.replace(/^v/, "") === target;
  const watching =
    !expired &&
    (Boolean(u?.staging) ||
      Boolean(u?.checking) ||
      u?.phase === "staged" ||
      (Boolean(target) && !verified && u?.phase !== "failed"));
  useEffect(() => {
    if (!watching) return;
    const timer = setTimeout(() => expire(true), 180000);
    return () => clearTimeout(timer);
  }, [watching]);
  useDraftGuard(!!proxy);
  useEffect(() => {
    if (!watching) return;
    const timer = setInterval(refresh, 2500);
    return () => clearInterval(timer);
  }, [watching, refresh]);
  useEffect(() => {
    if (target && (verified || u?.phase === "failed")) sessionStorage.removeItem("aegiss-update-target");
  }, [target, u, verified]);
  if (!u) return status;
  const release = u.latest_release;
  async function run(action: "check" | "apply" | "save" | "clear") {
    if (!u || busy) return;
    wait(true);
    say("");
    try {
      const address = proxy.trim() || undefined;
      if (action === "apply" && release) {
        const m = await getSystemMetrics();
        const count = m.runtime.active_explorations + m.runtime.active_conversations + m.runtime.active_main_agents;
        if (
          !confirm(
            u.current_version +
              " → " +
              release.tag_name +
              "\n" +
              t("活跃任务与会话合计", "Active tasks and sessions") +
              " " +
              count +
              "\n" +
              t(
                "将下载并重启整个实例，可能中断在途工作。确认已备份并继续？",
                "Downloads and restarts the instance. In-flight work may stop. Backed up and ready to continue?",
              ),
          )
        )
          return;
        expire(false);
        const next = await applySystemUpdate(address);
        replace(next.status);
        const version = release.tag_name.replace(/^v/, "");
        track(version);
        sessionStorage.setItem("aegiss-update-target", version);
      } else if (action === "check") {
        replace(await checkSystemUpdate(address));
      } else {
        replace(
          await runtimeMutate<SystemUpdateStatus>(
            "/api/v1/system/update/proxy",
            { proxy: action === "clear" ? "" : address },
            "PUT",
          ),
        );
        set("");
        say(t("已更新代理设置", "Proxy settings saved"));
      }
    } catch {
      say(t("操作失败，请检查版本、网络或代理。", "Operation failed. Check the version, network and proxy."));
      refresh();
    } finally {
      wait(false);
    }
  }
  const phase: Record<string, string> = {
    idle: t("空闲", "Idle"),
    downloading: t("下载中", "Downloading"),
    verifying: t("校验中", "Verifying"),
    extracting: t("解压中", "Extracting"),
    staged: t("等待重启", "Awaiting restart"),
    failed: t("失败", "Failed"),
  };
  return (
    <ModuleCard
      tone="emerald"
      title={t("系统升级", "Updates")}
      actions={
        <span className="font-mono text-muted-foreground text-xs">
          {t("当前版本", "Version")} {u.current_version}
        </span>
      }
    >
      {status}
      <ModuleBlock title={u.repo}>
        <p className="flex flex-wrap items-center gap-2">
          <Badge variant={u.phase === "failed" ? "destructive" : u.checking || u.staging ? "secondary" : "outline"}>
            {u.checking ? t("检查中…", "Checking…") : phase[u.phase] || u.phase}
          </Badge>
          {u.progress_pct > 0 && (
            <span className="tabular-nums">
              <progress className="h-1.5 w-24 accent-emerald-600" max={100} value={u.progress_pct} /> {u.progress_pct}%
            </span>
          )}
          {u.last_checked_at && (
            <span className="text-muted-foreground text-xs">
              · {t("上次检查", "Checked")} {new Date(u.last_checked_at).toLocaleString()}
            </span>
          )}
        </p>
        {target && (
          <p role="status">
            {verified ? t("重启后版本已核对", "Version verified") : `${t("目标版本", "Target")} ${target}`}
            {error && t(" · 正在重连", " · reconnecting")}
          </p>
        )}
        {expired && !verified && (
          <div role="alert" className="flex flex-wrap items-center gap-2">
            {t("尚未核对目标版本，请检查服务状态。", "Version not confirmed. Check service status.")}{" "}
            <Button
              size="sm"
              variant="outline"
              onClick={() => {
                expire(false);
                refresh();
              }}
            >
              {t("重新核对", "Verify again")}
            </Button>
          </div>
        )}
        {(u.in_docker || !u.selfupdate_enabled || u.comparable === false) && (
          <ul className="list-disc space-y-0.5 pl-4 text-muted-foreground text-xs">
            {u.in_docker && (
              <li>
                {t(
                  "容器部署建议通过宿主机更新，容器内修改可能丢失。",
                  "Update container deployments on the host. In-container changes may be lost.",
                )}
              </li>
            )}
            {!u.selfupdate_enabled && <li>{t("部署端未开启自升级", "Self-update disabled on host")}</li>}
            {u.comparable === false && <li>{t("非发行版本，无法比较版本", "Not a comparable release build")}</li>}
          </ul>
        )}
      </ModuleBlock>
      {release && (
        <ModuleBlock
          title={
            <>
              {release.tag_name} ·{" "}
              {u.update_available
                ? t("可用更新", "Update available")
                : u.comparable
                  ? t("已是最新", "Up to date")
                  : t("不可比较", "Unknown")}
            </>
          }
        >
          <p className="max-h-56 overflow-auto whitespace-pre-wrap">{release.body}</p>
        </ModuleBlock>
      )}
      {(note || u.last_error) && (
        <p role="status">{note || t("升级或检查失败，请重试。", "Check or staging failed. Retry.")}</p>
      )}
      <fieldset disabled={busy || u.staging || u.checking || u.phase === "staged" || !!error} className="space-y-3">
        <details className="group">
          <summary className="flex cursor-pointer list-none items-center gap-1.5 font-medium [&::-webkit-details-marker]:hidden">
            <ChevronRight className="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-90" />
            {t("更新代理", "Update proxy")} · {u.proxy_set ? t("已保存", "Saved") : t("未设置", "Unset")}
          </summary>
          <label htmlFor="update-proxy" className="mt-3 grid gap-1.5">
            {t("本次使用，留空沿用已保存的代理", "Temporary override. Blank uses saved proxy.")}
            <Input
              id="update-proxy"
              type={proxy.includes("@") ? "password" : "text"}
              autoComplete={proxy.includes("@") ? "new-password" : "off"}
              placeholder="http(s):// · socks5://"
              value={proxy}
              onChange={(e) => set(e.target.value)}
            />
          </label>
          <div className="my-2 flex gap-2">
            <Button size="sm" variant="outline" disabled={!proxy.trim()} onClick={() => run("save")}>
              {t("保存代理", "Save proxy")}
            </Button>
            <Button size="sm" variant="outline" disabled={!u.proxy_set} onClick={() => run("clear")}>
              {t("清除代理", "Clear proxy")}
            </Button>
          </div>
        </details>
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="outline" onClick={() => run("check")}>
            {t("检查更新", "Check for updates")}
          </Button>
          <Button size="sm" disabled={!u.can_apply} onClick={() => run("apply")}>
            {t("下载并重启升级", "Apply & restart")}
          </Button>
        </div>
      </fieldset>
    </ModuleCard>
  );
}
