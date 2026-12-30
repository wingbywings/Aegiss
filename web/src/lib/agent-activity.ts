import type { Activity, ActivitySummary, SessionTodos, TodoItem } from "./runtime-api";

type ToolGroup = { items: Activity[]; calls: number; errors: number; tools: string[] };

export const emptySummary: ActivitySummary = {
  last_id: 0,
  tokens: 0,
  models: {},
  approvals: {},
  todos: {},
};

export function parseTodoWriteInput(detail?: string): TodoItem[] | null {
  if (!detail) return null;
  let parsed: unknown;
  try {
    parsed = JSON.parse(detail);
  } catch {
    return null;
  }
  if (!parsed || typeof parsed !== "object" || !("todos" in parsed)) return null;
  const raw = (parsed as { todos?: unknown }).todos;
  if (!Array.isArray(raw)) return null;
  const items: TodoItem[] = [];
  for (const entry of raw) {
    if (!entry || typeof entry !== "object") continue;
    const rawContent = (entry as { content?: unknown }).content;
    if (typeof rawContent !== "string") continue;
    const content = rawContent.trim();
    if (!content) continue;
    const rawStatus = (entry as { status?: unknown }).status;
    const status = typeof rawStatus === "string" && rawStatus.trim() ? rawStatus.trim().toLowerCase() : "pending";
    items.push({ content, status });
  }
  return items;
}

export function extractSessionTodos(a: Activity): SessionTodos | null {
  if (a.kind !== "tool_use" || a.tool !== "TodoWrite") return null;
  const items = parseTodoWriteInput(a.detail);
  if (items === null) return null;
  return { id: a.id, items, updated_at: a.created_at };
}

export function applyConversationTodo(current: SessionTodos | null, a: Activity): SessionTodos | null {
  const next = extractSessionTodos(a);
  if (!next || next.id <= (current?.id ?? 0)) return current;
  return next;
}

export function summarizeTodoCounts(items: TodoItem[]) {
  let completed = 0;
  let inProgress = 0;
  for (const item of items) {
    if (item.status === "completed") completed++;
    else if (item.status === "in_progress") inProgress++;
  }
  const total = items.length;
  const pending = total - completed - inProgress;
  const percent = total === 0 ? 0 : Math.round((completed / total) * 100);
  return { total, completed, inProgress, pending, percent };
}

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
  let todos = s.todos;
  if (a.kind === "tool_use" && a.tool === "TodoWrite") {
    const next = extractSessionTodos(a);
    const key = String(a.node_id ?? a.worker ?? "");
    if (next && key && (todos[key]?.id ?? 0) < next.id) {
      todos = { ...todos, [key]: next };
    }
  }
  if (
    last_id === s.last_id &&
    tokens === s.tokens &&
    models === s.models &&
    approvals === s.approvals &&
    todos === s.todos
  ) {
    return s;
  }
  return { last_id, tokens, models, approvals, todos };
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

// Reconnecting and refreshing change the snapshot time even when no facts changed.
export function pauseReportContent<T extends { as_of: string }>(report: T): string {
  const { as_of: _queriedAt, ...facts } = report;
  return JSON.stringify(facts);
}

export function mergeActivities(a: Activity[], b: Activity[]): Activity[] {
  const byId = new Map<number, Activity>();
  for (const item of a) byId.set(item.id, item);
  for (const item of b) {
    // An incident keeps its ID when more workers report interrupted calls.
    if ((item.notice_version ?? 0) >= (byId.get(item.id)?.notice_version ?? 0)) byId.set(item.id, item);
  }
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
