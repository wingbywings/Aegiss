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
