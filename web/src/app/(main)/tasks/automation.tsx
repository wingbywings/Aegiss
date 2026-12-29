"use client";

import { type FormEvent, useEffect, useRef, useState } from "react";

import Link from "next/link";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { newIdempotencyKey } from "@/lib/idempotency-key";
import { useLocale } from "@/lib/locale";
import { type Cadence, cadenceLabel, type Interval } from "@/lib/research-brief";
import { type Acceptance, RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";
import { decimalAmount, toMicros } from "@/lib/usdt";

import { CadenceFields } from "../research/cadence";
import { ExtensionPicker } from "../settings/domain-extensions";
import { AcceptanceFields, acceptanceFrom } from "./acceptance";
import type { Execution } from "./execution-history";

type Limits = { calls: number; tokens: number; micros: number; minutes: number; workers: number; concurrent: number };
type Kind = "manual" | "schedule" | "event";
type Config = {
  kind: Kind;
  extension_id?: number;
  topic?: string;
  min_seconds?: number;
  interval?: Interval;
  schedule?: { timezone: string; at?: string; weekdays?: number[]; window_minutes: number; misfire: "latest" };
  limits: Limits;
  carryover: boolean;
  turbo_mode?: boolean;
  acceptance?: Acceptance;
};
type Trigger = { id: number; revision: number; enabled: boolean; next_at?: string; config: Config };
type Fire = {
  id: number;
  trigger_id: number;
  exploration_id?: number;
  created_at: string;
  state: string;
  reason: string;
  calls: number;
  tokens: number;
};
type Automation = { triggers: Trigger[]; fires: Fire[] };

function cadenceOf(config?: Config): Cadence {
  return config?.interval ?? { weekday: config?.schedule?.weekdays?.[0] ?? 1, at: config?.schedule?.at ?? "09:00" };
}

function TriggerEditor({
  project,
  kind,
  existing,
  initial,
  restrictedWrites,
  rootTurboMode,
  busy,
  save,
  cancel,
}: {
  project: string;
  kind: Kind;
  existing?: Trigger;
  initial?: Acceptance;
  restrictedWrites?: boolean;
  rootTurboMode?: boolean;
  busy: boolean;
  save: (config: Config) => void;
  cancel: () => void;
}) {
  const zh = useLocale().locale === "zh";
  const t = (cn: string, en: string) => (zh ? cn : en);
  const config = existing?.config;
  const timezone = existing ? existing.config.schedule?.timezone : Intl.DateTimeFormat().resolvedOptions().timeZone;
  const [cadence, setCadence] = useState<Cadence>(cadenceOf(config));
  const scheduled = kind === "schedule";
  const eventMode = kind === "event";
  const [limitError, setLimitError] = useState("");
  const defaultTurbo = !restrictedWrites && (existing ? !!existing.config.turbo_mode : !!rootTurboMode);
  function submit(ev: FormEvent<HTMLFormElement>) {
    ev.preventDefault();
    const fd = new FormData(ev.currentTarget);
    let budget: number;
    try {
      budget = toMicros(String(fd.get("micros")));
    } catch {
      setLimitError(t("请填写 USDT 金额，最多 6 位小数。", "Enter a USDT amount with up to six decimals."));
      return;
    }
    const num = (key: string) => Number(fd.get(key));
    const calls = num("calls");
    const tokens = num("tokens");
    if (calls !== 0 && (calls < 2 || calls > 10000)) {
      setLimitError(t("调用次数需为 0（不限）或 2–10000。", "Calls must be 0 (unlimited) or 2–10000."));
      return;
    }
    if (tokens !== 0 && (tokens < 4096 || tokens > 1000000000)) {
      setLimitError(t("Tokens 需为 0（不限）或 4096–1000000000。", "Tokens must be 0 (unlimited) or 4096–1000000000."));
      return;
    }
    setLimitError("");
    const picker = ev.currentTarget.elements.namedItem("extension_id");
    const topic = picker instanceof HTMLSelectElement ? picker.selectedOptions[0]?.dataset.topic : undefined;
    save({
      kind,
      extension_id: eventMode ? num("extension_id") : undefined,
      topic: eventMode ? topic : undefined,
      min_seconds: eventMode ? num("min_seconds") : undefined,
      interval: scheduled && "unit" in cadence ? cadence : undefined,
      schedule: scheduled
        ? {
            timezone: String(fd.get("timezone")).trim(),
            at: "weekday" in cadence ? cadence.at : "",
            weekdays: "weekday" in cadence ? [cadence.weekday] : [],
            window_minutes: 60,
            misfire: "latest",
          }
        : undefined,
      limits: {
        calls: num("calls"),
        tokens: num("tokens"),
        micros: budget,
        minutes: num("minutes"),
        workers: num("workers"),
        concurrent: num("concurrent"),
      },
      carryover: fd.has("carryover"),
      turbo_mode: !restrictedWrites && fd.has("turbo_mode"),
      acceptance: acceptanceFrom(fd),
    });
  }
  return (
    <form className="space-y-3 rounded-lg border p-3" onSubmit={submit}>
      <fieldset className="space-y-3" disabled={busy}>
        <legend className="mb-2 font-medium">
          {kind === "manual" && t("手动重复执行", "Manual rerun")}
          {scheduled && t("定时执行", "Scheduled execution")}
          {eventMode && t("事件触发", "Event trigger")}
        </legend>
        {eventMode && (
          <>
            <ExtensionPicker project={project} initial={existing?.config.extension_id} />
            <Link
              className="inline-block text-primary text-xs underline"
              target="_blank"
              rel="noopener noreferrer"
              href={`/settings/?tab=domains&project=${project}`}
            >
              {t("管理领域扩展", "Manage domain extensions")}
            </Link>
            <label htmlFor="event-interval" className="grid gap-1">
              {t("最短触发间隔（秒）", "Minimum interval (seconds)")}
              <Input
                type="number"
                id="event-interval"
                name="min_seconds"
                min={1}
                max={86400}
                step={1}
                required
                defaultValue={existing?.config.min_seconds ?? 60}
              />
            </label>
            <p className="text-muted-foreground text-xs">
              {t(
                "保存后默认暂停，启用后接收所选主题。事件到达后由 Agent 自动调研、运行代码，并按任务权限与下方 Turbo 设置执行（可包含交易）。",
                "New event triggers start paused. Incoming events launch the Agent to research, run code, and act (including trading) within task permissions and the Turbo setting below.",
              )}
            </p>
          </>
        )}
        {scheduled && (
          <>
            <CadenceFields
              value={cadence}
              onChange={(next) => {
                if (next) setCadence(next);
              }}
            />
            <label htmlFor="rerun-timezone" className="grid gap-1">
              {t("时区", "Time zone")}
              <Input required name="timezone" id="rerun-timezone" defaultValue={timezone} />
            </label>
            <p className="text-muted-foreground text-xs">
              {t(
                "错过执行时，在 60 分钟内补跑最近一次。新计划保存后默认暂停。",
                "Missed slots run once within a 60-minute window. New schedules start paused.",
              )}
            </p>
          </>
        )}
        <div className="grid grid-cols-2 gap-3">
          {(
            [
              ["calls", t("调用次数", "Calls"), 80, 0, 10000],
              ["tokens", "Tokens", 500000, 0, 1000000000],
              ["micros", t("金额（USDT）", "Cost (USDT)"), 0, 0, 1000000000000],
              ["minutes", t("运行分钟数", "Minutes"), 60, 0, 10080],
              ["workers", t("执行器数量", "Workers"), 2, 1, 16],
              ["concurrent", t("领域并发", "Domain concurrency"), 1, 1, 32],
            ] as const
          ).map(([key, label, value, min, max]) => (
            <label key={key} htmlFor={`rerun-${key}`} className="grid gap-1">
              {label}
              <Input
                name={key}
                id={`rerun-${key}`}
                required
                type="number"
                inputMode={key === "micros" ? "decimal" : undefined}
                placeholder={key === "micros" ? "0.00" : undefined}
                min={min}
                max={key === "micros" ? max / 1000000 : max}
                step={key === "micros" ? 0.000001 : 1}
                defaultValue={
                  key === "micros"
                    ? decimalAmount(existing?.config.limits.micros ?? 0)
                    : existing
                      ? existing.config.limits[key]
                      : value
                }
              />
            </label>
          ))}
        </div>
        <p className="text-muted-foreground text-xs">
          {t(
            "调用、Token、金额与时长填 0 表示不限（非零下限：调用 ≥ 2，Token ≥ 4096）。",
            "Zero disables the call, token, cost or runtime cap (non-zero minimums: calls ≥ 2, tokens ≥ 4096).",
          )}
        </p>
        {limitError && (
          <p role="alert" className="text-destructive text-xs">
            {limitError}
          </p>
        )}
        <label className="flex items-start gap-2">
          <input
            type="checkbox"
            name="carryover"
            className="mt-1"
            defaultChecked={existing ? existing.config.carryover : false}
          />
          {t("沿用上一次执行摘要", "Carry over the previous execution summary")}
        </label>
        <label className="flex items-start gap-2">
          <input
            type="checkbox"
            name="turbo_mode"
            className="mt-1"
            disabled={busy || restrictedWrites}
            defaultChecked={defaultTurbo}
          />
          <span>
            {t(
              "启用 Turbo 模式（在已授权工具与技能前提下，允许 Agent 自主执行交易与链上写操作）",
              "Enable Turbo mode (allow the Agent to execute authorized trades and on-chain writes autonomously)",
            )}
          </span>
        </label>
        {restrictedWrites && (
          <p className="text-muted-foreground text-xs">
            {t(
              "当前根任务已勾选「限制写入」，与 Turbo 模式互斥；如需交易，请使用未限制写入的任务。",
              "The root task has restricted writes enabled, which conflicts with Turbo mode. Use a task without restricted writes to allow trading.",
            )}
          </p>
        )}
        <p className="text-muted-foreground text-xs">
          {t(
            "原任务验收要求始终生效，可在此增加条件。",
            "The original acceptance checks remain required. Add extra checks here.",
          )}
        </p>
        <AcceptanceFields initial={existing ? existing.config.acceptance : initial} />
        <div className="flex justify-end gap-2">
          <Button size="sm" variant="outline" type="button" onClick={cancel}>
            {t("取消", "Cancel")}
          </Button>
          <Button size="sm" type="submit">
            {t("保存配置", "Save configuration")}
          </Button>
        </div>
      </fieldset>
    </form>
  );
}

export function TaskAutomation({
  base,
  project,
  checks,
  restrictedWrites,
  rootTurboMode,
  onChanged,
}: {
  base: string;
  project: string;
  checks?: Acceptance;
  restrictedWrites?: boolean;
  rootTurboMode?: boolean;
  onChanged: () => void;
}) {
  const { locale } = useLocale();
  const zh = locale === "zh";
  const t = (cn: string, en: string) => (zh ? cn : en);
  const [data, setData] = useState<Automation>();
  const [error, setError] = useState("");
  const [info, setInfo] = useState("");
  const [edit, setEdit] = useState<Kind>();
  const [busy, setBusy] = useState(false);
  const [confirm, setConfirm] = useState<number>();
  const retry = useRef(new Map<string, string>());
  const [reload, setReload] = useState(0);
  // biome-ignore lint/correctness/useExhaustiveDependencies: refresh after a trigger mutation
  useEffect(() => {
    const ctrl = new AbortController();
    runtimeFetch<Automation>(`${base}/automation`, { signal: ctrl.signal, cache: "no-store" })
      .then((value) => {
        if (!ctrl.signal.aborted) setData(value);
      })
      .catch((err) => {
        if (!ctrl.signal.aborted) setError(String(err));
      });
    return () => ctrl.abort();
  }, [base, reload]);
  const existing = data?.triggers.find((item) => item.config.kind === edit);
  async function update(path: string, body: unknown, retryToken?: string) {
    if (busy) return;
    setBusy(true);
    setError("");
    setInfo("");
    try {
      const response = await runtimeMutate<Fire | Trigger>(`${base}/triggers${path}`, body);
      if (response && "state" in response) setInfo([response.state, response.reason].filter(Boolean).join(" · "));
      else setInfo(t("配置已更新", "Configuration saved"));
      if (retryToken) retry.current.delete(retryToken);
      setData(undefined);
      setEdit(undefined);
      setConfirm(undefined);
      setReload((n) => n + 1);
      onChanged();
    } catch (err) {
      if (err instanceof RuntimeAPIError && err.status === 409) {
        setEdit(undefined);
        setConfirm(undefined);
        setError(
          t(
            "配置或执行状态已变化，请核对后重试。",
            "The trigger or execution changed. Review the latest state before retrying.",
          ),
        );
        setReload((n) => n + 1);
      } else setError(String(err));
    } finally {
      setBusy(false);
    }
  }
  function control(plan: Trigger, action: "test" | "pause" | "resume") {
    const path = `/${plan.id}/${action}`;
    const payload: { revision: number; key?: string } = { revision: plan.revision };
    const token = action === "test" ? `${path}@${plan.revision}` : undefined;
    if (token) {
      let key = retry.current.get(token);
      if (!key) {
        key = newIdempotencyKey();
        retry.current.set(token, key);
      }
      payload.key = key;
    }
    void update(path, payload, token);
  }
  const kinds = {
    manual: t("手动重复", "Manual rerun"),
    schedule: t("定时执行", "Schedule"),
    event: t("事件触发", "Event"),
  };
  const fires = data?.fires ?? [];
  const planNames = new Map(data?.triggers?.map((plan) => [plan.id, kinds[plan.config.kind]]));

  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="mr-auto font-semibold">{t("重复执行", "Repeat task")}</h3>
        {(["manual", "schedule", "event"] as const).map((kind) => (
          <Button
            key={kind}
            size="sm"
            variant={edit === kind ? "default" : "outline"}
            disabled={busy || !data}
            onClick={() => {
              setEdit(kind);
              setConfirm(undefined);
              setError("");
              setInfo("");
            }}
          >
            {kinds[kind]}
          </Button>
        ))}
      </div>
      {!data && error && (
        <Button
          size="sm"
          variant="outline"
          onClick={() => {
            setError("");
            setReload((n) => n + 1);
          }}
        >
          {t("重试", "Retry")}
        </Button>
      )}
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
      {info && (
        <p role="status" className="text-muted-foreground">
          {info}
        </p>
      )}
      {edit && (
        <TriggerEditor
          key={edit + existing?.revision}
          project={project}
          kind={edit}
          existing={existing}
          initial={checks}
          restrictedWrites={restrictedWrites}
          rootTurboMode={rootTurboMode}
          busy={busy}
          cancel={() => setEdit(undefined)}
          save={(config) => update("", { ...config, revision: existing?.revision })}
        />
      )}
      {data?.triggers.map((plan) => (
        <div key={plan.id} className="space-y-2 rounded-lg border p-3">
          <div className="flex flex-wrap items-center gap-2">
            <strong>{kinds[plan.config.kind]}</strong>
            <Badge variant={plan.enabled ? "default" : "secondary"}>
              {plan.enabled ? t("已启用", "Enabled") : t("已暂停", "Paused")}
            </Badge>
            {plan.config.turbo_mode && <Badge variant="destructive">Turbo</Badge>}
            <span className="text-muted-foreground text-xs">r{plan.revision}</span>
            {plan.config.kind === "schedule" && (
              <p className="w-full">
                {cadenceLabel(cadenceOf(plan.config), zh)} · {plan.config.schedule?.timezone}
              </p>
            )}
            {plan.config.kind === "event" && (
              <p className="w-full break-all font-mono text-xs">
                #{plan.config.extension_id} · {plan.config.topic} · {plan.config.min_seconds}s
              </p>
            )}
            {plan.enabled && plan.next_at && (
              <p className="w-full text-xs">
                {t("下次执行", "Next run")} · {new Date(plan.next_at).toLocaleString(locale)}
              </p>
            )}
          </div>
          <div className="flex flex-wrap gap-2">
            <Button
              size="sm"
              variant="outline"
              disabled={busy || !!edit}
              onClick={() => control(plan, plan.enabled ? "pause" : "resume")}
            >
              {plan.enabled ? t("暂停", "Pause") : t("启用", "Enable")}
            </Button>
            {plan.config.kind !== "event" && (
              <Button size="sm" variant="outline" disabled={busy || !!edit} onClick={() => setConfirm(plan.id)}>
                {t("试跑", "Test run")}
              </Button>
            )}
          </div>
          {plan.config.kind !== "event" && confirm === plan.id && (
            <div className="space-y-2 border-t pt-2">
              <p>
                {t(
                  "试跑会创建一次真实执行，消耗模型额度。",
                  "A test run starts a real execution and consumes model quota.",
                )}
              </p>
              <div className="flex gap-2">
                <Button size="sm" disabled={busy} onClick={() => control(plan, "test")}>
                  {t("确认试跑", "Start test run")}
                </Button>
                <Button size="sm" variant="outline" disabled={busy} onClick={() => setConfirm(undefined)}>
                  {t("取消", "Cancel")}
                </Button>
              </div>
            </div>
          )}
        </div>
      ))}
      {!!fires.length && (
        <details>
          <summary className="cursor-pointer font-medium">
            {t("触发记录", "Trigger activity")} · {fires.length}
          </summary>
          <ol className="mt-2 divide-y">
            {fires.map((fire) => (
              <li className="space-y-1 py-2 text-xs" key={fire.id}>
                <div className="flex flex-wrap gap-2">
                  <strong>
                    {planNames.get(fire.trigger_id)} · {fire.state}
                  </strong>
                  <span>{new Date(fire.created_at).toLocaleString(locale)}</span>
                  {fire.exploration_id && (
                    <Link className="underline" href={`/tasks/?project=${project}&id=${fire.exploration_id}`}>
                      #{fire.exploration_id}
                    </Link>
                  )}
                </div>
                <p className="break-words text-muted-foreground">
                  {fire.reason} · {fire.calls} {t("次调用", "calls")} · {fire.tokens} tokens
                </p>
              </li>
            ))}
          </ol>
        </details>
      )}
    </section>
  );
}

