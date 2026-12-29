"use client";

import { useEffect, useState } from "react";

import { moduleInsetClass, SearchField } from "@/components/console/detail-layout";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { type ChatAgent, RuntimeAPIError, runtimeMutate } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";
import { cn } from "@/lib/utils";

import { skillBindingsChannel } from "./agent-skills";
import { usePanel, useText } from "./common";
import { selectClass } from "./credential-panel";

type Choice = {
  key: string;
  name: string;
  description?: string;
  group: string;
  supported_by?: string[];
  unavailable?: "role" | "automatic" | "skill";
  default_off?: boolean;
  required_skill?: string;
};
type Catalog = {
  revision: number;
  agent: string;
  catalog: Choice[];
  tools: string[] | null;
};

const labels: Record<string, string> = {
  Read: "读取文件",
  Write: "写入文件",
  Edit: "替换文件内容",
  MultiEdit: "批量编辑文件",
  LS: "列出目录",
  Glob: "按路径查找文件",
  Grep: "搜索文件内容",
  Bash: "执行命令",
  sleep: "等待",
  WebFetch: "读取网页",
  web_search: "联网搜索",
  TodoWrite: "管理待办",
  Compress: "压缩上下文（需启用 Noa）",
  SearchExtraTools: "搜索按需加载的工具和参数",
  ExecuteExtraTool: "调用已解锁的按需工具",
  domain_library: "查询成果库",
  domain_knowledge: "召回领域记忆（需开启记忆召回）",
  graph_overview: "概览任务图",
  read_graph: "读取任务图",
  node_detail: "查看节点详情",
  create_goal: "添加目标",
  prove_goal: "用证据核验目标",
  create_intent: "派发意图",
  record_fact: "记录事实",
  add_hint: "补充提示",
  add_constraint: "添加约束",
  get_worker_output: "查看执行结果",
  get_worker_trace: "查看执行轨迹",
  get_task_status: "查看任务状态",
  update_task: "修改任务目标或描述",
  revise_and_restart: "修订并重启任务",
  list_worker_traces: "列出执行轨迹",
  search_all_worker_traces: "搜索执行轨迹",
  kill_worker: "终止执行者",
  steer_worker: "指导执行者",
  set_goals: "拆分目标",
  set_constraints: "提取约束",
  list_tasks: "查看任务列表",
  spawn_task: "创建任务",
  get_task_graph: "查看任务图",
  pause_task: "暂停任务",
  resume_task: "恢复任务",
  cancel_task: "取消任务",
  restart_task: "重启任务",
  resize_task: "调整并发数",
  add_task_goal: "追加目标",
  add_task_hint: "补充任务提示",
  control_worker: "管理执行者",
  create_chat_agent: "新建对话 Agent",
  inspect_platform: "查看平台配置",
  get_domain_overview: "查看领域概览",
  get_task_detail: "查看任务详情",
  list_task_files: "列出任务文件",
  read_task_file: "读取任务文件",
  copy_task_files: "复制任务文件到会话",
  list_research_series: "列出连续研究",
  get_research_series: "查看连续研究详情",
  create_research_series: "创建连续研究",
  polymarket_market: "Polymarket 公开行情与市场研究（只读）",
  polymarket_portfolio: "Polymarket 账户持仓与订单预览（只读）",
  polymarket_trade: "Polymarket 下单交易与链上操作（写操作）",
  kalshi_market: "Kalshi 公开行情与市场研究（只读）",
  kalshi_portfolio: "Kalshi 账户持仓与订单预览（只读）",
  kalshi_trade: "Kalshi 下单交易与订单管理（写操作）",
  wdk_market: "WDK 公开链上查询（只读）",
  wdk_portfolio: "WDK 钱包余额与交易预估（只读）",
  wdk_trade: "WDK 转账、兑换与跨链（写操作）",
  wdk_wallet: "WDK 消息签名与合约交易（写操作）",
};

export function useRoleTitles(): Record<string, string> {
  const t = useText();
  return {
    main: t("主会话（Main）", "Main"),
    goals: t("目标拆解（Goals）", "Goals"),
    planner: t("规划者（Planner）", "Planner"),
    worker: t("执行者（Worker）", "Worker"),
    auto: t("技术专家（Auto）", "Technical expert"),
    assistant: t("通用助手（Assistant）", "General assistant"),
    research_planner: t("研究规划助手", "Research planning agent"),
    memory: t("记忆管理助手（Memory）", "Memory agent"),
  };
}

type ToolScope = { onClose: () => void } & (
  | { project: string; agent: ChatAgent; role?: never }
  | { role: string; project?: never; agent?: never }
);

