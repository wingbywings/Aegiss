export type ResearchFieldChange = {
  field: string;
  old_value?: unknown;
  new_value?: unknown;
};

export type ResearchDiffItem = {
  key: string;
  title?: string;
  kind: string;
  old_record?: Record<string, unknown>;
  new_record?: Record<string, unknown>;
  field_changes?: ResearchFieldChange[];
};

export const RESEARCH_DIFF_PAGE_SIZE = 10;

export function isHttpUrl(v: unknown): v is string {
  if (typeof v !== "string") return false;
  const s = v.trim();
  return /^https?:\/\/\S+$/i.test(s);
}

export function inferRecordTitle(rec: Record<string, unknown> | undefined, fallback: string): string {
  if (!rec) return fallback;
  for (const field of ["title", "name", "label", "summary", "question"]) {
    const val = rec[field];
    if (typeof val === "string" && val.trim()) return val.trim();
  }
  return fallback;
}

export function filterResearchDiffItems(items: ResearchDiffItem[], queryText: string, kind: string) {
  const query = queryText.trim().toLowerCase();
  return items.filter((item) => {
    if (kind && item.kind !== kind) return false;
    if (!query) return true;
    const fieldsText = (item.field_changes ?? []).map((fc) => fc.field).join(" ");
    return `${item.key} ${item.title ?? ""} ${fieldsText}`.toLowerCase().includes(query);
  });
}

export function formatResearchValue(value: unknown) {
  if (value == null || value === "") return "—";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}

export type ResearchDiffTone = "positive" | "negative" | "changed" | "warning" | "neutral";

export function diffKindTone(kind: string): ResearchDiffTone {
  switch (kind) {
    case "added":
      return "positive";
    case "removed":
      return "negative";
    case "changed":
      return "changed";
    default:
      return "neutral";
  }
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
    confirmed: ["已确认", "Confirmed"],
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
    changed: "有变化",
  };
  return zh ? (names[kind] ?? kind) : kind.replaceAll("_", " ");
}

export type ResearchIssue = { message: string; path?: string; code?: string };
export function issueLabel(issue: ResearchIssue, zh: boolean) {
  const fixes: Record<string, string> = {
    missing_headline: "请填写本期核心结论（headline）",
    invalid_headline: "核心结论格式或长度不合法",
    missing_report: "请提供 report_file 或 report_markdown 主报告",
    invalid_report: "报告内容不合法或超过 1 MiB",
    invalid_report_file: "无法读取工作区中的报告文件",
    invalid_records_file: "无法读取或解析结构化记录文件（需为 JSON 数组）",
    invalid_record: "结构化记录必须为 JSON 对象",
    missing_record_key: "结构化记录缺少约定的去重键字段",
    duplicate_record_key: "结构化记录去重键重复",
    invalid_highlight: "关键要点格式或长度不合法",
    invalid_notes: "下期关注说明过长或包含非法字符",
    invalid_status: "检查状态不合法",
    invalid_id: "核对来源或键名编号",
    invalid_time: "补充带时区的实际采集时间",
    missing_receipt: "补充本期已完成 Worker 的执行回执",
    invalid_receipt: "核对本期回执与来源是否匹配",
    required_source: "补查必查来源并提供成功回执（或修改/豁免来源配置）",
    invalid_tool: "核对领域工具名称",
    invalid_count: "检查数组元素数量上限",
    incompatible_schema: "使用结构版本 1",
    unknown_template: "使用 general_v1 模板",
  };
  const msg = zh && issue.code && Object.hasOwn(fixes, issue.code) ? fixes[issue.code] : issue.message;
  return [msg, issue.path].filter(Boolean).join(" · ");
}
