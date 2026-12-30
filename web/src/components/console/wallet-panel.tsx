"use client";

import { useCallback, useEffect, useState } from "react";

import { Check, Copy, Plus, ScrollText, Wallet } from "lucide-react";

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
import { Textarea } from "@/components/ui/textarea";
import { useLocale } from "@/lib/locale";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

export type WalletPublicMeta = {
  alias: string;
  note?: string;
  evm_address?: string;
  sol_address?: string;
  created_at?: string;
};

type AuditEvent = {
  event_id: string;
  timestamp: string;
  action: string;
  wallet_alias?: string;
  wallet_address?: string;
  chain?: string;
  params?: Record<string, unknown>;
  status: string;
  tx_hash?: string;
  order_id?: string;
  duration_ms?: number;
  error?: string;
  source?: string;
  shard?: string;
};

type ShardInfo = {
  name: string;
  size: number;
  lines: number;
  updated_at: string;
};

type AuditPage = {
  items: AuditEvent[];
  total: number;
  page: number;
  page_size: number;
  shards: ShardInfo[];
};

export function CopyAddressButton({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[11px] hover:bg-muted"
      title={value}
      onClick={() => {
        void navigator.clipboard?.writeText(value);
        setCopied(true);
        setTimeout(() => setCopied(false), 1500);
      }}
    >
      <span className="text-muted-foreground">{label}:</span>
      <span>{value.length > 18 ? `${value.slice(0, 8)}…${value.slice(-6)}` : value}</span>
      {copied ? <Check className="size-3 text-emerald-500" /> : <Copy className="size-3 opacity-60" />}
    </button>
  );
}

