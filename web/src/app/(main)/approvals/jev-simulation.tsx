"use client";

import { useState } from "react";

import { useConsoleContext } from "@/components/console/console-shell";
import { ModuleCard, moduleInsetClass } from "@/components/console/detail-layout";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { useLocale } from "@/lib/locale";
import { type ApprovalReview, type JevSimulation, simulateJev } from "@/lib/runtime-api";

export function JevSimulationPanel({
  config,
  disabled,
  revision,
}: {
  config: ApprovalReview;
  disabled: boolean;
  revision?: number;
}) {
  const { projectId } = useConsoleContext();
  const { locale } = useLocale();
  const t = (zh: string, en: string) => (locale === "zh" ? zh : en);
  const [tool, setTool] = useState("Write");
  const [args, setArgs] = useState('{"file_path":"example.txt","content":"sample"}');
  const [background, setBackground] = useState("");
  const [busy, setBusy] = useState(false);
  const [last, setLast] = useState<{ key: string; result?: JevSimulation; error?: string }>();
  const sample = { config, project_id: Number(projectId || 0), tool, arguments_json: args, background };
  const key = JSON.stringify([sample, revision]);
  const result = last?.key === key ? last.result : undefined;
  const verdict = result?.verdict;
  async function run(mode: "preview" | "run") {
    setBusy(true);
    setLast(undefined);
    try {
      const result = await simulateJev({ ...sample, mode });
      setLast({ key, result });
    } catch {
      setLast({
        key,
        error: t(
          "预演失败，请检查 JSON 对象、重复字段、工具名、配置和领域脱敏服务。",
          "Could not simulate. Check the JSON object, duplicate fields, tool name, settings and domain redaction service.",
        ),
      });
    } finally {
      setBusy(false);
    }
  }
  return (
    <ModuleCard
      tone="teal"
      title={t("Jev 策略模拟", "Jev policy simulation")}
      description={
        <>
          {projectId
            ? `${t("凭据脱敏使用领域", "Mask credentials from domain")} #${projectId}`
            : t("无领域凭据脱敏", "Global scope, no domain credential masking")}{" "}
          ·{" "}
          {t(
            "按当前草稿模拟启用审查，优先匹配规则。不读取会话文件、不执行工具、不创建审批，不计入正式统计。请使用虚构样例。",
            "Tests the current draft as enabled. Rules run first. No session files are read, tools executed, approvals created or live statistics recorded. Use synthetic examples.",
          )}
        </>
      }
    >
      <div className="grid gap-3 sm:grid-cols-2">
        <label htmlFor="jev-sample-tool" className="grid gap-1.5">
          {t("模拟工具名", "Sample tool")}
          <Input id="jev-sample-tool" value={tool} onChange={(e) => setTool(e.target.value)} />
        </label>
        <label htmlFor="jev-sample-background" className="grid gap-1.5">
          {t("模拟用户背景（可选）", "User context (optional)")}
          <Input id="jev-sample-background" value={background} onChange={(e) => setBackground(e.target.value)} />
        </label>
      </div>
      <label htmlFor="jev-sample-args" className="grid gap-1.5">
        {t("模拟工具参数（JSON 对象）", "Tool arguments (JSON object)")}
        <Textarea
          id="jev-sample-args"
          className="field-sizing-fixed min-h-24 font-mono text-xs"
          value={args}
          onChange={(e) => setArgs(e.target.value)}
        />
      </label>
      <div className="flex flex-wrap gap-2">
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={busy || disabled || !tool.trim() || !args.trim()}
          onClick={() => run("preview")}
        >
          {t("本地预览请求", "Preview locally")}
        </Button>
        <Button
          type="button"
          size="sm"
          disabled={busy || disabled || !tool.trim() || !args.trim()}
          onClick={() => run("run")}
        >
          {t("调用 Jev 模拟", "Run with Jev")}
        </Button>
      </div>
      <p className="text-muted-foreground text-xs">
        {t(
          "本地预览不联网。调用模拟会将样例发送至所选实例，适用当前超时和重试设置，可能产生费用。",
          "Preview does not contact the provider. A live simulation sends the sample to the selected instance. Timeouts and retries apply. Charges may apply.",
        )}
      </p>
      {busy && <p role="status">{t("正在模拟…", "Simulating…")}</p>}
      {last?.key === key && last.error && (
        <p role="alert" className="text-destructive">
          {last.error}
        </p>
      )}
      {result && (
        <div aria-live="polite" className={`${moduleInsetClass} min-w-0 space-y-2 break-words p-3 text-xs`}>
          {result.source === "skipped" ? (
            <p>{t("工具不在审查范围内，未调用模型。", "Outside review scope. No model call.")}</p>
          ) : (
            <>
              {result.source === "rule" && <strong>{t("规则裁决，未调用模型", "Rule decision, no model call")}</strong>}
              {result.model && (
                <p>
                  {result.model} {result.revision > 0 ? `· v${result.revision}` : ""}
                </p>
              )}
              {verdict && (
                <p>
                  {t("模型原判", "Model choice")} · {verdict.choice} · {t("置信度", "Confidence")} {verdict.confidence}{" "}
                  ·{" "}
                  {Object.entries(verdict.probabilities)
                    .map(([name, p]) => `${name} ${p}`)
                    .join(" · ")}
                </p>
              )}
              {result.action && (
                <strong>
                  {t("最终裁决", "Final decision")} · {result.action}
                </strong>
              )}
              {result.reason && <p>{result.reason}</p>}
              {result.evidence_notes?.length ? (
                <p>
                  {t("证据提示", "Evidence notes")} · {result.evidence_notes.join(", ")}
                </p>
              ) : null}
              {result.attempts?.map((a) => (
                <p key={a.attempt}>
                  #{a.attempt} · {a.phase} · {a.failure || a.status} · {a.latency_ms} ms · ↑ {a.input_tokens} ↓{" "}
                  {a.output_tokens}
                </p>
              ))}
              {result.request && (
                <details open={result.phase === "preview"}>
                  <summary className="cursor-pointer">{t("模拟请求体", "Simulation request")}</summary>
                  <p className="break-all">SHA-256 · {result.request_digest}</p>
                  <pre className="max-h-80 overflow-auto whitespace-pre-wrap break-all">{result.request}</pre>
                </details>
              )}
            </>
          )}
        </div>
      )}
    </ModuleCard>
  );
}
