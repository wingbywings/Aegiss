import { newIdempotencyKey } from "@/lib/idempotency-key";
import { getLocalStorageValue } from "@/lib/local-storage.client";
import {
  buildLLMRecordsQuery,
  dedupeServerLogs,
  GLOBAL_SSE_EVENTS,
  type LLMRetryPolicy,
  LOCALE_HEADER,
  resolveRequestLocale,
  type ServerLog,
  type SystemMetrics,
  type SystemUpdateStatus,
  type WorkspaceFileContent,
  type WorkspaceFileEntry,
  type WorkspaceFileList,
  type WorkspaceFileMode,
  workspaceFilesBasePath,
} from "@/lib/runtime-contracts";

import { type SideLookup, type SideScope, sideQuery, sideTarget } from "./side-questions";

export {
  buildLLMRecordsQuery,
  dedupeServerLogs,
  GLOBAL_SSE_EVENTS,
  type LLMRetryPolicy,
  LOCALE_HEADER,
  resolveRequestLocale,
  type ServerLog,
  type SystemMetrics,
  type SystemUpdateStatus,
  type WorkspaceFileContent,
  type WorkspaceFileEntry,
  type WorkspaceFileList,
  type WorkspaceFileMode,
  workspaceFilesBasePath,
};

export class RuntimeAPIError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly code?: string,
    readonly reason?: string,
    readonly blockers?: DeletionBlocker[],
  ) {
    super(message);
  }
}

export async function runtimeFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  if (typeof window !== "undefined" && !headers.has(LOCALE_HEADER)) {
    const saved = getLocalStorageValue("aegiss.console.locale") ?? getLocalStorageValue("aegiss.workbench.locale");
    const docLang = typeof document !== "undefined" ? document.documentElement.lang : null;
    headers.set(LOCALE_HEADER, resolveRequestLocale(saved, docLang));
  }
  const response = await fetch(path, {
    credentials: "same-origin",
    ...init,
    headers,
  });
  if (!response.ok) {
    const problem = await response.json().catch(() => ({}));
    throw new RuntimeAPIError(
      problem.message ?? problem.code ?? `HTTP ${response.status}`,
      response.status,
      problem.code,
      problem.reason,
      problem.blockers,
    );
  }
  return response.status === 204 ? (undefined as T) : response.json();
}