export function WalletActionsBar({ project, onCreated }: { project: string; onCreated: () => void }) {
  const { locale } = useLocale();
  const zh = locale === "zh";
  const [createOpen, setCreateOpen] = useState(false);
  const [auditOpen, setAuditOpen] = useState(false);

  // Create/import wallet modal state
  const [mode, setMode] = useState<"generate" | "import">("generate");
  const [alias, setAlias] = useState("");
  const [note, setNote] = useState("");
  const [evmKey, setEvmKey] = useState("");
  const [solKey, setSolKey] = useState("");
  const [mnemonic, setMnemonic] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [created, setCreated] = useState<WalletPublicMeta | null>(null);

  async function submitWallet(e: React.FormEvent) {
    e.preventDefault();
    if (!alias.trim()) return;
    setBusy(true);
    setError("");
    try {
      const res = await runtimeMutate<{ wallet: WalletPublicMeta }>(`/api/v1/projects/${project}/wallets`, {
        mode,
        alias: alias.trim(),
        note: note.trim(),
        evm_private_key: mode === "import" ? evmKey.trim() : "",
        sol_private_key: mode === "import" ? solKey.trim() : "",
        mnemonic: mode === "import" ? mnemonic.trim() : "",
      });
      setCreated(res.wallet);
      setEvmKey("");
      setSolKey("");
      setMnemonic("");
      onCreated();
      window.dispatchEvent(new Event("aegiss:published"));
    } catch (err) {
      setError(
        err instanceof RuntimeAPIError
          ? `${err.code || err.message}`
          : err instanceof Error
            ? err.message
            : String(err),
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="flex flex-wrap items-center gap-2">
      <Button
        size="sm"
        variant="outline"
        onClick={() => {
          setError("");
          setCreated(null);
          setAlias("");
          setNote("");
          setEvmKey("");
          setSolKey("");
          setMnemonic("");
          setMode("generate");
          setCreateOpen(true);
        }}
      >
        <Plus className="mr-1 size-3.5" />
        <Wallet className="mr-1 size-3.5" />
        {zh ? "新建钱包" : "New wallet"}
      </Button>
      <Button size="sm" variant="outline" onClick={() => setAuditOpen(true)}>
        <ScrollText className="mr-1 size-3.5" />
        {zh ? "钱包操作审计日志" : "Wallet audit log"}
      </Button>

      <Dialog open={createOpen} onOpenChange={(v) => !busy && setCreateOpen(v)}>
        <DialogContent className="sm:max-w-lg" onInteractOutside={(e) => e.preventDefault()}>
          <DialogHeader>
            <DialogTitle>{zh ? "在成果库中创建钱包" : "Create wallet in library"}</DialogTitle>
            <DialogDescription>
              {zh
                ? "钱包以二进制 .bgwkey 信封保存于领域成果库，对本领域任务只读挂载（/library/latest/）。界面与模型对话均不回显私钥。"
                : "Stored as a binary .bgwkey envelope in the domain library and mounted read-only at /library/latest/. Private keys are never displayed in UI or LLM context."}
            </DialogDescription>
          </DialogHeader>
          {created ? (
            <div className="space-y-3 text-xs">
              <p className="font-medium text-emerald-600 dark:text-emerald-400">
                {zh
                  ? `钱包「${created.alias}」已创建并发布到成果库`
                  : `Wallet "${created.alias}" created and published`}
              </p>
              <div className="flex flex-wrap gap-2">
                {created.evm_address && <CopyAddressButton value={created.evm_address} label="EVM" />}
                {created.sol_address && <CopyAddressButton value={created.sol_address} label="SOL" />}
              </div>
              <DialogFooter>
                <Button size="sm" onClick={() => setCreateOpen(false)}>
                  {zh ? "完成" : "Done"}
                </Button>
              </DialogFooter>
            </div>
          ) : (
            <form className="space-y-3 text-xs" onSubmit={(e) => void submitWallet(e)}>
              <div className="flex gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant={mode === "generate" ? "default" : "outline"}
                  onClick={() => setMode("generate")}
                >
                  {zh ? "自动生成新钱包" : "Generate fresh wallet"}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={mode === "import" ? "default" : "outline"}
                  onClick={() => setMode("import")}
                >
                  {zh ? "导入已有私钥/助记词" : "Import existing key/mnemonic"}
                </Button>
              </div>
              <label htmlFor="wallet-alias" className="grid gap-1">
                <span>{zh ? "钱包别名" : "Wallet alias"}</span>
                <Input
                  id="wallet-alias"
                  value={alias}
                  onChange={(e) => setAlias(e.target.value)}
                  placeholder={zh ? "例如：research-wallet-1" : "e.g. research-wallet-1"}
                  required
                />
              </label>
              <label htmlFor="wallet-note" className="grid gap-1">
                <span>{zh ? "备注（可选）" : "Note (optional)"}</span>
                <Input
                  id="wallet-note"
                  value={note}
                  onChange={(e) => setNote(e.target.value)}
                  placeholder={zh ? "例如：少量链上研究资金专用" : "e.g. Small research budget"}
                />
              </label>
              {mode === "import" && (
                <>
                  <label htmlFor="wallet-evm-key" className="grid gap-1">
                    <span>{zh ? "EVM 私钥（0x + 64 位十六进制，可选）" : "EVM private key (optional)"}</span>
                    <Input
                      id="wallet-evm-key"
                      type="password"
                      autoComplete="off"
                      value={evmKey}
                      onChange={(e) => setEvmKey(e.target.value)}
                      placeholder="0x..."
                    />
                  </label>
                  <label htmlFor="wallet-sol-key" className="grid gap-1">
                    <span>{zh ? "Solana 私钥（Base58，可选）" : "Solana private key (Base58, optional)"}</span>
                    <Input
                      id="wallet-sol-key"
                      type="password"
                      autoComplete="off"
                      value={solKey}
                      onChange={(e) => setSolKey(e.target.value)}
                    />
                  </label>
                  <label htmlFor="wallet-mnemonic" className="grid gap-1">
                    <span>{zh ? "助记词（可选）" : "Mnemonic (optional)"}</span>
                    <Textarea
                      id="wallet-mnemonic"
                      rows={2}
                      value={mnemonic}
                      onChange={(e) => setMnemonic(e.target.value)}
                      placeholder={zh ? "12/24 个英文单词" : "12 or 24 words"}
                    />
                  </label>
                </>
              )}
              {error && (
                <p role="alert" className="rounded bg-destructive/10 px-2 py-1.5 text-destructive">
                  {error}
                </p>
              )}
              <DialogFooter>
                <Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => setCreateOpen(false)}>
                  {zh ? "取消" : "Cancel"}
                </Button>
                <Button type="submit" size="sm" disabled={busy || !alias.trim()}>
                  {busy ? (zh ? "创建中…" : "Creating…") : zh ? "确认创建" : "Create"}
                </Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>

      <WalletAuditDialog project={project} open={auditOpen} onOpenChange={setAuditOpen} />
    </div>
  );
}

export function WalletAuditDialog({
  project,
  open,
  onOpenChange,
}: {
  project: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { locale } = useLocale();
  const zh = locale === "zh";
  const [data, setData] = useState<AuditPage | null>(null);
  const [shard, setShard] = useState("");
  const [action, setAction] = useState("");
  const [chain, setChain] = useState("");
  const [status, setStatus] = useState("");
  const [page, setPage] = useState(1);
  const [loading, setLoading] = useState(false);

  const load = useCallback(async () => {
    if (!open) return;
    setLoading(true);
    try {
      const qs = new URLSearchParams({ page: String(page), page_size: "20" });
      if (shard) qs.set("shard", shard);
      if (action) qs.set("action", action);
      if (chain) qs.set("chain", chain);
      if (status) qs.set("status", status);
      const res = await runtimeFetch<AuditPage>(`/api/v1/projects/${project}/wallet-audit?${qs.toString()}`, {
        cache: "no-store",
      });
      setData(res);
    } catch {
      setData({ items: [], total: 0, page: 1, page_size: 20, shards: [] });
    } finally {
      setLoading(false);
    }
  }, [open, project, page, shard, action, chain, status]);

  useEffect(() => {
    void load();
  }, [load]);

  const totalPages = data ? Math.max(1, Math.ceil(data.total / data.page_size)) : 1;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-4xl">
        <DialogHeader>
          <DialogTitle>{zh ? "钱包操作审计日志（分片存储）" : "Wallet Audit Log (Sharded)"}</DialogTitle>
          <DialogDescription>
            {zh
              ? "集中汇总领域内所有任务与会话的钱包操作记录（自动脱敏，不含私钥/助记词）。每分片上限 2 MiB 自动切分。"
              : "Aggregated redacted wallet operations across all tasks and sessions in this domain. Rolls over at 2 MiB per JSONL shard."}
          </DialogDescription>
        </DialogHeader>
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <select
            className="h-8 rounded border bg-background px-2"
            value={shard}
            onChange={(e) => {
              setShard(e.target.value);
              setPage(1);
            }}
          >
            <option value="">{zh ? "全部分片" : "All shards"}</option>
            {data?.shards.map((s) => (
              <option key={s.name} value={s.name}>
                {s.name} ({s.lines})
              </option>
            ))}
          </select>
          <select
            className="h-8 rounded border bg-background px-2"
            value={action}
            onChange={(e) => {
              setAction(e.target.value);
              setPage(1);
            }}
          >
            <option value="">{zh ? "全部操作" : "All actions"}</option>
            <option value="init">init</option>
            <option value="web_generate">web_generate</option>
            <option value="web_import">web_import</option>
            <option value="balance">balance</option>
            <option value="security">security</option>
            <option value="quote">quote</option>
            <option value="quote_transfer">quote_transfer</option>
            <option value="quote_swap">quote_swap</option>
            <option value="quote_bridge">quote_bridge</option>
            <option value="swap">swap</option>
            <option value="bridge">bridge</option>
            <option value="transfer">transfer</option>
            <option value="contract_call">contract_call</option>
            <option value="send_tx">send_tx</option>
            <option value="sign_message">sign_message</option>
            <option value="tx_status">tx_status</option>
            <option value="order-status">order-status</option>
            <option value="pm_list_wallets">pm_list_wallets</option>
            <option value="pm_wallet_status">pm_wallet_status</option>
            <option value="pm_approvals_status">pm_approvals_status</option>
            <option value="pm_get_my_positions">pm_get_my_positions</option>
            <option value="pm_list_open_orders">pm_list_open_orders</option>
            <option value="pm_list_trades">pm_list_trades</option>
            <option value="pm_preview_order">pm_preview_order</option>
            <option value="pm_setup_approvals">pm_setup_approvals</option>
            <option value="pm_fund_deposit_wallet">pm_fund_deposit_wallet</option>
            <option value="pm_withdraw_deposit_wallet">pm_withdraw_deposit_wallet</option>
            <option value="pm_wrap_pusd">pm_wrap_pusd</option>
            <option value="pm_unwrap_pusd">pm_unwrap_pusd</option>
            <option value="pm_place_limit_order">pm_place_limit_order</option>
            <option value="pm_place_market_order">pm_place_market_order</option>
            <option value="pm_cancel_order">pm_cancel_order</option>
            <option value="pm_cancel_all_orders">pm_cancel_all_orders</option>
            <option value="pm_split">pm_split</option>
            <option value="pm_merge">pm_merge</option>
            <option value="pm_redeem">pm_redeem</option>
            <option value="kalshi_list_accounts">kalshi_list_accounts</option>
            <option value="kalshi_get_balance">kalshi_get_balance</option>
            <option value="kalshi_get_positions">kalshi_get_positions</option>
            <option value="kalshi_list_orders">kalshi_list_orders</option>
            <option value="kalshi_get_order">kalshi_get_order</option>
            <option value="kalshi_list_fills">kalshi_list_fills</option>
            <option value="kalshi_list_settlements">kalshi_list_settlements</option>
            <option value="kalshi_preview_order">kalshi_preview_order</option>
            <option value="kalshi_place_order">kalshi_place_order</option>
            <option value="kalshi_batch_place_orders">kalshi_batch_place_orders</option>
            <option value="kalshi_amend_order">kalshi_amend_order</option>
            <option value="kalshi_decrease_order">kalshi_decrease_order</option>
            <option value="kalshi_cancel_order">kalshi_cancel_order</option>
            <option value="kalshi_batch_cancel_orders">kalshi_batch_cancel_orders</option>
            <option value="kalshi_cancel_all_orders">kalshi_cancel_all_orders</option>
            <option value="kalshi_transfer_shard">kalshi_transfer_shard</option>
          </select>
          <Input
            className="h-8 w-28"
            placeholder={zh ? "链 (base/sol)" : "Chain"}
            value={chain}
            onChange={(e) => {
              setChain(e.target.value);
              setPage(1);
            }}
          />
          <select
            className="h-8 rounded border bg-background px-2"
            value={status}
            onChange={(e) => {
              setStatus(e.target.value);
              setPage(1);
            }}
          >
            <option value="">{zh ? "全部状态" : "All status"}</option>
            <option value="ok">ok</option>
            <option value="error">error</option>
          </select>
          <Button size="sm" variant="outline" onClick={() => void load()} disabled={loading}>
            {zh ? "刷新" : "Refresh"}
          </Button>
        </div>

        <div className="overflow-x-auto rounded border text-xs">
          <table className="w-full text-left">
            <thead className="bg-muted/50 text-muted-foreground">
              <tr>
                <th className="p-2">{zh ? "时间" : "Time"}</th>
                <th className="p-2">{zh ? "操作" : "Action"}</th>
                <th className="p-2">{zh ? "钱包" : "Wallet"}</th>
                <th className="p-2">{zh ? "链" : "Chain"}</th>
                <th className="p-2">{zh ? "状态" : "Status"}</th>
                <th className="p-2">{zh ? "交易哈希 / 详情" : "Tx / Detail"}</th>
              </tr>
            </thead>
            <tbody className="divide-y">
              {loading && (
                <tr>
                  <td colSpan={6} className="p-4 text-center text-muted-foreground">
                    {zh ? "加载中…" : "Loading…"}
                  </td>
                </tr>
              )}
              {!loading && (!data || data.items.length === 0) && (
                <tr>
                  <td colSpan={6} className="p-4 text-center text-muted-foreground">
                    {zh ? "暂无钱包操作审计记录" : "No wallet audit records yet"}
                  </td>
                </tr>
              )}
              {!loading &&
                data?.items.map((ev) => (
                  <tr key={ev.event_id || ev.timestamp + ev.action} className="align-top">
                    <td className="whitespace-nowrap p-2 font-mono text-[11px]">{ev.timestamp}</td>
                    <td className="p-2 font-medium">{ev.action}</td>
                    <td className="p-2 font-mono text-[11px]">
                      {ev.wallet_alias || "-"}
                      {ev.wallet_address ? ` (${ev.wallet_address.slice(0, 8)}…)` : ""}
                    </td>
                    <td className="p-2">{ev.chain || "-"}</td>
                    <td className="p-2">
                      <Badge variant={ev.status === "ok" ? "secondary" : "destructive"}>{ev.status}</Badge>
                    </td>
                    <td className="max-w-xs break-all p-2 font-mono text-[11px]">
                      {ev.tx_hash && <div>tx: {ev.tx_hash}</div>}
                      {ev.order_id && <div>order: {ev.order_id}</div>}
                      {ev.error && <div className="text-destructive">{ev.error}</div>}
                      {!ev.tx_hash && !ev.order_id && !ev.error && ev.source && (
                        <span className="text-muted-foreground">{ev.source}</span>
                      )}
                    </td>
                  </tr>
                ))}
            </tbody>
          </table>
        </div>

        <div className="flex items-center justify-between text-muted-foreground text-xs">
          <span>
            {zh
              ? `共 ${data?.total ?? 0} 条 · ${data?.shards.length ?? 0} 个分片 · 第 ${page}/${totalPages} 页`
              : `${data?.total ?? 0} records · ${data?.shards.length ?? 0} shards · Page ${page}/${totalPages}`}
          </span>
          <div className="flex gap-2">
            <Button size="sm" variant="outline" disabled={page <= 1} onClick={() => setPage((p) => p - 1)}>
              {zh ? "上一页" : "Prev"}
            </Button>
            <Button size="sm" variant="outline" disabled={page >= totalPages} onClick={() => setPage((p) => p + 1)}>
              {zh ? "下一页" : "Next"}
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
