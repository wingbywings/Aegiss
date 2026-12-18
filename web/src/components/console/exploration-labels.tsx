import {
  Compass,
  Flag,
  FlaskConical,
  Layers,
  Lightbulb,
  type LucideIcon,
  Milestone,
  Target,
  Waypoints,
} from "lucide-react";

import type { Locale } from "@/lib/locale";
import { cn } from "@/lib/utils";

type Label = { zh: string; en: string; color: string };
const kinds: Record<string, Label & { icon: LucideIcon }> = {
  begin: { zh: "起点", en: "Start", color: "#64748b", icon: Flag },
  goal: { zh: "目标", en: "Goal", color: "#059669", icon: Target },
  intent: { zh: "意图", en: "Intent", color: "#3478ed", icon: Compass },
  fact: { zh: "事实", en: "Fact", color: "#e59013", icon: FlaskConical },
  finding: { zh: "发现", en: "Finding", color: "#e65477", icon: Milestone },
  hint: { zh: "提示", en: "Hint", color: "#8b5cf6", icon: Lightbulb },
  digest: { zh: "摘要", en: "Digest", color: "#0d9488", icon: Layers },
};

export function kindMeta(kind: string) {
  return kinds[kind] ?? { zh: kind, en: kind, color: "#64748b", icon: Waypoints };
}

const relations: Record<string, Label> = {
  spawns: { zh: "派生", en: "Spawns", color: "#10b981" },
  derived_from: { zh: "源自", en: "Derived from", color: "#6366f1" },
  yields: { zh: "产出", en: "Yields", color: "#ed9b17" },
  proves: { zh: "证明", en: "Proves", color: "#f15a70" },
  covers: { zh: "涵盖", en: "Covers", color: "#14b8a6" },
};

export function relationMeta(rel: string) {
  return relations[rel] ?? { zh: rel, en: rel, color: "#64748b" };
}

const states: Record<string, string> = {
  open: "待处理",
  running: "执行中",
  paused: "已暂停",
  done: "已完成",
  blocked: "受阻",
  exhausted: "已耗尽",
  stopped: "已停止",
  deleted: "已删除",
  met: "已验证",
  abandoned: "已放弃",
  confirmed: "已确认",
  dismissed: "已排除",
  origin: "初始输入",
  active: "生效中",
  superseded: "已替代",
};

export function GraphState({ state, locale }: { state: string; locale: Locale }) {
  return (
    <span
      title={state}
      className={cn(
        "inline-flex shrink-0 items-center gap-1.5 font-medium text-muted-foreground text-xs",
        ["done", "confirmed", "met", "active"].includes(state) && "text-emerald-700 dark:text-emerald-400",
        ["exhausted", "blocked", "stopped"].includes(state) && "text-rose-600 dark:text-rose-400",
        state === "running" && "text-blue-600 dark:text-blue-400",
        state === "paused" && "text-amber-700 dark:text-amber-400",
      )}
    >
      <span
        className={cn(
          "size-1.5 rounded-full bg-current",
          state === "running" && "ring-4 ring-blue-500/15 motion-safe:animate-pulse",
        )}
      />
      {locale === "zh" ? (states[state] ?? state) : state}
    </span>
  );
}

export function KindIcon({ kind, small = false }: { kind: string; small?: boolean }) {
  const { color, icon: Icon } = kindMeta(kind);
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center justify-center rounded-lg text-white shadow-xs",
        small ? "size-5 rounded-md" : "size-7",
      )}
      style={{ backgroundColor: color }}
    >
      <Icon className={small ? "size-3" : "size-4"} />
    </span>
  );
}
