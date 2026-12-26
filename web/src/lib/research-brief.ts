export type Week = { weekday: number; at: string };
export type Interval = { unit: "days" | "hours"; every: number; at?: string };
export type Cadence = Week | Interval;
export function weekdays(zh: boolean) {
  return zh
    ? ["周一", "周二", "周三", "周四", "周五", "周六", "周日"]
    : ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"];
}
export function cadenceLabel(value: Cadence, zh: boolean) {
  if ("weekday" in value) return (zh ? "每" : "Every ") + weekdays(zh)[value.weekday - 1] + " " + value.at;
  const n = value.every;
  if (value.unit === "hours") return zh ? `每隔 ${n} 小时` : n === 1 ? "Every hour" : `Every ${n} hours`;
  return zh ? `每隔 ${n} 天 ${value.at}` : n === 1 ? `Daily at ${value.at}` : `Every ${n} days at ${value.at}`;
}
export type ResearchSeriesView = "overview" | "config" | "schedule" | "history" | "results";

export function resolveResearchSeriesView(view: string | null, hasVersionParams: boolean): ResearchSeriesView {
  if (view === "config" || view === "schedule" || view === "history" || view === "results") return view;
  if (!view && hasVersionParams) return "results";
  return "overview";
}

export type SourceKind = "webpage" | "tool" | "reference";
export type ContinuityMode = "carryover" | "independent";
export type AdvancementMode = "auto" | "manual";

export type SourceItem = {
  id?: string;
  url?: string;
  kind?: SourceKind;
  tool?: string;
  label?: string;
  required?: boolean;
  waived?: boolean;
  waived_reason?: string;
  waived_by?: string;
  waived_at?: string;
};
export type SourceProbeResult = {
  source_id?: string;
  url: string;
  kind?: string;
  ok: boolean;
  http_status?: number;
  blocked?: boolean;
  warning?: string;
};
export const KNOWN_RESEARCH_TOOLS = ["kalshi_market", "polymarket_market"] as const;

export function effectiveSourceKind(item: SourceItem): SourceKind {
  if (item.kind === "webpage" || item.kind === "tool" || item.kind === "reference") return item.kind;
  if (item.tool?.trim()) return "tool";
  if (item.url?.trim()) return "webpage";
  return "reference";
}

export function sourceKindLabel(kind: SourceKind, zh: boolean): string {
  switch (kind) {
    case "tool":
      return zh ? "领域工具" : "Domain tool";
    case "reference":
      return zh ? "仅参考" : "Reference";
    default:
      return zh ? "网页核验" : "Webpage";
  }
}

export function continuityModeLabel(mode: string | undefined, zh: boolean): string {
  if (mode === "independent") return zh ? "每期独立执行" : "Independent periods";
  return zh ? "延续上期上下文" : "Carryover context";
}

export function advancementModeLabel(mode: string | undefined, zh: boolean): string {
  if (mode === "manual") return zh ? "人工确认基线" : "Manual baseline gate";
  return zh ? "自动推进" : "Auto-advance";
}

