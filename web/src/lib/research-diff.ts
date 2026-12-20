export type ResearchDiffItem = {
  product_id: string;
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

export function filterResearchDiffItems(items: ResearchDiffItem[], productOrMetric: string, kind: string) {
  const query = productOrMetric.trim().toLowerCase();
  return items.filter((item) => {
    if (kind && item.kind !== kind) return false;
    if (!query) return true;
    return `${item.product_id} ${item.metric_id ?? ""}`.toLowerCase().includes(query);
  });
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
