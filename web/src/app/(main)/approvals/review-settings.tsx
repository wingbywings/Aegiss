"use client";
import { useEffect, useState } from "react";

import { ChevronRight } from "lucide-react";

import { ModuleCard } from "@/components/console/detail-layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { useLocale } from "@/lib/locale";
import {
  type ApprovalReview,
  type ApprovalSettings,
  approvalSettings,
  getModelCatalog,
  type JevInstance,
  type LLMProfile,
  saveApprovalSettings,
} from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";

import { selectClass } from "../settings/credential-panel";
import { JevInstances } from "./jev-instances";
import { JevSimulationPanel } from "./jev-simulation";
import { JudgeStats } from "./judge-stats";

type Judge = ApprovalReview["judge"];
const compatible = "Bash,WebFetch,web_search,shell_open,shell_send,Write,Edit,MultiEdit";
export function ReviewSettings() {
  const { locale } = useLocale();
  const t = (cn: string, en: string) => (locale === "zh" ? cn : en);
  const [data, setData] = useState<ApprovalSettings>();
  const [draft, setDraft] = useState<ApprovalReview>();
  const [instances, setInstances] = useState<JevInstance[]>([]);
  const [models, setModels] = useState<LLMProfile[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    let active = true;
    void approvalSettings()
      .then((s) => {
        if (active) {
          setData(s);
          setDraft(s.config);
        }
      })
      .catch((e) => {
        if (active) setError(String(e));
      });
    void getModelCatalog()
      .then((m) => {
        if (active) setModels(m.items.filter((x) => !x.disabled));
      })
      .catch((e) => {
        if (active) setError(String(e));
      });
    return () => {
      active = false;
    };
  }, []);
  useDraftGuard(!!draft && JSON.stringify(data?.config) !== JSON.stringify(draft));
  if (!draft || !data) return <p>{error || t("加载中…", "Loading…")}</p>;
  const config = draft;
  const j = config.judge;
  function change(p: Partial<Judge>) {
    setSaved(false);
    setDraft({ ...config, judge: { ...j, ...p } });
  }
  function num(
    k: "timeout_seconds" | "retry_count" | "retry_interval_ms" | "ask_timeout_seconds" | "confidence_threshold",
    label: string,
    min: number,
    max: number,
  ) {
    return (
      <label htmlFor={k} className="grid gap-1.5">
        {label}
        <Input
          id={k}
          type="number"
          min={min}
          max={max}
          required
          step={k === "confidence_threshold" ? 0.01 : 1}
          value={j[k]}
          onChange={(e) => change({ [k]: Number(e.target.value) })}
        />
      </label>
    );
  }
  function choice(
    k: "fail_action" | "ask_timeout_action" | "incomplete_script_action",
    label: string,
    items: string[],
  ) {
    return (
      <label className="grid gap-1.5">
        {label}
        <select className={selectClass} value={j[k]} onChange={(e) => change({ [k]: e.target.value })}>
          {items.map((v) => (
            <option key={v}>{v}</option>
          ))}
        </select>
      </label>
    );
  }
  const bytes = new TextEncoder().encode(j.prompt.trim()).length;
  const tooLong = j.jev && bytes > 6000;
  let scope = "custom";
  if (draft.tools === "*") scope = "all";
  if (draft.tools === compatible) scope = "compatible";
  return (
    <div className="space-y-4">
      <JevInstances items={instances} onUpdate={setInstances} selected={data.config.judge.jev_id} pending={j.jev_id} />
      <form
        className="space-y-4 text-sm"
        onSubmit={async (e) => {
          e.preventDefault();
          if (tooLong) return;
          setError("");
          setBusy(true);
          try {
            const s = await saveApprovalSettings(config);
            setData(s);
            setDraft(s.config);
            setSaved(true);
          } catch (err) {
            setError(String(err));
          } finally {
            setBusy(false);
          }
        }}
      >
        <ModuleCard
          tone="sky"
          title={t("审查范围", "Review scope")}
          description={t(
            "设置影响所有领域的规则和模型审查。用逗号分隔工具名，* 表示全部。未列出的工具跳过审查。",
            "Applies to rules and model review across all domains. Use comma-separated names or * for all. Unlisted tools skip review.",
          )}
        >
          <div className="grid gap-3 sm:grid-cols-2">
            <label htmlFor="approval-scope" className="grid gap-1.5">
              {t("审查范围预设", "Review scope")}
              <select
                id="approval-scope"
                className={selectClass}
                value={scope}
                onChange={(e) => {
                  setSaved(false);
                  const v = e.target.value;
                  let tools = "";
                  if (v === "all") tools = "*";
                  if (v === "compatible") tools = compatible;
                  setDraft({ ...config, tools });
                }}
              >
                <option value="all">{t("全部工具", "All tools")}</option>
                <option value="compatible">{t("预设范围（8 个工具）", "Preset scope (8 tools)")}</option>
                <option value="custom">{t("自定义工具范围", "Custom tools")}</option>
              </select>
            </label>
            <label htmlFor="approval-tools" className="grid gap-1.5">
              {t("纳入审查的工具", "Tools subject to review")}
              <Input
                id="approval-tools"
                required
                value={draft.tools}
                onChange={(e) => {
                  setSaved(false);
                  setDraft({ ...config, tools: e.target.value });
                }}
              />
            </label>
          </div>
        </ModuleCard>
        <ModuleCard tone="amber" title={t("模型审查", "Model review")}>
          <label className="flex min-h-8 cursor-pointer items-center gap-2 font-semibold">
            <input type="checkbox" checked={j.enabled} onChange={(e) => change({ enabled: e.target.checked })} />
            {t("未命中规则时启用模型审查", "Review unmatched calls with a model")}
          </label>
          <p className="text-muted-foreground text-xs">
            {t(
              "启用后，当前调用参数、可用的用户消息与工作区脚本快照会发送给所选模型。",
              "When enabled, call arguments, available user message and workspace script snapshots are shared with the selected model.",
            )}
          </p>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            <label htmlFor="approval-reviewer" className="grid gap-1.5">
              {t("审批模型", "Reviewer")}
              <select
                id="approval-reviewer"
                className={selectClass}
                value={j.jev ? `jev:${j.jev_id ?? ""}` : String(j.profile_id)}
                onChange={(e) => {
                  const value = e.target.value;
                  const jev = value.startsWith("jev:");
                  change({
                    jev,
                    jev_id: jev ? value.slice(4) || undefined : undefined,
                    profile_id: jev ? 0 : Number(value),
                  });
                }}
              >
                <option value="0">{t("默认模型池", "Default pool")}</option>
                {models.map((m) => (
                  <option key={m.id} value={m.id}>
                    {m.name}
                  </option>
                ))}
                {j.profile_id > 0 && !models.some((m) => m.id === j.profile_id) && (
                  <option value={j.profile_id}>
                    #{j.profile_id} · {t("不可用", "Unavailable")}
                  </option>
                )}
                {instances.map((item) => (
                  <option key={item.id} value={`jev:${item.id}`}>
                    Jev · {item.name} ({item.model})
                  </option>
                ))}
                {j.jev_id && !instances.some((item) => item.id === j.jev_id) && (
                  <option disabled value={`jev:${j.jev_id}`}>
                    Jev · {t("实例不可用", "Instance unavailable")}
                  </option>
                )}
                {(data.jev_available || (j.jev && !j.jev_id)) && (
                  <option value="jev:" disabled={!data.jev_available}>
                    Jev · {t("环境变量", "Environment")} {!data.jev_available && t("（不可用）", "(unavailable)")}
                  </option>
                )}
              </select>
            </label>
            {j.jev && num("confidence_threshold", t("最低置信度", "Minimum confidence"), 0, 1)}
            {num("timeout_seconds", t("单次审查秒数", "Seconds per attempt"), 1, 3600)}
            {num("retry_count", t("额外重试次数", "Retries"), 0, 20)}
            {num("retry_interval_ms", t("重试间隔（毫秒）", "Retry interval (ms)"), 0, 3600000)}
            {choice("fail_action", t("审查失败", "On failure"), ["ask", "deny", "allow"])}
            {!j.jev && choice("incomplete_script_action", t("脚本快照不完整", "Incomplete snapshot"), ["model", "ask"])}
            {num("ask_timeout_seconds", t("人工等待秒数，0 不限", "Wait seconds, 0 for unlimited"), 0, 31536000)}
            {choice("ask_timeout_action", t("人工等待超时", "On approval timeout"), ["deny", "allow"])}
          </div>
          {j.jev && (
            <div className="space-y-2 text-muted-foreground text-xs">
              <p>
                {t(
                  "Jev 先拒绝明确危害，再判断是否需人工确认。证据不全、响应无效或配置不可用时，失败策略中的放行会改为人工确认。",
                  "Jev checks denial before escalation. Incomplete evidence, invalid responses or configuration errors override fallback allow with manual review.",
                )}
              </p>
              <details className="group">
                <summary className="flex cursor-pointer list-none items-center gap-1.5 [&::-webkit-details-marker]:hidden">
                  <ChevronRight className="size-3.5 shrink-0 transition-transform group-open:rotate-90" />
                  {t("查看内置审批策略", "View built-in policy")}
                </summary>
                <div className="mt-2 rounded-lg border border-background/70 bg-background/75 p-3 dark:border-white/10 dark:bg-background/40">
                  <p className="whitespace-pre-wrap">{data.default_prompt}</p>
                </div>
              </details>
            </div>
          )}
          <label htmlFor="approval-prompt" className="grid gap-1.5">
            {t("审查提示词，留空使用默认策略", "Review policy, blank uses default")}
            <Textarea
              id="approval-prompt"
              className="field-sizing-fixed min-h-36"
              value={j.prompt}
              placeholder={data.default_prompt}
              onChange={(e) => change({ prompt: e.target.value })}
            />
          </label>
          {j.jev && (
            <p
              role={tooLong ? "alert" : undefined}
              className={tooLong ? "text-destructive" : "text-muted-foreground text-xs"}
            >
              {t("Jev 补充策略", "Jev supplemental policy")} · {bytes} / 6000 {t("字节", "bytes")}{" "}
              {tooLong && t("超出限制，请缩短后保存。", "Limit exceeded. Shorten the policy to save.")}
            </p>
          )}
        </ModuleCard>
        <div className="flex flex-wrap items-center gap-3">
          <Button size="sm" disabled={busy || tooLong} type="submit">
            {t("保存全局设置", "Save global settings")}
          </Button>
          {saved && <span role="status">{t("已保存", "Saved")}</span>}
          {error && (
            <span className="text-destructive" role="alert">
              {error}
            </span>
          )}
        </div>
      </form>
      {j.jev && (
        <JevSimulationPanel
          config={config}
          disabled={tooLong || busy}
          revision={instances.find((i) => i.id === j.jev_id)?.revision}
        />
      )}
      <JudgeStats initial={data.usage} instances={instances} models={models} />
    </div>
  );
}
