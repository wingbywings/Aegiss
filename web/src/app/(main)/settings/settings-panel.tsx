"use client";

import { useEffect, useState } from "react";

import { ChevronRight, LockKeyhole, Plus, RotateCcw, Save } from "lucide-react";

import { useConsoleContext } from "@/components/console/console-shell";
import { type ModuleTone, moduleInsetClass, moduleToneClass } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";
import { cn } from "@/lib/utils";

import { useText } from "./common";
import { CredentialPanel, selectClass } from "./credential-panel";
import { ConnectionTest, ResourcePath } from "./resource-fields";
import {
  embeddingMessage,
  fieldName,
  groupTitle,
  modelTestMessage,
  networkProxyMessage,
  type Setting,
  tokenValidationMessage,
  webSearchDefaultEndpoints,
  webSearchDefaultURL,
  webSearchMessage,
} from "./settings-copy";

const endpoint = "/api/v1/settings";
export type Snapshot = {
  warnings?: string[];
  legacy_mcp?: "web" | "env";
  resource_errors?: Record<string, string>;
  initialized?: Record<string, boolean>;
  revision: number;
  fields: Setting[];
};

const GROUP_TONES: Record<string, ModuleTone> = {
  EMBEDDING: "teal",
  EMBEDDING_STANDBY: "teal",
  NETWORK: "sky",
  WEBSEARCH: "sky",
  MCP: "violet",
  VAULT: "amber",
  WEBHOOK: "rose",
  DEPLOYMENT: "slate",
};
function groupTone(id: string): ModuleTone {
  if (GROUP_TONES[id]) return GROUP_TONES[id];
  if (id.startsWith("EMBEDDING")) return "teal";
  if (id.startsWith("WEBSEARCH") || id.startsWith("LLM")) return "sky";
  return "slate";
}

function failure(problem: unknown, zh: boolean) {
  const error = problem instanceof RuntimeAPIError ? problem : undefined;
  switch (error?.code) {
    case "settings_conflict":
      return zh
        ? "其他窗口已更新设置，请重新加载后再编辑。"
        : "Settings changed in another window. Reload before editing.";
    case "replace_embedding_key":
      return zh
        ? "更改向量地址或 CA 证书时，请重新输入或清除向量 API 密钥。环境密钥需在部署端更改。"
        : "Re-enter or clear the embedding key when changing the URL or CA. Change environment keys on the host.";
    case "replace_websearch_key":
      return zh
        ? "更改搜索接口地址时，请重新输入或清除对应的搜索 API 密钥。环境密钥需在部署端更改。"
        : "Re-enter or clear the web search API key when changing its base URL. Change environment keys on the host.";
    case "replace_model_key":
      return zh
        ? "更改协议、地址或代理时，请重新输入该模型的密钥。环境密钥需在部署端更改。"
        : "Re-enter the model key when changing the provider, URL or proxy. Environment keys are managed on the host.";
    case "invalid_settings_path":
      return zh
        ? "请使用资源根目录下已存在的绝对路径，根目录见「部署信息」。"
        : "Use an existing absolute path under the resource root in Deployment.";
    case "settings_write_failed":
      return zh
        ? "写入失败，请检查数据目录权限和可用空间。"
        : "Could not write settings. Check directory permissions and free space.";
    case "model_test_failed":
      return modelTestMessage(zh, error.reason, error.message);
    case "invalid_model":
      return zh ? "请选择接口协议并提供有效密钥。" : "Select a provider and supply a valid API key.";
    case "invalid_settings":
      return zh
        ? "请检查字段格式、成对单价、领域和令牌长度。"
        : "Check field formats, paired prices, domain and token lengths.";
    case "settings_unavailable":
      return zh
        ? "无法启用这组配置。请检查密钥、模型重名、领域绑定和本机资源。原配置仍有效。"
        : "Could not activate settings. Check keys, unique model names, domain bindings and local resources. Previous settings remain active.";
    default:
      return zh
        ? "无法访问系统设置，请检查网络与登录状态。"
        : "Settings unavailable. Check your connection and session.";
  }
}

