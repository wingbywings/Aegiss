"use client";
import { useState } from "react";

import { ModuleCard, ModuleRow } from "@/components/console/detail-layout";
import { Button } from "@/components/ui/button";
import { RuntimeAPIError, runtimeMutate } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";

import { AgentMCP } from "./agent-mcp";
import { AgentSkills } from "./agent-skills";
import { AgentTools, useRoleTitles } from "./agent-tools";
import { usePanel, useText } from "./common";
import { selectClass } from "./credential-panel";

type Role = {
  key: string;
  version: number;
  model: string;
  model_locked: boolean;
  thinking_disabled: boolean;
};
type Data = { items: Role[] };

export function RoleModels() {
  const t = useText();
  const titles = useRoleTitles();
  const [mcpRole, showMCP] = useState("");
  const [skillsRole, showSkills] = useState("");
  const [toolRole, showTools] = useState("");
  const path = "/api/v1/role-models";
  const { data: roles, status, refresh, replace } = usePanel<Data>(path);
  const catalog = usePanel<{ model: string; models: string[]; excluded?: string[] }>("/api/v1/models");
  const [edits, set] = useState<Record<string, Role>>({});
  const [error, fail] = useState("");
  const [saved, notice] = useState(false);
  const [busy, setBusy] = useState(false);
  const changes = Object.values(edits);
  useDraftGuard(changes.length > 0);
  if (!roles || !catalog.data)
    return (
      <>
        {status}
        {catalog.status}
      </>
    );
  const { models, model: primary, excluded } = catalog.data;
  const { items } = roles;
  const original = Object.fromEntries(items.map((r) => [r.key, r]));
  const current = { ...original, ...edits };
  function modify(row: Role) {
    const next = { ...edits };
    const old = original[row.key];
    if (
      row.model === old.model &&
      row.model_locked === old.model_locked &&
      (row.thinking_disabled !== false) === (old.thinking_disabled !== false)
    )
      delete next[row.key];
    else next[row.key] = row;
    set(next);
    notice(false);
    fail("");
  }
  const conflicts = changes.filter((r) => r.version !== (original[r.key]?.version ?? 0));
  async function save() {
    if (!changes.length || busy) return;
    setBusy(true);
    fail("");
    try {
      const result = await runtimeMutate<Data>(path, { items: changes }, "PATCH");
      replace({ items: [...items.filter((r) => !edits[r.key]), ...result.items] });
      set({});
      notice(true);
    } catch (e) {
      fail(
        e instanceof RuntimeAPIError && [409, 412].includes(e.status)
          ? t(
              "角色版本有变化，未保存任何行。重新读取后核对修改。",
              "Roles changed. No rows saved. Reload and review changes.",
            )
          : t("保存失败，已保留修改。", "Could not save. Your changes are kept."),
      );
    } finally {
      setBusy(false);
    }
  }
  function row(k: Role["key"]) {
    const r = current[k];
    if (!r) return null;
    const invalid = !!r.model && !models.includes(r.model);
    const title = titles[k];
    const draftsOnly = k === "memory";
    const hasThinkingToggle = k === "memory" || k === "research_planner";
    const lockLabel = t("固定使用此模型", "Use only this model");
    const thinkingLabel = t("关闭思考模式", "Disable thinking");
    return (
      <ModuleRow key={k} className="space-y-2">
        <div className="grid grid-cols-[1fr_auto] items-center gap-2 xl:grid-cols-[minmax(8rem,12rem)_minmax(8rem,1fr)_auto_auto_4rem] xl:gap-3">
          <strong className="col-span-2 xl:col-span-1">
            {title}
            {edits[k] ? " *" : ""}
          </strong>
          <select
            aria-label={title + t(" 模型", " model")}
            className={`${selectClass} col-span-2 min-w-0 xl:col-span-1`}
            value={r.model}
            onChange={(e) => {
              const model = e.target.value;
              modify({ ...r, model, model_locked: !!model && r.model_locked });
            }}
          >
            <option value="">{t("全局默认", "Global default")}</option>
            {invalid && (
              <option value={r.model}>
                {r.model} · {t("失效", "Unavailable")}
              </option>
            )}
            {models.map((m) => (
              <option value={m} key={m}>
                {m}
                {excluded?.includes(m) ? t("（仅手动）", " (manual only)") : ""}
              </option>
            ))}
          </select>
          <label className="flex min-h-8 items-center gap-2 has-disabled:text-muted-foreground">
            <input
              type="checkbox"
              className="size-4 accent-primary"
              aria-label={`${title} ${lockLabel}`}
              disabled={!r.model}
              checked={r.model_locked}
              onChange={(e) => modify({ ...r, model_locked: e.target.checked })}
            />
            {lockLabel}
          </label>
          <div className="col-span-2 flex flex-wrap items-center gap-2 xl:col-span-1">
            {draftsOnly ? (
              <span className="text-center text-muted-foreground text-xs">{t("无会话工具", "No session tools")}</span>
            ) : (
              <Button
                size="sm"
                variant="outline"
                aria-label={title + t(" 配置工具", " Configure tools")}
                onClick={() => showTools(k)}
              >
                {t("配置工具", "Configure tools")}
              </Button>
            )}
            <Button
              size="sm"
              variant="outline"
              aria-label={title + t(" MCP 服务", " MCP services")}
              disabled={draftsOnly}
              onClick={() => showMCP(k)}
            >
              {t("MCP 服务", "MCP services")}
            </Button>
            <Button
              size="sm"
              variant="outline"
              aria-label={title + t(" 技能", " Skills")}
              disabled={draftsOnly}
              onClick={() => showSkills(k)}
            >
              {t("技能", "Skills")}
            </Button>
          </div>
          {edits[k] && (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                const next = { ...edits };
                delete next[k];
                set(next);
              }}
            >
              {t("撤销", "Undo")}
            </Button>
          )}
        </div>
        {hasThinkingToggle && (
          <label className="flex min-h-8 items-center gap-2">
            <input
              type="checkbox"
              className="size-4 accent-primary"
              aria-label={`${title} ${thinkingLabel}`}
              checked={r.thinking_disabled !== false}
              onChange={(e) => modify({ ...r, thinking_disabled: e.target.checked })}
            />
            {thinkingLabel}
          </label>
        )}
        {invalid && (
          <p className="text-destructive text-xs">{t("绑定失效，请重新选择", "Model unavailable. Select another.")}</p>
        )}
        {conflicts.some((c) => c.key === k) && (
          <div role="alert" className="flex flex-wrap items-center gap-2">
            {t("版本冲突，当前模型", "Conflict. Current model")} · {original[k]?.model || primary}
            <Button size="sm" variant="outline" onClick={() => modify({ ...r, version: original[k].version })}>
              {t("核对后保留我的修改", "Keep my edit after review")}
            </Button>
          </div>
        )}
      </ModuleRow>
    );
  }
  return (
    <ModuleCard
      tone="violet"
      title={t("全局角色模型", "Global role models")}
      description={t(
        "内置角色的模型、工具和技能授权由所有领域共用。MCP 服务还受可用范围限制。未锁定的对话角色可在新建会话时另选模型。领域自建 Agent 在「领域管理」中配置。",
        "Built-in roles share models, tools and skills. MCP access also depends on the service’s domain scope. Unlocked chats can select a different model. Manage custom agents in Domain management.",
      )}
    >
      <p className="text-muted-foreground">
        {t("全局默认", "Global default")} · {primary || t("无可用模型", "No model available")}　
        {t(
          "未勾选时，调用失败会按全局顺序回退。固定后，模型不可用时该角色将无法运行。",
          "Unchecked roles use the global fallback order. A role with a fixed model stops if that model is unavailable.",
        )}
      </p>
      {!models.length && (
        <a href="/settings/?tab=llm" className="block w-fit underline">
          {t("添加模型", "Add a model")}
        </a>
      )}
      <fieldset className="min-w-0 space-y-2" disabled={busy}>
        {Object.keys(titles).map(row)}
      </fieldset>
      {mcpRole && <AgentMCP path={path + "/" + mcpRole + "/mcp"} title={titles[mcpRole]} onClose={() => showMCP("")} />}
      {skillsRole && (
        <AgentSkills
          path={path + "/" + skillsRole + "/skills"}
          title={titles[skillsRole]}
          onClose={() => showSkills("")}
        />
      )}
      {toolRole && <AgentTools role={toolRole} onClose={() => showTools("")} />}
      {error && (
        <div role="alert" className="flex flex-wrap items-center gap-2">
          {error} {conflicts.map((c) => titles[c.key]).join(" · ")}
          {status}
          <Button size="sm" variant="outline" onClick={refresh}>
            {t("重新读取", "Reload")}
          </Button>
        </div>
      )}
      {saved && <p role="status">{t("已保存。下次角色选模时生效。", "Saved for the next model selection.")}</p>}
      {!!changes.length && (
        <div className="sticky bottom-2 z-10 flex flex-wrap items-center gap-2 rounded-xl border bg-card p-2 shadow-md">
          {changes.length} {t("项修改", "changes")}
          <Button
            disabled={busy || !!conflicts.length || changes.some((r) => r.model && !models.includes(r.model))}
            onClick={save}
          >
            {t("保存角色模型", "Save role models")}
          </Button>
          <Button disabled={busy} variant="outline" onClick={() => set({})}>
            {t("放弃修改", "Discard")}
          </Button>
        </div>
      )}
    </ModuleCard>
  );
}
