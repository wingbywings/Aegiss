export const BUSY_AGENT_STATES = new Set(["running", "decomposing", "planning", "verifying", "finalizing"]);

export function isBusyAgentState(state: string): boolean {
  return BUSY_AGENT_STATES.has(state);
}

export const DEFAULT_STATUS_TEXT = "text-muted-foreground";
export const DEFAULT_STATUS_BADGE = "bg-muted text-muted-foreground";

export const statusTextColors: Record<string, string> = {
  running: "text-blue-700 dark:text-blue-400",
  open: "text-blue-700 dark:text-blue-400",
  decomposing: "text-blue-700 dark:text-blue-400",
  planning: "text-blue-700 dark:text-blue-400",
  verifying: "text-blue-700 dark:text-blue-400",
  finalizing: "text-blue-700 dark:text-blue-400",
  queued: "text-sky-700 dark:text-sky-400",
  waiting: "text-sky-700 dark:text-sky-400",
  connecting: "text-sky-700 dark:text-sky-400",
  approval: "text-violet-700 dark:text-violet-400",
  done: "text-emerald-700 dark:text-emerald-400",
  achieved: "text-emerald-700 dark:text-emerald-400",
  met: "text-emerald-700 dark:text-emerald-400",
  confirmed: "text-emerald-700 dark:text-emerald-400",
  active: "text-emerald-700 dark:text-emerald-400",
  paused: "text-amber-700 dark:text-amber-400",
  exhausted: "text-orange-700 dark:text-orange-400",
  blocked: "text-red-700 dark:text-red-400",
  failed: "text-red-700 dark:text-red-400",
  stopped: "text-rose-700 dark:text-rose-400",
  cancelled: "text-rose-700 dark:text-rose-400",
};

export const statusBadgeColors: Record<string, string> = {
  running: "bg-blue-500/10 text-blue-700 dark:text-blue-400",
  open: "bg-blue-500/10 text-blue-700 dark:text-blue-400",
  decomposing: "bg-blue-500/10 text-blue-700 dark:text-blue-400",
  planning: "bg-blue-500/10 text-blue-700 dark:text-blue-400",
  verifying: "bg-blue-500/10 text-blue-700 dark:text-blue-400",
  finalizing: "bg-blue-500/10 text-blue-700 dark:text-blue-400",
  queued: "bg-sky-500/10 text-sky-700 dark:text-sky-400",
  waiting: "bg-sky-500/10 text-sky-700 dark:text-sky-400",
  connecting: "bg-sky-500/10 text-sky-700 dark:text-sky-400",
  approval: "bg-violet-500/10 text-violet-700 dark:text-violet-400",
  done: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
  achieved: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
  met: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
  confirmed: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
  active: "bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
  paused: "bg-amber-500/10 text-amber-700 dark:text-amber-400",
  exhausted: "bg-orange-500/10 text-orange-700 dark:text-orange-400",
  blocked: "bg-red-500/10 text-red-700 dark:text-red-400",
  failed: "bg-red-500/10 text-red-700 dark:text-red-400",
  stopped: "bg-rose-500/10 text-rose-700 dark:text-rose-400",
  cancelled: "bg-rose-500/10 text-rose-700 dark:text-rose-400",
};

export function statusTextClass(state: string): string {
  return statusTextColors[state] ?? DEFAULT_STATUS_TEXT;
}

export function statusBadgeClass(state: string): string {
  return statusBadgeColors[state] ?? DEFAULT_STATUS_BADGE;
}

export function graphStateTextClass(state: string): string {
  if (state === "open") return statusTextClass("queued");
  return statusTextClass(state);
}
