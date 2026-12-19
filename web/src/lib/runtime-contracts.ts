export const LOCALE_HEADER = "X-Aegiss-Locale";

export function resolveRequestLocale(savedLocale?: string | null, documentLang?: string | null): "zh" | "en" {
  if (savedLocale === "en") return "en";
  if (savedLocale === "zh") return "zh";
  if (documentLang?.toLowerCase().startsWith("en")) return "en";
  return "zh";
}

export type LLMRetryPolicy = {
  connect: { attempts: number; delays_ms: number[] };
  empty: { attempts: number; delays_ms: number[] };
  intent: { attempts: number; interval_ms: number };
  breaker: { attempts: number; cooldowns_ms: number[] };
  test_timeout_ms: number;
  planning_timeout_ms: number;
  heartbeat_ms: number;
};

export type ServerLog = {
  seq: number;
  db_id?: number;
  ts: string;
  level: string;
  tag: string;
  text: string;
};

export const GLOBAL_SSE_EVENTS = [
  "approval.changed",
  "approval.pending",
  "approval.approved",
  "approval.denied",
  "approval.expired",
  "exploration_status",
  "conversation_status",
] as const;

export function dedupeServerLogs(prev: ServerLog[], entry: ServerLog, maxKeep = 200): ServerLog[] {
  if (prev.some((x) => x.seq === entry.seq)) {
    return prev;
  }
  return [...prev.slice(-(maxKeep - 1)), entry];
}

export function buildLLMRecordsQuery(page = 0, pageSize = 40): string {
  return `/api/v1/llm/records?page=${page}&page_size=${pageSize}`;
}

export type WorkspaceFileEntry = {
  name: string;
  path: string;
  is_dir: boolean;
  size: number;
  mod_time: string;
  ext?: string;
};

export type WorkspaceFileList = {
  root_exists: boolean;
  path: string;
  query?: string;
  entries: WorkspaceFileEntry[];
};

export type WorkspaceFileContent = {
  path: string;
  size: number;
  mime: string;
  is_binary: boolean;
  truncated: boolean;
  content: string;
};

export type WorkspaceFileMode = "exploration" | "project" | "conversation";

export function workspaceFilesBasePath(mode: WorkspaceFileMode, id: number): string {
  if (mode === "exploration") return `/api/v1/explorations/${id}/files`;
  if (mode === "conversation") return `/api/v1/conversations/${id}/files`;
  return `/api/v1/projects/${id}/files`;
}

export type SystemMetrics = {
  version: string;
  uptime_seconds: number;
  started_at: string;
  go_version: string;
  goos: string;
  goarch: string;
  num_cpu: number;
  goroutines: number;
  memory: {
    alloc_bytes: number;
    total_alloc_bytes: number;
    heap_inuse_bytes: number;
    live_heap_bytes: number;
    sys_bytes: number;
    num_gc: number;
  };
  db: {
    open_connections: number;
    in_use: number;
    idle: number;
    wait_count: number;
    wait_duration_ms: number;
    max_open_connections: number;
  };
  runtime: {
    active_explorations: number;
    active_conversations: number;
    active_main_agents: number;
    sandbox_mode: string;
    sandbox_enabled: boolean;
  };
};

export type SystemUpdateStatus = {
  current_version: string;
  in_docker: boolean;
  selfupdate_enabled: boolean;
  can_apply: boolean;
  repo: string;
  phase: string;
  progress_pct: number;
  message: string;
  checking: boolean;
  staging: boolean;
  update_available: boolean;
  latest_release?: {
    tag_name: string;
    name?: string;
    body?: string;
    published_at?: string;
    html_url?: string;
  } | null;
  last_checked_at?: string;
  last_error?: string;
  proxy_set?: boolean;
  comparable?: boolean;
};
