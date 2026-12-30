"use client";
import { useEffect, useState } from "react";

import { ChevronRight, Plus, X } from "lucide-react";

import { useConsoleContext } from "@/components/console/console-shell";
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
import { Textarea } from "@/components/ui/textarea";
import { newIdempotencyKey } from "@/lib/idempotency-key";
import {
  listAllPages,
  type MCPConfig,
  type MCPServer,
  mcpPath,
  RuntimeAPIError,
  runtimeMutate,
  saveMCPServer,
} from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";
import { cn } from "@/lib/utils";

import { useText } from "../settings/common";
import { selectClass } from "../settings/credential-panel";
import { connectionValues, parseMCPConfig } from "./config";

type Row = { id: string; key: string; value: string };
function row(key = "", value = ""): Row {
  return { id: newIdempotencyKey(), key, value };
}

export function MCPDialog({ server, close, saved }: { server?: MCPServer; close: () => void; saved: () => void }) {
  const t = useText();
  const { projects } = useConsoleContext();
  const [ids, setIds] = useState(server?.project_ids ?? []);
  const [restricted, restrict] = useState(ids.length > 0);
  const [snapshots, setSnapshots] = useState(server?.save_snapshots ?? false);
  const [name, setName] = useState(server?.name ?? "");
  const [transport, protocol] = useState<MCPServer["transport"]>(server?.transport ?? "http");
  const local = transport === "stdio";
  const [endpoint, setEndpoint] = useState("");
  const [args, setArgs] = useState<Row[]>([]);
  const [entries, setEntries] = useState<Row[]>([]);
  const [pin, setPin] = useState("");
  const [bearer, setBearer] = useState("");
  const [insecure, tls] = useState(server?.insecure ?? false);
  const [enabled, enable] = useState(server?.enabled ?? true);
  const [mode, setMode] = useState(server ? "keep" : "replace");
  const [json, paste] = useState("");
  const [busy, wait] = useState(false);
  const [error, notice] = useState("");
  const [dirty, mark] = useState(false);
  useDraftGuard(dirty, true);
  function reset(next: string) {
    setMode(next);
    setEndpoint("");
    setArgs([]);
    setEntries([]);
    setBearer("");
    setPin("");
    tls(next === "replace" ? false : (server?.insecure ?? false));
    protocol(server?.transport ?? "http");
    notice("");
    paste("");
  }
  function fill() {
    try {
      const c = parseMCPConfig(json);
      modified();
      reset("replace");
      if (c.name) setName(c.name);
      setEndpoint(c.endpoint);
      protocol(c.transport);
      tls(c.insecure);
      setArgs(c.args.map((v) => row("", v)));
      setEntries(Object.entries(c.entries).map(([k, v]) => row(k, v)));
      setBearer(c.bearer);
    } catch {
      notice(
        t(
          "请粘贴单个服务的 JSON。检查协议、地址、参数和键值类型。",
          "Paste one server as JSON. Check its transport, endpoint, arguments and values.",
        ),
      );
    }
  }
  const [testing, test] = useState(false);
  const [result, show] = useState<string>();
  function modified() {
    mark(true);
    show(undefined);
    notice("");
  }
  async function save(probe = false) {
    show(undefined);
    notice("");
    if (json.trim()) {
      notice(t("请先填入表单，或清空粘贴的 JSON。", "Apply or clear the pasted JSON first."));
      return;
    }
    if (restricted && !ids.length) {
      notice(t("请选择至少一个领域。", "Select at least one domain."));
      return;
    }
    const data: MCPConfig = {
      project_ids: restricted ? ids : [],
      save_snapshots: restricted && snapshots,
      name: name.trim(),
      transport,
      enabled,
      updated_at: server?.updated_at,
      insecure,
      keep_endpoint: mode !== "replace",
    };
    if (mode === "replace") {
      if (local) {
        data.command = endpoint.trim();
        data.args = args.map((a) => a.value);
      } else data.url = endpoint.trim();
    }
    if (pin) {
      [data.bearer_id, data.bearer_version] = pin.split("/").map(Number);
    }
    if (mode !== "keep") {
      try {
        const values = connectionValues(local, entries, bearer);
        if (local) data.env = values;
        else data.headers = values;
      } catch {
        notice(
          t(
            "请检查空白或重复的键。Bearer 令牌已使用 Authorization 请求头。",
            "Check empty or duplicate keys. Bearer tokens use the Authorization header.",
          ),
        );
        return;
      }
    }
    wait(true);
    test(probe);
    try {
      if (probe) {
        const res = await runtimeMutate<{ tools: { name: string }[] }>(`${mcpPath(server?.id)}/test`, {
          ...data,
        });
        show(
          t(
            `连接成功，发现 ${res.tools.length} 个工具。配置尚未保存。`,
            `Connected. Found ${res.tools.length} tools. Configuration not saved.`,
          ),
        );
        return;
      }
      await saveMCPServer(data, server?.id);
      saved();
    } catch (e) {
      const code = e instanceof RuntimeAPIError ? e.code : "";
      const errors: Record<string, string> = {
        discovery_failed: t(
          "连接失败，请检查地址、凭据或本地运行环境。",
          "Could not connect. Check the URL, credentials or local runtime.",
        ),
        invalid_mcp_credential: t(
          "请核对唯一所属领域和凭据版本。更换领域时，请重新选择凭据或清除引用。",
          "Check the single domain and credential version. Replace or clear credentials when changing domains.",
        ),
        invalid_mcp_scope: t("请检查领域选择和快照设置。", "Check domain selection and snapshot settings."),
        invalid_mcp_name: t("服务名称不能为空，最多 128 字节。", "Use a name of up to 128 bytes."),
        invalid_mcp_endpoint: t(
          "请输入完整的 HTTP 或 HTTPS 地址，不含用户名、密码或片段。",
          "Use an HTTP or HTTPS URL without user info or a fragment.",
        ),
        invalid_mcp_headers: t("请检查请求头名称和值。", "Check header names and values."),
        invalid_mcp_command: t(
          "请填写可执行文件，参数请逐项添加。",
          "Enter an executable. Add each argument separately.",
        ),
        invalid_mcp_env: t(
          "变量名仅支持字母、数字和下划线，不能以数字开头。",
          "Use letters, digits and underscores. Start with a letter or underscore.",
        ),
        mcp_changed: t("配置已变更，请刷新后重试。", "Configuration changed. Refresh and retry."),
        invalid_or_duplicate_mcp: t(
          "服务名称与已有服务冲突，或配置已更新。请刷新后重试。",
          "Name conflict or concurrent update. Refresh and retry.",
        ),
      };
      notice(errors[code ?? ""] ?? t("保存失败，请检查配置。", "Could not save. Check the configuration."));
    } finally {
      wait(false);
      test(false);
    }
  }
  function dismiss() {
    if (!busy && (!dirty || confirm(t("放弃未保存的配置？", "Discard unsaved configuration?")))) close();
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) dismiss();
      }}
    >
      <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>
            {server ? t("编辑 MCP 服务", "Edit MCP service") : t("新建 MCP 服务", "New MCP service")}
          </DialogTitle>
          <DialogDescription>
            {t(
              "仅已授权的 Agent 能在允许的领域使用此连接和凭据。",
              "Only assigned agents in allowed domains can use this connection and its credentials.",
            )}
          </DialogDescription>
        </DialogHeader>
        <form
          className="min-w-0 space-y-4"
          autoComplete="off"
          onChange={modified}
          onSubmit={(e) => {
            e.preventDefault();
            void save();
          }}
        >
          <fieldset className="min-w-0 space-y-4" disabled={busy}>
            {server && (
              <div className="space-y-1.5">
                <p className="font-medium">
                  {server.transport} · {server.url ? server.url : t("本地命令", "Local command")}
                </p>
                <select
                  className={selectClass}
                  aria-label={t("连接修改方式", "Edit mode")}
                  value={mode}
                  onChange={(e) => reset(e.target.value)}
                >
                  <option value="keep">{t("保留连接和凭据", "Keep connection and credentials")}</option>
                  <option value="values">
                    {server.transport === "stdio"
                      ? t("替换全部环境变量", "Replace all environment variables")
                      : t("替换令牌和全部请求头", "Replace token and all headers")}
                  </option>
                  <option value="replace">{t("重新配置整个连接", "Replace entire connection")}</option>
                </select>
                <p className="text-muted-foreground text-xs">
                  {t(
                    "已保存的连接详情和密钥不会回显。替换时留空的值将被清除。",
                    "Saved details and secrets stay hidden. Empty replacements clear saved values.",
                  )}
                </p>
              </div>
            )}
            {mode === "replace" && (
              <details className={cn(moduleInsetClass, "group p-3 text-xs")}>
                <summary className="flex cursor-pointer list-none items-center gap-2 font-medium [&::-webkit-details-marker]:hidden">
                  <ChevronRight className="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-90" />
                  {t("从 JSON 快速填入", "Fill from JSON")}
                </summary>
                <p className="my-2">
                  {t(
                    "支持单个服务对象或只含一个服务的 mcpServers 配置。仅在本地解析。",
                    "Paste a server object or a single entry in mcpServers. Parsed locally.",
                  )}
                </p>
                <Textarea
                  aria-label="MCP JSON"
                  spellCheck={false}
                  className="mb-2 font-mono text-xs"
                  value={json}
                  onChange={(e) => paste(e.target.value)}
                  placeholder={'{"mcpServers":{"docs":{"url":"https://example.com/mcp"}}}'}
                />
                <Button size="sm" variant="outline" type="button" disabled={!json.trim()} onClick={fill}>
                  {t("填入表单", "Fill form")}
                </Button>
              </details>
            )}
            <div className="grid gap-3 sm:grid-cols-2">
              <label htmlFor="mcp-name" className="grid gap-1.5">
                {t("服务名称", "Service name")}
                <Input
                  id="mcp-name"
                  required
                  placeholder="docs"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                />
              </label>
              {mode === "replace" && (
                <label className="grid gap-1.5">
                  {t("传输协议", "Transport")}
                  <select
                    className={selectClass}
                    value={transport}
                    onChange={(e) => {
                      const next = e.target.value as MCPServer["transport"];
                      if ((next === "stdio") !== local) reset("replace");
                      protocol(next);
                    }}
                  >
                    <option value="http">Streamable HTTP</option>
                    <option value="sse">SSE</option>
                    <option value="stdio">{t("stdio（本地命令）", "stdio (local)")}</option>
                  </select>
                </label>
              )}
            </div>
            {mode === "replace" && (
              <>
                <div className="space-y-1.5">
                  <label htmlFor="mcp-endpoint" className="grid gap-1.5">
                    {local ? t("可执行文件", "Executable") : t("服务地址", "Server URL")}
                    <Input
                      id="mcp-endpoint"
                      className="font-mono"
                      type={local ? "text" : "url"}
                      value={endpoint}
                      required
                      placeholder={local ? "npx" : `https://example.com/${transport === "http" ? "mcp" : "sse"}`}
                      onChange={(e) => {
                        setPin("");
                        setEndpoint(e.target.value);
                        if (!/^https:/i.test(e.target.value)) tls(false);
                      }}
                    />
                  </label>
                  {local && (
                    <p className="text-muted-foreground text-xs">
                      {t(
                        "只填命令名或路径。按顺序逐项添加参数，包含空格的参数也只占一行。",
                        "Use a command or path. Add arguments in order, one per field, including spaces.",
                      )}
                    </p>
                  )}
                </div>
                {local && (
                  <Rows args items={args} update={setArgs} label={t("启动参数", "Arguments")} mark={modified} />
                )}
                {!local && /^https:/i.test(endpoint) && (
                  <label className="flex min-h-9 items-center gap-2 text-xs">
                    <input
                      type="checkbox"
                      checked={insecure}
                      onChange={(e) => {
                        setPin("");
                        tls(e.target.checked);
                      }}
                    />
                    {t("跳过 TLS 证书验证（有风险，仅限测试）", "Skip TLS verification (unsafe, testing only)")}
                  </label>
                )}
              </>
            )}
            {mode !== "keep" && (
              <>
                {!local && (
                  <label htmlFor="mcp-bearer" className="grid gap-1.5">
                    {t("Bearer 令牌（可选）", "Bearer token (optional)")}
                    <Input
                      id="mcp-bearer"
                      type="password"
                      autoComplete="new-password"
                      disabled={!!pin}
                      value={bearer}
                      onChange={(e) => setBearer(e.target.value)}
                      placeholder={t("只需粘贴令牌，自动添加 Bearer", "Paste the token without the Bearer prefix")}
                    />
                  </label>
                )}
                <Rows
                  items={entries}
                  update={setEntries}
                  label={local ? t("环境变量", "Environment variables") : t("自定义请求头", "Custom headers")}
                  mark={modified}
                />
              </>
            )}
            <fieldset className="space-y-2 rounded-lg border p-3">
              <legend className="px-1 font-medium">{t("可用范围", "Domain access")}</legend>
              <select
                className={selectClass}
                aria-label={t("可用范围", "Domain access")}
                value={restricted ? "selected" : "all"}
                onChange={(e) => {
                  setPin("");
                  restrict(e.target.value === "selected");
                }}
              >
                <option value="all">{t("所有领域及全局对话", "All domains and global chats")}</option>
                <option value="selected">{t("仅指定领域", "Selected domains only")}</option>
              </select>
              {restricted && (
                <>
                  <div className="max-h-36 space-y-2 overflow-auto">
                    {[...new Set([...projects.map((p) => Number(p.id)), ...ids])].map((id) => (
                      <label key={id} className="flex items-center gap-2 break-all">
                        <input
                          type="checkbox"
                          checked={ids.includes(id)}
                          onChange={(e) => {
                            setPin("");
                            setIds(e.target.checked ? [...ids, id] : ids.filter((i) => i !== id));
                          }}
                        />
                        {projects.find((p) => Number(p.id) === id)?.name ?? "#" + id}
                      </label>
                    ))}
                    {!projects.length && !ids.length && <p>{t("请先创建领域。", "Create a domain first.")}</p>}
                  </div>
                  {mode === "keep" && server?.bearer_id && (
                    <p className="text-xs">
                      {t("已绑定领域凭据", "Pinned credential")} #{server.bearer_id} · v{server.bearer_version}
                    </p>
                  )}
                  {mode !== "keep" &&
                    ids.length === 1 &&
                    !local &&
                    !insecure &&
                    /^https:/i.test(mode === "replace" ? endpoint.trim() : (server?.url ?? "")) && (
                      <BearerPin
                        key={ids[0]}
                        project={ids[0]}
                        value={pin}
                        choose={(v) => {
                          setPin(v);
                          if (v) setBearer("");
                        }}
                      />
                    )}
                  <label className="flex min-h-9 items-start gap-2 border-t pt-2">
                    <input
                      type="checkbox"
                      className="mt-1"
                      checked={snapshots}
                      onChange={(e) => setSnapshots(e.target.checked)}
                    />
                    {t(
                      "将每次成功调用的文本结果保存到所属领域的成果库",
                      "Publish successful text results to the calling domain’s library",
                    )}
                  </label>
                  <p className="text-muted-foreground text-xs">
                    {t(
                      "本领域的其他任务和对话也能读取快照。含敏感信息的服务请保持关闭。",
                      "Other tasks and chats in that domain can read snapshots. Keep this off for sensitive services.",
                    )}
                  </p>
                </>
              )}
            </fieldset>
            <label className="flex min-h-9 items-center gap-2">
              <input type="checkbox" checked={enabled} onChange={(e) => enable(e.target.checked)} />
              {t("启用服务", "Enable service")}
            </label>
          </fieldset>
          {result && (
            <p role="status" className="text-sm">
              {result}
            </p>
          )}
          {local && (
            <p className="text-muted-foreground text-xs">
              {t(
                "测试会在临时工作区启动该命令，请先核对命令和参数。",
                "Testing starts this command in a temporary workspace. Review the executable and arguments first.",
              )}
            </p>
          )}
          {error && (
            <p role="alert" className="text-destructive text-sm">
              {error}
            </p>
          )}
          <DialogFooter>
            <Button
              type="button"
              className="sm:mr-auto"
              variant="outline"
              disabled={busy || !name.trim() || (mode === "replace" && !endpoint.trim())}
              onClick={(e) => {
                if (e.currentTarget.form?.reportValidity()) void save(true);
              }}
            >
              {testing ? t("测试中…", "Testing…") : t("测试连接", "Test connection")}
            </Button>
            <Button type="button" variant="outline" disabled={busy} onClick={dismiss}>
              {t("取消", "Cancel")}
            </Button>
            <Button type="submit" disabled={busy || !name.trim() || (mode === "replace" && !endpoint.trim())}>
              {busy && !testing ? t("保存中…", "Saving…") : t("保存服务", "Save service")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function Rows({
  items,
  update,
  label,
  args,
  mark,
}: {
  items: Row[];
  update: (items: Row[]) => void;
  label: string;
  args?: boolean;
  mark: () => void;
}) {
  const t = useText();
  function change(next: Row[]) {
    mark();
    update(next);
  }
  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between">
        <span>{label}</span>
        <Button
          type="button"
          size="xs"
          variant="outline"
          aria-label={t("添加 ", "Add ") + label}
          onClick={() => change([...items, row()])}
        >
          <Plus />
          {t("添加", "Add")}
        </Button>
      </div>
      {items.map((r, i) => (
        <div key={r.id} className="flex items-center gap-1.5">
          {!args && (
            <Input
              className="min-w-0 flex-1"
              required
              aria-label={`${label} ${i + 1}${t(" 键", " key")}`}
              placeholder={t("名称", "Name")}
              value={r.key}
              onChange={(e) => change(items.map((a) => (a === r ? { ...r, key: e.target.value } : a)))}
            />
          )}
          <Input
            className="min-w-0 flex-[1.5]"
            type={args ? "text" : "password"}
            autoComplete="new-password"
            aria-label={`${label} ${i + 1}`}
            placeholder={args ? (["-y", "@example/mcp"][i] ?? t("参数", "Argument")) : t("值", "Value")}
            value={r.value}
            onChange={(e) => change(items.map((a) => (a === r ? { ...r, value: e.target.value } : a)))}
          />
          <Button
            type="button"
            size="icon-sm"
            variant="ghost"
            aria-label={`${t("移除 ", "Remove ") + label} ${i + 1}`}
            onClick={() => change(items.filter((a) => a !== r))}
          >
            <X />
          </Button>
        </div>
      ))}
    </div>
  );
}

