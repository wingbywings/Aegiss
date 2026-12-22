export type ResearchDiffItem = {
  product_id: string;
  product_name?: string;
  metric_name?: string;
  metric_id?: string;
  kind: string;
  old_value?: unknown;
  new_value?: unknown;
  absolute?: string;
  percent?: string;
  reason?: string;
  new_status?: string;
  old_source?: string;
  new_source?: string;
  old_receipts?: number[];
  new_receipts?: number[];
  old_collected_at?: string;
  new_collected_at?: string;
};

export const RESEARCH_DIFF_PAGE_SIZE = 10;
const LONG_VALUE_CHARS = 80;

export function filterResearchDiffItems(items: ResearchDiffItem[], productOrMetric: string, kind: string) {
  const query = productOrMetric.trim().toLowerCase();
  return items.filter((item) => {
    if (kind && item.kind !== kind) return false;
    if (!query) return true;
    return `${item.product_id} ${item.metric_id ?? ""} ${item.product_name ?? ""} ${item.metric_name ?? ""}`
      .toLowerCase()
      .includes(query);
  });
}

export function formatResearchValue(value: unknown) {
  if (value == null || value === "") return "—";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  try {
    return JSON.stringify(value);
  } catch {
    return String(value);
  }
}

export function researchValueLines(text: string) {
  const parts = text
    .split(/\s*;\s*/)
    .map((part) => part.trim())
    .filter(Boolean);
  return parts.length >= 3 ? parts : [text];
}

export function isLongResearchValue(text: string) {
  return text.length > LONG_VALUE_CHARS || researchValueLines(text).length > 1 || text.includes("\n");
}

export function formatResearchReceipts(ids: number[]) {
  return ids.map((id) => `#${id}`).join(", ");
}

export function paginateResearchDiffItems<T>(items: T[], page: number, size = RESEARCH_DIFF_PAGE_SIZE) {
  const pages = Math.max(1, Math.ceil(items.length / size) || 1);
  const current = Math.min(Math.max(0, page), pages - 1);
  return {
    page: current,
    pages,
    size,
    total: items.length,
    items: items.slice(current * size, current * size + size),
  };
}

export function researchStatusLabel(status: string, zh: boolean) {
  const labels: Record<string, [string, string]> = {
    draft: ["待补证", "Needs evidence"],
    validated: ["已校验", "Validated"],
    accepted: ["已验收", "Accepted"],
    confirmed: ["正式基线", "Official baseline"],
    rejected: ["已拒绝", "Rejected"],
    withdrawn: ["已撤回", "Withdrawn"],
    failed: ["失败", "Failed"],
  };
  const pair = labels[status];
  if (!pair) return status;
  return zh ? pair[0] : pair[1];
}

export function changeLabel(kind: string, zh: boolean) {
  const names: Record<string, string> = {
    added: "新增",
    removed: "移除",
    unchanged: "无变化",
    increase: "上升",
    decrease: "下降",
    changed: "变化",
    text_changed: "内容变化",
    scope: "范围调整",
    caliber: "比较口径变化",
    not_returned: "未返回",
    renamed: "更名",
    unverified: "未核实",
    missing: "缺失",
    inaccessible: "无法访问",
    not_applicable: "不适用",
    verified: "已核实",
    zero: "零值",
  };
  return zh ? (names[kind] ?? kind) : kind.replaceAll("_", " ");
}

export type ResearchIssue = { message: string; path?: string; code?: string };
export function issueLabel(issue: ResearchIssue, zh: boolean) {
  const fixes: Record<string, string> = {
    invalid_name: "补全对象或指标名称",
    invalid_status: "检查观测状态",
    invalid_id: "核对对象、指标或来源编号",
    invalid_time: "补充带时区的实际采集时间",
    missing_receipt: "补充本期执行回执",
    invalid_receipt: "核对本期回执与来源是否匹配",
    required_source: "补查必查来源并提供成功回执",
    incomplete_products: "补齐未提交的对象",
    incomplete_metrics: "补齐遗漏的指标",
    unknown_product: "使用本期对象编号",
    unknown_metric: "使用本期指标编号",
    name_mismatch: "按本期编号沿用原名称",
    invalid_count: "检查对象或指标数量",
    missing_unit: "补充单位或币种",
    reason_required: "说明无法核实的原因",
    incompatible_schema: "使用结构版本 1",
    unknown_template: "使用本期研究模板",
  };
  const msg = zh && issue.code && Object.hasOwn(fixes, issue.code) ? fixes[issue.code] : issue.message;
  return [msg, issue.path].filter(Boolean).join(" · ");
}
