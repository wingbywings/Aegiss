import type { Activity, ActivitySummary } from "./runtime-api";

type ToolGroup = { items: Activity[]; calls: number; errors: number; tools: string[] };

export const emptySummary: ActivitySummary = {
  last_id: 0,
  tokens: 0,
  models: {},
  approvals: {},
};

// Keep summary state consistent as live SSE activities arrive after the initial snapshot.
export function applySummaryActivity(s: ActivitySummary, a: Activity): ActivitySummary {
  const last_id = Math.max(s.last_id, a.id);
  let tokens = s.tokens;
  if (a.kind === "result") {
    tokens += (a.input_tokens ?? 0) + (a.output_tokens ?? 0);
  }
  let models = s.models;
  if (a.kind === "model" && a.summary) {
    const key = String(a.node_id ?? a.worker);
    if ((s.models[key]?.id ?? 0) < a.id) {
      models = { ...s.models, [key]: { id: a.id, model: a.summary } };
    }
  }
  let approvals = s.approvals;
  if (a.kind === "approval_request" && a.detail) {
    try {
      const id = JSON.parse(a.detail)?.request_id;
      if (typeof id === "number" && Number.isFinite(id) && id > 0) {
        const key = String(a.node_id ?? a.worker);
        approvals = { ...s.approvals, [String(id)]: key };
      }
    } catch {
      // Legacy activities may lack a structured request ID.
    }
  }
  if (last_id === s.last_id && tokens === s.tokens && models === s.models && approvals === s.approvals) {
    return s;
  }
  return { last_id, tokens, models, approvals };
}

// An old request stays in the transcript after it is decided. Only the
// current graph snapshot can tell us whether a session is still waiting.
export function pendingApprovalSessions(
  approvals: Record<string, string>,
  states?: Record<number, string>,
): Set<string> {
  const sessions = new Set<string>();
  if (!states || !Object.values(states).includes("pending")) return sessions;
  for (const [reqId, session] of Object.entries(approvals)) {
    if (states[Number(reqId)] === "pending" && session) {
      sessions.add(session);
    }
  }
  return sessions;
}

export function mergeActivities(a: Activity[], b: Activity[]): Activity[] {
  const byId = new Map<number, Activity>();
  for (const item of a) byId.set(item.id, item);
  for (const item of b) byId.set(item.id, item);
  return [...byId.values()].sort((left, right) => left.id - right.id);
}

export function matchesSession(a: Activity, session: string): boolean {
  if (a.kind === "model") return false;
  if (session === "all") return true;
  if (a.kind === "usage") return false;
  if (session === "mainagent") return a.worker === "human" || a.worker === "mainagent";
  if (session === "planner") return a.worker === "planner";
  return a.node_id != null && String(a.node_id) === session;
}

export function matchesQuery(a: Activity, q: string): boolean {
  const trimmed = q.trim();
  if (!trimmed) return true;
  const needle = trimmed.toLowerCase();
  return [a.summary, a.detail, a.tool].some((field) => field?.toLowerCase().includes(needle));
}

export function activityAgent(item: Activity) {
  // Standalone chats use configurable agent keys, even names like "planner".
  if (item.conversation_id) return "chat";
  // Planner events belong to a task-wide session and have no intent ID.
  if (item.worker === "planner") return "planner";
  if (item.node_id != null && item.worker !== "mainagent" && item.worker !== "human") return "worker";
}

// Keep the original sequence intact. Count calls, not request/result rows.
// Usage and thinking can be interleaved between a tool's input and output.
export function groupAgentTools(activities: Activity[]): (Activity | ToolGroup)[] {
  const rows: (Activity | ToolGroup)[] = [];
  let pending: Activity[] = [];
  let calls = 0;
  function flush() {
    if (!pending.length) return;
    const tools = [...new Set(pending.flatMap((a) => (a.tool ? [a.tool] : [])))];
    const errors = pending.filter((a) => a.is_error).length;
    rows.push({ items: pending, calls, errors, tools });
    pending = [];
    calls = 0;
  }
  for (const item of activities) {
    const first = pending[0];
    if (
      first &&
      (item.conversation_id !== first.conversation_id || item.node_id !== first.node_id || item.worker !== first.worker)
    ) {
      flush();
    }
    if (item.kind === "tool_use" && activityAgent(item)) {
      calls++;
      pending.push(item);
    } else if (pending.length && (item.kind === "tool_result" || item.kind === "usage" || item.kind === "thinking")) {
      pending.push(item);
    } else {
      flush();
      rows.push(item);
    }
  }
  flush();
  return rows;
}
