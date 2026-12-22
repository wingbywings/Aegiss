"use client";

import {
  createContext,
  type FormEvent,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useEffectEvent,
  useMemo,
  useState,
} from "react";

import Link from "next/link";
import { usePathname, useSearchParams } from "next/navigation";

import {
  Activity as ActivityIcon,
  Boxes,
  ChevronsUpDown,
  FolderCog,
  FolderOpen,
  FolderPlus,
  Languages,
  Layers,
  Library,
  LoaderCircle,
  LogOut,
  Menu,
  MessageSquare,
  Moon,
  Network,
  PanelLeftClose,
  PanelLeftOpen,
  Settings,
  Settings2,
  ShieldAlert,
  SlidersHorizontal,
  Sparkles,
  Sun,
  X,
} from "lucide-react";

import { RecordingControl } from "@/app/(main)/settings/recording-control";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";
import { consoleCopy } from "@/lib/console-i18n";
import { getLocalStorageValue, setLocalStorageValue } from "@/lib/local-storage.client";
import { useLocale } from "@/lib/locale";
import {
  createProject,
  fetchHealth,
  GLOBAL_SSE_EVENTS,
  listConversations,
  listExplorations,
  listProjects,
  loginSession,
  logoutSession,
  type ProjectSummary,
  pendingApprovalsByWorker,
  RuntimeAPIError,
  setupPassword,
} from "@/lib/runtime-api";
import { canLeaveSettings } from "@/lib/settings-navigation";
import { resolveSettings } from "@/lib/settings-sections";

import { Connectivity } from "./connectivity";

const PROJECT_STORAGE_KEY = "aegiss.console.project_id";
const SIDEBAR_COLLAPSED_KEY = "aegiss.console.sidebar_collapsed";

type ConsoleContextValue = {
  projects: ProjectSummary[];
  projectId: string;
  setProjectId: (id: string) => void;
  updateProject: (project: ProjectSummary) => void;
  removeProject: (id: string) => void;
  openNewProject: () => void;
  pendingApprovals: number;
  refreshGlobal: () => Promise<void>;
  eventTick: number;
};

const ConsoleContext = createContext<ConsoleContextValue | null>(null);

export function useConsoleContext() {
  const context = useContext(ConsoleContext);
  if (!context) throw new Error("ConsoleShell is required");
  return context;
}

export function EmptyDomain() {
  const { openNewProject } = useConsoleContext();
  const { locale } = useLocale();
  const copy = consoleCopy[locale];
  return (
    <div className="grid justify-items-center gap-4 rounded-xl border border-dashed p-12">
      <p className="text-muted-foreground text-sm">{copy.noProjects}</p>
      <Button onClick={openNewProject}>
        <FolderPlus />
        {copy.newProject}
      </Button>
    </div>
  );
}

const NAV_GROUPS = [
  {
    label: "navFeatures",
    items: [
      { href: "/tasks/", key: "navTasks", icon: ActivityIcon },
      { href: "/chat/", key: "navChat", icon: MessageSquare },
      { href: "/materials/", key: "navMaterials", icon: FolderOpen },
      { href: "/artifacts/", key: "navArtifacts", icon: Library },
      { href: "/research/", key: "navResearch", icon: Library },
      { href: "/knowledge/", key: "navKnowledge", icon: Network },
    ],
  },
  {
    label: "navSystem",
    items: [
      { href: "/settings/?tab=llm", key: "navModels", icon: Boxes },
      { href: "/skills/", key: "navSkills", icon: Sparkles },
      { href: "/approvals/", key: "navApprovals", icon: ShieldAlert },
      { href: "/settings/?tab=domains", key: "navDomains", icon: FolderCog },
      { href: "/settings/", key: "navSettings", icon: Settings2 },
    ],
  },
] as const;