export function isValidResearchSourceURL(s: string): boolean {
  try {
    const u = new URL(s);
    return (
      /^https?:\/\/[^/]/i.test(s) &&
      !!u.hostname &&
      !u.username &&
      !u.password &&
      !s.split("/")[2].includes("@") &&
      !/[?#\\\s]/.test(s) &&
      !/%(?![a-f\d]{2})/i.test(s)
    );
  } catch {
    return false;
  }
}

export type Brief = {
  title: string;
  objective: string;
  deliverable_spec: string;
  methodology: string;
  record_key?: string;
  continuity_mode?: ContinuityMode;
  advancement_mode?: AdvancementMode;
  turbo_mode?: boolean;
  sources: string[];
  source_items?: SourceItem[];
  weekly?: Week | null;
  interval?: Interval | null;
};

export function emptyBrief(): Brief {
  return {
    title: "",
    objective: "",
    deliverable_spec: "",
    methodology: "",
    record_key: "",
    continuity_mode: "carryover",
    advancement_mode: "auto",
    turbo_mode: false,
    sources: [],
    source_items: [],
  };
}

export function normalizeBrief(b: Brief): Brief {
  const list = (v: string[]) => v.map((s) => s.trim()).filter(Boolean);
  const rawItems = (b.source_items ?? [])
    .map((item) => {
      const url = item.url?.trim() || "";
      const tool = item.tool?.trim() || "";
      const label = item.label?.trim() || "";
      const kind = effectiveSourceKind({ ...item, url, tool, label });
      const required = kind === "reference" ? false : (item.required ?? true);
      return {
        ...(item.id ? { id: item.id } : {}),
        kind,
        ...(url ? { url } : {}),
        ...(tool ? { tool } : {}),
        ...(label ? { label } : {}),
        required,
      };
    })
    .filter((item) => Boolean(item.url || item.tool || item.label));
  return {
    ...b,
    title: b.title.trim(),
    objective: b.objective.trim(),
    deliverable_spec: b.deliverable_spec.trim(),
    methodology: b.methodology.trim(),
    record_key: b.record_key?.trim() || "",
    continuity_mode: b.continuity_mode === "independent" ? "independent" : "carryover",
    advancement_mode: b.advancement_mode === "manual" ? "manual" : "auto",
    turbo_mode: Boolean(b.turbo_mode),
    sources: list(b.sources),
    ...(rawItems.length ? { source_items: rawItems } : { source_items: undefined }),
  };
}

export function briefError(b: Brief, zh: boolean) {
  const t = (cn: string, en: string) => (zh ? cn : en);
  if (!b.title || [...b.title].length > 160)
    return t("研究主题请填写 1 至 160 个字。", "Enter a title of 1–160 characters.");
  if (!b.objective || [...b.objective].length > 2000)
    return t("研究目标请填写 1 至 2000 个字。", "Enter an objective of 1–2,000 characters.");
  if ([...b.deliverable_spec].length > 4000)
    return t("交付要求请控制在 4000 字内。", "Limit deliverable requirements to 4,000 characters.");
  if ([...b.methodology].length > 8000)
    return t("方法与约束请控制在 8000 字内。", "Limit methodology to 8,000 characters.");
  if (b.record_key && !/^[A-Za-z_][A-Za-z0-9._-]{0,63}$/.test(b.record_key))
    return t(
      "去重键名须以字母或下划线开头，仅含字母、数字、._-，长度不超过 64。",
      "Record key must start with a letter or underscore and contain only letters, digits, ._- (max 64).",
    );
  if (b.sources.length > 128) return t("信息来源最多 128 项。", "Sources allow at most 128 entries.");
  if (new Set(b.sources).size !== b.sources.length)
    return t("信息来源有重复项，请合并或区分。", "Sources contain duplicates.");
  const invalid = b.sources.findIndex((s) => [...s].length > 512 || !isValidResearchSourceURL(s));
  if (invalid >= 0)
    return t(
      `请检查第 ${invalid + 1} 个网址。请用完整的 http 或 https 地址，去掉登录信息、参数和页内定位。`,
      `Check URL ${invalid + 1}. Use HTTP(S) without credentials, query or fragment.`,
    );
  const items = b.source_items ?? [];
  if (b.sources.length > 0 && items.length > 0)
    return t("请勿同时混用旧版网址列表和结构化信息来源。", "Use either sources or source_items, not both.");
  if (items.length > 128) return t("信息来源最多 128 项。", "Sources allow at most 128 entries.");
  const seenItems = new Set<string>();
  for (let i = 0; i < items.length; i++) {
    const item = items[i];
    const kind = effectiveSourceKind(item);
    const url = item.url?.trim() ?? "";
    const tool = item.tool?.trim() ?? "";
    const label = item.label?.trim() ?? "";
    if (url && ([...url].length > 512 || !isValidResearchSourceURL(url))) {
      return t(
        `请检查第 ${i + 1} 个来源网址。请用完整的 http 或 https 地址，去掉登录信息、参数和页内定位。`,
        `Check source ${i + 1} URL. Use HTTP(S) without credentials, query or fragment.`,
      );
    }
    if (tool && !/^[A-Za-z][A-Za-z0-9._-]{0,63}$/.test(tool)) {
      return t(`请检查第 ${i + 1} 个来源的工具名称。`, `Check source ${i + 1} tool identifier.`);
    }
    if (label && [...label].length > 160) {
      return t(`第 ${i + 1} 个来源的备注最多 160 个字。`, `Source ${i + 1} label must be 160 characters or fewer.`);
    }
    if (kind === "webpage" && !url) {
      return t(`第 ${i + 1} 个网页来源必须填写网址。`, `Webpage source ${i + 1} requires a URL.`);
    }
    if (kind === "tool" && !tool) {
      return t(`第 ${i + 1} 个工具来源必须填写工具名称。`, `Tool source ${i + 1} requires a tool name.`);
    }
    if (kind === "reference" && !url && !label) {
      return t(`第 ${i + 1} 个参考来源请填写网址或说明。`, `Reference source ${i + 1} requires a URL or label.`);
    }
    const key = `${kind}|${url}|${tool}|${label.toLowerCase()}`;
    if (seenItems.has(key)) {
      return t("信息来源有重复项，请合并或区分。", "Sources contain duplicates.");
    }
    seenItems.add(key);
  }
  return "";
}