export function ExecutionDiff({ base, runs }: { base: string; runs: Execution[] }) {
  const { locale } = useLocale();
  const t = (cn: string, en: string) => (locale === "zh" ? cn : en);
  const [from, setFrom] = useState("");
  const [to, setTo] = useState("");
  const [diff, setDiff] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const candidates = runs.filter((run) => !!run.exploration_id);
  if (candidates.length < 2) return null;
  const a = from || String(candidates[1].exploration_id);
  const b = to || String(candidates[0].exploration_id);
  async function load() {
    setError("");
    setBusy(true);
    try {
      const result = await runtimeFetch<{ diff: string }>(`${base}/diff?from=${a}&to=${b}`, { cache: "no-store" });
      setDiff(result.diff);
    } catch (err) {
      setError(String(err));
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="space-y-2 border-t pt-3">
      <h3 className="font-semibold">{t("比较两次执行", "Compare executions")}</h3>
      <div className="flex flex-wrap items-end gap-2">
        {(
          [
            ["from", t("起点", "From"), a, setFrom],
            ["to", t("终点", "To"), b, setTo],
          ] as const
        ).map(([key, title, value, change]) => (
          <label key={key} className="grid min-w-32 flex-1 gap-1 text-xs">
            {title}
            <select
              value={value}
              disabled={busy}
              className="h-8 rounded-md border bg-background px-2"
              onChange={(ev) => {
                change(ev.target.value);
                setDiff(undefined);
                setError("");
              }}
            >
              {candidates.map((run) => (
                <option key={run.key} value={run.exploration_id}>
                  #{run.exploration_id} · {new Date(run.started_at).toLocaleString(locale)}
                </option>
              ))}
            </select>
          </label>
        ))}
        <Button size="sm" disabled={busy || a === b} onClick={load}>
          {t("查看差异", "Show diff")}
        </Button>
      </div>
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
      {diff !== undefined && (
        <pre className="max-h-72 overflow-auto rounded-md bg-muted p-3 text-xs">
          {diff || t("两次执行无差异", "No differences")}
        </pre>
      )}
    </section>
  );
}