export function runtimeMutate<T>(
  path: string,
  body?: unknown,
  method: "POST" | "PUT" | "PATCH" | "DELETE" = "POST",
  version?: number,
): Promise<T> {
  const headers = new Headers({
    "Content-Type": "application/json",
    "Idempotency-Key": newIdempotencyKey(),
  });
  if (version !== undefined) headers.set("If-Match", `"${version}"`);
  return runtimeFetch<T>(path, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}

export type HealthResponse = {
  status: string;
  product?: string;
  version?: string;
  schema_version?: number;
  setup_required?: boolean;
};

export type ProjectSummary = {
  revision: number;
  id: string;
  name: string;
  mcp_visible: boolean;
};

export type Acceptance = {
  file?: string;
  command?: string;
  url?: string;
  artifact_id?: number;
  review?: boolean;
  confirm?: boolean;
};
export type Receipt = {
  observation?: {
    returned_at: string;
    provisional_state: string;
    cancellation?: string;
    exit_code?: number;
    http_status?: number;
  };
  interrupt?: {
    activity_id: number | null;
    kind: string;
    cause: string | null;
    resumed_at: string | null;
    resolved_at: string | null;
    resolution: string | null;
  };
  id: number;
  revision: number;
  attempt_id: number;
  tool: string;
  state: string;
  target: string;
  size_bytes: number;
  sha256: string;
  exit_code?: number;
  http_status?: number;
  started_at: string;
};
export type DependencyChoice = { artifact_id: number; import: boolean; inherit: boolean; latest: boolean };
export type TaskDependency = DependencyChoice & {
  name: string;
  source_task?: number;
  source_path: string;
  workspace_path?: string;
  version: number;
  sha256: string;
  size: number;
};
export type TaskHandoff = {
  progress_summary: string;
  persistent_state?: Record<string, unknown>;
  next_actions?: string;
  goal_fulfilled?: boolean;
  updated_revision?: number;
  updated_at?: string;
};
export type Exploration = {
  dependencies?: TaskDependency[];
  research_period?: number;
  revision?: number;
  goals: number;
  met: number;
  running: number;
  blocked_intents: number;
  exhausted_intents: number;
  blocked: number;
  id: number;
  project_id: number;
  task_id?: number | null;
  description: string;
  goal: string;
  status: string;
  round_no: number;
  summary?: string;
  handoff?: TaskHandoff;
  max_workers: number;
  deadline_unix: number;
  output_locale?: string;
  turbo_mode?: boolean;
  restricted_writes?: boolean;
  enabled_trade_tools?: string[];
  trade_writes_block_reason?: string;
  created_at: string;
  updated_at: string;
  root_id?: number;
  run_ordinal?: number;
  execution_count?: number;
};

export type ExplorationNode = {
  revision?: number;
  attempt_id?: number;
  id: number;
  exploration_id: number;
  kind: string;
  payload: unknown;
  priority: number;
  state: string;
  origin?: string;
  owner?: string;
  blocked_reason?: string;
  delete_reason?: string;
  cold_since_round?: number | null;
  content_version: number;
  created_at: string;
  updated_at: string;
  completed_at?: string | null;
};

export type ExplorationEdge = {
  exploration_id: number;
  src_id: number;
  dst_id: number;
  rel: string;
  created_at: string;
};

export type TaskConstraint = {
  id: number;
  exploration_id: number;
  mode: string;
  rule: string;
  created_at: string;
};

export type DeliverySnapshot = {
  goal_id: number;
  goal_summary?: string;
  fact_id: number;
  revision: number;
  name: string;
  sha256: string;
  size_bytes?: number;
  created_at?: string;
};

export type ExplorationGraph = {
  goal_checks?: Record<number, string>;
  deliveries?: DeliverySnapshot[];
  approval_states?: Record<number, string>;
  nodes: ExplorationNode[];
  edges: ExplorationEdge[];
  constraints: TaskConstraint[];
};

export type Activity = {
  id: number;
  notice_version?: number;
  exploration_id?: number;
  conversation_id?: number;
  node_id?: number | null;
  worker?: string;
  kind?: string;
  tool?: string;
  tool_use_id?: string;
  is_error?: boolean;
  summary?: string;
  detail?: string;
  input_tokens?: number | null;
  output_tokens?: number | null;
  cache_read_tokens?: number | null;
  cache_write_tokens?: number | null;
  created_at: string;
};

export type ChatAgent = {
  key: string;
  name: string;
  prompt: string;
  llm_profile_id?: number | null;
};

export type Conversation = {
  instance_model_id?: string;
  last_model?: string;
  model_activity_id?: number;
  agent_kind: "legacy" | "auto" | "assistant" | "custom";
  agent_name?: string;
  id: number;
  project_id?: number | null;
  agent_key: string;
  title: string;
  llm_profile_id?: number | null;
  sandbox_scope?: string;
  sandbox_owner_id?: string;
  pinned?: boolean;
  running?: boolean;
  created_at: string;
  updated_at: string;
};

export type SideQuestionExchange = {
  id: string;
  client_request_id: string;
  ordinal: number;
  sequence: number;
  question: string;
  status: string;
  answer: string;
  snapshot_at?: string;
  context?: SideScope & {
    phase?: string;
    answer_model?: string;
    report_as_of?: string;
    snapshot_summarized?: boolean;
    history_summarized?: boolean;
    missing_snapshot?: boolean;
    truncated?: boolean;
    read_failed?: boolean;
    lookup_failed?: boolean;
    sources?: SideLookup[];
  };
  error?: string;
  created_at?: string;
  updated_at?: string;
};

export type SkillItem = {
  bindings: { roles?: string[]; domain_agents: number };
  browser_cli_mode?: string;
  browser_exports?: boolean;
  wallet_sandbox_ready?: boolean;
  wallet_sandbox_image?: string;
  wdk_sandbox_ready?: boolean;
  wdk_sandbox_image?: string;
  polymarket_sandbox_ready?: boolean;
  polymarket_sandbox_image?: string;
  kalshi_credentials_ready?: boolean;
  kalshi_credential_count?: number;
  dependency_issues?: { kind: string; name: string; reason: string }[];
  id: string;
  name?: string;
  description?: string;
  review_status?: string;
  builtin?: boolean;
  sha256: string;
  manifest: {
    name: string;
    description: string;
    version: string;
  };
  state: string;
  review_state: string;
  review_revision: number;
  usage?: {
    calls: number;
    tasks: number;
    browser_calls: number;
  };
  react_calls?: number;
  last_used_at?: string;
  last_agent?: string;
  created_at?: string;
};

export type SkillContentResponse = {
  id: string;
  name: string;
  description: string;
  version: string;
  builtin: boolean;
  editable: boolean;
  content: string;
};

export type SkillUsageResponse = {
  items: Array<{
    id: string;
    task_id: string;
    task: string;
    agent_key: string;
    kind: string;
    used_at: string;
  }>;
  react_events?: Array<{
    skill_id: string;
    skill_name: string;
    agent_role: string;
    source: string;
    used_at: string;
  }>;
};

export type MCPServer = {
  discovery?: "pending" | "empty" | "failed" | "ready";
  project_ids?: number[];
  save_snapshots?: boolean;
  bearer_id?: number;
  bearer_version?: number;
  tools?: Array<{ name: string; description?: string }>;
  id: number;
  name: string;
  transport: "http" | "sse" | "stdio";
  url?: string;
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  insecure?: boolean;
  enabled: boolean;
  created_at?: string;
  updated_at?: string;
};

export type APIToken = {
  id: number;
  project_id?: number | null;
  name: string;
  token_prefix?: string;
  scopes: string[];
  max_active_runs?: number;
  revoked_at?: string | null;
  expires_at?: string | null;
  last_used_at?: string | null;
  created_at: string;
};

export type MCPAuditEntry = {
  id: number;
  project_id?: number | null;
  token_id?: number;
  token_name?: string;
  tool?: string;
  args?: string;
  ok?: boolean;
  result?: string;
  remote_addr?: string;
  duration_ms?: number;
  created_at: string;
};

export type ApprovalRule = {
  id: number;
  name: string;
  tool_pattern: string;
  arg_pattern?: string;
  tool_match: "glob" | "regex" | "string";
  match_type: "regex" | "string" | "legacy";
  timeout_enabled: boolean;
  timeout_seconds: number;
  timeout_action: "deny" | "allow";
  message: string;
  action: "ask" | "allow" | "deny";
  enabled: boolean;
  priority: number;
  created_at?: string;
  updated_at?: string;
};

export type ApprovalReview = {
  tools: string;
  judge: {
    enabled: boolean;
    profile_id: number;
    jev: boolean;
    jev_id?: string;
    prompt: string;
    timeout_seconds: number;
    retry_count: number;
    retry_interval_ms: number;
    fail_action: "ask" | "allow" | "deny";
    ask_timeout_seconds: number;
    ask_timeout_action: "allow" | "deny";
    incomplete_script_action: "model" | "ask";
    confidence_threshold: number;
  };
};
export type JudgeCounts = {
  local_failures: number;
  started: number;
  responses: number;
  calls: number;
  attempts: number;
  failures: number;
  measured: number;
  avg_latency_ms: number;
  input_tokens: number;
  output_tokens: number;
  cache_read: number;
  cache_write: number;
};
export type JudgePeriod = JudgeCounts & { key: string };
export type JudgeUsage = JudgeCounts & { daily: JudgePeriod[]; reviewers: JudgePeriod[] };
export function judgeUsage(days: number, reviewer: string, signal?: AbortSignal) {
  return runtimeFetch<JudgeUsage>(`/api/v1/approvals/usage?days=${days}&reviewer=${encodeURIComponent(reviewer)}`, {
    signal,
  });
}
export function pendingApprovalsByWorker(project: string, task?: number, signal?: AbortSignal) {
  return runtimeFetch<{ pending: number; workers: Record<string, number> }>(
    `/api/v1/approvals/pending-summary?project_id=${encodeURIComponent(project)}&exploration_id=${task ?? ""}`,
    { signal },
  );
}
export type ExecutionFocus = {
  id: number;
  worker: string;
  project_id?: number;
  exploration_id?: number;
  conversation_id?: number;
  run_id: string;
  tool_use_id: string;
  tool: string;
  input: unknown;
  output: string;
  action: string;
  status: string;
  truncated: boolean;
};
export function approvalExecution(id: number, signal?: AbortSignal) {
  return runtimeFetch<ExecutionFocus>(`/api/v1/approvals/requests/${id}/execution`, { signal });
}
export type ApprovalSettings = {
  config: ApprovalReview;
  default_prompt: string;
  jev_available: boolean;
  usage: JudgeUsage;
};
export type ApprovalPage = { items: ApprovalRequest[]; total: number; pending: number; size: number; page: number };
export type ApprovalRequest = {
  judge_attempts?: Array<{
    phase: string;
    attempt: number;
    reviewer: string;
    revision?: number;
    model: string;
    status: string;
    failure?: string;
    latency_ms: number;
    input_tokens: number;
    output_tokens: number;
    created_at: string;
    request_digest?: string;
  }>;
  decision_source: string;
  audit?: {
    jev_request?: string;
    jev_verdict?: JevVerdict;
    phase?: string;
    execution_status: string;
    effective_action?: string;
    output?: string;
    tool_use_id?: string;
    output_truncated?: boolean;
    rule_name?: string;
  };
  id: number;
  project_id?: number | null;
  exploration_id?: number | null;
  conversation_id?: number | null;
  intent_id?: number | null;
  worker: string;
  tool: string;
  input: unknown;
  rule_id?: number | null;
  reason?: string;
  status: "pending" | "approved" | "denied" | "expired";
  decision_note?: string;
  decided_at?: string | null;
  created_at: string;
};

export type LLMProfile = {
  from_environment?: boolean;
  instance_model_id?: string;
  api_key_hint?: string;
  priced?: boolean;
  input_micros?: number;
  output_micros?: number;
  max_tokens_field?: string;
  session_header_key?: string;
  id: number;
  name: string;
  format: "openai" | "anthropic" | "openai-responses" | "gemini";
  base_url: string;
  proxy?: string;
  model: string;
  has_api_key?: boolean;
  rate_per_second?: number;
  rate_per_minute?: number;
  context_window_k?: number;
  thinking_type?: string;
  reasoning_effort?: string;
  is_default: boolean;
  disabled?: boolean;
  priority: number;
  pool_exclude: boolean;
  streaming?: boolean;
  max_tokens?: number;
};

export type LLMHealthItem = {
  profile_id: number;
  name: string;
  model: string;
  open: boolean;
  fails: number;
  trips: number;
  open_until?: string;
  last_error?: string;
};

export type LLMRecord = {
  id: number;
  project_id?: number | null;
  run_id?: number | null;
  ts: string;
  model?: string;
  profile_name?: string;
  session_id?: string;
  worker?: string;
  status?: string;
  error?: string;
  latency_ms?: number;
  input_tokens?: number;
  output_tokens?: number;
  cache_read?: number;
  cache_write?: number;
  request_body?: string;
  response_body?: string;
  raw_request?: string;
  raw_response?: string;
};

export type SandboxContainer = {
  cpu_percent?: number;
  mem_usage_bytes?: number;
  pids_current?: number;
  container_id?: string;
  short_id?: string;
  ip_address?: string;
  name?: string;
  scope?: string;
  owner_id?: string;
  state?: string;
  image?: string;
  network?: string;
  active_runs?: number;
};

export type SandboxStatus = {
  available?: boolean;
  error?: string;
  docker_proxy_needs_upgrade?: boolean;
  mode: string;
  enabled?: boolean;
  image?: string;
  network?: string;
  memory_mb?: number;
  cpus?: number;
  containers?: SandboxContainer[];
};

export function fetchHealth() {
  return runtimeFetch<HealthResponse>("/api/health");
}

export function loginSession(password: string) {
  return runtimeMutate<{ status?: string }>("/api/v1/sessions", { password }, "POST");
}

export function setupPassword(password: string) {
  return runtimeMutate<{ status?: string }>("/api/v1/setup", { password }, "POST");
}

export function logoutSession() {
  return runtimeFetch<void>("/api/v1/sessions/current", {
    method: "DELETE",
    credentials: "same-origin",
  });
}

export async function listAllPages<T>(path: string, signal?: AbortSignal): Promise<T[]> {
  const items: T[] = [];
  let cursor = "";
  do {
    const url = cursor ? path + (path.includes("?") ? "&" : "?") + "cursor=" + encodeURIComponent(cursor) : path;
    const page = await runtimeFetch<{ items: T[]; next_cursor?: string }>(url, { signal });
    items.push(...(page.items ?? []));
    cursor = page.next_cursor ?? "";
  } while (cursor);
  return items;
}

export function listProjects() {
  return listAllPages<ProjectSummary>("/api/v1/projects");
}

export function createProject(name: string) {
  return runtimeMutate<ProjectSummary>("/api/v1/projects", { name });
}

export type DeletionBlocker = { task_id: number; run_id?: number };

export function projectDeletionBlockers(id: string, signal: AbortSignal) {
  return runtimeFetch<{ items: DeletionBlocker[] }>(`/api/v1/projects/${id}/deletion-blockers`, { signal });
}

type DeletionResult = { deleted: number; cleanup_failed?: boolean };

export function deleteProject(project: ProjectSummary) {
  return runtimeMutate<DeletionResult>(`/api/v1/projects/${project.id}`, undefined, "DELETE", project.revision);
}

export function deleteExploration(id: number) {
  return runtimeMutate<DeletionResult>(`/api/v1/explorations/${id}`, undefined, "DELETE");
}

export function deleteWorkbenchExecution(project: string | number, taskKey: string, executionKey: string) {
  return runtimeMutate<DeletionResult>(
    `/api/v1/projects/${encodeURIComponent(String(project))}/workbench/tasks/${encodeURIComponent(taskKey)}/executions/${encodeURIComponent(executionKey)}`,
    undefined,
    "DELETE",
  );
}

// Explorations (ReAct)
export async function listExplorations(projectId?: string | number, signal?: AbortSignal): Promise<Exploration[]> {
  const qs = projectId ? `?project_id=${encodeURIComponent(String(projectId))}` : "";
  const res = await runtimeFetch<{ items: Exploration[] }>(`/api/v1/explorations${qs}`, { signal });
  return res.items ?? [];
}

export function createExploration(payload: {
  dependencies?: DependencyChoice[];
  acceptance?: Acceptance;
  triggers?: Record<string, unknown>[];
  enable_triggers?: boolean;
  project_id: number;
  goal: string;
  description?: string;
  max_workers?: number;
  deadline_unix?: number;
  auto_start?: boolean;
  output_locale?: string;
  turbo_mode?: boolean;
  restricted_writes?: boolean;
}) {
  return runtimeMutate<Exploration>("/api/v1/explorations", payload, "POST");
}

export function setExplorationTurbo(id: number, turboMode: boolean) {
  return runtimeMutate<Exploration>(`/api/v1/explorations/${id}/turbo`, { turbo_mode: turboMode }, "PATCH");
}

export function resizeExploration(id: number, limit: number) {
  return runtimeMutate<{ max_workers: number }>(`/api/v1/explorations/${id}/workers`, { max_workers: limit }, "PATCH");
}

export function addExplorationGoal(id: number, summary: string) {
  return runtimeMutate<{ id: number }>(`/api/v1/explorations/${id}/goals`, { summary });
}

export function getExploration(id: number) {
  return runtimeFetch<Exploration>(`/api/v1/explorations/${id}`);
}

export function getWorkerTradeTools(projectId: number | string) {
  return runtimeFetch<{ enabled_trade_tools: string[] }>(`/api/v1/projects/${projectId}/worker-trade-tools`, {
    cache: "no-store",
  });
}

export function getExplorationGraph(id: number) {
  return runtimeFetch<ExplorationGraph>(`/api/v1/explorations/${id}/graph`);
}

export type WorkerHistoryItem = {
  intent_id: number;
  revision: number;
  attempt_id?: number;
  owner?: string;
  state: string;
  summary?: string;
  detail?: string;
  blocked_reason?: string;
  output?: string;
  last_error?: string;
  latest?: string;
  steps: number;
  current: boolean;
  started_at?: string | null;
  finished_at?: string | null;
  completed_at?: string | null;
  created_at: string;
};

export type WorkerHistoryPage = { items: WorkerHistoryItem[]; has_more: boolean };

export async function getExplorationWorkerHistory(
  id: number,
  {
    before = 0,
    limit = 50,
    q = "",
    scope = "historical",
  }: { before?: number; limit?: number; q?: string; scope?: "historical" | "current" | "all" } = {},
): Promise<WorkerHistoryPage> {
  const params = new URLSearchParams({
    before: String(before),
    limit: String(limit),
    scope,
  });
  const trimmed = q.trim();
  if (trimmed) params.set("q", trimmed);
  const res = await runtimeFetch<Partial<WorkerHistoryPage>>(
    `/api/v1/explorations/${id}/worker-history?${params.toString()}`,
  );
  return { items: res.items ?? [], has_more: !!res.has_more };
}

export type TodoStatus = "pending" | "in_progress" | "completed" | (string & {});

export type TodoItem = {
  content: string;
  status: TodoStatus;
};

export type SessionTodos = {
  id: number;
  items: TodoItem[];
  updated_at?: string;
};

export type ActivityPage = {
  items: Activity[];
  has_more: boolean;
  todos?: SessionTodos | null;
};

export type ActivitySummary = {
  last_id: number;
  tokens: number;
  models: Record<string, { id: number; model: string }>;
  approvals: Record<string, string>;
  todos: Record<string, SessionTodos>;
};

export async function listExplorationActivities(id: number, after = 0): Promise<Activity[]> {
  const res = await runtimeFetch<{ items: Activity[] }>(`/api/v1/explorations/${id}/activities?after=${after}`);
  return res.items ?? [];
}

export async function getExplorationActivityPage(
  id: number,
  {
    session = "all",
    before = 0,
    limit = 50,
    q = "",
  }: { session?: string; before?: number; limit?: number; q?: string } = {},
): Promise<ActivityPage> {
  const params = new URLSearchParams({
    session,
    before: String(before),
    limit: String(limit),
  });
  const trimmed = q.trim();
  if (trimmed) params.set("q", trimmed);
  const res = await runtimeFetch<Partial<ActivityPage>>(`/api/v1/explorations/${id}/activities?${params.toString()}`);
  return { items: res.items ?? [], has_more: !!res.has_more };
}

export async function getExplorationActivitySummary(id: number): Promise<ActivitySummary> {
  const res = await runtimeFetch<ActivitySummary>(`/api/v1/explorations/${id}/activity-summary`);
  return {
    last_id: res.last_id ?? 0,
    tokens: res.tokens ?? 0,
    models: res.models ?? {},
    approvals: res.approvals ?? {},
    todos: res.todos ?? {},
  };
}

export function controlExploration(id: number, action: "pause" | "resume" | "cancel" | "restart") {
  return runtimeMutate<{ status: string }>(`/api/v1/explorations/${id}/${action}`, {});
}

export function chatExplorationMain(id: number, message: string) {
  return runtimeMutate<{ status?: string; exploration_id?: number; reply?: string }>(
    `/api/v1/explorations/${id}/chat`,
    { message },
  );
}

export function stopExplorationMain(id: number) {
  return runtimeMutate<{ stopped: boolean; exploration_id: number }>(`/api/v1/explorations/${id}/chat/stop`, {});
}

export function steerExplorationIntent(id: number, intentId: number, message: string) {
  return runtimeMutate<{ steered: number }>(`/api/v1/explorations/${id}/intents/${intentId}/steer`, { message });
}

export function killExplorationIntent(id: number, intentId: number) {
  return runtimeMutate<{ killed: number }>(`/api/v1/explorations/${id}/intents/${intentId}/kill`, {});
}

export function pauseExplorationIntent(id: number, intentId: number) {
  return runtimeMutate<{ paused: number }>(`/api/v1/explorations/${id}/intents/${intentId}/pause`, {});
}

export function resumeExplorationIntent(id: number, intentId: number) {
  return runtimeMutate<{ resumed: number }>(`/api/v1/explorations/${id}/intents/${intentId}/resume`, {});
}

export function rerunExplorationIntent(id: number, intentId: number) {
  return runtimeMutate<{ requeued: number }>(`/api/v1/explorations/${id}/intents/${intentId}/rerun`, {});
}

export function rerunBlockedExplorationIntents(id: number) {
  return runtimeMutate<{ requeued: number }>(`/api/v1/explorations/${id}/intents/rerun-blocked`, {});
}

export function openSideQuestions(
  mode: "exploration" | "conversation",
  id: number,
  intentId = 0,
  role = "planner",
  selection = "",
) {
  const qs = "?" + sideQuery(intentId, role, selection);
  const url =
    mode === "exploration"
      ? `/api/v1/explorations/${id}/side-questions${qs}`
      : `/api/v1/conversations/${id}/side-questions`;
  return new EventSource(url, { withCredentials: true });
}

export function askExplorationSideQuestion(
  id: number,
  question: string,
  intentId: number,
  role: string,
  scope: SideScope,
  lookups: SideLookup[],
  inspect: boolean,
) {
  return runtimeMutate<SideQuestionExchange>(`/api/v1/explorations/${id}/side-questions`, {
    question,
    ...sideTarget(intentId, role, scope),
    lookups,
    inspect,
    client_request_id: newIdempotencyKey(),
  });
}

export type SideEvidence = {
  as_of: string;
  status: Record<string, unknown>;
  lookups?: { source: SideLookup; records: Record<string, unknown>[] | Record<string, unknown> | null }[];
};

export function previewSideEvidence(
  id: number,
  intentId: number,
  role: string,
  scope: SideScope,
  lookups: SideLookup[],
) {
  return runtimeMutate<SideEvidence>(`/api/v1/explorations/${id}/side-questions/evidence`, {
    ...sideTarget(intentId, role, scope),
    lookups,
  });
}

// Conversations (Chat)
function chatAgentPath(project: string, key?: string) {
  return `/api/v1/projects/${encodeURIComponent(project)}/chat-agents${key ? `/${encodeURIComponent(key)}` : ""}`;
}

export async function listChatAgents(project: string) {
  return (await runtimeFetch<{ items: ChatAgent[] }>(chatAgentPath(project))).items;
}

export function saveChatAgent(project: string, agent: ChatAgent, edit: boolean) {
  return runtimeMutate<ChatAgent>(chatAgentPath(project, edit ? agent.key : undefined), agent, edit ? "PUT" : "POST");
}

export function deleteChatAgent(project: string, key: string) {
  return runtimeMutate<void>(chatAgentPath(project, key), undefined, "DELETE");
}

export async function listConversations(projectId?: string | number, signal?: AbortSignal): Promise<Conversation[]> {
  const qs = projectId ? `?project_id=${encodeURIComponent(String(projectId))}` : "";
  const res = await runtimeFetch<{ items: Conversation[] }>(`/api/v1/conversations${qs}`, { signal });
  return res.items ?? [];
}

export function createConversation(payload: {
  project_id?: number | null;
  agent_key?: string;
  title?: string;
  llm_profile_id?: number | null;
  instance_model_id?: string;
  use_model_pool?: boolean;
}) {
  return runtimeMutate<Conversation>("/api/v1/conversations", payload);
}

export function getConversation(id: number) {
  return runtimeFetch<Conversation>(`/api/v1/conversations/${id}`);
}

export function patchConversation(id: number, payload: { title?: string; pinned?: boolean }) {
  return runtimeMutate<Conversation>(`/api/v1/conversations/${id}`, payload, "PATCH");
}

export function deleteConversation(id: number) {
  return runtimeMutate<{ deleted: number }>(`/api/v1/conversations/${id}`, undefined, "DELETE");
}

export async function listConversationActivities(id: number, after = 0): Promise<Activity[]> {
  const res = await runtimeFetch<{ items: Activity[] }>(`/api/v1/conversations/${id}/activities?after=${after}`);
  return res.items ?? [];
}

export async function getConversationActivityPage(
  id: number,
  { before = 0, limit = 50 }: { before?: number; limit?: number } = {},
): Promise<ActivityPage> {
  const params = new URLSearchParams({
    before: String(before),
    limit: String(limit),
  });
  const res = await runtimeFetch<Partial<ActivityPage>>(`/api/v1/conversations/${id}/activities?${params.toString()}`);
  return { items: res.items ?? [], has_more: !!res.has_more, todos: res.todos ?? null };
}

export function sendConversationMessage(id: number, message: string) {
  return runtimeMutate<{ status?: string; conversation_id?: number; reply?: string }>(
    `/api/v1/conversations/${id}/messages`,
    { message },
  );
}

export function stopConversation(id: number) {
  return runtimeMutate<{ stopped: boolean; conversation_id: number }>(`/api/v1/conversations/${id}/stop`, {});
}

export function askConversationSideQuestion(id: number, question: string) {
  return runtimeMutate<SideQuestionExchange>(`/api/v1/conversations/${id}/side-questions`, {
    question,
    client_request_id: newIdempotencyKey(),
  });
}

// Skills
export async function listSkills(project = ""): Promise<SkillItem[]> {
  return listAllPages<SkillItem>("/api/v1/skills" + (project ? "?project_id=" + encodeURIComponent(project) : ""));
}

export function getSkillContent(skillId: string) {
  return runtimeFetch<SkillContentResponse>(`/api/v1/skills/${encodeURIComponent(skillId)}/content`);
}

export function createInlineSkill(payload: {
  name: string;
  description: string;
  version?: string;
  content: string;
  enable?: boolean;
}) {
  return runtimeMutate<SkillItem>("/api/v1/skills/inline", payload, "POST");
}

export function updateInlineSkill(
  skillId: string,
  revision: number,
  payload: { name?: string; description?: string; version?: string; content: string; enable?: boolean },
) {
  return runtimeMutate<SkillItem>(`/api/v1/skills/${encodeURIComponent(skillId)}/content`, payload, "PUT", revision);
}

export function deleteSkill(skillId: string, revision: number) {
  return runtimeMutate<void>(`/api/v1/skills/${encodeURIComponent(skillId)}`, undefined, "DELETE", revision);
}

export function reviewSkill(
  skillId: string,
  revision: number,
  sha256: string,
  decision: "enable" | "reject" | "revoke",
) {
  return runtimeFetch<SkillItem>(`/api/v1/skills/${encodeURIComponent(skillId)}/review`, {
    method: "POST",
    credentials: "same-origin",
    headers: {
      "Content-Type": "application/json",
      "If-Match": `"${revision}"`,
    },
    body: JSON.stringify({ sha256, decision }),
  });
}

export function listSkillUsage(skillId: string) {
  return runtimeFetch<SkillUsageResponse>(`/api/v1/skills/${encodeURIComponent(skillId)}/usage`);
}

// Agent MCP services
export type MCPConfig = Partial<MCPServer> & { headers?: Record<string, string>; keep_endpoint?: boolean };

export function mcpPath(id?: number) {
  return "/api/v1/mcp-servers" + (id ? "/" + id : "");
}

export function saveMCPServer(server: MCPConfig, id?: number) {
  return runtimeMutate<MCPServer>(mcpPath(id), server, id ? "PUT" : "POST");
}

export function deleteMCPServer(id: number) {
  return runtimeMutate(mcpPath(id), undefined, "DELETE");
}

export function discoverMCPServer(id: number) {
  return runtimeMutate<{ tools: NonNullable<MCPServer["tools"]> }>(mcpPath(id) + "/discover", {}, "POST");
}

// External MCP access
export function createAPIToken(payload: {
  project_id?: number | null;
  name: string;
  scopes: string[];
  max_active_runs?: number;
  expires_in_days?: number;
}) {
  return runtimeMutate<{ token: APIToken; plaintext: string }>("/api/v1/tokens", payload, "POST");
}

export function revokeAPIToken(id: number) {
  return runtimeMutate<{ revoked: number }>(`/api/v1/tokens/${id}/revoke`, {}, "POST");
}

export function deleteAPIToken(id: number) {
  return runtimeMutate<{ deleted: number }>(`/api/v1/tokens/${id}`, undefined, "DELETE");
}

// Approvals
export async function listApprovalRules(): Promise<ApprovalRule[]> {
  const res = await runtimeFetch<{ items: ApprovalRule[] }>("/api/v1/approvals/rules");
  return res.items ?? [];
}

export function saveApprovalRule(rule: Partial<ApprovalRule>, id?: number) {
  if (id) {
    return runtimeMutate<ApprovalRule>(`/api/v1/approvals/rules/${id}`, rule, "PUT");
  }
  return runtimeMutate<ApprovalRule>("/api/v1/approvals/rules", rule, "POST");
}

export function deleteApprovalRule(id: number) {
  return runtimeMutate<{ deleted: number }>(`/api/v1/approvals/rules/${id}`, undefined, "DELETE");
}

export function getApprovals(params: Record<string, string>, signal?: AbortSignal) {
  return runtimeFetch<ApprovalPage>("/api/v1/approvals/requests?" + new URLSearchParams(params), { signal });
}
export function approvalDetail(id: number) {
  return runtimeFetch<ApprovalRequest>(`/api/v1/approvals/requests/${id}`);
}
export type JevInstance = {
  id: string;
  revision: number;
  name: string;
  model: string;
  base_url: string;
  has_proxy: boolean;
};
export type JevDraft = Omit<JevInstance, "has_proxy"> & {
  api_key: string;
  proxy: string;
  clear_proxy: boolean;
};
const jevPath = "/api/v1/approvals/jev";
export function listJevInstances() {
  return runtimeFetch<{ items: JevInstance[] }>(jevPath);
}
export function saveJevInstance(draft: JevDraft) {
  const path = draft.id ? `${jevPath}/${encodeURIComponent(draft.id)}` : jevPath;
  return runtimeMutate<{ items: JevInstance[] }>(path, draft, draft.id ? "PUT" : "POST");
}
export function deleteJevInstance(item: JevInstance) {
  return runtimeMutate<{ items: JevInstance[] }>(
    `${jevPath}/${encodeURIComponent(item.id)}`,
    undefined,
    "DELETE",
    item.revision,
  );
}
export function fetchJevModels(draft: JevDraft) {
  return runtimeMutate<{ models: string[] }>(`${jevPath}/models`, draft);
}
export function testJevInstance(draft: JevDraft) {
  return runtimeMutate<{
    latency_ms: number;
    model: string;
    reply: string;
    choice: string;
    confidence: number;
    probabilities: Record<string, number>;
  }>(`${jevPath}/test`, draft);
}

export function approvalSettings() {
  return runtimeFetch<ApprovalSettings>("/api/v1/approvals/config");
}
export function saveApprovalSettings(config: ApprovalReview) {
  return runtimeMutate<ApprovalSettings>("/api/v1/approvals/config", config, "PUT");
}

export function decideApprovalRequest(id: number, decision: "approve" | "deny", note = "") {
  return runtimeMutate<{ status: string }>(`/api/v1/approvals/requests/${id}/${decision}`, { note }, "POST");
}

// LLM Pool, Sandbox, Server Logs
export type ChatRoleModels = Partial<Record<"auto" | "assistant", { model: string; locked: boolean }>>;

export type ModelCatalog = {
  chat_roles?: ChatRoleModels;
  default_model?: string;
  connections?: { id: string; name: string; excluded: boolean; conflict: boolean }[];
  items: LLMProfile[];
  source: "none" | "pool" | "instance";
  usable: number[];
  instances: string[];
};

export function getModelCatalog(signal?: AbortSignal) {
  return runtimeFetch<ModelCatalog>("/api/v1/llm/profiles", { signal });
}

export function setLLMOrder(before: number[], order: number[]) {
  return runtimeMutate<void>("/api/v1/llm/routes", { before, order }, "PATCH");
}

export function setLLMDisabled(id: number, disabled: boolean) {
  return runtimeMutate<void>(`/api/v1/llm/profiles/${id}/status`, { disabled }, "PATCH");
}

export type ChatModel = {
  key: string;
  name: string;
  model: string;
  profileId?: number;
  instanceId?: string;
};

export async function getChatModels() {
  const res = await getModelCatalog();
  const choices: ChatModel[] =
    res.source === "instance"
      ? (res.connections ?? []).map((p) => ({ key: p.id, name: p.name, model: p.name, instanceId: p.id }))
      : res.items
          .filter((p) => res.usable?.includes(p.id) ?? true)
          .map((p) => ({
            key: String(p.id),
            name: p.name,
            model: p.model,
            profileId: p.id,
            instanceId: p.instance_model_id,
          }));
  return { choices, defaultModel: res.default_model ?? "", chatRoles: res.chat_roles ?? {} };
}

export function saveLLMProfile(profile: Partial<LLMProfile> & { api_key?: string }, id?: number) {
  if (id) {
    return runtimeMutate<LLMProfile>(`/api/v1/llm/profiles/${id}`, profile, "PUT");
  }
  return runtimeMutate<LLMProfile>("/api/v1/llm/profiles", profile, "POST");
}

export function deleteLLMProfile(id: number) {
  return runtimeMutate<{ deleted: number }>(`/api/v1/llm/profiles/${id}`, undefined, "DELETE");
}

export function activateLLMProfile(id: number) {
  return runtimeMutate<{ activated?: number }>(`/api/v1/llm/profiles/${id}/activate`, {}, "POST");
}

export function testLLMProfile(id: number) {
  return runtimeMutate<{ ok?: boolean; latency_ms?: number; reply?: string; error?: string }>(
    `/api/v1/llm/profiles/${id}/test`,
    {},
    "POST",
  );
}

export function fetchUpstreamLLMModels(payload: {
  id?: number;
  format: string;
  base_url: string;
  proxy?: string;
  api_key?: string;
}) {
  return runtimeMutate<{ ok: boolean; models: string[]; error?: string }>("/api/v1/llm/models/fetch", payload, "POST");
}

export function testLLMDraft(payload: {
  id?: number;
  format: string;
  base_url: string;
  proxy?: string;
  model: string;
  api_key?: string;
}) {
  return runtimeMutate<{ ok: boolean; latency_ms?: number; reply?: string; error?: string }>(
    "/api/v1/llm/test-draft",
    payload,
    "POST",
  );
}

export async function listLLMHealth(signal?: AbortSignal): Promise<LLMHealthItem[]> {
  const res = await runtimeFetch<{ items: LLMHealthItem[] }>("/api/v1/llm/health", { signal });
  return res.items ?? [];
}

export function resetLLMHealth(id: number) {
  return runtimeMutate<{ reset: boolean }>(`/api/v1/llm/health/${id}/reset`, {}, "POST");
}

export function getLLMRetryPolicy() {
  return runtimeFetch<LLMRetryPolicy>("/api/v1/llm/retry-policy");
}

export function getLLMRecording() {
  return runtimeFetch<{ enabled: boolean }>("/api/v1/llm/recording");
}

export function setLLMRecording(enabled: boolean) {
  return runtimeMutate<{ enabled: boolean }>("/api/v1/llm/recording", { enabled }, "PUT");
}

export async function listLLMRecords(page = 0, pageSize = 40): Promise<LLMRecord[]> {
  const res = await runtimeFetch<{ items: LLMRecord[] }>(buildLLMRecordsQuery(page, pageSize));
  return res.items ?? [];
}

export function getLLMRecord(id: number) {
  return runtimeFetch<LLMRecord>(`/api/v1/llm/records/${id}`);
}

export function getSandboxStatus() {
  return runtimeFetch<SandboxStatus>("/api/v1/sandbox/status");
}

export function updateSandboxConfig(overrides: Record<string, unknown>) {
  return runtimeMutate<SandboxStatus>("/api/v1/sandbox/config", overrides, "PUT");
}

export async function listSandboxContainers(stats = false): Promise<SandboxContainer[]> {
  const res = await runtimeFetch<{ containers: SandboxContainer[] }>(
    `/api/v1/sandbox/containers${stats ? "?stats=1" : ""}`,
  );
  return res.containers ?? [];
}

export function taskSandboxAction(taskId: number, action: "start" | "stop" | "remove" | "reset") {
  return runtimeMutate<Record<string, unknown>>(`/api/v1/tasks/${taskId}/sandbox/${action}`, {}, "POST");
}

export async function listServerLogs(limit = 200): Promise<ServerLog[]> {
  const res = await runtimeFetch<{ items: ServerLog[] }>(`/api/v1/logs?limit=${limit}`);
  return res.items ?? [];
}

// Workspace File Explorer (Explorations & Projects)
export function listWorkspaceFiles(
  mode: WorkspaceFileMode,
  id: number,
  relPath = "",
  q = "",
): Promise<WorkspaceFileList> {
  const base = workspaceFilesBasePath(mode, id);
  const params = new URLSearchParams();
  if (relPath) params.set("path", relPath);
  if (q.trim()) params.set("q", q.trim());
  const qs = params.toString();
  return runtimeFetch<WorkspaceFileList>(`${base}${qs ? `?${qs}` : ""}`);
}

export function getWorkspaceFileContent(
  mode: WorkspaceFileMode,
  id: number,
  relPath: string,
): Promise<WorkspaceFileContent> {
  const base = workspaceFilesBasePath(mode, id);
  return runtimeFetch<WorkspaceFileContent>(`${base}/content?path=${encodeURIComponent(relPath)}`);
}

export function saveWorkspaceFileContent(
  mode: WorkspaceFileMode,
  id: number,
  relPath: string,
  content: string,
): Promise<{ path: string; size: number; saved: boolean }> {
  const base = workspaceFilesBasePath(mode, id);
  return runtimeMutate<{ path: string; size: number; saved: boolean }>(
    `${base}/content`,
    { path: relPath, content },
    "PUT",
  );
}

export function deleteWorkspaceFile(
  mode: WorkspaceFileMode,
  id: number,
  relPath: string,
): Promise<{ deleted: boolean; path: string }> {
  const base = workspaceFilesBasePath(mode, id);
  return runtimeFetch<{ deleted: boolean; path: string }>(`${base}?path=${encodeURIComponent(relPath)}`, {
    method: "DELETE",
    credentials: "same-origin",
  });
}

export function workspaceFileDownloadUrl(mode: WorkspaceFileMode, id: number, relPath: string): string {
  const base = workspaceFilesBasePath(mode, id);
  return `${base}/download?path=${encodeURIComponent(relPath)}`;
}

// System Metrics & Self-Update
export function getSystemMetrics() {
  return runtimeFetch<SystemMetrics>("/api/v1/system/metrics");
}

export function getSystemUpdateStatus() {
  return runtimeFetch<SystemUpdateStatus>("/api/v1/system/update/status");
}

export function checkSystemUpdate(proxy?: string) {
  return runtimeMutate<SystemUpdateStatus>("/api/v1/system/update/check", { proxy }, "POST");
}

export function applySystemUpdate(proxy?: string) {
  return runtimeMutate<{ started: boolean; status: SystemUpdateStatus }>(
    "/api/v1/system/update/apply",
    { proxy },
    "POST",
  );
}

export type JevVerdict = { choice: string; confidence: number; probabilities: Record<string, number> };
export type JevSimulation = {
  source: "rule" | "model" | "skipped";
  action: string;
  reason: string;
  model: string;
  revision: number;
  request: string;
  request_digest: string;
  policy_digest: string;
  evidence_notes: string[] | null;
  phase: string;
  failure: string;
  verdict: JevVerdict | null;
  attempts: ApprovalRequest["judge_attempts"] | null;
};
export function simulateJev(sample: {
  config: ApprovalReview;
  project_id: number;
  mode: "preview" | "run";
  tool: string;
  arguments_json: string;
  background: string;
}) {
  return runtimeMutate<JevSimulation>("/api/v1/approvals/jev/simulate", sample);
}
