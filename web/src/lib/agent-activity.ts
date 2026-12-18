import type { Activity } from "./runtime-api";

type ToolGroup = { items: Activity[]; calls: number; errors: number; tools: string[] };

// A worker slot can serve many intents. Replayed or late events must not
// replace a more recent model selection for the same session.
export function sessionModels(activities: Activity[]) {
  const models = new Map<string, { id: number; model: string }>();
  for (const item of activities) {
    if (item.kind !== "model" || !item.summary) continue;
    const key = String(item.node_id ?? item.worker);
    if ((models.get(key)?.id ?? 0) < item.id) models.set(key, { id: item.id, model: item.summary });
  }
  return models;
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

// An old request stays in the transcript after it is decided. Only the
// current graph snapshot can tell us whether a session is still waiting.
export function pendingApprovalSessions(activities: Activity[], states?: Record<number, string>) {
  const sessions = new Set<string>();
  if (!states || !Object.values(states).includes("pending")) return sessions;
  for (const item of activities) {
    if (item.kind !== "approval_request" || !item.detail) continue;
    try {
      const id = JSON.parse(item.detail)?.request_id;
      if (states[id] === "pending") sessions.add(String(item.node_id ?? item.worker));
    } catch {
      // Legacy activities may lack a structured request ID.
    }
  }
  return sessions;
}
