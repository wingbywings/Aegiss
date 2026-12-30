"use client";

import { type FormEvent, useEffect, useState } from "react";

import { KeyRound, Plus } from "lucide-react";

import { EmptyState, ModuleCard, ModuleRow } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import type { Locale } from "@/lib/locale";
import {
  listAllPages,
  type MCPServer,
  mcpPath,
  type ProjectSummary,
  RuntimeAPIError,
  runtimeMutate,
} from "@/lib/runtime-api";
import { canLeaveSettings, useDraftGuard } from "@/lib/settings-navigation";

import { mcpServicesPath } from "./settings-copy";
export const selectClass = "h-9 w-full rounded-md border border-input bg-background px-3 text-sm";

type Credential = { id: string; name: string; purpose: string; version: number; revoked_at?: string };
const purposes = ["http.bearer", "embedding.bearer", "kalshi.api_key", "polymarket.relayer_api_key"];

export function CredentialPanel({
  locale,
  projects,
  enabled,
  projectId,
}: {
  projectId: string;
  locale: Locale;
  projects: ProjectSummary[];
  enabled: boolean;
}) {
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const project = projectId;
  const [dirty, mark] = useState(false);
  useDraftGuard(dirty, true);
  const [notice, note] = useState("");
  const [services, setServices] = useState<MCPServer[]>([]);
  const connections = (item: Credential) =>
    services.filter((s) => String(s.bearer_id) === item.id && s.project_ids?.[0] === Number(project));
  function impact(c: Credential) {
    return [
      `${projects.find((p) => String(p.id) === project)?.name} · ${c.name}`,
      ...connections(c).map((s) => `MCP · ${s.name} · v${s.bearer_version}`),
    ].join("\n");
  }
  const [items, setItems] = useState<Credential[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [mode, setMode] = useState<"create" | Credential>();
  const rotation = mode && mode !== "create" ? mode : undefined;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string>("");
  const [selectedPurpose, setSelectedPurpose] = useState<string>(purposes[0]);
  const activePurpose = rotation ? rotation.purpose : selectedPurpose;
  const path = `/api/v1/projects/${project}/credentials`;

  useEffect(() => {
    if (!project || !enabled) return;
    const abort = new AbortController();
    setBusy(true);
    Promise.all([listAllPages<Credential>(path, abort.signal), listAllPages<MCPServer>(mcpPath(), abort.signal)])
      .then(([data, servers]) => {
        if (abort.signal.aborted) return;
        setItems(data);
        setServices(servers);
      })
      .catch(() => {
        if (!abort.signal.aborted) setError(locale === "zh" ? "凭据加载失败。" : "Failed to load credentials.");
      })
      .finally(() => {
        if (!abort.signal.aborted) {
          setBusy(false);
          setLoaded(true);
        }
      });
    return () => abort.abort();
  }, [enabled, locale, path, project]);

  function openModal(next: "create" | Credential) {
    if (busy) return;
    mark(false);
    setError("");
    note("");
    setSelectedPurpose(next === "create" ? purposes[0] : next.purpose);
    setMode(next);
  }

  function closeModal() {
    if (busy) return;
    if (dirty && !canLeaveSettings()) return;
    mark(false);
    setError("");
    setMode(undefined);
  }

  async function applyChange(mutate: () => Promise<void>, message: string) {
    if (busy) return;
    setBusy(true);
    setError("");
    note("");
    try {
      await mutate();
      setMode(undefined);
      setItems(await listAllPages<Credential>(path));
      note(message);
    } catch (err) {
      if (err instanceof RuntimeAPIError && err.code === "invalid_kalshi_credential") {
        setError(
          t(
            "Kalshi 凭据校验失败：请检查环境（demo/prod）、API Key ID 以及 Ed25519/RSA 私钥 PEM 格式。",
            "Invalid Kalshi credential: verify env (demo/prod), API Key ID, and Ed25519/RSA private key PEM format.",
          ),
        );
      } else if (err instanceof RuntimeAPIError && err.code === "invalid_polymarket_credential") {
        setError(
          t(
            "Polymarket Relayer 凭据校验失败：请检查 Relayer API Key 以及可选的 Owner EOA 地址格式（0x 开头 40 位十六进制）。",
            "Invalid Polymarket Relayer credential: verify the Relayer API Key and optional Owner EOA address (0x-prefixed 40-hex).",
          ),
        );
      } else {
        setError(t("凭据操作失败，请核对输入并重新选择领域。", "Check your input and reselect the domain."));
      }
    } finally {
      setBusy(false);
    }
  }

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = event.currentTarget;
    if (
      rotation &&
      !confirm(
        `${impact(rotation)}\n${t("立即轮换？旧版本将失效。", "Rotate now? Previous version will stop working.")}`,
      )
    )
      return;
    void applyChange(
      async () => {
        const raw = Object.fromEntries(new FormData(form));
        const purpose = rotation ? rotation.purpose : String(raw.purpose ?? purposes[0]);
        let payloadValue = String(raw.value ?? "");
        if (purpose === "kalshi.api_key") {
          payloadValue = JSON.stringify({
            env: String(raw.kalshi_env ?? "demo").trim(),
            api_key_id: String(raw.kalshi_api_key_id ?? "").trim(),
            private_key_pem: String(raw.kalshi_private_key_pem ?? "").trim(),
          });
        } else if (purpose === "polymarket.relayer_api_key") {
          const address = String(raw.pm_relayer_address ?? "").trim();
          payloadValue = JSON.stringify({
            api_key: String(raw.pm_relayer_api_key ?? "").trim(),
            ...(address ? { address } : {}),
          });
        }
        if (rotation) await runtimeMutate(`${path}/${rotation.id}`, { value: payloadValue }, "PUT", rotation.version);
        else await runtimeMutate(path, { name: raw.name, purpose, value: payloadValue });
        form.reset();
        mark(false);
      },
      t("操作已生效。请检查下方固定版本。", "Applied. Review pinned versions."),
    );
  }

  function remove(item: Credential, action: "revoke" | "delete") {
    const permanent = action === "delete";
    const warning = permanent
      ? t(
          "彻底删除此凭据及其记录？此操作无法恢复，依赖它的连接将失效。同名重建后仍需重新绑定。",
          "Permanently delete this credential and its record? This cannot be undone. Connections will stop working until you bind a new credential, even if you reuse the name.",
        )
      : t(
          "撤销此凭据？依赖它的连接将失效，凭据名称和撤销记录会保留。",
          "Revoke this credential? Connections using it will stop working. The name and revocation record will be kept.",
        );
    if (!confirm(`${impact(item)}\n${warning}`)) return;
    void applyChange(
      () => runtimeMutate(`${path}/${item.id}${permanent ? "/permanent" : ""}`, undefined, "DELETE", item.version),
      permanent
        ? t("凭据已彻底删除。", "Credential permanently deleted.")
        : t("撤销成功，已保留凭据记录。", "Credential revoked. The record was kept."),
    );
  }

  return (
    <ModuleCard
      tone="amber"
      title={t("领域凭据", "Domain credentials")}
      description={
        !enabled
          ? t(
              "已有凭据记录，但缺少主密钥。请恢复原主密钥以启用凭据库。",
              "Existing credentials found. Restore the original vault key to enable the vault.",
            )
          : t(
              "操作立即生效。轮换后请在 MCP 服务中重新选择凭据，部署端引用需同步更新。",
              "Changes apply immediately. After rotation, reselect the credential in MCP services and update any host references.",
            )
      }
      actions={
        project && enabled ? (
          <Button size="sm" disabled={busy} onClick={() => openModal("create")}>
            <Plus />
            {t("新建凭据", "New credential")}
          </Button>
        ) : undefined
      }
    >
      {notice && <p role="status">{notice}</p>}
      {!enabled && (
        <a href="/settings/?tab=keys" className="block w-fit underline">
          {t("恢复凭据主密钥", "Restore vault key")}
        </a>
      )}
      {!mode && error && (
        <p role="alert" className="text-destructive text-sm">
          {error}
        </p>
      )}
      {loaded && project && enabled && !items.length && (
        <EmptyState icon={KeyRound}>{t("暂无凭据。", "No credentials yet.")}</EmptyState>
      )}
      {project &&
        enabled &&
        items.map((item) => (
          <ModuleRow key={item.id} className="flex flex-wrap items-center gap-2">
            <div className="mr-auto wrap-anywhere">
              <strong>{item.name}</strong> · {item.purpose} · ID {item.id} · v{item.version}
            </div>
            {connections(item).map((s) => (
              <a key={s.id} className="text-xs underline" href={mcpServicesPath}>
                MCP · {s.name} · v{s.bearer_version}
                {s.bearer_version !== item.version &&
                  t(" 版本过期，请在服务中更新", " outdated, update in MCP services")}
              </a>
            ))}
            {item.revoked_at ? (
              <Badge variant="secondary">{t("已撤销", "Revoked")}</Badge>
            ) : (
              <>
                <Button size="sm" variant="outline" disabled={busy} onClick={() => openModal(item)}>
                  {t("轮换", "Rotate")}
                </Button>
                <Button size="sm" variant="outline" disabled={busy} onClick={() => remove(item, "revoke")}>
                  {t("撤销", "Revoke")}
                </Button>
              </>
            )}
            <Button size="sm" variant="destructive" disabled={busy} onClick={() => remove(item, "delete")}>
              {t("彻底删除", "Delete permanently")}
            </Button>
          </ModuleRow>
        ))}
      <Dialog
        open={!!mode}
        onOpenChange={(open) => {
          if (!open) closeModal();
        }}
      >
        <DialogContent className="sm:max-w-lg" aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>
              {rotation ? `${t("轮换凭据", "Rotate credential")} · ${rotation.name}` : t("新建凭据", "New credential")}
            </DialogTitle>
          </DialogHeader>
          {mode && (
            <form
              onChange={() => mark(true)}
              key={`${project}/${rotation?.id ?? "create"}`}
              className="space-y-3 text-sm"
              onSubmit={save}
            >
              {!rotation && (
                <div className="grid gap-3 sm:grid-cols-2">
                  <label htmlFor="credential-name" className="grid gap-1.5">
                    {t("凭据名称", "Credential name")}
                    <Input id="credential-name" name="name" maxLength={120} required autoFocus />
                  </label>
                  <label className="grid gap-1.5">
                    {t("用途", "Purpose")}
                    <select
                      className={selectClass}
                      name="purpose"
                      value={selectedPurpose}
                      onChange={(e) => setSelectedPurpose(e.target.value)}
                    >
                      {purposes.map((p) => (
                        <option key={p}>{p}</option>
                      ))}
                    </select>
                  </label>
                </div>
              )}
              {activePurpose === "kalshi.api_key" ? (
                <div className="space-y-3">
                  <div className="grid gap-3 sm:grid-cols-2">
                    <label htmlFor="kalshi-env" className="grid gap-1.5">
                      {t("环境", "Environment")}
                      <select id="kalshi-env" className={selectClass} name="kalshi_env" defaultValue="demo">
                        <option value="demo">{t("Demo 沙箱（推荐演练）", "Demo sandbox")}</option>
                        <option value="prod">{t("Production 实盘", "Production live")}</option>
                      </select>
                    </label>
                    <label htmlFor="kalshi-api-key-id" className="grid gap-1.5">
                      {t("API Key ID", "API Key ID")}
                      <Input
                        id="kalshi-api-key-id"
                        name="kalshi_api_key_id"
                        autoComplete="off"
                        spellCheck={false}
                        required
                        autoFocus={!!rotation}
                      />
                    </label>
                  </div>
                  <label htmlFor="kalshi-private-key-pem" className="grid gap-1.5">
                    {t("私钥 PEM（Ed25519 / RSA）", "Private key PEM (Ed25519 / RSA)")}
                    <Textarea
                      id="kalshi-private-key-pem"
                      autoComplete="off"
                      spellCheck={false}
                      className="min-h-28 font-mono text-xs [-webkit-text-security:disc]"
                      required
                      name="kalshi_private_key_pem"
                      maxLength={12000}
                      placeholder="-----BEGIN PRIVATE KEY-----&#10;...&#10;-----END PRIVATE KEY-----"
                    />
                  </label>
                  <p className="text-muted-foreground text-xs">
                    {t(
                      "仅在 Go 进程内存瞬时解密用于请求签名，不向 Agent 或沙箱暴露私钥。建议为 Demo 与 Prod 分别创建不同名称的凭据。",
                      "Decrypted briefly in Go memory for request signing only; never exposed to agents or sandboxes. Use separate credential names for Demo and Prod.",
                    )}
                  </p>
                </div>
              ) : activePurpose === "polymarket.relayer_api_key" ? (
                <div className="space-y-3">
                  <label htmlFor="pm-relayer-api-key" className="grid gap-1.5">
                    {t("Relayer API Key", "Relayer API Key")}
                    <Input
                      id="pm-relayer-api-key"
                      name="pm_relayer_api_key"
                      autoComplete="off"
                      spellCheck={false}
                      className="font-mono text-xs [-webkit-text-security:disc]"
                      required
                      autoFocus={!!rotation}
                    />
                  </label>
                  <label htmlFor="pm-relayer-address" className="grid gap-1.5">
                    {t("Owner EOA 地址（可选，默认取当前签名钱包）", "Owner EOA address (optional)")}
                    <Input
                      id="pm-relayer-address"
                      name="pm_relayer_address"
                      autoComplete="off"
                      spellCheck={false}
                      className="font-mono text-xs"
                      placeholder="0x..."
                    />
                  </label>
                  <p className="text-muted-foreground text-xs">
                    {t(
                      "用于 Polymarket Deposit Wallet（POLY_1271 / signature_type=3）免 Gas 部署、授权与提现。可在 Polymarket Settings → API Keys → Relayer API Keys 获取，仅通过 stdin 注入隔离签名容器。",
                      "Used for gasless Polymarket Deposit Wallet (POLY_1271 / signature_type=3) deployment, approvals, and withdrawals. Obtain from Polymarket Settings → API Keys → Relayer API Keys; injected via stdin into the isolated signing container only.",
                    )}
                  </p>
                </div>
              ) : (
                <label htmlFor="credential-value" className="grid gap-1.5">
                  {t("凭据内容（支持多行私钥）", "Secret value (supports multiline keys)")}
                  <Textarea
                    id="credential-value"
                    autoComplete="off"
                    spellCheck={false}
                    className="[-webkit-text-security:disc]"
                    required
                    name="value"
                    maxLength={16384}
                    autoFocus={!!rotation}
                  />
                </label>
              )}
              {error && (
                <p role="alert" className="text-destructive text-sm">
                  {error}
                </p>
              )}
              <DialogFooter>
                <Button type="button" variant="outline" size="sm" disabled={busy} onClick={closeModal}>
                  {t("取消", "Cancel")}
                </Button>
                <Button type="submit" size="sm" disabled={busy}>
                  {rotation ? t("确认轮换", "Confirm rotation") : t("创建凭据", "Create credential")}
                </Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>
    </ModuleCard>
  );
}
