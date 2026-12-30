"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { AlertTriangle, ChevronRight, Plus } from "lucide-react";

import { ModuleCard } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import {
  deleteLLMProfile,
  fetchUpstreamLLMModels,
  getModelCatalog,
  type LLMHealthItem,
  type LLMProfile,
  listLLMHealth,
  type ModelCatalog,
  RuntimeAPIError,
  resetLLMHealth,
  runtimeFetch,
  runtimeMutate,
  saveLLMProfile,
  setLLMDisabled,
  setLLMOrder,
  testLLMDraft,
  testLLMProfile,
} from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";
import { cn } from "@/lib/utils";

import { modelImpact, useText } from "./common";
import { selectClass } from "./credential-panel";
import {
  activeFallbackModelId,
  canReuseKey,
  draftRequest,
  linkedModelRequest,
  llmAdvancedMetricDefaults,
  llmAdvancedMetricValue,
  modelHealthAlertLevel,
  modelSettingKey,
} from "./llm-models";
import { ModelOrder } from "./model-order";
import { modelTestMessage } from "./settings-copy";
import type { Snapshot } from "./settings-panel";

const blank: LLMProfile = {
  id: 0,
  name: "",
  format: "openai",
  base_url: "",
  model: "",
  is_default: false,
  priority: 0,
  pool_exclude: false,
  streaming: true,
};

