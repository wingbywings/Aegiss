"use client";

import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import { type Cadence, weekdays } from "@/lib/research-brief";

export function CadenceFields({
  value,
  onChange,
  optional = false,
}: {
  value: Cadence | null;
  onChange: (v: Cadence | null) => void;
  optional?: boolean;
}) {
  const zh = useLocale().locale === "zh";
  const t = (a: string, b: string) => (zh ? a : b);
  const prefix = optional ? "brief" : "period";
  const type = value ? ("weekday" in value ? "weekly" : value.unit) : "once";
  const at = value?.at || "09:00";
  const input = "block mt-1 h-9 w-full rounded-lg border bg-background px-2";
  return (
    <fieldset className="grid min-w-0 gap-3 sm:grid-cols-3">
      <label>
        {t("执行周期", "Frequency")}
        <select
          name="frequency"
          className={input}
          value={type}
          onChange={(e) => {
            switch (e.target.value) {
              case "weekly":
                onChange({ weekday: 1, at });
                break;
              case "days":
                onChange({ unit: "days", every: 1, at });
                break;
              case "hours":
                onChange({ unit: "hours", every: 6 });
                break;
              default:
                onChange(null);
            }
          }}
        >
          {optional && <option value="once">{t("仅本期", "This period only")}</option>}
          <option value="weekly">{t("每周", "Weekly")}</option>
          <option value="days">{t("每隔几天", "Every N days")}</option>
          <option value="hours">{t("每隔几小时", "Every N hours")}</option>
        </select>
      </label>
      {value &&
        ("weekday" in value ? (
          <label>
            {t("星期", "Day of week")}
            <select
              name="weekday"
              className={input}
              value={value.weekday}
              onChange={(e) => onChange({ ...value, weekday: Number(e.target.value) })}
            >
              {weekdays(zh).map((v, i) => (
                <option key={v} value={i + 1}>
                  {v}
                </option>
              ))}
            </select>
          </label>
        ) : (
          <label htmlFor={`${prefix}-every`}>
            {value.unit === "days" ? t("间隔天数", "Days between runs") : t("间隔小时数", "Hours between runs")}
            <Input
              id={`${prefix}-every`}
              name="every"
              className="mt-1"
              type="number"
              required
              step={1}
              min={1}
              max={value.unit === "days" ? 3650 : 87600}
              value={value.every || ""}
              onChange={(e) => onChange({ ...value, every: Number(e.target.value) })}
            />
          </label>
        ))}
      {value && type !== "hours" && (
        <label htmlFor={`${prefix}-at`}>
          {t("当地时间", "Local time")}
          <Input
            id={`${prefix}-at`}
            name="at"
            className="mt-1"
            type="time"
            required
            value={value.at ?? ""}
            onChange={(e) => onChange({ ...value, at: e.target.value })}
          />
        </label>
      )}
      {type === "days" && (
        <p className="text-muted-foreground text-xs sm:col-span-3">
          {t(
            "从启用或改期当天起，间隔指定的天数后按当地时间运行。",
            "Count calendar days from activation or rescheduling and run at the selected local time.",
          )}
        </p>
      )}
      {type === "hours" && (
        <p className="text-muted-foreground text-xs sm:col-span-3">
          {t(
            "从启用或改期时刻起按实际小时数运行，跨午夜也会执行。",
            "Count elapsed hours from activation or rescheduling, including overnight.",
          )}
        </p>
      )}
    </fieldset>
  );
}