export function AgentTools({ project, agent, role, onClose }: ToolScope) {
  const t = useText();
  const path = agent
    ? `/api/v1/projects/${project}/session-tools?agent=${encodeURIComponent(agent.key)}`
    : `/api/v1/role-models/${encodeURIComponent(role)}/tools`;
  const { data, status, replace, refresh } = usePanel<Catalog>(path);
  const [draft, setDraft] = useState<{ tools: string[] | null }>();
  const [query, search] = useState("");
  const [filter, setFilter] = useState("all");
  const [busy, wait] = useState(false);
  const [note, notice] = useState("");
  const dirty = draft !== undefined;
  useDraftGuard(dirty, !role);
  const names = useRoleTitles();
  useEffect(() => {
    if (typeof BroadcastChannel === "undefined") return;
    const channel = new BroadcastChannel(skillBindingsChannel);
    const onMessage = () => refresh();
    channel.addEventListener("message", onMessage);
    return () => {
      channel.removeEventListener("message", onMessage);
      channel.close();
    };
  }, [refresh]);
  function panel(content: React.ReactNode) {
    return (
      <Dialog
        open
        onOpenChange={(open) => {
          if (!open && !busy && (!dirty || confirm(t("放弃尚未保存的工具修改？", "Discard unsaved tool changes?"))))
            onClose();
        }}
      >
        <DialogContent className="sm:max-w-4xl" aria-describedby={undefined}>
          <DialogTitle className="pr-8 [overflow-wrap:anywhere]">
            {agent
              ? `${agent.name} @${agent.key} · ${t("配置工具", "Configure tools")}`
              : `${names[role]} · ${t("全局工具", "Global tools")}`}
          </DialogTitle>
          <section className="space-y-3 min-w-0 [overflow-wrap:anywhere]">{content}</section>
        </DialogContent>
      </Dialog>
    );
  }
  const groups: Record<string, string> = {
    role: t("当前角色工具", "Current role tools"),
    workspace: t("工作区与通用工具", "Workspace & general"),
    domain: t("领域资源", "Domain resources"),
    skill: t("技能专属工具", "Skill tools"),
    automatic: t("按需调用入口", "Deferred tool access"),
    other: t("其他角色工具", "Other roles’ tools"),
  };
  const reasons = {
    disabled: t("已停用", "Disabled"),
    role: t("当前角色不支持", "Unsupported for this role"),
    automatic: t("自动", "Automatic"),
    skill: t("需先关联技能", "Requires skill"),
  };
  function groupOf(c: Choice) {
    return c.unavailable === "role" && c.group === "role" ? "other" : c.group;
  }
  function supportedBy(c: Choice) {
    return c.supported_by?.map((key) => names[key === "mainagent" ? "main" : key]?.split("（")[0] ?? key).join(" · ");
  }
  if (!data) return panel(status);
  const all = data.catalog.filter((c) => !c.unavailable).map((c) => c.key);
  const defaults = data.catalog.filter((c) => !c.unavailable && !c.default_off).map((c) => c.key);
  const selection = (draft ?? data).tools;
  const selected = new Set(selection ?? defaults);
  const current = all.filter((key) => selected.has(key));
  function checked(c: Choice) {
    return !c.unavailable && selected.has(c.key);
  }
  const term = query.trim().toLowerCase();
  const filtered = data.catalog.filter((c) => {
    if (filter === "available" && c.unavailable) return false;
    if (filter === "selected" && !checked(c)) return false;
    return [c.name, labels[c.name], c.description, groups[groupOf(c)], supportedBy(c), ...(c.supported_by ?? [])]
      .join(" ")
      .toLowerCase()
      .includes(term);
  });
  const missing = [];
  if (data.agent === "planner") missing.push("create_intent", "prove_goal");
  if (data.agent === "worker") missing.push("record_fact");
  function edit(keys: string[] | null) {
    notice("");
    setDraft({ tools: keys });
  }
  async function save() {
    if (!data || busy || !dirty) return;
    wait(true);
    try {
      replace(
        await runtimeMutate<Catalog>(
          path,
          selection === null ? { reset: true } : { tools: current },
          "PUT",
          data.revision,
        ),
      );
      setDraft(undefined);
      notice(t("工具设置已保存。", "Tool settings saved."));
    } catch (e) {
      notice(
        e instanceof RuntimeAPIError && [409, 412, 422].includes(e.status)
          ? t("配置或工具目录已变化，请重新加载后核对。", "The catalog or settings changed. Reload and review.")
          : t("保存失败，请重试。", "Save failed. Please retry."),
      );
    } finally {
      wait(false);
    }
  }
  return panel(
    <>
      <div className="sticky top-0 z-10 flex flex-wrap items-center gap-2 bg-popover py-1">
        <Badge variant="outline">
          {selection === null ? t("跟随默认", "Defaults") : t("指定名单", "Fixed list")} · {t("已选", "Selected")}{" "}
          {current.length}/{all.length}
        </Badge>
        <Button className="ml-auto" size="sm" disabled={!dirty || busy} onClick={() => void save()}>
          {role ? t("保存全局工具", "Save global tools") : t("保存设置", "Save settings")}
        </Button>
      </div>
      {status}
      {note && (
        <div role="status" className="flex flex-wrap items-center gap-2">
          {note}
          {dirty && (
            <Button
              size="xs"
              variant="outline"
              onClick={() => {
                setDraft(undefined);
                notice("");
                refresh();
              }}
            >
              {t("重新加载", "Reload")}
            </Button>
          )}
        </div>
      )}
      <p className="text-xs font-medium">
        {role
          ? t(
              "所有领域共用这份工具名单。MCP 服务在角色旁单独配置。",
              "All domains share this tool list. Manage MCP services separately next to each role.",
            )
          : t(
              "工具设置仅对当前领域的此 Agent 生效。MCP 服务和技能需单独配置。",
              "These tools apply only to this agent in this domain. Configure MCP services and skills separately.",
            )}
      </p>
      <p className="text-xs text-muted-foreground">
        {t(
          "下方列出所有 Agent 的内置工具。保存后仅启用当前角色勾选的工具。跟随默认时，新增的可用工具会自动勾选。",
          "Built-in tools for all agents are listed. Save to enable only the checked tools for this role. Defaults include new eligible tools.",
        )}
      </p>
      {missing.some((key) => !selected.has(key)) && (
        <p role="alert" className="text-xs text-amber-700 dark:text-amber-400">
          {t(
            "关闭派工、核验或事实记录工具可能导致任务无法自动完成。",
            "Disabling dispatch, proof or fact recording may prevent automatic completion.",
          )}
        </p>
      )}
      <fieldset disabled={busy} className="space-y-4 min-w-0">
        <div className="flex gap-2 flex-wrap items-center">
          <select
            className={cn(selectClass, "h-8 max-w-40")}
            aria-label={t("筛选工具", "Filter tools")}
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          >
            <option value="all">
              {t("全部工具", "All tools")} ({data.catalog.length})
            </option>
            <option value="available">
              {t("当前可选", "Selectable")} ({all.length})
            </option>
            <option value="selected">
              {t("已勾选", "Checked")} ({data.catalog.filter(checked).length})
            </option>
          </select>
          <SearchField
            className="min-w-36 flex-1 [&_input]:h-8"
            placeholder={t("搜索工具或角色", "Find tools or roles")}
            value={query}
            onChange={(e) => search(e.target.value)}
          />
          <Button size="xs" variant="outline" onClick={() => edit(all)}>
            {t("全选可用", "Select all available")}
          </Button>
          <Button size="xs" variant="outline" onClick={() => edit([])}>
            {t("全部清空", "Clear all")}
          </Button>
          <Button size="xs" variant="outline" disabled={selection === null} onClick={() => edit(null)}>
            {t("恢复默认", "Use defaults")}
          </Button>
        </div>
        {Object.entries(groups).map(([group, title]) => {
          const items = filtered.filter((c) => groupOf(c) === group);
          if (!items.length) return null;
          return (
            <div key={group} className="space-y-2">
              <h3 className="font-medium text-muted-foreground text-xs tracking-wide">
                {title} · {items.filter(checked).length}/{items.length}
              </h3>
              {group === "automatic" && (
                <p className="text-xs text-muted-foreground">
                  {t(
                    "会话加载已授权的 MCP 工具时，自动启用这两个入口。",
                    "Both entry points are enabled automatically when the session loads selected MCP tools.",
                  )}
                </p>
              )}
              <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3">
                {items.map((c) => (
                  <label
                    key={c.key}
                    className={cn(
                      moduleInsetClass,
                      "flex cursor-pointer gap-2 p-2.5 transition-colors hover:bg-muted/50 has-checked:border-primary/50 has-checked:bg-primary/5 has-disabled:cursor-not-allowed has-disabled:bg-muted/40 has-disabled:opacity-60",
                    )}
                    title={c.description}
                  >
                    <input
                      type="checkbox"
                      className="mt-1 self-start"
                      aria-label={c.name}
                      checked={checked(c)}
                      disabled={!!c.unavailable}
                      onChange={(e) =>
                        edit(e.target.checked ? [...current, c.key] : current.filter((k) => k !== c.key))
                      }
                    />
                    <span className="min-w-0 space-y-1 text-xs">
                      <span className="block font-mono font-medium">
                        {c.name}{" "}
                        {c.unavailable && group !== "other" && (
                          <Badge variant="outline">
                            {c.unavailable === "skill" && c.required_skill
                              ? t(`需先关联 ${c.required_skill} 技能`, `Link ${c.required_skill} skill first`)
                              : reasons[c.unavailable]}
                          </Badge>
                        )}{" "}
                      </span>
                      {c.supported_by?.length ? (
                        <span className="block text-muted-foreground">{supportedBy(c)}</span>
                      ) : null}
                      <span className="line-clamp-2 text-muted-foreground">
                        {t(
                          labels[c.name] ?? c.description ?? "",
                          c.description ?? "Compress context when Noa is enabled",
                        )}
                      </span>
                    </span>
                  </label>
                ))}
              </div>
            </div>
          );
        })}
        {!filtered.length && <p className="text-muted-foreground">{t("没有匹配的工具。", "No matching tools.")}</p>}
      </fieldset>
    </>,
  );
}