export function ModelManager({ focus }: { focus: string }) {
  const t = useText();
  const [tested, setTested] = useState<Record<number, number>>({});
  const [healthError, healthFailed] = useState(false);
  const [blocked, block] = useState(false);
  const [settings, setSettings] = useState<Snapshot>();
  const focused = useRef(false);

  const { locale } = useLocale();
  const zh = locale === "zh";
  const copy = consoleCopy[locale];
  const labels = copy.settings;
  const [catalog, setCatalog] = useState<ModelCatalog>();
  const [health, setHealth] = useState<LLMHealthItem[]>([]);
  const [draft, setDraft] = useState<LLMProfile>();
  const [key, setKey] = useState("");
  const [options, setOptions] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const loading = useRef<AbortController | null>(null);
  const reload = useCallback(async () => {
    loading.current?.abort();
    const controller = new AbortController();
    loading.current = controller;
    const { signal } = controller;
    void listLLMHealth(signal)
      .then((states) => {
        if (!signal.aborted) {
          healthFailed(false);
          setHealth(states);
        }
      })
      .catch(() => {
        if (!signal.aborted) {
          healthFailed(true);
          setHealth([]);
        }
      });
    try {
      const next = await getModelCatalog(signal);
      const snapshot = next.items.some((p) => p.instance_model_id)
        ? await runtimeFetch<Snapshot>("/api/v1/settings", { signal })
        : undefined;
      if (signal.aborted) return;
      setSettings(snapshot);
      setCatalog({
        ...next,
        items: next.items.map((p) =>
          p.priced === false ? { ...p, input_micros: undefined, output_micros: undefined } : p,
        ),
      });
    } catch (e) {
      if (!signal.aborted) setError(String(e));
    }
  }, []);
  useEffect(() => {
    void reload();
    return () => loading.current?.abort();
  }, [reload]);
  useEffect(() => {
    if (!focus || !catalog || focused.current) return;
    const group = settings?.fields.find((f) => f.key === focus)?.group;
    const profile = group && catalog.items.find((p) => p.instance_model_id === group);
    if (profile) {
      focused.current = true;
      setDraft(profile);
    }
  }, [catalog, focus, settings]);
  useEffect(() => {
    if (!draft?.id || !focus) return;
    const frame = requestAnimationFrame(() => {
      const el = document.getElementById(focus);
      el?.closest("details")?.setAttribute("open", "");
      el?.scrollIntoView({ block: "center" });
      el?.focus({ preventScroll: true });
    });
    return () => cancelAnimationFrame(frame);
  }, [draft?.id, focus]);
  const baseline = catalog?.items.find((x) => x.id === draft?.id) || blank;
  const changed = !!draft && (!!key || JSON.stringify(draft) !== JSON.stringify(baseline));
  useDraftGuard(changed);
  function edit(profile?: LLMProfile) {
    setDraft(profile);
    block(false);
    setKey("");
    setOptions([]);
    setError("");
    setNotice("");
  }
  async function run(task: () => Promise<unknown>, refresh = true) {
    if (busy) return;
    setBusy(true);
    block(false);
    setError("");
    setNotice("");
    try {
      await task();
      if (refresh) await reload();
    } catch (e) {
      if (!(e instanceof RuntimeAPIError)) {
        setError(String(e));
        return;
      }
      switch (String(e.code)) {
        case "model_order_changed":
          await reload();
          setError(
            t("模型列表已变更，已重新加载，请再次排序。", "The list changed and was reloaded. Please reorder again."),
          );
          break;
        case "settings_conflict":
          setError(t("配置已变更，请重新加载页面后再编辑。", "Settings changed. Reload before editing."));
          break;
        case "replace_model_key":
          setError(t("连接地址已修改，请重新输入密钥。", "Enter a new key for this endpoint."));
          break;
        case "model_in_use_by_locked_role":
          block(true);
          setError(
            t("已有锁定角色引用该模型，请先重新绑定。", "A locked role references this model. Rebind it first."),
          );
          break;
        case "model_conflict":
          setError(t("模型名称重复，请使用其他名称。", "Choose a unique profile name."));
          break;
        case "model_test_failed":
          setError(modelTestMessage(zh, e.reason, e.message));
          break;
        case "invalid_settings":
        case "settings_unavailable":
          setError(t("请检查连接地址、模型名称和参数范围。", "Check the endpoint, model name and parameter ranges."));
          break;
        default:
          setError(String(e));
      }
    } finally {
      setBusy(false);
    }
  }
  if (!catalog)
    return (
      <p role="status">
        {error || copy.loading}
        {error && (
          <Button
            onClick={() => {
              setError("");
              void reload();
            }}
          >
            {t("重试", "Retry")}
          </Button>
        )}
      </p>
    );
  const original = catalog.items.find((p) => p.id === draft?.id);
  const linked = draft?.instance_model_id;
  const locked = (field: string) => {
    const setting = modelSettingKey(linked, field);
    return !!setting && !!settings?.fields.find((f) => f.key === setting)?.locked;
  };
  const fieldProps = (field: string) => ({
    id: modelSettingKey(linked, field),
    disabled: locked(field) || (["format", "base_url", "proxy"].includes(field) && locked("api_key")),
  });
  const sameConnection =
    original &&
    draft &&
    original.format === draft.format &&
    (original.base_url ?? "") === (draft.base_url ?? "").trim() &&
    !draft.proxy;
  const reuse =
    !!original &&
    (linked
      ? sameConnection && catalog.instances.includes(linked)
      : (original.disabled || catalog.usable.includes(original.id)) && canReuseKey(original, draft));
  const canCall = !!key.trim() || !!reuse;
  const connection = {
    id: draft?.id,
    format: draft?.format ?? "openai",
    base_url: draft?.base_url?.trim() ?? "",
    proxy: draft?.proxy?.trim(),
    api_key: key.trim(),
  };
  const actionsDisabled = busy || !!draft;
  function closeDraft() {
    if (!busy && (!changed || confirm(t("放弃模型草稿？", "Discard model draft?")))) edit();
  }
  async function approve(prompt: string, names?: string[], remove = false) {
    const impact = await modelImpact(zh, names, remove);
    if (impact.blocked) {
      block(true);
      setError(t("请先在角色模型中重新绑定锁定项。", "Rebind locked global roles first.") + impact.text);
      return false;
    }
    return confirm(prompt + impact.text);
  }
  function save(profile: LLMProfile) {
    void run(async () => {
      if (
        original &&
        (original.name !== profile.name || original.model !== profile.model) &&
        !(await approve(
          t("改名可能影响现有角色绑定，继续？", "Renaming may affect role bindings. Continue?"),
          [original.name, original.model].filter((n) => n !== profile.model && n !== profile.name),
          true,
        ))
      )
        return;
      if (profile.instance_model_id && settings && original) {
        await runtimeMutate("/api/v1/settings", linkedModelRequest(original, profile, key, settings.revision), "PATCH");
      } else {
        const { id, api_key_hint, instance_model_id, from_environment, is_default, disabled, priority, ...payload } =
          profile;
        await saveLLMProfile(
          {
            ...payload,
            priced: profile.input_micros !== undefined && profile.output_micros !== undefined,
            api_key: key.trim(),
          },
          id,
        );
      }
      edit();
      setTested({});
      setNotice(t("已保存，下次选模生效。", "Saved for subsequent model selections."));
    });
  }
  const fallbackModelId = activeFallbackModelId(catalog.items, catalog.usable, health);
  return (
    <ModuleCard
      tone="sky"
      title={t("回退排序", "Fallback order")}
      description={t(
        "首个可用模型为主模型，失败时依次回退。拖动后自动保存。",
        "Models are tried from top to bottom, skipping disabled ones. Drag to reorder. Changes save automatically.",
      )}
      actions={
        <Button size="sm" disabled={actionsDisabled} onClick={() => edit(blank)}>
          <Plus />
          {zh ? "新增模型" : "Add model"}
        </Button>
      }
    >
      {!draft && healthError && (
        <p role="alert" className="text-destructive">
          {t("健康状态暂不可用", "Health unavailable")}
        </p>
      )}
      {!draft && blocked && (
        <a href="/settings/?tab=roles" className="block w-fit underline">
          {t("重新绑定", "Rebind roles")}
        </a>
      )}
      {!draft && error && (
        <p role="alert" className="whitespace-pre-wrap break-all text-destructive text-sm">
          {error}
        </p>
      )}
      {!draft && notice && (
        <p role="status" className="break-words text-muted-foreground text-sm">
          {notice}
        </p>
      )}
      <Dialog
        open={!!draft}
        onOpenChange={(open) => {
          if (!open) closeDraft();
        }}
      >
        <DialogContent className="sm:max-w-3xl" aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>
              {draft?.id ? (zh ? "编辑模型 · " : "Edit model · ") + original?.name : zh ? "新增模型" : "Add model"}
            </DialogTitle>
          </DialogHeader>
          {draft && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                save(draft);
              }}
              className="text-sm"
            >
              <fieldset disabled={busy} className="space-y-4">
                {draft.from_environment && (
                  <p className="text-muted-foreground text-xs">
                    {t(
                      "环境配置导入 · 灰色字段由环境变量控制，修改后需重启服务。",
                      "Imported from environment · Change locked fields on the host and restart the service.",
                    )}
                  </p>
                )}
                <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
                  <label className="grid gap-1.5">
                    {labels.format}
                    <select
                      {...fieldProps("format")}
                      className={selectClass}
                      value={draft.format}
                      onChange={(e) => {
                        if (
                          (draft.thinking_type || draft.reasoning_effort || draft.max_tokens_field) &&
                          !confirm(
                            t(
                              "改变协议将重置思考、推理与输出兼容字段。继续？",
                              "Switch protocol and reset reasoning and compatibility fields?",
                            ),
                          )
                        )
                          return;
                        setDraft({
                          ...draft,
                          format: e.target.value as LLMProfile["format"],
                          thinking_type: locked("thinking_type") ? draft.thinking_type : "",
                          reasoning_effort: locked("reasoning_effort") ? draft.reasoning_effort : "",
                          max_tokens_field: locked("max_tokens_field") ? draft.max_tokens_field : "",
                        });
                        setOptions([]);
                      }}
                    >
                      {["openai", "openai-responses", "anthropic", "gemini"].map((f) => (
                        <option key={f}>{f}</option>
                      ))}
                    </select>
                  </label>
                  <label className="grid gap-1.5">
                    {labels.baseUrl}
                    <Input
                      {...fieldProps("base_url")}
                      value={draft.base_url ?? ""}
                      placeholder={zh ? "留空使用供应商默认地址" : "Provider default"}
                      onChange={(e) => {
                        setDraft({ ...draft, base_url: e.target.value });
                        setOptions([]);
                      }}
                    />
                  </label>
                  <label className="grid gap-1.5">
                    {labels.apiKey}
                    <Input
                      {...fieldProps("api_key")}
                      type="password"
                      autoComplete="new-password"
                      value={key}
                      placeholder={
                        reuse ? (zh ? "留空保留原密钥" : "Leave blank to keep") : zh ? "请输入密钥" : "Key required"
                      }
                      onChange={(e) => {
                        setKey(e.target.value);
                        setOptions([]);
                      }}
                    />
                  </label>
                  <label className="grid gap-1.5">
                    {labels.model}
                    <Input
                      {...fieldProps("model")}
                      list="upstream-models"
                      required
                      value={draft.model}
                      onChange={(e) =>
                        setDraft({
                          ...draft,
                          model: e.target.value,
                          name: !draft.id && (!draft.name || draft.name === draft.model) ? e.target.value : draft.name,
                        })
                      }
                    />
                  </label>
                  <datalist id="upstream-models">
                    {options.map((m) => (
                      <option key={m} value={m} />
                    ))}
                  </datalist>
                  <label className="grid gap-1.5">
                    {labels.profileName}
                    <Input
                      required
                      placeholder={draft.model || t("默认使用上游模型 ID", "Defaults to upstream ID")}
                      value={draft.name}
                      onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                    />
                  </label>
                </div>
                {original && !reuse && (
                  <p className="text-muted-foreground text-xs">
                    {zh ? "密钥不可用或连接信息已修改，请重新输入密钥。" : "Enter a key for this connection."}
                  </p>
                )}
                <details className="group rounded-lg border border-background/70 bg-background/75 p-3 dark:border-white/10 dark:bg-background/40">
                  <summary className="flex cursor-pointer list-none items-center gap-2 font-medium [&::-webkit-details-marker]:hidden">
                    <ChevronRight className="size-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-90" />
                    {zh ? "高级设置 · 推理、输出、限流与计价" : "Advanced · reasoning, output, limits and pricing"}
                  </summary>
                  <p className="mt-2 text-muted-foreground text-xs">
                    {t(
                      "留空时使用灰色默认值：上下文窗口 200K，输出上限 32768，每秒和每分钟限制为 0（不限制）。报价按整数美元／百万 token 成对填写，留空表示未定价，两个零表示免费。",
                      "Blank fields use the grey defaults: context 200K, max tokens 32768, and rate limits 0 (unlimited). Enter paired whole USD per million tokens. Blank means unpriced. Two zeros mean free.",
                    )}
                  </p>
                  <div className="mt-3 grid gap-3 md:grid-cols-3">
                    <label className="grid gap-1.5">
                      {zh ? "代理" : "Proxy"}
                      <Input
                        type={(draft.proxy ?? "").includes("@") ? "password" : "text"}
                        autoComplete={(draft.proxy ?? "").includes("@") ? "new-password" : "off"}
                        {...fieldProps("proxy")}
                        placeholder={
                          linked && settings?.fields.some((f) => f.key === modelSettingKey(linked, "proxy") && f.set)
                            ? t("已设置，留空保留", "Set · leave blank to keep")
                            : "http(s):// · socks5://"
                        }
                        value={draft.proxy ?? ""}
                        onChange={(e) => {
                          setDraft({ ...draft, proxy: e.target.value });
                          setOptions([]);
                        }}
                      />
                    </label>
                    {(
                      [
                        ["thinking_type", zh ? "思考模式" : "Thinking", ["enabled", "disabled"]],
                        ["reasoning_effort", zh ? "推理强度" : "Reasoning", ["low", "medium", "high", "xhigh", "max"]],
                        [
                          "max_tokens_field",
                          zh ? "输出上限字段" : "Token field",
                          ["max_tokens", "max_completion_tokens"],
                        ],
                      ] as const
                    )
                      .filter(
                        ([field]) =>
                          !!draft[field] ||
                          draft.format === "openai" ||
                          (field !== "max_tokens_field" && draft.format === "anthropic") ||
                          (field === "reasoning_effort" && draft.format === "openai-responses"),
                      )
                      .map(([field, title, choices]) => (
                        <label key={field} className="grid gap-1.5">
                          {title}
                          <select
                            className={selectClass}
                            {...fieldProps(field)}
                            value={draft[field] ?? ""}
                            onChange={(e) => setDraft({ ...draft, [field]: e.target.value })}
                          >
                            <option value="">{zh ? "默认" : "Default"}</option>
                            {choices.map((v) => (
                              <option key={v}>{v}</option>
                            ))}
                          </select>
                        </label>
                      ))}
                    {(
                      [
                        ["context_window_k", zh ? "上下文窗口 (K)" : "Context (K)"],
                        ["max_tokens", zh ? "输出上限" : "Max tokens"],
                        ["rate_per_second", zh ? "每秒请求数" : "Requests/s"],
                        ["rate_per_minute", zh ? "每分钟请求数" : "Requests/min"],
                        ["input_micros", zh ? "输入单价 (USD/1M tokens)" : "Input (USD/1M tokens)"],
                        ["output_micros", zh ? "输出单价 (USD/1M tokens)" : "Output (USD/1M tokens)"],
                      ] as const
                    ).map(([field, title]) => (
                      <label key={field} className="grid gap-1.5">
                        {title}
                        <Input
                          type="number"
                          min="0"
                          step={field.startsWith("rate") ? "any" : 1}
                          {...fieldProps(field)}
                          placeholder={
                            field in llmAdvancedMetricDefaults
                              ? llmAdvancedMetricDefaults[field as keyof typeof llmAdvancedMetricDefaults]
                              : undefined
                          }
                          value={llmAdvancedMetricValue(field, draft[field])}
                          onChange={(e) =>
                            setDraft({ ...draft, [field]: e.target.value === "" ? undefined : Number(e.target.value) })
                          }
                        />
                      </label>
                    ))}
                    <label className="flex min-h-9 items-center gap-2">
                      <input
                        type="checkbox"
                        checked={draft.streaming ?? true}
                        onChange={(e) => setDraft({ ...draft, streaming: e.target.checked })}
                      />
                      {zh ? "流式输出" : "Streaming"}
                    </label>
                    {!draft.is_default && catalog.items.length > 0 && (
                      <label className="flex min-h-9 items-center gap-2">
                        <input
                          type="checkbox"
                          checked={draft.pool_exclude}
                          onChange={(e) => setDraft({ ...draft, pool_exclude: e.target.checked })}
                        />
                        {zh ? "仅手动使用" : "Manual only"}
                      </label>
                    )}
                  </div>
                </details>
                <p className="text-muted-foreground text-xs">
                  {t(
                    "测试草稿会发送一次请求，可能计费，不保存修改。",
                    "Draft tests send a potentially billable request without saving.",
                  )}
                </p>
                {blocked && (
                  <a href="/settings/?tab=roles" className="block underline">
                    {t("重新绑定", "Rebind roles")}
                  </a>
                )}
                {error && (
                  <p role="alert" className="whitespace-pre-wrap break-all text-destructive text-sm">
                    {error}
                  </p>
                )}
                {notice && (
                  <p role="status" className="break-words text-muted-foreground text-sm">
                    {notice}
                  </p>
                )}
                <DialogFooter className="flex-wrap sm:justify-between">
                  <div className="flex flex-wrap gap-2">
                    {!linked && (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={Boolean(draft.disabled) || !canCall}
                        onClick={() =>
                          void run(async () => {
                            const models = (await fetchUpstreamLLMModels(connection)).models ?? [];
                            setOptions(models);

                            setNotice(
                              zh
                                ? `已拉取 ${models.length} 个模型，请在模型名称中选择。`
                                : `${models.length} models loaded`,
                            );
                          }, false)
                        }
                      >
                        {labels.fetchModels}
                      </Button>
                    )}
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={Boolean(draft.disabled) || !canCall || !draft.model.trim()}
                      onClick={() =>
                        void run(async () => {
                          if (linked && settings && original) {
                            const { changes, revision } = linkedModelRequest(original, draft, key, settings.revision);
                            await runtimeMutate("/api/v1/settings/test", { changes, revision, model: linked });
                            setNotice(t("连接成功", "Connected"));
                            return;
                          }
                          const result = await testLLMDraft(draftRequest(draft, key));
                          setNotice(`${zh ? "连接成功" : "Connected"} · ${result.latency_ms} ms`);
                        }, false)
                      }
                    >
                      {labels.testDraft}
                    </Button>
                  </div>
                  <div className="flex flex-wrap justify-end gap-2">
                    <Button type="button" variant="outline" size="sm" onClick={closeDraft}>
                      {copy.cancel}
                    </Button>
                    <Button
                      type="submit"
                      size="sm"
                      disabled={
                        !canCall ||
                        !draft.name.trim() ||
                        !draft.model.trim() ||
                        (draft.input_micros === undefined) !== (draft.output_micros === undefined)
                      }
                    >
                      {copy.save}
                    </Button>
                  </div>
                </DialogFooter>
              </fieldset>
            </form>
          )}
        </DialogContent>
      </Dialog>
      <ModelOrder
        items={catalog.items}
        usable={catalog.usable}
        disabled={actionsDisabled}
        onReorder={(before, order) => void run(() => setLLMOrder(before, order))}
        rowClassName={(p) => {
          if (p.disabled) return undefined;
          const level = modelHealthAlertLevel(health.find((h) => h.profile_id === p.id));
          if (level === "open") {
            return "border-red-500/45 bg-red-500/[0.04] dark:border-red-400/45 dark:bg-red-500/[0.08]";
          }
          if (level === "fallback" || fallbackModelId === p.id) {
            return "border-amber-500/45 bg-amber-500/[0.04] dark:border-amber-400/45 dark:bg-amber-500/[0.08]";
          }
          return undefined;
        }}
      >
        {(p, primary) => {
          const usable = catalog.usable.includes(p.id);
          const configured = !!p.instance_model_id && catalog.instances.includes(p.instance_model_id);
          const state = health.find((h) => h.profile_id === p.id);
          const open = state?.open;
          const alertLevel = modelHealthAlertLevel(state);
          const isFallbackActive = !p.disabled && fallbackModelId === p.id;
          const toggleLabel = `${p.disabled ? t("启用", "Enable") : t("禁用", "Disable")} ${p.name}`;
          return (
            <>
              <div className="mr-auto min-w-0 space-y-1">
                <div className="flex flex-wrap items-center gap-2">
                  <strong className="break-all text-sm">{p.name}</strong>
                  <Badge variant="outline">
                    {p.from_environment
                      ? t("环境配置导入", "Imported from environment")
                      : p.instance_model_id && !configured
                        ? t("来源已停用", "Source disabled")
                        : t("Web 配置", "Web configuration")}
                  </Badge>
                  {primary && <Badge>{zh ? "主模型" : "Primary"}</Badge>}
                  {!p.disabled && !usable && <Badge variant="destructive">{zh ? "配置不可用" : "Unavailable"}</Badge>}
                  {open && <Badge variant="destructive">{zh ? "熔断中" : "Circuit open"}</Badge>}
                  {alertLevel === "fallback" && (
                    <Badge
                      variant="outline"
                      className="border-amber-500/50 bg-amber-500/15 text-amber-800 dark:border-amber-400/50 dark:bg-amber-500/20 dark:text-amber-300"
                    >
                      {state && state.trips > 0 ? t("曾熔断", "Recently tripped") : t("失败回退", "Failing over")}
                    </Badge>
                  )}
                  {isFallbackActive && (
                    <Badge
                      variant="outline"
                      className="border-amber-500/50 bg-amber-500/15 text-amber-800 dark:border-amber-400/50 dark:bg-amber-500/20 dark:text-amber-300"
                    >
                      {t("当前回退", "Active fallback")}
                    </Badge>
                  )}
                </div>
                {tested[p.id] !== undefined && (
                  <p>
                    {t("最近测试通过", "Last test passed")} · {tested[p.id]} ms
                  </p>
                )}
                {state && alertLevel !== "none" && (
                  <p
                    role="alert"
                    className={cn(
                      "flex w-fit max-w-full items-start gap-1.5 break-all rounded-md border px-2 py-1 font-medium",
                      alertLevel === "open"
                        ? "border-red-500/45 bg-red-500/10 text-red-700 dark:border-red-400/45 dark:bg-red-500/15 dark:text-red-400"
                        : "border-amber-500/50 bg-amber-500/10 text-amber-800 dark:border-amber-400/45 dark:bg-amber-500/15 dark:text-amber-300",
                    )}
                  >
                    <AlertTriangle className="mt-0.5 size-3.5 shrink-0" aria-hidden="true" />
                    <span className="min-w-0">
                      {t("连续失败", "Failures")} {state.fails} · {t("熔断次数", "Trips")} {state.trips}
                      {open && state.open_until
                        ? ` · ${t("冷却至", "Cooldown until")} ${new Date(state.open_until).toLocaleString()}`
                        : ""}
                      {state.last_error ? ` · ${state.last_error}` : ""}
                    </span>
                  </p>
                )}
                <p className="break-all text-muted-foreground">
                  {[p.format, p.model, p.base_url].filter(Boolean).join(" · ")}
                </p>
              </div>
              <fieldset disabled={actionsDisabled} className="flex min-w-0 flex-wrap items-center gap-1">
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!!p.instance_model_id && !configured}
                  onClick={() => edit(p)}
                >
                  {zh ? "编辑" : "Edit"}
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!usable}
                  onClick={() =>
                    void run(async () => {
                      setTested((old) => {
                        const next = { ...old };
                        delete next[p.id];
                        return next;
                      });
                      const r = await testLLMProfile(p.id);
                      setTested((old) => ({ ...old, [p.id]: r.latency_ms ?? 0 }));
                      setNotice(`${p.name + (zh ? " 连接成功" : " connected")} · ${r.latency_ms} ms`);
                    })
                  }
                >
                  {copy.test}
                </Button>
                {open && (
                  <Button size="sm" variant="secondary" onClick={() => void run(() => resetLLMHealth(p.id))}>
                    {labels.resetCircuit}
                  </Button>
                )}
                {!p.is_default && !primary && !configured && (
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => {
                      void run(async () => {
                        if (
                          await approve(
                            `${t("删除模型连接？", "Delete model connection?")} ${p.name}`,
                            [p.name, p.model],
                            true,
                          )
                        )
                          await deleteLLMProfile(p.id);
                      });
                    }}
                  >
                    {copy.delete}
                  </Button>
                )}
                <label
                  htmlFor={`model-enabled-${p.id}`}
                  className="ml-3 flex cursor-pointer items-center gap-2 text-muted-foreground"
                >
                  <Switch
                    id={`model-enabled-${p.id}`}
                    aria-label={toggleLabel}
                    title={toggleLabel}
                    disabled={actionsDisabled}
                    checked={!p.disabled}
                    onCheckedChange={(enabled) => void run(() => setLLMDisabled(p.id, !enabled))}
                  />
                  {p.disabled ? t("已禁用", "Disabled") : t("已启用", "Enabled")}
                </label>
              </fieldset>
            </>
          );
        }}
      </ModelOrder>
      {catalog.items.length > 0 && (
        <p className="text-muted-foreground text-xs">
          {t("测试连接可能产生费用。", "Connection tests may incur charges.")}
        </p>
      )}
    </ModuleCard>
  );
}
