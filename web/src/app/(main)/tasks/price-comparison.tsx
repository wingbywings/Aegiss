"use client";

import { useEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { newIdempotencyKey } from "@/lib/idempotency-key";
import { useLocale } from "@/lib/locale";
import { runtimeFetch } from "@/lib/runtime-api";

import { showExternalAgents } from "./m4-ui";

type Run = {
  intent_id: number;
  revision: number;
  state: string;
  backend: string;
  reason?: string;
  result?: {
    model: string;
    elapsed_ms: number;
    verified: boolean;
    usage: { input_tokens: number; output_tokens: number; cache_read_tokens: number; cache_write_tokens: number };
    cost_micros: number | null;
    delivery?: string;
    receipt_id?: number;
  };
};
type History = { items: Run[]; claude_enabled: boolean };

export function parseRows(input: string) {
  const seen = new Set<string>();
  const rows = input
    .trim()
    .split(/\r?\n/)
    .map((line) => {
      const parts = line.trim().split(/[\t,， ]+/);
      const [id, before, after] = parts;
      if (
        parts.length !== 3 ||
        !/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$/.test(id) ||
        seen.has(id) ||
        ![before, after].every((x) => /^\d+$/.test(x) && Number(x) <= 1e12)
      )
        return null;
      seen.add(id);
      return { id, before: Number(before), after: Number(after) };
    });
  return rows.length <= 24 && rows.every(Boolean) ? rows : null;
}

export function PriceComparison({ id, revision, active }: { id: number; revision: number; active: boolean }) {
  const t = useLocale().locale === "zh" ? (zh: string, _en: string) => zh : (_zh: string, en: string) => en;
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [data, setData] = useState<History>();
  const [loadError, setLoadError] = useState(false);
  const [feedback, setFeedback] = useState("");
  const [version, refresh] = useState(0);
  const retry = useRef<{ key: string; body: string } | null>(null);
  const path = `/api/v1/explorations/${id}/price-comparisons`;
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    let timer: number | undefined;
    async function load() {
      try {
        const d = await runtimeFetch<History>(path, {
          signal: controller.signal,
          cache: version > 0 ? "reload" : "no-store",
        });
        if (controller.signal.aborted) return;
        setData(d);
        setLoadError(false);
        if (d.items.some((r) => r.state === "open" || r.state === "running")) timer = window.setTimeout(load, 2500);
      } catch {
        if (!controller.signal.aborted) setLoadError(true);
      }
    }
    void load();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [open, path, version]);
  async function submit(fd: FormData) {
    const rows = parseRows(String(fd.get("prices")));
    if (!rows) {
      setFeedback(
        t(
          "请检查每行的唯一 ID 和两列非负整数，最多 24 行。",
          "Use a unique ID and two nonnegative integers per row, up to 24 rows.",
        ),
      );
      return;
    }
    const body = JSON.stringify({
      revision,
      backend: showExternalAgents ? fd.get("backend") : "native",
      currency: String(fd.get("currency")).toUpperCase(),
      rows,
    });
    if (retry.current?.body !== body) retry.current = { body, key: newIdempotencyKey() };
    setBusy(true);
    try {
      const answer = await runtimeFetch<{ intent_id: number }>(path, {
        method: "POST",
        headers: { "Content-Type": "application/json", "Idempotency-Key": retry.current.key },
        body,
      });
      retry.current = null;
      setFeedback(t("已加入执行队列", "Queued intent") + " #" + answer.intent_id);
      refresh((v) => v + 1);
    } catch {
      setFeedback(
        t(
          "派发未确认。请检查任务状态、审批和约束，再用相同输入重试。",
          "Dispatch unconfirmed. Check the task, approvals and constraints before retrying the same input.",
        ),
      );
    } finally {
      setBusy(false);
    }
  }
  const states: Record<string, string> = {
    open: t("排队中", "Queued"),
    running: t("运行中", "Running"),
    done: t("已完成", "Done"),
    blocked: t("已阻塞", "Blocked"),
    paused: t("已暂停", "Paused"),
    exhausted: t("已超限", "Exhausted"),
    stopped: t("已停止", "Stopped"),
  };
  return (
    <details className="border-t pt-3 text-sm" onToggle={(e) => setOpen(e.currentTarget.open)} data-price-comparison="">
      <summary className="cursor-pointer font-medium">{t("价格核对试点", "Price comparison pilot")}</summary>
      {open && (
        <div className="mt-3 space-y-3">
          <p className="text-muted-foreground">
            {t(
              "仅向当前 Worker 模型发送下方数据。每次最多调用一次，限时 60 秒。系统逐行复算差额，通过后在任务文件中生成报告。",
              "Only the rows below go to the Worker model. One call, up to 60 seconds. Verified reports appear in task files.",
            )}
          </p>
          {active && data && (
            <form
              className="space-y-2"
              onSubmit={(e) => {
                e.preventDefault();
                if (!busy) void submit(new FormData(e.currentTarget));
              }}
            >
              <div className="flex flex-wrap gap-3">
                {showExternalAgents && (
                  <label>
                    {t("执行器", "Executor")}
                    <select name="backend" className="ml-2 h-9 rounded-md border bg-background px-2" disabled={busy}>
                      <option value="native">Aegiss</option>
                      <option value="claude-code" disabled={!data.claude_enabled}>
                        Claude Code · {t("Aegiss 桥接", "Aegiss bridge")}
                        {!data.claude_enabled && t("（未启用）", " (disabled)")}
                      </option>
                    </select>
                  </label>
                )}
                <label className="flex items-center gap-2" htmlFor="price-currency">
                  {t("币种", "Currency")}
                  <Input
                    className="w-24"
                    name="currency"
                    id="price-currency"
                    pattern="[A-Za-z]{3}"
                    required
                    defaultValue="USD"
                    disabled={busy}
                  />
                </label>
              </div>
              <label className="block" htmlFor="price-rows">
                {t(
                  "每行输入产品 ID、上期价格、本期价格。价格使用最小货币单位，如分。",
                  "Enter product ID, previous price, current price per line in minor units, e.g. cents.",
                )}
              </label>
              <textarea
                id="price-rows"
                className="w-full rounded-md border bg-background p-2 font-mono"
                rows={3}
                placeholder={"basic, 990, 1290\npro, 2490, 1990"}
                name="prices"
                required
                disabled={busy}
              />
              <Button type="submit" size="sm" disabled={busy}>
                {t("提交核对", "Compare prices")}
              </Button>
            </form>
          )}
          {feedback && <p role="status">{feedback}</p>}
          {loadError && <p role="alert">{t("无法加载核对记录", "Could not load comparison history")}</p>}
          {data?.items.map((r) => (
            <div className="space-y-1 border-t pt-2" key={r.intent_id}>
              <p>
                #{r.intent_id} · R{r.revision} ·{" "}
                {showExternalAgents && (r.backend === "native" ? "Aegiss · " : "Claude Code · Aegiss · ")}
                {states[r.state] ?? r.state}
              </p>
              {r.result && (
                <p className="text-muted-foreground">
                  {r.result.model} · {r.result.elapsed_ms} ms ·{" "}
                  {Object.values(r.result.usage).reduce((a, b) => a + b, 0)} tokens ·{" "}
                  {r.result.cost_micros == null
                    ? t("费用未知", "Unpriced")
                    : r.result.cost_micros + t(" 微单位", " microunits")}
                </p>
              )}
              {r.state === "done" && r.result?.verified && (
                <p>
                  {t("本机已核验", "Locally verified")} · {r.result.delivery} · {t("回执", "Receipt")} #
                  {r.result.receipt_id}
                </p>
              )}
              {r.reason && <p className="wrap-anywhere text-muted-foreground">{r.reason}</p>}
            </div>
          ))}
          <Button type="button" variant="outline" size="sm" onClick={() => refresh((v) => v + 1)}>
            {t("刷新核对记录", "Refresh history")}
          </Button>
        </div>
      )}
    </details>
  );
}