export function ConsoleShell({ children }: { children: ReactNode }) {
  const pathname = usePathname() || "/tasks/";
  const params = useSearchParams();
  const settingsKey = pathname.startsWith("/settings") ? resolveSettings(params.get("tab")).navKey : null;
  const settingsProject = settingsKey ? params.get("project") : null;
  const { locale, changeLocale } = useLocale();
  const copy = consoleCopy[locale];

  const [checking, setChecking] = useState(true);
  const [setupRequired, setSetupRequired] = useState(false);
  const [needsAuth, setNeedsAuth] = useState(false);
  const [password, setPassword] = useState("");
  const [authBusy, setAuthBusy] = useState(false);
  const [authError, setAuthError] = useState("");

  const [projects, setProjects] = useState<ProjectSummary[]>([]);
  const [projectId, setProjectIdState] = useState("");
  const [pendingApprovals, setPendingApprovals] = useState(0);
  const [runningTasks, setRunningTasks] = useState(0);
  const [runningConversations, setRunningConversations] = useState(0);
  const [eventTick, setEventTick] = useState(0);
  const [mobileOpen, setMobileOpen] = useState(false);
  const [collapsed, setCollapsed] = useState(false);
  const [creating, setCreating] = useState(false);
  const [saving, setSaving] = useState(false);
  const [projectError, setProjectError] = useState("");
  const [preferences, showPreferences] = useState(false);
  useEffect(() => {
    const open = () => showPreferences(true);
    window.addEventListener("aegiss:preferences", open);
    return () => window.removeEventListener("aegiss:preferences", open);
  }, []);
  const [dark, setDark] = useState(false);

  const setProjectId = useCallback((id: string) => {
    setProjectIdState(id);
    if (window.location.pathname.replace(/\/$/, "") === "/tasks") {
      window.history.replaceState(null, "", `/tasks/?project=${encodeURIComponent(id)}`);
    } else {
      const url = new URL(window.location.href);
      if (url.pathname.startsWith("/chat")) url.searchParams.delete("agent");
      if (url.searchParams.has("project") || url.pathname.startsWith("/settings")) {
        url.searchParams.set("project", id);
        window.history.replaceState(null, "", url);
      }
    }
    setMobileOpen(false);
    setLocalStorageValue(PROJECT_STORAGE_KEY, id);
  }, []);

  const loadWorkspace = useCallback(async () => {
    setChecking(true);
    setAuthError("");
    try {
      const health = await fetchHealth();
      if (health.setup_required) {
        setSetupRequired(true);
        setNeedsAuth(true);
        return;
      }
      setSetupRequired(false);
      const list = await listProjects();
      setProjects(list);
      setNeedsAuth(false);
      const qProject =
        typeof window !== "undefined" ? new URLSearchParams(window.location.search).get("project") || "" : "";
      const saved = getLocalStorageValue(PROJECT_STORAGE_KEY);
      if (qProject && list.some((p) => String(p.id) === qProject)) {
        setProjectIdState(qProject);
        setLocalStorageValue(PROJECT_STORAGE_KEY, qProject);
      } else if (saved && list.some((p) => String(p.id) === saved)) {
        setProjectIdState(saved);
      } else if (list.length > 0) {
        const firstId = String(list[0].id);
        setProjectIdState(firstId);
        setLocalStorageValue(PROJECT_STORAGE_KEY, firstId);
      }
    } catch (err) {
      if (err instanceof RuntimeAPIError && err.status === 401) {
        setNeedsAuth(true);
      } else {
        setAuthError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setChecking(false);
    }
  }, []);

  useEffect(() => {
    const darkMode = getLocalStorageValue("desk-dark") === "true";
    document.documentElement.classList.toggle("dark", darkMode);
    setDark(darkMode);
    setCollapsed(getLocalStorageValue(SIDEBAR_COLLAPSED_KEY) === "true");
    void loadWorkspace();
  }, [loadWorkspace]);

  const toggleCollapsed = useCallback(() => {
    setCollapsed((value) => {
      const next = !value;
      setLocalStorageValue(SIDEBAR_COLLAPSED_KEY, String(next));
      return next;
    });
  }, []);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (!(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== "b") return;
      if (window.matchMedia("(max-width: 1023px)").matches) return;
      event.preventDefault();
      toggleCollapsed();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [toggleCollapsed]);

  useEffect(() => {
    const syncProject = (id: string | null) => {
      if (id && projects.some((p) => String(p.id) === id)) {
        setProjectIdState(id);
        setLocalStorageValue(PROJECT_STORAGE_KEY, id);
      }
    };
    syncProject(settingsProject);
    const onPopState = () => syncProject(new URL(location.href).searchParams.get("project"));
    window.addEventListener("popstate", onPopState);
    return () => window.removeEventListener("popstate", onPopState);
  }, [projects, settingsProject]);

  const removeProject = useCallback(
    (id: string) => {
      setProjects((prev) => prev.filter((p) => p.id !== id));
      if (projectId === id) {
        const next = projects.find((p) => p.id !== id)?.id ?? "";
        setProjectIdState(next);
        setLocalStorageValue(PROJECT_STORAGE_KEY, next);
      }
      const url = new URL(window.location.href);
      if (url.searchParams.get("project") !== id) return;
      if (url.pathname.startsWith("/settings")) {
        window.history.replaceState(null, "", "/settings/?tab=domains");
      } else {
        url.searchParams.delete("project");
        url.searchParams.delete("id");
        url.searchParams.delete("agent");
        window.history.replaceState(null, "", url);
      }
    },
    [projectId, projects],
  );
  const onProjectDeleted = useEffectEvent((id: string) => removeProject(id));

  // Global SSE event subscription (zero-poll refresh + pending approvals counter)
  useEffect(() => {
    if (needsAuth || checking) return;
    let counter: AbortController | undefined;
    const es = new EventSource(
      `/api/v1/events/stream${projectId ? `?project_id=${projectId}&global_approvals=1` : ""}`,
      {
        withCredentials: true,
      },
    );
    const onGlobal = () => {
      setEventTick((n) => n + 1);
      counter?.abort();
      counter = new AbortController();
      const { signal } = counter;
      void pendingApprovalsByWorker("", undefined, signal)
        .then((reqs) => {
          if (!signal.aborted) setPendingApprovals(reqs.pending);
        })
        .catch(() => undefined);
      if (projectId) {
        void listExplorations(projectId, signal)
          .then((list) => {
            if (!signal.aborted) setRunningTasks(list.filter((item) => item.status === "open").length);
          })
          .catch(() => undefined);
      } else {
        setRunningTasks(0);
      }
      void listConversations(projectId || undefined, signal)
        .then((list) => {
          if (!signal.aborted) setRunningConversations(list.filter((item) => Boolean(item.running)).length);
        })
        .catch(() => undefined);
    };
    onGlobal();
    es.addEventListener("ready", onGlobal);
    es.onmessage = onGlobal;
    es.addEventListener("project_deleted", (event) => {
      onProjectDeleted(JSON.parse(event.data).project_id);
      onGlobal();
    });
    for (const ev of GLOBAL_SSE_EVENTS) {
      es.addEventListener(ev, onGlobal);
    }
    return () => {
      counter?.abort();
      es.close();
    };
  }, [needsAuth, checking, projectId]);

  const toggleTheme = () => {
    const next = !dark;
    document.documentElement.classList.toggle("dark", next);
    setLocalStorageValue("desk-dark", String(next));
    setDark(next);
  };

  async function handleAuthSubmit(e: FormEvent) {
    e.preventDefault();
    if (!password.trim()) return;
    setAuthBusy(true);
    setAuthError("");
    try {
      if (setupRequired) {
        await setupPassword(password);
        setSetupRequired(false);
      }
      await loginSession(password);
      setPassword("");
      await loadWorkspace();
    } catch (err) {
      setAuthError(err instanceof Error ? err.message : String(err));
    } finally {
      setAuthBusy(false);
    }
  }

  async function handleNewProject(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const data = new FormData(e.currentTarget);
    const name = String(data.get("name")).trim();
    if (!name || saving || !canLeaveSettings(true)) return;
    setSaving(true);
    setProjectError("");
    try {
      const project = await createProject(name);
      setProjects((prev) => [...prev, project]);
      setProjectId(String(project.id));
      setCreating(false);
    } catch (err) {
      setProjectError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  }

  async function handleLogout() {
    if (!canLeaveSettings()) return;
    await logoutSession().catch(() => undefined);
    setNeedsAuth(true);
    setProjects([]);
    setProjectIdState("");
    setPendingApprovals(0);
    setRunningTasks(0);
    setRunningConversations(0);
    setMobileOpen(false);
    setCreating(false);
  }

  const ctxValue = useMemo<ConsoleContextValue>(
    () => ({
      projects,
      projectId,
      setProjectId,
      updateProject: (project) => setProjects((prev) => prev.map((p) => (p.id === project.id ? project : p))),
      removeProject,
      openNewProject: () => setCreating(true),
      pendingApprovals,
      refreshGlobal: loadWorkspace,
      eventTick,
    }),
    [projects, projectId, setProjectId, removeProject, pendingApprovals, loadWorkspace, eventTick],
  );

  if (checking) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-background text-muted-foreground text-sm">
        {copy.loading}
      </div>
    );
  }

  if (needsAuth) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-muted/20 p-6">
        <form onSubmit={handleAuthSubmit} className="w-full max-w-sm space-y-4 rounded-xl border bg-card p-6 shadow-sm">
          <div className="flex items-center gap-2.5">
            <img src="/aegiss-icon-192.png" alt="" className="size-8 rounded-lg" />
            <div>
              <h1 className="font-semibold text-base">{setupRequired ? copy.setupTitle : copy.authTitle}</h1>
              <p className="text-muted-foreground text-xs">{copy.brand}</p>
            </div>
          </div>
          {authError && <p className="rounded-md bg-destructive/10 px-3 py-2 text-destructive text-xs">{authError}</p>}
          <Input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            placeholder={copy.passwordPlaceholder}
            autoFocus
          />
          <Button type="submit" className="w-full" disabled={authBusy}>
            {setupRequired ? copy.submitSetup : copy.submitLogin}
          </Button>
          <div className="space-y-1 border-t pt-3 text-center text-[11px] text-muted-foreground">
            <p>
              {copy.legalCopyright} ·{" "}
              <a
                href="https://www.gnu.org/licenses/agpl-3.0.html"
                target="_blank"
                rel="noreferrer"
                className="underline hover:text-foreground"
              >
                AGPL-3.0
              </a>{" "}
              ·{" "}
              <a
                href="https://github.com/wingbywings/Aegiss"
                target="_blank"
                rel="noreferrer"
                className="underline hover:text-foreground"
              >
                {copy.legalSource}
              </a>
            </p>
            <p>{copy.legalLicense}</p>
          </div>
        </form>
      </div>
    );
  }

  const railLabel = collapsed ? "lg:hidden" : "";
  const sidebarBody = (
    <div
      className={`flex h-full flex-col gap-3 overflow-y-auto overscroll-contain bg-sidebar p-3 ${
        collapsed ? "lg:items-center lg:px-1.5" : ""
      }`}
    >
      <div className={`flex items-center justify-between px-1 ${collapsed ? "lg:flex-col lg:gap-2 lg:px-0" : ""}`}>
        <Link
          href="/tasks/"
          onClick={() => setMobileOpen(false)}
          className="flex items-center gap-2.5 font-semibold text-sm"
          title={copy.brand}
        >
          <img src="/aegiss-icon-192.png" alt="" className="size-7 rounded-md" />
          <span className={railLabel}>{copy.brand}</span>
        </Link>
        <div className="flex items-center gap-1">
          <Button
            variant="ghost"
            size="icon"
            className="hidden lg:inline-flex"
            aria-label={collapsed ? copy.expandSidebar : copy.collapseSidebar}
            title={collapsed ? copy.expandSidebar : copy.collapseSidebar}
            aria-pressed={collapsed}
            onClick={toggleCollapsed}
          >
            {collapsed ? <PanelLeftOpen className="size-4" /> : <PanelLeftClose className="size-4" />}
          </Button>
          <Button
            variant="ghost"
            size="icon"
            className="lg:hidden"
            aria-label={copy.closeMenu}
            onClick={() => setMobileOpen(false)}
          >
            <X className="size-4" />
          </Button>
        </div>
      </div>

      <div
        className={`space-y-1.5 rounded-xl border border-blue-200 bg-blue-50 p-2 text-blue-800 dark:border-blue-400/30 dark:bg-blue-500/10 dark:text-blue-200 ${
          collapsed ? "lg:w-full lg:border-0 lg:bg-transparent lg:p-0 dark:lg:bg-transparent" : ""
        }`}
      >
        <div className={`flex items-center gap-1 ${collapsed ? "lg:hidden" : ""}`}>
          <label htmlFor="project-id" className="mr-auto flex items-center gap-1.5 pl-1 font-semibold text-xs">
            <Layers className="size-4" />
            {copy.projectLabel}
          </label>
          <Button variant="ghost" size="xs" className="px-1.5" onClick={ctxValue.openNewProject}>
            <FolderPlus />
            {copy.newProject}
          </Button>
          {projectId && (
            <Button asChild variant="ghost" size="icon-sm">
              <Link
                href={`/settings/?tab=domains&project=${projectId}`}
                onClick={() => setMobileOpen(false)}
                aria-label={copy.domainSettings}
                title={copy.domainSettings}
              >
                <Settings />
              </Link>
            </Button>
          )}
        </div>
        {collapsed && (
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="outline"
                size="icon"
                className="mx-auto hidden size-9 lg:inline-flex"
                aria-label={copy.projectLabel}
                onClick={toggleCollapsed}
              >
                <Layers className="size-4" />
              </Button>
            </TooltipTrigger>
            <TooltipContent side="right">
              {projects.find((p) => String(p.id) === projectId)?.name ?? copy.projectLabel}
            </TooltipContent>
          </Tooltip>
        )}
        <div className={`relative ${collapsed ? "lg:hidden" : ""}`}>
          <select
            id="project-id"
            value={projectId}
            title={projects.find((p) => String(p.id) === projectId)?.name}
            onChange={(e) => {
              if (canLeaveSettings(true)) setProjectId(e.target.value);
            }}
            className="h-10 w-full min-w-0 appearance-none truncate rounded-lg border border-blue-200 bg-background pr-8 pl-2.5 font-semibold text-base text-foreground shadow-xs transition-colors hover:border-blue-400 focus-visible:outline-2 focus-visible:outline-blue-500 dark:border-blue-400/40 dark:hover:border-blue-300"
          >
            {projects.length === 0 ? (
              <option value="">{copy.noProjects}</option>
            ) : (
              projects.map((p) => (
                <option key={p.id} value={String(p.id)}>
                  {p.name}
                </option>
              ))
            )}
          </select>
          <ChevronsUpDown className="pointer-events-none absolute top-1/2 right-2.5 size-4 -translate-y-1/2" />
        </div>
      </div>

      <nav className="min-h-0 flex-1 space-y-3 overflow-y-auto [@media(max-height:480px)]:flex-none">
        {NAV_GROUPS.map(({ label, items }) => (
          <section
            key={label}
            aria-label={copy[label]}
            className={`space-y-1 not-first:border-t not-first:pt-3 ${collapsed ? "lg:w-full" : ""}`}
          >
            <h2 className={`px-2.5 pb-1 font-medium text-muted-foreground text-xs ${railLabel}`}>{copy[label]}</h2>
            {items.map(({ href, key, icon: Icon }) => {
              const active = settingsKey
                ? key === settingsKey
                : pathname === href.slice(0, -1) || pathname.startsWith(href);
              const separator = href.includes("?") ? "&" : "?";
              const projectQuery =
                projectId && key !== "navApprovals" && key !== "navDomains" ? `${separator}project=${projectId}` : "";
              const link = (
                <Link
                  key={href}
                  href={href + projectQuery}
                  aria-current={active ? "page" : undefined}
                  title={copy[key]}
                  onClick={() => setMobileOpen(false)}
                  className={`relative flex min-h-9 items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-sm transition-colors ${
                    collapsed ? "lg:justify-center lg:px-0" : ""
                  } ${
                    active
                      ? "bg-sidebar-primary/10 font-medium text-sidebar-accent-foreground"
                      : "text-sidebar-foreground/80 hover:bg-sidebar-accent"
                  }`}
                >
                  <Icon className="size-4 shrink-0" />
                  <span className={railLabel}>{copy[key]}</span>
                  {key === "navTasks" && runningTasks > 0 && (
                    <span
                      role="status"
                      aria-label={copy.runningTasksIndicator}
                      title={copy.runningTasksIndicator}
                      className={`ml-auto inline-flex items-center text-blue-600 dark:text-blue-400 ${
                        collapsed ? "lg:absolute lg:top-1 lg:right-1 lg:ml-0" : ""
                      }`}
                    >
                      <LoaderCircle className={`size-3.5 motion-safe:animate-spin ${collapsed ? "lg:size-3" : ""}`} />
                    </span>
                  )}
                  {key === "navChat" && runningConversations > 0 && (
                    <span
                      role="status"
                      aria-label={copy.runningConversationsIndicator}
                      title={copy.runningConversationsIndicator}
                      className={`ml-auto inline-flex items-center text-emerald-600 dark:text-emerald-400 ${
                        collapsed ? "lg:absolute lg:top-1 lg:right-1 lg:ml-0" : ""
                      }`}
                    >
                      <LoaderCircle className={`size-3.5 motion-safe:animate-spin ${collapsed ? "lg:size-3" : ""}`} />
                    </span>
                  )}
                  {key === "navApprovals" && pendingApprovals > 0 && (
                    <Badge
                      variant="destructive"
                      className={`ml-auto h-5 px-1.5 text-[11px] ${
                        collapsed ? "lg:absolute lg:top-0.5 lg:right-0.5 lg:ml-0 lg:h-4 lg:min-w-4 lg:px-1" : ""
                      }`}
                    >
                      {pendingApprovals}
                    </Badge>
                  )}
                </Link>
              );
              if (!collapsed) return link;
              return (
                <Tooltip key={href}>
                  <TooltipTrigger asChild>{link}</TooltipTrigger>
                  <TooltipContent side="right">{copy[key]}</TooltipContent>
                </Tooltip>
              );
            })}
          </section>
        ))}
      </nav>

      <div className={`space-y-1.5 border-t pt-3 ${collapsed ? "lg:w-full" : ""}`}>
        <Button
          variant="ghost"
          size="sm"
          className={`w-full justify-start gap-2 text-xs ${collapsed ? "lg:justify-center lg:px-0" : ""}`}
          title={locale === "zh" ? "个人偏好" : "Preferences"}
          onClick={() => showPreferences(true)}
        >
          <SlidersHorizontal />
          <span className={railLabel}>{locale === "zh" ? "个人偏好" : "Preferences"}</span>
        </Button>
        <div className={`flex items-center gap-1.5 ${collapsed ? "lg:flex-col" : ""}`}>
          <Button
            variant="outline"
            size="sm"
            className={`flex-1 justify-start gap-2 text-xs ${collapsed ? "lg:size-8 lg:flex-none lg:justify-center lg:px-0" : ""}`}
            onClick={() => changeLocale(locale === "zh" ? "en" : "zh")}
            aria-label={copy.localeLabel}
            title={copy.localeLabel}
          >
            <Languages className="size-3.5" />
            <span className={railLabel}>{locale === "zh" ? "中文 / EN" : "EN / 中文"}</span>
          </Button>
          <Button variant="outline" size="icon" className="size-8" onClick={toggleTheme} aria-label={copy.themeToggle}>
            {dark ? <Sun className="size-3.5" /> : <Moon className="size-3.5" />}
          </Button>
          <Button variant="outline" size="icon" className="size-8" onClick={handleLogout} aria-label={copy.logout}>
            <LogOut className="size-3.5" />
          </Button>
        </div>
        <div className={`flex items-center justify-between px-1 pt-1 text-[11px] text-muted-foreground ${railLabel}`}>
          <span>{copy.legalCopyright}</span>
          <span className="flex items-center gap-1.5">
            <a
              href="https://www.gnu.org/licenses/agpl-3.0.html"
              target="_blank"
              rel="noreferrer"
              className="underline hover:text-foreground"
              title={copy.legalLicense}
            >
              AGPL-3.0
            </a>
            <span>·</span>
            <a
              href="https://github.com/wingbywings/Aegiss"
              target="_blank"
              rel="noreferrer"
              className="underline hover:text-foreground"
            >
              {copy.legalSource}
            </a>
          </span>
        </div>
      </div>
    </div>
  );

  return (
    <ConsoleContext.Provider value={ctxValue}>
      <Dialog open={preferences} onOpenChange={showPreferences}>
        <DialogContent aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>
              {locale === "zh" ? "个人偏好 · 本浏览器立即生效" : "Preferences · applied in this browser"}
            </DialogTitle>
          </DialogHeader>
          <div className="flex gap-3">
            <Button variant="outline" onClick={() => changeLocale(locale === "zh" ? "en" : "zh")}>
              中文 / EN
            </Button>
            <Button variant="outline" onClick={toggleTheme}>
              {copy.themeToggle}
            </Button>
          </div>
          <label className="grid gap-2 text-sm">
            {locale === "zh" ? "发送快捷键" : "Send shortcut"}
            <select
              className="rounded-md border bg-background p-2"
              defaultValue={getLocalStorageValue("aegiss-send-key") ?? "enter"}
              onChange={(e) => {
                setLocalStorageValue("aegiss-send-key", e.target.value);
                window.dispatchEvent(new Event("aegiss:shortcut"));
              }}
            >
              <option value="enter">Enter</option>
              <option value="modified">Ctrl / ⌘ + Enter</option>
            </select>
            {locale === "zh" ? "Shift + Enter 换行" : "Shift + Enter for a new line"}
          </label>
          <div className="space-y-1 border-t pt-3 text-muted-foreground text-xs">
            <p className="font-medium text-foreground">{copy.legalNoticeLabel}</p>
            <p>{copy.legalCopyright}</p>
            <p>{copy.legalLicense}</p>
            <p className="flex gap-3">
              <a
                href="https://www.gnu.org/licenses/agpl-3.0.html"
                target="_blank"
                rel="noreferrer"
                className="underline hover:text-foreground"
              >
                GNU AGPL-3.0
              </a>
              <a
                href="https://github.com/wingbywings/Aegiss"
                target="_blank"
                rel="noreferrer"
                className="underline hover:text-foreground"
              >
                {copy.legalSource} (GitHub)
              </a>
            </p>
          </div>
        </DialogContent>
      </Dialog>
      <Dialog
        open={creating}
        onOpenChange={(open) => {
          if (!saving) {
            setCreating(open);
            setProjectError("");
          }
        }}
      >
        <DialogContent aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>{copy.newProject}</DialogTitle>
          </DialogHeader>
          <form onSubmit={handleNewProject} className="space-y-4">
            <Input
              name="name"
              aria-label={copy.projectName}
              placeholder={copy.projectName}
              maxLength={120}
              required
              pattern=".*\S.*"
            />
            {projectError && <p role="alert">{projectError}</p>}
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                disabled={saving}
                onClick={() => {
                  setCreating(false);
                  setProjectError("");
                }}
              >
                {copy.cancel}
              </Button>
              <Button type="submit" disabled={saving}>
                {saving ? copy.saving : copy.create}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
      <TooltipProvider>
        <div className="react-console flex min-h-screen bg-background text-foreground">
          {mobileOpen && (
            <button
              type="button"
              aria-label={copy.closeMenu}
              className="fixed inset-0 z-40 bg-black/40 lg:hidden"
              onClick={() => setMobileOpen(false)}
            />
          )}
          <aside
            id="console-sidebar"
            className={`fixed top-0 left-0 z-40 h-dvh w-64 shrink-0 border-r shadow-lg transition-[width] duration-200 lg:sticky lg:z-auto lg:block lg:shadow-none ${
              collapsed ? "lg:w-14" : "lg:w-60"
            } ${mobileOpen ? "block" : "hidden"}`}
          >
            {sidebarBody}
          </aside>
          <div className="flex min-w-0 flex-1 flex-col">
            <header className="flex h-12 items-center justify-between border-b px-4 lg:hidden">
              <Button
                variant="ghost"
                size="icon"
                aria-label={copy.openMenu}
                aria-controls="console-sidebar"
                aria-expanded={mobileOpen}
                onClick={() => setMobileOpen(true)}
              >
                <Menu className="size-4" />
              </Button>
              <span className="font-semibold text-sm">{copy.brand}</span>
              <Link href="/approvals/">
                {pendingApprovals > 0 && <Badge variant="destructive">{pendingApprovals}</Badge>}
              </Link>
            </header>
            <main
              key={settingsKey ?? (pathname.startsWith("/approvals") ? "approvals" : projectId)}
              className="min-w-0 flex-1 p-4 md:p-6"
            >
              <Connectivity locale={locale} />
              {!settingsKey && <RecordingControl compact />}
              {authError ? (
                <div role="alert">
                  {authError} <Button onClick={() => void loadWorkspace()}>{copy.refresh}</Button>
                </div>
              ) : (
                children
              )}
            </main>
          </div>
        </div>
      </TooltipProvider>
    </ConsoleContext.Provider>
  );
}
