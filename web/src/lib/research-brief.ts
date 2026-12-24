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
export type Brief = {
  title: string;
  subjects: string[];
  metrics: string[];
  sources: string[];
  instructions: string;
  weekly?: Week | null;
  interval?: Interval | null;
};

export function emptyBrief(): Brief {
  return { title: "", subjects: [""], metrics: [""], sources: [], instructions: "" };
}

export function researchTemplates(zh: boolean) {
  const t = (cn: string, en: string) => (zh ? cn : en);
  return [
    {
      key: "product",
      title: t("竞品跟踪", "Competitor tracking"),
      example: t("例如，Cursor Pro", "e.g. Cursor Pro"),
      metrics: zh
        ? ["月付价格及币种", "使用额度", "核心功能"]
        : ["Monthly price and currency", "Usage allowance", "Core features"],
      instructions: t(
        "优先查阅官方定价页和更新日志。区分套餐、地区与计费周期。",
        "Prefer official pricing and release notes. Distinguish tiers, regions and billing cycles.",
      ),
    },
    {
      key: "industry",
      title: t("行业动态", "Industry trends"),
      example: t("例如，中国新能源汽车市场", "e.g. EV market in China"),
      metrics: zh
        ? ["近 7 天主要事件", "近 7 天政策变化", "最新公开市场数据及统计期"]
        : [
            "Major events in the last 7 days",
            "Policy changes in the last 7 days",
            "Latest market figures and reporting period",
          ],
      instructions: t(
        "注明事件日期与发布机构，区分已发布政策和征求意见稿。",
        "Include event dates and publishers. Separate adopted policies from proposals.",
      ),
    },
    {
      key: "open",
      title: t("开源项目", "Open-source projects"),
      example: t("例如，golang/go", "e.g. golang/go"),
      metrics: zh
        ? ["最新稳定版本", "稳定版发布日期", "近 7 天合并的 PR 数", "重大变更"]
        : ["Latest stable version", "Release date", "PRs merged in the last 7 days", "Breaking changes"],
      instructions: t(
        "查阅项目仓库和发布记录，区分正式版与预览版。",
        "Use the project repository and releases. Distinguish stable versions from previews.",
      ),
    },
    {
      key: "models",
      title: t("AI 模型", "AI models"),
      example: t("填写模型名及版本", "Model name and version"),
      metrics: zh
        ? ["输入价格（美元/百万 Token）", "输出价格（美元/百万 Token）", "上下文长度（Token）", "支持的输入类型"]
        : [
            "Input price (USD per million tokens)",
            "Output price (USD per million tokens)",
            "Context length (tokens)",
            "Input modalities",
          ],
      instructions: t(
        "以官方 API 文档为准，单独标明缓存和分层定价。",
        "Use official API documentation. Note caching and tiered pricing separately.",
      ),
    },
    {
      key: "tech",
      title: t("技术研究", "Technology research"),
      example: t("例如，向量检索", "e.g. Vector search"),
      metrics: zh
        ? ["近 7 天代表性论文", "可复现实验结果", "技术局限"]
        : ["Notable papers in the last 7 days", "Reproducible results", "Limitations"],
      instructions: t(
        "优先使用原论文和公开代码，注明实验条件和未验证的结论。",
        "Use original papers and public code. Note experimental conditions and unverified claims.",
      ),
    },
  ];
}

export function normalizeBrief(b: Brief): Brief {
  const list = (v: string[]) => v.map((s) => s.trim()).filter(Boolean);
  return {
    ...b,
    title: b.title.trim(),
    subjects: list(b.subjects),
    metrics: list(b.metrics),
    sources: list(b.sources),
    instructions: b.instructions.trim(),
  };
}

export function briefError(b: Brief, zh: boolean) {
  const t = (cn: string, en: string) => (zh ? cn : en);
  if (!b.title || [...b.title].length > 160)
    return t("研究主题请填写 1 至 160 个字。", "Enter a title of 1–160 characters.");
  if ([...b.instructions].length > 6000)
    return t("补充要求请控制在 6000 字内。", "Limit instructions to 6,000 characters.");
  if (!b.subjects.length) return t("请填写至少一个研究对象。", "Enter at least one subject.");
  if (!b.metrics.length) return t("请填写至少一项关注内容。", "Enter at least one measure.");
  for (const [items, max, name] of [
    [b.subjects, 64, t("研究对象", "Subjects")],
    [b.metrics, 32, t("关注内容", "Measures")],
    [b.sources, 128, t("信息来源", "Sources")],
  ] as const) {
    if (items.length > max) return t(`${name}最多 ${max} 项。`, `${name} allow at most ${max} entries.`);
    const limit = items === b.sources ? 512 : 160;
    if (items.some((v) => [...v].length > limit))
      return t(`${name}每项最多 ${limit} 个字。`, `${name} must be ${limit} characters or fewer per entry.`);
    const values = items === b.sources ? items : items.map((s) => s.toLowerCase());
    if (new Set(values).size !== values.length)
      return t(`${name}有重复项，请合并或区分。`, `${name} contain duplicates.`);
  }
  const invalid = b.sources.findIndex((s) => {
    try {
      const u = new URL(s);
      return (
        !/^https?:\/\/[^/]/i.test(s) ||
        !u.hostname ||
        !!u.username ||
        !!u.password ||
        s.split("/")[2].includes("@") ||
        /[?#\\\s]/.test(s) ||
        /%(?![a-f\d]{2})/i.test(s)
      );
    } catch {
      return true;
    }
  });
  if (invalid >= 0)
    return t(
      `请检查第 ${invalid + 1} 个网址。请用完整的 http 或 https 地址，去掉登录信息、参数和页内定位。`,
      `Check URL ${invalid + 1}. Use HTTP(S) without credentials, query or fragment.`,
    );
  if (b.interval) {
    const { unit, every, at } = b.interval;
    if (
      b.weekly ||
      !["hours", "days"].includes(unit) ||
      !Number.isInteger(every) ||
      every < 1 ||
      every > (unit === "days" ? 3650 : 87600)
    )
      return t("请输入正整数，最多 3650 天或 87600 小时。", "Use a whole number from 1 to 3,650 days or 87,600 hours.");
    if (unit === "days" ? !/^([01]\d|2[0-3]):[0-5]\d$/.test(at ?? "") : !!at)
      return t("请检查执行时间。", "Check the run time.");
  }
  if (
    b.weekly &&
    (!Number.isInteger(b.weekly.weekday) ||
      b.weekly.weekday < 1 ||
      b.weekly.weekday > 7 ||
      !/^([01]\d|2[0-3]):[0-5]\d$/.test(b.weekly.at))
  )
    return t("请选择每周的日期和时间。", "Choose a weekly day and time.");
  return "";
}