type CredentialChoice = { id: string; name: string; version: number; purpose: string; revoked_at?: string };

function BearerPin({ project, value, choose }: { project: number; value: string; choose: (value: string) => void }) {
  const t = useText();
  const [items, setItems] = useState<CredentialChoice[]>([]);
  const [failed, fail] = useState(false);
  useEffect(() => {
    const abort = new AbortController();
    listAllPages<CredentialChoice>(`/api/v1/projects/${project}/credentials`, abort.signal)
      .then((rows) => setItems(rows.filter((c) => c.purpose === "http.bearer" && !c.revoked_at)))
      .catch(() => {
        if (!abort.signal.aborted) fail(true);
      });
    return () => abort.abort();
  }, [project]);
  return (
    <label className="grid gap-1.5 text-xs">
      {t("领域凭据（可选）", "Domain credential (optional)")}
      <select value={value} onChange={(e) => choose(e.target.value)} className={selectClass}>
        <option value="">{t("不引用领域凭据", "No credential reference")}</option>
        {items.map((c) => (
          <option key={c.id} value={`${c.id}/${c.version}`}>
            {c.name} · v{c.version}
          </option>
        ))}
      </select>
      <span className="text-muted-foreground">
        {failed
          ? t("目前无法读取凭据。", "Credentials unavailable.")
          : t(
              "仅支持 http.bearer。轮换后请重新选择版本。",
              "Only http.bearer is supported. Select the new version after rotation.",
            )}
      </span>
    </label>
  );
}
