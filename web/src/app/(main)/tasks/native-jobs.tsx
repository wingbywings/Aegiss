"use client";

import { useEffect, useRef, useState } from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { newIdempotencyKey } from "@/lib/idempotency-key";
import { useLocale } from "@/lib/locale";
import { runtimeFetch } from "@/lib/runtime-api";

import { parseRows } from "./price-comparison";

const names: Record<string, string> = {
  "claude-native": "Claude Code",
  "codex-native": "Codex CLI",
  "grok-native": "Grok Build",
};
type Agent = { backend: string; status: string; model?: string };
type Run = {
  intent_id: number;
  revision: number;
  backend: string;
  mode: string;
  state: string;
  reason?: string;
  result?: {
    elapsed_ms: number;
    verified: boolean;
    delivery?: string;
    receipt_id?: number;
    launched: boolean;
    usage: { model?: string; input_tokens: number | null; output_tokens: number | null; estimated_usd: number | null };
  };
};
type History = { agents?: Agent[]; items: Run[] };
const available = (a: Agent) => a.status === "ready" || a.status === "unchecked";

export function NativeJobs({
  id,
  revision,
  active,
  openFiles,
}: {
  id: number;
  revision: number;
  active: boolean;
  openFiles: () => void;
}) {
  const t = useLocale().locale === "zh" ? (zh: string, _en: string) => zh : (_zh: string, en: string) => en;
  const [open, setOpen] = useState(false);
  const [version, refresh] = useState(0);
  const [agents, setAgents] = useState<Agent[]>([]);
  const [items, setItems] = useState<Run[]>([]);
  const [mode, setMode] = useState("draft");
  const [busy, setBusy] = useState(false);
  const [feedback, setFeedback] = useState("");
  const [failed, setFailed] = useState(false);
  const [backend, setBackend] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const retry = useRef<{ key: string; body: string } | null>(null);
  const path = `/api/v1/explorations/${id}/native-jobs`;
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    let timer: number | undefined;
    async function load(status: boolean) {
      try {
        const d = await runtimeFetch<History>(path + (status ? "?status=1" : ""), {
          signal: controller.signal,
          cache: version ? "reload" : "no-store",
        });
        if (controller.signal.aborted) return;
        if (d.agents) setAgents(d.agents);
        setItems(d.items);
        setFailed(false);
        if (d.items.some((r) => r.state === "open" || r.state === "running"))
          timer = window.setTimeout(() => void load(false), 2500);
      } catch {
        if (!controller.signal.aborted) setFailed(true);
      }
    }
    void load(true);
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [open, path, version]);
  const canSubmit = agents.some((a) => a.backend === backend && available(a)) && !failed;
  async function submit(fd: FormData) {
    if (!confirmed || !canSubmit || busy) return;
    const rows = mode === "price" ? parseRows(String(fd.get("prices"))) : null;
    if (mode === "price" && !rows) {
      setFeedback(
        t(
          "请检查每行的唯一 ID 和两列非负整数，最多 24 行。",
          "Use a unique ID and two nonnegative integers per row, up to 24 rows.",
        ),
      );
      return;
    }
    const instruction = String(fd.get("instruction") ?? "").trim();
    const material = String(fd.get("material") ?? "");
    if (
      mode === "draft" &&
      (!instruction || new Blob([instruction]).size > 4096 || new Blob([material]).size > 32768)
    ) {
      setFeedback(
        t("请填写指令，指令限 4 KiB，材料限 32 KiB。", "Enter instructions up to 4 KiB and material up to 32 KiB."),
      );
      return;
    }
    const body = JSON.stringify({
      revision,
      backend,
      mode,
      confirm_external: true,
      ...(mode === "price" ? { currency: String(fd.get("currency")).toUpperCase(), rows } : { instruction, material }),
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
    } catch {
      setFeedback(
        t(
          "派发未确认，请核对记录、登录状态、审批和任务约束。相同输入重试会沿用请求编号。",
          "Dispatch unconfirmed. Check history, login, approvals and constraints. Retry unchanged to reuse the request ID.",
        ),
      );
    } finally {
      setBusy(false);
      setConfirmed(false);
      refresh((v) => v + 1);
    }
  }
  const statuses: Record<string, string> = {
    ready: t("已登录", "Signed in"),
    unchecked: t("无法预检登录", "Login unverified"),
    disabled: t("未启用", "Disabled"),
    unavailable: t("不可用", "Unavailable"),
    login_required: t("需登录", "Sign in required"),
  };
  const states: Record<string, string> = {
    open: t("排队中", "Queued"),
    running: t("执行中", "Running"),
    blocked: t("已阻止", "Blocked"),
    done: t("执行结束", "Finished"),
    paused: t("已暂停", "Paused"),
    exhausted: t("已超限", "Exhausted"),
    stopped: t("已停止", "Stopped"),
  };
  const draft = t("生成草稿", "Draft");
  const price = t("价格核对", "Compare prices");
  return (
    <details
      data-native-jobs=""
      className="border-t pt-3 text-sm"
      onToggle={(e) => {
        setOpen(e.currentTarget.open);
        setConfirmed(false);
      }}
    >
      <summary className="cursor-pointer font-medium">
        {t("外部智能体 · 原生执行", "External agents · Native execution")}
      </summary>
      {open && (
        <div className="mt-3 space-y-3">
          <p className="text-muted-foreground">
            {t(
              "使用服务端 CLI 当前账号及原生模型。提交内容会保存在任务中，并交给所选外部服务，可能消耗账号额度。请勿填写密钥或敏感资料。",
              "Uses the server CLI account and its model. Submitted data is stored with the task and sent to the selected service. Account charges may apply. Omit secrets and sensitive data.",
            )}
          </p>
          <div className="flex flex-wrap items-center gap-3">
            {agents.map((a) => (
              <span key={a.backend}>
                {names[a.backend]} · {statuses[a.status]} {a.model}
              </span>
            ))}
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={busy}
              onClick={() => {
                setConfirmed(false);
                refresh((v) => v + 1);
              }}
            >
              {t("刷新登录与记录", "Refresh logins and runs")}
            </Button>
          </div>
          {failed && <p role="alert">{t("无法读取执行记录", "Could not load runs")}</p>}
          {active && agents.some(available) && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                void submit(new FormData(e.currentTarget));
              }}
            >
              <fieldset disabled={busy} className="space-y-3">
                <div className="flex flex-wrap items-center gap-3">
                  <label>
                    {t("智能体", "Agent")}
                    <select
                      required
                      className="ml-2 h-9 rounded-md border bg-background px-2"
                      name="backend"
                      value={backend}
                      onChange={(e) => {
                        setBackend(e.target.value);
                        setConfirmed(false);
                      }}
                    >
                      <option value="">{t("请选择", "Select agent")}</option>
                      {agents.map((a) => (
                        <option value={a.backend} key={a.backend} disabled={!available(a)}>
                          {names[a.backend]} · {statuses[a.status]}
                        </option>
                      ))}
                    </select>
                  </label>
                  <label>
                    {t("工作类型", "Job type")}
                    <select
                      className="ml-2 h-9 rounded-md border bg-background px-2"
                      name="mode"
                      value={mode}
                      onChange={(e) => {
                        setMode(e.target.value);
                        setConfirmed(false);
                      }}
                    >
                      <option value="draft">{draft}</option>
                      <option value="price">{price}</option>
                    </select>
                  </label>
                </div>
                {mode === "draft" ? (
                  <>
                    <label className="block">
                      {t("工作指令（最多 4 KiB）", "Instructions (4 KiB max)")}
                      <textarea
                        className="mt-1 w-full rounded-md border bg-background p-2"
                        name="instruction"
                        rows={2}
                        required
                        onChange={() => setConfirmed(false)}
                      />
                    </label>
                    <label className="block">
                      {t("补充材料（可选，最多 32 KiB）", "Material (optional, 32 KiB max)")}
                      <textarea
                        name="material"
                        rows={3}
                        className="mt-1 w-full rounded-md border bg-background p-2"
                        onChange={() => setConfirmed(false)}
                      />
                    </label>
                    <p className="text-muted-foreground">
                      {t(
                        "限时 5 分钟。草稿保存为文本文件，内容需人工复核。",
                        "Up to 5 minutes. Review the saved text draft before use.",
                      )}
                    </p>
                  </>
                ) : (
                  <>
                    <label htmlFor="native-currency" className="flex items-center gap-2">
                      {t("币种", "Currency")}
                      <Input
                        id="native-currency"
                        name="currency"
                        defaultValue="USD"
                        className="w-24"
                        required
                        pattern="[a-zA-Z]{3}"
                        onChange={() => setConfirmed(false)}
                      />
                    </label>
                    <label className="block">
                      {t(
                        "每行输入 ID、上期价格、本期价格（最小货币单位）。限时 2 分钟，本机逐行复算。",
                        "Enter ID, previous and current price per row in minor units. Up to 2 minutes. Each row is verified locally.",
                      )}
                      <textarea
                        className="mt-1 w-full rounded-md border bg-background p-2 font-mono"
                        rows={3}
                        name="prices"
                        required
                        placeholder="basic, 990, 1290"
                        onChange={() => setConfirmed(false)}
                      />
                    </label>
                  </>
                )}
                <label className="flex items-center gap-2">
                  <input
                    type="checkbox"
                    required
                    disabled={!canSubmit}
                    checked={confirmed}
                    onChange={(e) => setConfirmed(e.target.checked)}
                  />
                  {t(
                    "同意将以上内容发送给所选智能体，并使用服务端账号额度",
                    "Send this input to the selected agent using the server account quota",
                  )}
                </label>
                <Button type="submit" size="sm" disabled={!confirmed || !canSubmit || busy}>
                  {t("提交原生执行", "Run external agent")}
                </Button>
              </fieldset>
            </form>
          )}
          {feedback && <p role="status">{feedback}</p>}
          {items.map((r) => (
            <div key={r.intent_id} className="space-y-1 border-t pt-2">
              <p>
                #{r.intent_id} · R{r.revision} · {names[r.backend]} · {r.mode === "price" ? price : draft} ·{" "}
                {states[r.state] ?? r.state}
              </p>
              {r.result?.launched && (
                <p className="text-muted-foreground">
                  {r.result.usage.model ?? t("CLI 默认模型", "CLI default")} · {r.result.elapsed_ms} ms ·{" "}
                  {t("输入 / 输出", "In / out")} {r.result.usage.input_tokens ?? "?"} /{" "}
                  {r.result.usage.output_tokens ?? "?"} tokens ·{" "}
                  {r.result.usage.estimated_usd == null
                    ? t("费用未知", "Cost unknown")
                    : t("CLI 估算 $", "CLI estimate $") + r.result.usage.estimated_usd}
                </p>
              )}
              {r.state === "done" && r.result?.delivery && (
                <p>
                  {r.result.verified ? t("本机已复算", "Locally verified") : t("待人工复核", "Needs review")} ·{" "}
                  {t("回执", "Receipt")} #{r.result.receipt_id} ·{" "}
                  <button className="underline wrap-anywhere" type="button" onClick={openFiles}>
                    {r.result.delivery}
                  </button>
                </p>
              )}
              {r.reason && <p className="wrap-anywhere text-muted-foreground">{r.reason}</p>}
            </div>
          ))}
        </div>
      )}
    </details>
  );
}
