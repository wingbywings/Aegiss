"use client";

import { useRef, useState } from "react";

import { ArrowLeft, Check, ClipboardList, LayoutGrid, LoaderCircle, PencilLine, Plus, Sparkles, X } from "lucide-react";

import { choices, DependencyPicker, dependencyError, type Selected } from "@/components/console/task-dependencies";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { newIdempotencyKey } from "@/lib/idempotency-key";
import { useLocale } from "@/lib/locale";
import {
  type Brief,
  briefError,
  cadenceLabel,
  emptyBrief,
  normalizeBrief,
  researchTemplates,
} from "@/lib/research-brief";
import { RuntimeAPIError, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

import { CadenceFields } from "./cadence";

type Mode = "ai" | "template" | "manual";
type Proposal = { reply: string; draft: Brief | null };

function Rows({
  title,
  hint,
  placeholder,
  values,
  set,
  add,
  zh,
}: {
  title: string;
  hint: string;
  placeholder: string;
  values: string[];
  set: (v: string[]) => void;
  add: string;
  zh: boolean;
}) {
  return (
    <fieldset className="min-w-0 space-y-2">
      <legend className="font-medium">{title}</legend>
      <p className="text-muted-foreground text-xs">{hint}</p>
      {values.map((v, i) => (
        <div className="flex gap-1" key={i}>
          <Input
            aria-label={title + " " + (i + 1)}
            value={v}
            maxLength={512}
            placeholder={placeholder}
            onPaste={(e) => {
              const lines = e.clipboardData
                .getData("text")
                .split(/\r?\n/)
                .map((s) => s.trim())
                .filter(Boolean);
              if (lines.length > 1 && !v) {
                e.preventDefault();
                set([...values.slice(0, i), ...lines, ...values.slice(i + 1)]);
              }
            }}
            onChange={(e) => set(values.map((s, j) => (j === i ? e.target.value : s)))}
          />
          <Button
            variant="ghost"
            size="icon"
            aria-label={(zh ? "删除" : "Remove ") + title + " " + (i + 1)}
            onClick={() => set(values.filter((_, j) => j !== i))}
          >
            <X />
          </Button>
        </div>
      ))}
      <Button variant="outline" size="sm" onClick={() => set([...values, ""])}>
        <Plus />
        {add}
      </Button>
    </fieldset>
  );
}

export function ResearchCreator({ project }: { project: string }) {
  const zh = useLocale().locale === "zh";
  const t = (cn: string, en: string) => (zh ? cn : en);
  const modes = [
    ["ai", Sparkles, t("AI 帮我规划", "Plan with AI")],
    ["template", LayoutGrid, t("从模板创建", "Use a template")],
    ["manual", PencilLine, t("手动配置", "Manual setup")],
  ] as const;
  const templates = researchTemplates(zh);
  const [mode, setMode] = useState<Mode>("ai");
  const [message, setMessage] = useState("");
  const [reply, setReply] = useState("");
  const [clarify, setClarify] = useState(false);
  const [template, setTemplate] = useState("");
  const [drafts, setDrafts] = useState<Record<Mode, Brief | null>>({ ai: null, template: null, manual: emptyBrief() });
  const [deps, setDeps] = useState<Selected[]>([]);
  const [early, setEarly] = useState(false);
  const [preview, setPreview] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [paused, setPaused] = useState(false);
  const request = useRef({ body: "", key: "" });
  const heading = useRef<HTMLHeadingElement>(null);
  const focus = () => requestAnimationFrame(() => heading.current?.focus());
  const active = templates.find((v) => v.key === template);
  const example = t(
    "跟踪 Cursor Pro 和 GitHub Copilot Pro 的月付价格、使用额度和新增功能，优先使用官方定价页。每周一上午九点对比变化。",
    "Track Cursor Pro and GitHub Copilot Pro monthly prices, allowances and new features. Prefer official pricing pages. Compare changes each Monday at 09:00.",
  );
  const path = `/api/v1/projects/${project}/research`;
  const draft = drafts[mode];
  const brief = normalizeBrief(draft ?? emptyBrief());
  const issue = briefError(brief, zh);
  const cadence = brief.interval ?? brief.weekly ?? null;
  const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  function update(patch: Partial<Brief>) {
    setDrafts((prev) => ({ ...prev, [mode]: { ...(prev[mode] ?? emptyBrief()), ...patch } }));
    setError("");
  }
  async function plan() {
    if (!message.trim() || busy) return;
    setBusy(true);
    setError("");
    setReply("");
    try {
      const res = await runtimeMutate<Proposal>(path + "/draft", { message: message.trim() });
      setReply(res.reply);
      setClarify(!res.draft);
      if (res.draft) setDrafts((prev) => ({ ...prev, ai: res.draft }));
      if (res.draft) focus();
    } catch (e) {
      const code = e instanceof RuntimeAPIError ? e.code : "";
      setError(
        code === "no_llm_configured" || code === "research_planner_locked_model_unavailable"
          ? t(
              "研究规划助手没有可用模型。请检查全局角色模型，或改用模板和手动配置。",
              "No model is available for the research planning agent. Check global role models or use another method.",
            )
          : `${t(
              "助手未能生成有效草稿。请写明研究对象和关注内容后重试，或使用其他方式。",
              "Could not draft a plan. Specify subjects and measures, or use another method.",
            )}${e instanceof RuntimeAPIError && e.reason ? ` ${t("原因：", "Reason:")} ${e.reason}` : ""}`,
      );
    } finally {
      setBusy(false);
    }
  }
  async function create() {
    if (!preview || issue || busy) return;
    setBusy(true);
    setError("");
    const body = JSON.stringify({
      brief,
      dependencies: choices(deps),
      auto_start: !paused,
      enable_when_ready: !!cadence && early,
      draft_timezone: cadence ? timezone : undefined,
    });
    if (request.current.body !== body) request.current = { body, key: newIdempotencyKey() };
    try {
      const res = await runtimeFetch<{ task: { id: number } }>(path, {
        method: "POST",
        headers: { "Content-Type": "application/json", "Idempotency-Key": request.current.key },
        body,
      });
      window.location.assign(`/tasks/?project=${project}&id=${res.task.id}`);
    } catch (e) {
      setBusy(false);
      setError(
        dependencyError(e, zh) ||
          (e instanceof RuntimeAPIError && e.status === 422
            ? t("请返回检查名称、指标和来源网址。", "Review the names, measures and URLs.")
            : t(
                "创建未确认。可重试同一份计划，或刷新查看任务列表。",
                "Creation was not confirmed. Retry the same plan or check your task list.",
              )),
      );
    }
  }
  return (
    <section className="space-y-4 rounded-xl border bg-card p-4 text-sm sm:p-6">
      <div className="space-y-1">
        <h2 className="font-semibold text-base">
          {preview ? t("确认第一期研究计划", "Review your first period") : t("新建连续研究", "New research series")}
        </h2>
        <p className="text-muted-foreground">
          {t(
            "第一期记录现状，验收后可作为后续对比基准。",
            "Capture the current state, then review the result and choose it as a baseline.",
          )}
        </p>
      </div>
      {!preview && (
        <fieldset
          className="flex flex-wrap gap-1 rounded-lg bg-muted p-1"
          aria-label={t("创建方式", "Creation method")}
        >
          {modes.map(([key, Icon, title]) => (
            <Button
              key={key}
              size="sm"
              variant={mode === key ? "default" : "ghost"}
              className="flex-1"
              aria-pressed={mode === key}
              disabled={busy}
              onClick={() => {
                setMode(key);
                setError("");
              }}
            >
              <Icon />
              {title}
            </Button>
          ))}
        </fieldset>
      )}
      {!preview && mode === "ai" && (
        <div className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label className="font-medium" htmlFor="research-request">
              {t("想长期关注什么？", "What would you like to track?")}
            </label>
            <a className="text-muted-foreground text-xs underline" href="/settings/?tab=roles">
              {t("研究规划助手 · 模型设置", "Research planning agent · Models")}
            </a>
          </div>
          <Textarea
            id="research-request"
            value={message}
            disabled={busy}
            maxLength={4000}
            placeholder={example}
            onChange={(e) => setMessage(e.target.value)}
            className="min-h-24"
          />
          <p className="text-muted-foreground text-xs">
            {t(
              "生成草稿会调用模型，可能产生费用。助手不会启动任务或启用周期计划。",
              "Generating a draft may incur model charges. It will not run tasks or enable schedules.",
            )}
          </p>
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Button variant="ghost" size="sm" disabled={busy || !!message} onClick={() => setMessage(example)}>
              {t("填入示例", "Use example")}
            </Button>
            <Button size="sm" disabled={busy || !message.trim()} onClick={plan}>
              {busy ? <LoaderCircle className="animate-spin" /> : <Sparkles />}
              {busy
                ? t("正在规划…", "Planning…")
                : draft
                  ? t("重新生成并替换草稿", "Regenerate and replace draft")
                  : t("生成研究草稿", "Generate draft")}
            </Button>
          </div>
          {reply && (
            <p className="rounded-lg bg-muted p-3" role="status">
              {reply}
              {clarify && t(" 请在上方补充说明后重新生成。", " Add details above and generate again.")}
            </p>
          )}
        </div>
      )}
      {!preview && mode === "template" && (
        <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
          {templates.map((v) => (
            <button
              type="button"
              key={v.key}
              className="space-y-1 rounded-lg border p-3 text-left hover:bg-muted aria-pressed:border-primary aria-pressed:bg-muted"
              aria-pressed={v.key === template}
              onClick={() => {
                if (v.key === template) return;
                setTemplate(v.key);
                update({
                  title: draft?.title && draft.title !== active?.title ? draft.title : v.title,
                  metrics: v.metrics,
                  instructions: v.instructions,
                  subjects: draft?.subjects ?? [""],
                  sources: draft?.sources ?? [],
                });
              }}
            >
              <span className="block font-medium">{v.title}</span>
              <span className="text-muted-foreground text-xs">{v.metrics.join(" · ")}</span>
            </button>
          ))}
        </div>
      )}
      {draft && !preview && (
        <div className="space-y-4 border-t pt-4">
          <h3 tabIndex={-1} ref={heading} className="font-semibold outline-none">
            {t("编辑研究范围", "Edit research scope")}
          </h3>
          <label className="block font-medium" htmlFor="research-title">
            {t("研究主题", "Research title")}
          </label>
          <Input
            id="research-title"
            maxLength={160}
            value={draft.title}
            onChange={(e) => update({ title: e.target.value })}
            placeholder={t("例如，AI 编程助手个人版价格跟踪", "e.g. AI coding subscriptions")}
          />
          <div className="grid items-start gap-5 md:grid-cols-2">
            <Rows
              zh={zh}
              title={t("研究对象", "Subjects")}
              hint={t("每行一个对象，可一次粘贴多行。", "One per row. Paste multiple lines into a blank field.")}
              placeholder={mode === "template" ? (active?.example ?? "") : t("例如，Cursor Pro", "e.g. Cursor Pro")}
              add={t("添加对象", "Add subject")}
              values={draft.subjects}
              set={(subjects) => update({ subjects })}
            />
            <div className="space-y-2">
              <Rows
                zh={zh}
                title={t("关注内容", "Measures")}
                hint={t(
                  "每个对象都要核对的项目，数值由智能体调查。",
                  "What to check for each subject. Agents collect the values.",
                )}
                placeholder={t("例如，月付价格（美元/月）", "e.g. Monthly price (USD)")}
                add={t("添加关注项", "Add measure")}
                values={draft.metrics}
                set={(metrics) => update({ metrics })}
              />
              {mode === "manual" && (
                <div className="flex flex-wrap gap-1">
                  {templates[0].metrics.map((v) => (
                    <Button
                      size="sm"
                      variant="secondary"
                      key={v}
                      disabled={brief.metrics.includes(v)}
                      onClick={() => update({ metrics: [...brief.metrics, v] })}
                    >
                      + {v}
                    </Button>
                  ))}
                </div>
              )}
            </div>
          </div>
          <Rows
            zh={zh}
            title={t("信息来源（选填）", "Sources (optional)")}
            hint={t(
              "指定的网址会标记为必查。只填公开网页，请核对 AI 建议的网址。",
              "Specified pages are marked required. Use public pages and check AI suggestions.",
            )}
            placeholder="https://"
            values={draft.sources}
            set={(sources) => update({ sources })}
            add={t("添加来源网址", "Add source URL")}
          />
          <label className="block space-y-2" htmlFor="research-instructions">
            <span>{t("补充要求（选填）", "Additional instructions (optional)")}</span>
            <Textarea
              id="research-instructions"
              maxLength={2000}
              value={draft.instructions}
              onChange={(e) => update({ instructions: e.target.value })}
              placeholder={t(
                "例如，只比较美国地区个人版，注明数据日期。",
                "e.g. Compare US individual tiers only, noting data dates.",
              )}
            />
          </label>
          <DependencyPicker project={project} value={deps} onChange={setDeps} research disabled={busy} />
          <CadenceFields
            optional
            value={cadence}
            onChange={(v) => update({ weekly: v && "weekday" in v ? v : null, interval: v && "unit" in v ? v : null })}
          />
          {cadence && (
            <p className="text-muted-foreground text-xs">
              {t(
                "按当前时区保存，可在下一步提前启用。只有确认对比基准后才会自动执行。",
                "You can enable the schedule in the next step. Runs wait for a confirmed baseline.",
              )}{" "}
              · {timezone}
            </p>
          )}
          <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-4">
            <p aria-live="polite" className="text-muted-foreground">
              {issue ||
                t(
                  `${brief.subjects.length} 个对象 × ${brief.metrics.length} 项内容，共需核对 ${brief.subjects.length * brief.metrics.length} 项`,
                  `${brief.subjects.length} subjects × ${brief.metrics.length} measures`,
                )}
            </p>
            <Button
              disabled={busy || !!issue}
              onClick={() => {
                setEarly(false);
                setPreview(true);
                setError("");
                focus();
              }}
            >
              <ClipboardList />
              {t("预览研究计划", "Preview plan")}
            </Button>
          </div>
        </div>
      )}
      {preview && (
        <div className="space-y-4">
          <h3 ref={heading} tabIndex={-1} className="font-semibold text-lg outline-none">
            {brief.title}
          </h3>
          <dl className="grid gap-3 rounded-lg bg-muted/60 p-4 sm:grid-cols-[auto_1fr]">
            {(
              [
                [t("研究对象", "Subjects"), brief.subjects],
                [t("关注内容", "Measures"), brief.metrics],
                [t("必查来源", "Required sources"), brief.sources],
                [t("补充要求", "Instructions"), brief.instructions ? [brief.instructions] : []],
                [
                  t("执行周期", "Frequency"),
                  cadence
                    ? [
                        cadenceLabel(cadence, zh) +
                          " · " +
                          timezone +
                          (early ? t("（等待对比基准）", " (waiting for baseline)") : t("（尚未启用）", " (inactive)")),
                      ]
                    : [t("仅本期", "This period only")],
                ],
              ] as const
            ).map(([name, values]) => (
              <div key={String(name)} className="contents">
                <dt className="text-muted-foreground">{name}</dt>
                <dd className="min-w-0 whitespace-pre-wrap break-words">{values.join("\n") || t("未指定", "None")}</dd>
              </div>
            ))}
          </dl>
          {deps.length > 0 && (
            <div className="space-y-1 rounded-lg border p-3">
              <strong>{t("复用已有成果", "Reuse published files")}</strong>
              {deps.map((d) => (
                <p key={d.artifact_id} className="wrap-anywhere">
                  {d.item.name} · V{d.item.version} · #{d.artifact_id} ·{" "}
                  {d.import ? t("导入工作区", "Import into workspace") : t("仅引用", "Reference only")} ·{" "}
                  {!d.inherit
                    ? t("仅本期", "This period only")
                    : d.latest
                      ? t("后续跟随同来源最新版", "Follow latest from same source")
                      : t("后续固定此版本", "Pinned for later periods")}
                </p>
              ))}
            </div>
          )}
          {cadence && (
            <div className="space-y-1 rounded-lg border p-3">
              <label className="flex items-center gap-2">
                <input
                  name="early"
                  type="checkbox"
                  checked={early}
                  disabled={busy}
                  onChange={(e) => setEarly(e.target.checked)}
                />
                {t("提前启用周期计划", "Enable schedule now")}
              </label>
              <p className="text-xs text-muted-foreground">
                {early
                  ? t(
                      "计划将等待你验收第一期并确认对比基准，再按所选周期自动运行。每期最多 80 次调用、50 万 Token、60 分钟，未设金额上限。可在周期计划中修改。",
                      "Runs start on schedule after you accept and confirm the baseline. Each run allows 80 calls, 500,000 tokens and 60 minutes with no cost cap. Edit these limits in Recurring research.",
                    )
                  : t("默认保存为停用草稿，创建后可随时启用。", "Saved disabled by default. You can enable it later.")}
              </p>
            </div>
          )}
          <label className="flex items-center gap-2">
            <input type="checkbox" checked={paused} disabled={busy} onChange={(e) => setPaused(e.target.checked)} />
            {t("仅创建，稍后在任务页启动", "Create paused and start later from Tasks")}
          </label>
          <p className="text-muted-foreground text-xs">
            {paused
              ? t("创建后将进入暂停的任务。", "The task will be paused.")
              : t("确认后立即执行第一期，可能产生模型费用。", "Confirmation starts a potentially billable task.")}
          </p>
          <div className="flex flex-wrap justify-between gap-2">
            <Button
              variant="outline"
              disabled={busy}
              onClick={() => {
                setPreview(false);
                setError("");
                focus();
              }}
            >
              <ArrowLeft />
              {t("返回修改", "Back to edit")}
            </Button>
            <Button disabled={busy || !!issue} onClick={create}>
              <Check />
              {paused ? t("确认创建", "Confirm creation") : t("确认并开始第一期", "Confirm and start")}
            </Button>
          </div>
        </div>
      )}
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}
    </section>
  );
}