export function InstanceSettings({
  groups = [],
  focus = "",
  credentials = false,
}: {
  groups?: string[];
  focus?: string;
  credentials?: boolean;
}) {
  const { locale } = useLocale();
  const { projects, projectId } = useConsoleContext();

  const t = useText();
  const [showStandby, setShowStandby] = useState(false);
  const [conflicts, compare] = useState<string[]>([]);
  const zh = locale === "zh";
  const [snapshot, setSnapshot] = useState<Snapshot>();
  const [changes, setChanges] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const count = Object.keys(changes).length;

  useEffect(() => {
    if (snapshot) return;
    const abort = new AbortController();
    runtimeFetch<Snapshot>(endpoint, { signal: abort.signal })
      .then((result) => {
        setSnapshot(result);
      })
      .catch((problem) => {
        if (!abort.signal.aborted) setError(failure(problem, zh));
      });
    return () => abort.abort();
  }, [snapshot, zh]);

  useDraftGuard(count > 0);
  useEffect(() => {
    if (!snapshot || !focus) return;
    const el = document.getElementById(focus);
    if (el) {
      for (let parent: HTMLElement | null = el; parent; parent = parent.parentElement) {
        if (parent.tagName === "DETAILS") parent.setAttribute("open", "");
      }
      el.scrollIntoView({ block: "center" });
      el.focus({ preventScroll: true });
    }
  }, [snapshot, focus]);
  const fields = snapshot?.fields ?? [];
  const read = (f: Setting) => changes[f.key] ?? f.value ?? "";
  const routing = (key: string) => fields.find((f) => f.key === key);
  const routingValue = (key: string) => {
    const field = routing(key);
    return field ? read(field) : "";
  };
  function write(next: Record<string, string>, f: Setting, value: string, clear = false) {
    if (!clear && value === (f.value ?? "")) delete next[f.key];
    else next[f.key] = value;
  }
  function edit(f: Setting, value: string, clear = false) {
    const next = { ...changes };

    write(next, f, value, clear);
    setChanges(next);
    setError("");
    setNotice("");
  }

  function fieldError(f: Setting, message: string) {
    const el = document.getElementById(f.key);
    el?.closest("details")?.setAttribute("open", "");
    el?.focus();
    setError(fieldName(f, locale) + " · " + message);
  }

  async function submit() {
    if (!snapshot || busy) return;
    for (const f of fields.filter((f) => f.key in changes)) {
      const v = read(f);
      if (!v) continue;
      if (/_(TOKEN|SECRET)$/.test(f.key)) {
        const message = tokenValidationMessage(v, zh);
        if (message) return fieldError(f, message);
      }
      const invalid =
        (f.kind === "dimensions" && (!Number.isInteger(+v) || +v < 2 || +v > 4096)) ||
        (f.kind === "price" && (!Number.isInteger(+v) || +v < 0 || +v > 1000000)) ||
        (f.kind === "url" && !/^https?:\/\/[^\s?#]+$/.test(v)) ||
        (f.kind === "path" && !v.startsWith("/")) ||
        (f.key.endsWith("_CATALOG_SHA256") && !/^[a-f0-9]{64}$/i.test(v));
      if (invalid) return fieldError(f, t("格式或范围不正确", "check format and range"));
    }
    if (
      "AEGISS_PROJECT_ARCHIVE_KEY" in changes &&
      routing("AEGISS_PROJECT_ARCHIVE_KEY")?.set &&
      !confirm(
        t(
          "替换或清除前请保管旧归档密钥，否则历史归档可能无法读取。继续？",
          "Keep the old key to read previous archives. Continue?",
        ),
      )
    )
      return;
    setBusy("save");
    setNotice("");
    setError("");
    try {
      const result = await runtimeMutate<Snapshot>(endpoint, { revision: snapshot.revision, changes }, "PATCH");
      setSnapshot(result);
      setChanges({});

      compare([]);
      setNotice(
        result.warnings?.length
          ? t("配置已保存，部分资源初始化异常，请核对", "Saved with resource warnings") +
              " · " +
              result.warnings.join(", ")
          : t("设置已生效。", "Settings applied."),
      );
    } catch (problem) {
      if (problem instanceof RuntimeAPIError && problem.code === "settings_conflict") {
        const latest = await runtimeFetch<Snapshot>(endpoint).catch(() => null);
        if (latest)
          compare(
            fields
              .filter((f) => {
                const current = latest.fields.find((x) => x.key === f.key);
                return (
                  f.value !== current?.value || f.set !== current?.set || (f.kind === "secret" && f.key in changes)
                );
              })
              .map((f) => fieldName(f, locale)),
          );
      }
      setError(failure(problem, zh));
    } finally {
      setBusy("");
    }
  }

  function vaultHint() {
    const key = routing("AEGISS_CREDENTIAL_KEY");
    if (!key?.set)
      return t(
        "检测到已有凭据记录。请填入原主密钥以恢复凭据库，保存后将锁定。",
        "Existing credentials found. Enter the original vault key to restore access. It locks after saving.",
      );
    if (key.source === "host")
      return t(
        "主密钥用于加密领域凭据。请将数据目录中的 .credential-key 与数据库分开备份。",
        "The vault key encrypts domain credentials. Back up .credential-key from the data directory separately from the database.",
      );
    return t(
      "主密钥用于加密领域凭据。请单独保管原主密钥，恢复数据时需要使用。",
      "The vault key encrypts domain credentials. Keep a separate copy for recovery.",
    );
  }

  function input(f: Setting) {
    const secret = f.kind === "secret";
    const clearing = secret && changes[f.key] === "";
    const value = read(f);
    const maskInput = secret || (f.kind === "proxy" && value.includes("@"));

    if (f.kind === "host" || f.group === "DEPLOYMENT" || (f.key === "AEGISS_CREDENTIAL_KEY" && f.locked)) {
      let display = value ? value : "—";
      if (secret) display = f.set ? t("已设置", "Set") : t("未配置", "Unset");
      let status = `${display} · ${f.source}`;
      if (f.key === "AEGISS_CREDENTIAL_KEY") {
        if (f.source === "host") status = t("已自动生成 · 已锁定", "Generated automatically · Locked");
        if (f.source === "env") status = t("环境变量 · 已锁定", "Environment · Locked");
        if (f.source === "web") status = t("已保存 · 已锁定", "Saved · Locked");
      }
      return (
        <div key={f.key} id={f.key} className="grid min-w-0 gap-1 text-sm">
          <span className="font-medium">{fieldName(f, locale)}</span>
          <span className="wrap-anywhere text-muted-foreground">{status}</span>
        </div>
      );
    }

    const placeholder =
      secret && f.set
        ? clearing
          ? zh
            ? "保存后清除"
            : "Pending removal"
          : zh
            ? "已设置，留空保留"
            : "Set · leave blank to keep"
        : f.kind === "price"
          ? "0–1000000"
          : f.kind === "proxy" || (f.key.endsWith("_PROXY") && f.key !== "AEGISS_NO_PROXY")
            ? "http(s):// · socks5(h)://"
            : f.key === "AEGISS_NO_PROXY"
              ? "localhost,127.0.0.1,::1,searxng,.local"
              : f.kind === "url"
                ? webSearchDefaultURL(f.key) ||
                  (f.key === "AEGISS_WEBSEARCH_SEARXNG_BASE_URL" ? "http://searxng:8080" : "https://")
                : "";
    return (
      <div
        key={f.key}
        className={cn(
          "grid min-w-0 gap-1.5",
          focus === f.key &&
            "rounded-lg border border-primary/40 bg-background/75 p-2 dark:border-white/10 dark:bg-background/40",
        )}
      >
        <div className="flex items-center justify-between gap-2 text-sm">
          <label htmlFor={f.key} title={f.key} className="font-medium">
            {fieldName(f, locale)}
          </label>
          {f.locked ? (
            <span className="inline-flex items-center gap-1 text-xs text-muted-foreground">
              <LockKeyhole size={12} />
              {f.source === "env" ? (zh ? "环境变量" : "Environment") : zh ? "已锁定" : "Locked"}
            </span>
          ) : secret && f.set ? (
            <button
              type="button"
              className="text-xs text-muted-foreground underline"
              onClick={() => edit(f, "", !clearing)}
            >
              {clearing ? (zh ? "撤销清除" : "Undo") : zh ? "清除" : "Clear"}
            </button>
          ) : null}
        </div>
        {f.kind === "path" ? (
          <ResourcePath field={f} value={value} edit={(v) => edit(f, v)} />
        ) : f.kind === "websearch-provider" ? (
          <select
            id={f.key}
            className={selectClass}
            disabled={f.locked}
            value={value === "auto" ? "" : value}
            onChange={(e) => edit(f, e.target.value)}
          >
            <option value="">
              {t(
                "自动（Tavily → Brave → Serper → SearXNG → DuckDuckGo）",
                "Auto (Tavily → Brave → Serper → SearXNG → DuckDuckGo)",
              )}
            </option>
            <option value="tavily">Tavily</option>
            <option value="brave">Brave Search</option>
            <option value="serper">Serper (Google)</option>
            <option value="searxng">{t("SearXNG（自托管）", "SearXNG (self-hosted)")}</option>
            <option value="duckduckgo">{t("DuckDuckGo（免密钥）", "DuckDuckGo (no key)")}</option>
            <option value="disabled">{t("停用", "Disabled")}</option>
          </select>
        ) : f.kind === "bool" ? (
          <input
            role="switch"
            aria-checked={value === "1"}
            type="checkbox"
            className="size-4 justify-self-start accent-primary"
            id={f.key}
            disabled={f.locked}
            checked={value === "1"}
            onChange={(e) => edit(f, e.target.checked ? "1" : "")}
          />
        ) : (
          <Input
            id={f.key}
            className="h-9"
            disabled={f.locked}
            autoComplete={maskInput ? "new-password" : "off"}
            type={maskInput ? "password" : ["price", "dimensions"].includes(f.kind) ? "number" : "text"}
            min={f.kind === "dimensions" ? 2 : 0}
            max={f.kind === "dimensions" ? 4096 : 1000000}
            spellCheck={false}
            inputMode={["id", "price", "dimensions"].includes(f.kind) ? "numeric" : undefined}
            placeholder={placeholder}
            value={value}
            onChange={(e) => edit(f, e.target.value)}
          />
        )}
        {f.key === "AEGISS_GLOBAL_PROXY" && (
          <p className="text-xs text-muted-foreground">
            {t(
              "提示：Agent 的 WebFetch、web_search、浏览器中继、MCP 与沙箱/本地命令默认共享该代理；配置不安全的代理可能存在请求内容与外发凭据泄露风险。",
              "Note: WebFetch, web_search, browser relay, MCP, and sandbox/local commands share this proxy by default. An untrusted proxy may expose outbound requests.",
            )}
          </p>
        )}
        {f.key === "AEGISS_NO_PROXY" && (
          <p className="text-xs text-muted-foreground">
            {t(
              "以逗号分隔的直连域名、IP 或 CIDR（本机回环 localhost / 127.0.0.1 / ::1 默认自动跳过代理）。",
              "Comma-separated hosts, domains, IPs, or CIDRs to bypass the proxy (loopback localhost / 127.0.0.1 / ::1 are bypassed automatically).",
            )}
          </p>
        )}
      </div>
    );
  }

  const requested = fields.find((f) => f.key === focus)?.group;
  const standby = "EMBEDDING_STANDBY";
  const hideStandby =
    groups.includes(standby) &&
    !showStandby &&
    requested !== standby &&
    !fields.some((f) => f.group === standby && (f.set || f.key in changes));
  const list = groups.filter((id) => !hideStandby || id !== standby);
  const footer = (
    <div className="sticky bottom-3 z-10 flex flex-wrap items-center gap-2 rounded-xl border bg-card p-3 shadow-md">
      {!!count && (
        <details className="w-full text-xs">
          <summary>
            {count} {t("项修改 · 查看影响范围", "changes · review")}
          </summary>
          <ul className="max-h-28 overflow-auto">
            {fields
              .filter((f) => f.key in changes)
              .map((f) => (
                <li key={f.key}>
                  {groupTitle(f.group, locale)} · {fieldName(f, locale)} ·{" "}
                  {f.kind === "secret" ||
                  (f.kind === "proxy" && (read(f).includes("@") || (f.value ?? "").includes("@")))
                    ? read(f)
                      ? t("替换", "Replace")
                      : t("清除", "Clear")
                    : (f.value ?? "—") + " → " + (read(f) ?? "—")}
                </li>
              ))}
          </ul>
        </details>
      )}
      {!!conflicts.length && (
        <p>
          {t("远端变化或需复核的密钥", "Remote changes or secrets to review")} · {conflicts.join(", ")}
        </p>
      )}
      <div className="mr-auto min-w-0 text-sm [overflow-wrap:anywhere]" role={error ? "alert" : "status"}>
        {error ? (
          <div className="text-destructive whitespace-pre-wrap">{error}</div>
        ) : (
          notice ||
          (count ? (zh ? count + " 项修改待保存" : count + " unsaved changes") : zh ? "暂无修改" : "No changes")
        )}
      </div>
      <Button
        variant="outline"
        disabled={!!busy}
        onClick={() => {
          if (count && !confirm(zh ? "放弃所有未保存的修改？" : "Discard all unsaved changes?")) return;
          setError("");
          setNotice("");
          setBusy("reload");
          void runtimeFetch<Snapshot>(endpoint)
            .then((result) => {
              setSnapshot(result);
              setChanges({});
              compare([]);
            })
            .catch((problem) => setError(failure(problem, zh)))
            .finally(() => setBusy(""));
        }}
      >
        <RotateCcw />
        {zh ? "重新加载" : "Reload"}
      </Button>
      <Button disabled={!!busy || !count} onClick={() => void submit()}>
        <Save />
        {busy === "save" ? (zh ? "保存中…" : "Saving…") : zh ? "保存并应用" : "Save & apply"}
      </Button>
    </div>
  );
  return (
    <section className="min-w-0 space-y-4">
      {snapshot && credentials && (
        <CredentialPanel
          key={projectId}
          locale={locale}
          projects={projects}
          enabled={!!routing("AEGISS_CREDENTIAL_KEY")?.set}
          projectId={projectId}
        />
      )}
      {snapshot && hideStandby && (
        <Button variant="outline" size="sm" onClick={() => setShowStandby(true)}>
          <Plus />
          {t("添加备用向量服务", "Add standby embeddings")}
        </Button>
      )}
      <div className="min-w-0 space-y-3">
        {!snapshot && !error && (
          <p role="status" className="text-muted-foreground text-sm">
            {zh ? "正在加载…" : "Loading…"}
          </p>
        )}
        {snapshot &&
          list.map((id, index) => {
            const items = fields.filter((f) => f.group === id);
            const statusItems = items;
            const warning = snapshot.warnings?.includes(id);
            const dirty = statusItems.some((f) => f.key in changes);
            const status = dirty
              ? zh
                ? "待保存"
                : "Modified"
              : warning
                ? t("初始化异常", "Initialization failed")
                : snapshot.initialized?.[id]
                  ? t("已初始化", "Initialized")
                  : statusItems.some((f) => f.set)
                    ? ["DEPLOYMENT", "VAULT", "MCP"].includes(id)
                      ? t("已配置", "Configured")
                      : t("已配置 · 待核对", "Configured · check required")
                    : t("未配置", "Not configured");
            const statusVariant = dirty
              ? "default"
              : warning
                ? "destructive"
                : ["已初始化", "已配置", "Initialized", "Configured"].includes(status)
                  ? "secondary"
                  : "outline";
            const body = (
              <fieldset disabled={!!busy} className="mb-4 min-w-0 space-y-4">
                {id === "MCP" && (
                  <div className="space-y-1 text-sm text-muted-foreground">
                    <p>
                      {t("所有领域共用一个对外 MCP 接口。", "All domains share one MCP endpoint.")}{" "}
                      <code>POST /api/v1/mcp</code>
                    </p>
                    <p>
                      {t(
                        "全局令牌只能访问在「领域管理 → 领域信息」中允许外部 MCP 访问的领域。调用时先用 list_projects 查询领域，再用 project_id 指定目标领域。",
                        "Global tokens only cover domains that allow external MCP access under Domain management → Domain profile. Use list_projects to find a domain, then pass its project_id.",
                      )}
                    </p>
                    {snapshot.legacy_mcp && (
                      <p role="alert" className="text-destructive">
                        {snapshot.legacy_mcp === "web"
                          ? t(
                              "旧版服务令牌已停用。请设置新的全局令牌，或在「API 令牌」中签发限定领域的令牌。",
                              "Legacy server tokens are disabled. Set new global tokens or issue domain-scoped tokens under API tokens.",
                            )
                          : t(
                              "旧版服务令牌已停用。请移除部署环境中的旧领域和服务令牌设置，重启后在此设置新令牌。",
                              "Legacy server tokens are disabled. Remove the old domain and server tokens from the environment, restart and set new tokens here.",
                            )}
                      </p>
                    )}
                  </div>
                )}
                {id.startsWith("EMBEDDING") && (
                  <div className="space-y-2 text-sm">
                    {warning && !dirty && (
                      <p role="alert" className="text-destructive">
                        {t(...embeddingMessage(snapshot.resource_errors?.[id]))}
                      </p>
                    )}
                    {snapshot.initialized?.[id + "_LEGACY"] ? (
                      <p>
                        {t(
                          "旧版配置仅服务原绑定领域。改用实例 API 密钥后可共享，部署端旧绑定需在部署端移除。",
                          "Legacy connection limited to the original domain. Set an instance API key to share it and remove any deployment binding on the host.",
                        )}
                      </p>
                    ) : (
                      <strong>{t("实例共享 · 各领域独立索引", "Shared service · separate domain indexes")}</strong>
                    )}
                    <p>
                      {id === "EMBEDDING"
                        ? t(
                            "开启召回的领域会自动为有效记忆建索引。服务会收到脱敏后的记忆、检索词和相关任务或对话上下文。服务不可用时使用基础模式。",
                            "Domains with recall enabled automatically index active memories. The service receives redacted memories, queries and relevant task or chat context. Basic mode is available offline.",
                          )
                        : t(
                            "备用服务用于旧版 Run 索引。各领域单独切换活动索引。",
                            "Standby embeddings serve legacy Run indexes. Each domain selects its own active index.",
                          )}
                    </p>
                    <p className="text-xs text-muted-foreground">
                      {t(
                        "填写服务根地址或 /v1，系统会补全 /v1/embeddings。也可填写完整接口路径。",
                        "Use a base URL or /v1 to append the embeddings endpoint automatically, or enter a full endpoint URL.",
                      )}
                    </p>
                    {routingValue("AEGISS_" + id + "_URL").startsWith("http:") && (
                      <p className="text-xs">
                        {t(
                          "HTTP 会明文传输密钥和内容。仅在可信网络中使用私网或回环 IP。",
                          "HTTP sends the key and content in cleartext. Use only private or loopback IPs on trusted networks.",
                        )}
                      </p>
                    )}
                    {snapshot.initialized?.[id] && (
                      <p>
                        pgvector ·{" "}
                        {snapshot.initialized?.VECTOR
                          ? t("就绪", "Ready")
                          : t(
                              "不可用，请在应用数据库的 public 架构启用 vector 扩展后重载配置。",
                              "Unavailable. Enable vector in the public schema of the application database and reload settings.",
                            )}
                      </p>
                    )}
                  </div>
                )}
                {id === "VAULT" && (
                  <div className="space-y-1 text-sm text-muted-foreground">
                    <p>{vaultHint()}</p>
                    <p>
                      {t(
                        "仅在导出加密领域摘要时需要归档密钥。可用 openssl rand -base64 32 单独生成并备份。",
                        "Only encrypted domain summary exports require an archive key. Generate it with openssl rand -base64 32 and keep a separate backup.",
                      )}
                    </p>
                  </div>
                )}
                {items.some((f) => f.kind === "path") && (
                  <p className="break-all text-sm text-muted-foreground">
                    {zh ? "证书文件须位于 " : "Certificate files must be under "}
                    {fields.find((f) => f.key === "AEGISS_SETTINGS_ROOT")?.value}
                  </p>
                )}
                {items.some((f) => /_(TOKEN|SECRET)$/.test(f.key)) && (
                  <p className="text-sm text-muted-foreground">
                    {zh
                      ? "每个令牌或签名密钥至少 32 字节，请使用不同的随机值。"
                      : "Use separate random tokens and signing secrets of at least 32 bytes each."}
                  </p>
                )}
                {id === "DEPLOYMENT" && (
                  <p className="text-sm text-muted-foreground">
                    {zh
                      ? "这些参数在 Web 服务启动前读取，修改部署配置后重启生效。"
                      : "These values are read before startup. Change the deployment and restart to apply."}
                  </p>
                )}
                {id === "NETWORK" && (
                  <div className="space-y-2 text-sm">
                    {warning && !dirty && (
                      <p role="alert" className="text-destructive">
                        {t(...networkProxyMessage(snapshot.resource_errors?.NETWORK))}
                      </p>
                    )}
                    <p>
                      {t(
                        "统一配置 Agent 所有网络出口（WebFetch、web_search、公开浏览器中继、公开网页读取、MCP 服务以及沙箱/本地 Bash 工具）默认使用的全局出站代理；LLM 模型、Jev 审批与系统更新仍各自独立配置。保存后立即热生效，无需重启。",
                        "Configure one global outbound proxy shared by all Agent network egresses (WebFetch, web_search, public browser relay, public page fetch, MCP, and sandbox/local Bash). LLM models, Jev reviewers, and system updates keep their own proxy fields. Applies immediately on save.",
                      )}
                    </p>
                    <p className="text-xs text-muted-foreground">
                      {t(
                        "本机部署可填写 http://127.0.0.1:<端口> 或 socks5h://127.0.0.1:<端口>（沙箱容器内会自动将回环地址映射为 host.docker.internal）；若主服务运行在 Docker 内，请直接填写 http://host.docker.internal:<端口> 并在宿主机代理开启「允许局域网连接」。纯 TUN Fake-IP（198.18.0.0/15）模式也可在清空代理后设置 AEGISS_PUBLIC_DNS_FALLBACK=google。",
                        "On native hosts use http://127.0.0.1:<port> or socks5h://127.0.0.1:<port> (Docker sandbox containers rewrite loopback to host.docker.internal automatically). If Aegiss itself runs in Docker, enter http://host.docker.internal:<port> and enable Allow LAN on your host proxy. For TUN Fake-IP (198.18.0.0/15) without an HTTP proxy, clear Proxy URL and set AEGISS_PUBLIC_DNS_FALLBACK=google.",
                      )}
                    </p>
                  </div>
                )}
                {id === "WEBSEARCH" && (
                  <div className="space-y-2 text-sm">
                    {warning && !dirty && (
                      <p role="alert" className="text-destructive">
                        {t(...webSearchMessage(snapshot.resource_errors?.WEBSEARCH))}
                      </p>
                    )}
                    <p>
                      {t(
                        "为通用助手和任务 Worker 提供内置 web_search 能力，出站请求自动使用「执行与资源 → 全局代理」的配置。各引擎在下方的独立卡片按需配置；自动模式（auto）在超时、限流、认证或网络异常时按 Tavily → Brave → Serper → SearXNG → DuckDuckGo 顺序自动回退（DuckDuckGo 免密钥、无需配置，默认自动兜底）。",
                        "Provides built-in web_search for General Assistant and task Workers, automatically using the proxy configured under Execution → Network proxy. Configure each engine independently below; Auto mode falls back sequentially across configured engines (Tavily → Brave → Serper → SearXNG → DuckDuckGo) on timeout, rate-limit, auth, or network errors (DuckDuckGo requires no API key or setup).",
                      )}
                    </p>
                    <p className="text-xs text-muted-foreground">
                      {zh ? "DuckDuckGo 默认官方地址：" : "DuckDuckGo default endpoint: "}
                      <code className="break-all">{webSearchDefaultEndpoints.WEBSEARCH_DUCKDUCKGO}</code>
                    </p>
                  </div>
                )}
                {id.startsWith("WEBSEARCH_") && (
                  <div className="space-y-2 text-sm">
                    {warning && !dirty && (
                      <p role="alert" className="text-destructive">
                        {t(...webSearchMessage(snapshot.resource_errors?.[id]))}
                      </p>
                    )}
                    <p className="text-muted-foreground">
                      {id === "WEBSEARCH_SEARXNG" ? (
                        <>
                          {t(
                            "仅需填写自建 SearXNG 服务地址（免 API 密钥，需开启 JSON 输出）。Compose 默认服务地址为 ",
                            "Enter only your self-hosted SearXNG base URL (no API key required; JSON format must be enabled). Compose default: ",
                          )}
                          <code className="break-all">http://searxng:8080</code>
                          {t(
                            "；如在可信内网或 Compose 网络使用 HTTP，请开启「允许局域网 HTTP」。",
                            ". Enable Allow LAN HTTP if using plain HTTP on a trusted LAN or Compose network.",
                          )}
                        </>
                      ) : (
                        <>
                          {zh
                            ? "只需填写 API 密钥即可启用；接口地址留空时默认请求 "
                            : "Enter an API key to enable; leaving Base URL blank uses "}
                          <code className="break-all">{webSearchDefaultURL(id)}</code>
                          {zh ? "。" : "."}
                        </>
                      )}
                    </p>
                  </div>
                )}
                <div className="grid gap-4 md:grid-cols-2">{items.map((f) => input(f))}</div>
                {!dirty &&
                  snapshot.initialized?.[id] &&
                  (["EMBEDDING", standby, "NETWORK", "WEBSEARCH"].includes(id) || id.startsWith("WEBSEARCH_")) && (
                    <ConnectionTest key={snapshot.revision} group={id} />
                  )}
              </fieldset>
            );
            const keys = (
              <details className="group">
                <summary className="flex cursor-pointer list-none items-center gap-1.5 text-muted-foreground text-xs [&::-webkit-details-marker]:hidden">
                  <ChevronRight className="size-3.5 shrink-0 transition-transform group-open:rotate-90" />
                  {zh ? "环境变量" : "Environment keys"}
                </summary>
                <div className="mt-2 grid gap-x-6 gap-y-1 rounded-lg border border-background/70 bg-background/75 p-3 text-xs dark:border-white/10 dark:bg-background/40 sm:grid-cols-2">
                  {items.map((f) => (
                    <div key={f.key} className="wrap-anywhere">
                      <span className="text-muted-foreground">{fieldName(f, locale)} ·</span>{" "}
                      <span className="font-mono">{f.key}</span>
                    </div>
                  ))}
                </div>
              </details>
            );
            return (
              <details
                key={id}
                id={"config-" + id}
                className={cn(
                  "group min-w-0 rounded-xl border p-4 text-sm shadow-xs sm:p-5",
                  moduleToneClass(groupTone(id)),
                )}
                open={requested === id || (id === standby && showStandby) || index === 0}
              >
                <summary className="flex cursor-pointer list-none flex-wrap items-center gap-2 group-open:mb-4 [&::-webkit-details-marker]:hidden">
                  <ChevronRight className="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-90" />
                  <h3 className="font-semibold">{groupTitle(id, locale)}</h3>
                  <Badge variant={statusVariant} className="ml-auto max-w-full wrap-anywhere font-normal">
                    {status}
                  </Badge>
                </summary>
                {body}
                {keys}
              </details>
            );
          })}
      </div>

      {count > 0 || error || busy
        ? footer
        : notice && (
            <p role="status" className="text-sm">
              {notice}
            </p>
          )}
    </section>
  );
}
