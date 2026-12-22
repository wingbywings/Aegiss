"use client";

import { type FormEvent, useCallback, useEffect, useRef, useState } from "react";

import Link from "next/link";
import { useSearchParams } from "next/navigation";

import { Bot, Files, MessageSquarePlus, Pencil, Send, Square, Trash2 } from "lucide-react";

import { ApprovalFocus } from "@/components/console/approval-records";
import { useConsoleContext } from "@/components/console/console-shell";
import { moduleToneClass } from "@/components/console/detail-layout";
import { MessageInput } from "@/components/console/message-input";
import { SessionTodosControl } from "@/components/console/session-todos-dialog";
import { SIDE_QUESTION_DIALOG_CLASS, SideQuestionWorkspace } from "@/components/console/side-question-workspace";
import { ActivityTranscript } from "@/components/console/transcript";
import { TranscriptHistory } from "@/components/console/transcript-history";
import { WorkspaceFileExplorer } from "@/components/console/workspace-file-explorer";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { useTailScroll } from "@/hooks/use-tail-scroll";
import { applyConversationTodo, mergeActivities } from "@/lib/agent-activity";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import {
  type Activity,
  type ChatAgent,
  type ChatModel,
  type ChatRoleModels,
  type Conversation,
  createConversation,
  deleteConversation,
  getChatModels,
  getConversationActivityPage,
  listChatAgents,
  listConversations,
  patchConversation,
  RuntimeAPIError,
  type SessionTodos,
  sendConversationMessage,
  stopConversation,
} from "@/lib/runtime-api";
import { cn } from "@/lib/utils";

export default function ChatPage() {
  const { projectId } = useConsoleContext();
  const params = useSearchParams();
  const agent = params.get("project") === projectId ? params.get("agent") : null;
  return <DomainChat key={`${projectId}/${agent}`} projectId={projectId} initialAgent={agent} />;
}

function DomainChat({ projectId, initialAgent }: { projectId: string; initialAgent: string | null }) {
  const { locale } = useLocale();
  const copy = consoleCopy[locale];
  const cCopy = copy.chat;

  const [items, setItems] = useState<Conversation[]>([]);
  const [models, setModels] = useState<ChatModel[]>([]);
  const [defaultModel, setDefaultModel] = useState("");
  const [chatRoles, setChatRoles] = useState<ChatRoleModels>({});
  const [liveModels, setLiveModels] = useState<Record<number, { id: number; model: string }>>({});
  const [selectedId, setSelectedId] = useState<number>(() =>
    typeof window === "undefined" ? 0 : Number(new URL(location.href).searchParams.get("conversation")) || 0,
  );
  const [approvalStates, setApprovalStates] = useState<Record<number, string>>({});
  const [activities, setActivities] = useState<Activity[]>([]);
  const [todos, setTodos] = useState<SessionTodos | null>(null);
  const [hasMore, setHasMore] = useState(false);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [historyError, setHistoryError] = useState("");
  const [loaded, setLoaded] = useState(false);
  const [historyNonce, setHistoryNonce] = useState(0);
  const gen = useRef(0);
  const [newTitle, setNewTitle] = useState("");
  const [agents, setAgents] = useState<ChatAgent[]>([]);
  const defaultAgent = projectId ? "auto" : "assistant";
  const [agentKey, setAgentKey] = useState(initialAgent ? initialAgent : defaultAgent);
  const custom = agentKey !== "assistant" && agentKey !== "auto" && agentKey !== "research_planner";
  const chosenAgent = agents.find((agent) => agent.key === agentKey);
  const [modelOverride, setModelOverride] = useState<string | null>(null);
  const agentModel = chosenAgent?.llm_profile_id?.toString() ?? "";
  const role =
    agentKey === "auto" || agentKey === "assistant" || agentKey === "research_planner"
      ? chatRoles[agentKey]
      : undefined;
  const modelKey = role?.locked ? "" : (modelOverride ?? agentModel);
  const selectedModel = models.find((m) => m.key === modelKey);
  const missingModel = (!!modelKey && !selectedModel) || (!!role?.locked && !role.model);
  const [message, setMessage] = useState("");
  const [running, setRunning] = useState(false);
  const [showSide, setShowSide] = useState(false);
  const [showFiles, setShowFiles] = useState(false);
  const [renaming, setRenaming] = useState<Conversation | null>(null);
  const [renameTitle, setRenameTitle] = useState("");
  const [renameBusy, setRenameBusy] = useState(false);
  const [renameError, setRenameError] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const canCreate = !busy && (!custom || !!chosenAgent) && !missingModel;

  function chooseAgent(key: string) {
    setAgentKey(key);
    setModelOverride(null);
  }

  const loadList = useCallback(async () => {
    try {
      const [list, catalog, custom] = await Promise.all([
        listConversations(projectId || undefined),
        getChatModels().catch(() => ({ choices: [], defaultModel: "", chatRoles: {} })),
        projectId ? listChatAgents(projectId) : [],
      ]);
      setItems(list);
      setAgents(custom);
      setModels(catalog.choices);
      setDefaultModel(catalog.defaultModel);
      setChatRoles(catalog.chatRoles);
      setSelectedId((prev) => (prev && list.some((c) => c.id === prev) ? prev : (list[0]?.id ?? 0)));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [projectId]);

  useEffect(() => {
    void loadList();
  }, [loadList]);

  // biome-ignore lint/correctness/useExhaustiveDependencies: historyNonce explicitly retriggers initial page + SSE load on retry
  useEffect(() => {
    // Load the latest page first, then open SSE starting after its newest ID.
    setActivities([]);
    setTodos(null);
    setApprovalStates({});
    setRunning(false);
    setMessage("");
    setHasMore(false);
    setLoadingOlder(false);
    setHistoryError("");
    setLoaded(false);
    setShowFiles(false);
    if (!selectedId) return;
    const n = ++gen.current;
    let closed = false;
    let es: EventSource | undefined;

    void (async () => {
      try {
        const page = await getConversationActivityPage(selectedId, { limit: 50 });
        if (closed || n !== gen.current) return;
        setActivities(page.items);
        setTodos(page.todos ?? null);
        setHasMore(page.has_more);
        setLoaded(true);
        const cursor = page.items.at(-1)?.id ?? 0;
        es = new EventSource(`/api/v1/conversations/${selectedId}/events?after=${cursor}`, { withCredentials: true });
        const onAct = (evt: MessageEvent) => {
          try {
            const act = JSON.parse(evt.data) as Activity;
            // The final result already carries token counts for the turn.
            if (act.kind === "usage") return;
            if (act.kind === "model") {
              const model = act.summary;
              if (model) {
                setLiveModels((prev) =>
                  (prev[selectedId]?.id ?? 0) >= act.id ? prev : { ...prev, [selectedId]: { id: act.id, model } },
                );
              }
              return;
            }
            setActivities((prev) => (prev.some((a) => a.id === act.id) ? prev : mergeActivities(prev, [act])));
            setTodos((prev) => applyConversationTodo(prev, act));
          } catch {
            // ignore keepalive
          }
        };
        es.addEventListener("activity", onAct as EventListener);
        es.addEventListener("approval_states", (evt) => setApprovalStates(JSON.parse(evt.data)));
        let wasRunning = false;
        es.addEventListener("status", (evt: MessageEvent) => {
          try {
            const st = JSON.parse(evt.data) as { status: string };
            if (st.status.startsWith("approval.")) return;
            const active = st.status === "running";
            setRunning(active);
            if (wasRunning && !active) void loadList();
            wasRunning = active;
          } catch {
            // ignore
          }
        });
      } catch (e) {
        if (closed || n !== gen.current) return;
        setHistoryError(e instanceof Error ? e.message : String(e));
        setLoaded(true);
      }
    })();

    return () => {
      closed = true;
      es?.close();
    };
  }, [selectedId, loadList, historyNonce]);

  async function loadOlder(force = false) {
    const first = activities[0];
    if (!selectedId || !first || loadingOlder || !hasMore || (historyError && !force)) return;
    const n = gen.current;
    setLoadingOlder(true);
    setHistoryError("");
    try {
      const r = await getConversationActivityPage(selectedId, { before: first.id, limit: 50 });
      if (n !== gen.current) return;
      setActivities((prev) => mergeActivities(r.items, prev));
      setHasMore(r.has_more);
    } catch (e) {
      if (n !== gen.current) return;
      setHistoryError(e instanceof Error ? e.message : String(e));
    } finally {
      if (n === gen.current) setLoadingOlder(false);
    }
  }

  const { ref, onScroll, stick } = useTailScroll({
    resetKey: selectedId,
    firstId: activities[0]?.id,
    lastId: activities.at(-1)?.id,
    hasMore: hasMore && !historyError,
    loading: loadingOlder || !loaded,
    onLoadOlder: () => void loadOlder(),
  });

  async function handleCreate(e: FormEvent) {
    e.preventDefault();
    if (!canCreate) return;
    setBusy(true);
    setError("");
    try {
      const created = await createConversation({
        project_id: projectId ? Number(projectId) : null,
        agent_key: agentKey,
        title: newTitle.trim(),
        llm_profile_id: selectedModel?.profileId,
        instance_model_id: selectedModel?.profileId ? undefined : selectedModel?.instanceId,
        use_model_pool: custom && modelOverride === "",
      });
      setNewTitle("");
      setModelOverride(null);
      await loadList();
      setSelectedId(created.id);
    } catch (err) {
      if (err instanceof RuntimeAPIError && err.code === "chat_model_unavailable") {
        setError(cCopy.modelUnavailable);
        await loadList();
      } else {
        setError(err instanceof Error ? err.message : String(err));
      }
    } finally {
      setBusy(false);
    }
  }

  async function handleSend(e: FormEvent) {
    e.preventDefault();
    const text = message.trim();
    if (!text || !selectedId || busy || running) return;
    setBusy(true);
    setError("");
    setRunning(true);
    try {
      await sendConversationMessage(selectedId, text);
      setMessage("");
      stick();
    } catch (err) {
      setRunning(false);
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function handleStop() {
    if (!selectedId) return;
    try {
      await stopConversation(selectedId);
      setRunning(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  function openRename(conv: Conversation) {
    setRenaming(conv);
    setRenameTitle(conv.title);
    setRenameError("");
  }

  async function submitRename(e: FormEvent) {
    e.preventDefault();
    if (!renaming || renameBusy) return;
    const next = renameTitle.trim();
    if (!next) return;
    setRenameBusy(true);
    setRenameError("");
    try {
      await patchConversation(renaming.id, { title: next });
      setRenaming(null);
      await loadList();
    } catch (err) {
      setRenameError(err instanceof Error ? err.message : String(err));
    } finally {
      setRenameBusy(false);
    }
  }

  async function handleDelete(id: number) {
    await deleteConversation(id);
    if (selectedId === id) setSelectedId(0);
    await loadList();
  }

  function agentLabel(conv: Conversation) {
    if (conv.agent_kind === "auto") return `${cCopy.expert} · @auto`;
    if (conv.agent_kind === "research_planner") return `${cCopy.researchPlanner} · @research_planner`;
    if (conv.agent_kind === "assistant") return `${cCopy.assistant} · @assistant`;
    return `${conv.agent_name ? `${conv.agent_name} · ` : ""}@${conv.agent_key}`;
  }

  let agentHint: string = cCopy.assistantHint;
  if (agentKey === "auto") agentHint = cCopy.expertHint;
  else if (agentKey === "research_planner") agentHint = cCopy.researchPlannerHint;
  const conversations = items.map((c) => {
    // A replay can start before the latest model returned by the list.
    const live = liveModels[c.id];
    const model = live && live.id > (c.model_activity_id ?? 0) ? live.model : c.last_model;
    const binding =
      c.agent_kind === "auto" || c.agent_kind === "assistant" || c.agent_kind === "research_planner"
        ? chatRoles[c.agent_kind]
        : undefined;
    const preset = binding?.locked
      ? binding.model
      : (models.find((m) =>
          c.instance_model_id
            ? m.instanceId === c.instance_model_id
            : c.llm_profile_id && m.profileId === c.llm_profile_id,
        )?.model ??
        binding?.model ??
        defaultModel);
    let modelLabel: string = cCopy.modelPending;
    if (model) modelLabel = `${cCopy.activeModel} · ${model}`;
    else if (preset) modelLabel = `${cCopy.presetModel} · ${preset}`;
    return { ...c, modelLabel };
  });
  const current = conversations.find((c) => c.id === selectedId);
  const showAutoEmpty =
    !!current && current.agent_kind === "auto" && loaded && !activities.length && !hasMore && !historyError;
  const showResearchPlannerEmpty =
    !!current && current.agent_kind === "research_planner" && loaded && !activities.length && !hasMore && !historyError;
  let bodyContent = null;
  if (current) {
    if (!loaded && !activities.length && !historyError) {
      bodyContent = <p className="py-8 text-center text-muted-foreground text-sm">{copy.loading}</p>;
    } else if (showAutoEmpty || showResearchPlannerEmpty) {
      const examples = showResearchPlannerEmpty
        ? [cCopy.researchExample1, cCopy.researchExample2]
        : [cCopy.taskExample, cCopy.toolExample];
      bodyContent = (
        <div className="mx-auto flex max-w-md flex-col gap-2 py-10 text-sm">
          <h3 className="mb-2 flex items-center gap-2 font-medium">
            <Bot className="size-5" />
            {showResearchPlannerEmpty ? cCopy.researchPlanner : cCopy.expert}
          </h3>
          {examples.map((text) => (
            <button
              key={text}
              type="button"
              onClick={() => setMessage(text)}
              className="rounded-lg border px-3 py-2.5 text-left text-muted-foreground hover:bg-muted hover:text-foreground"
            >
              {text}
            </button>
          ))}
        </div>
      );
    } else {
      bodyContent = (
        <ActivityTranscript
          key={current.id}
          foldAgentTools
          approvalStates={approvalStates}
          activities={activities}
          emptyLabel={historyError ? "" : copy.emptyState}
        />
      );
    }
  }

  return (
    <div className="space-y-4">
      <div>
        <h1 className="font-semibold text-xl">{cCopy.title}</h1>
        <p className="text-muted-foreground text-sm">{cCopy.subtitle}</p>
      </div>
      {error && <p className="rounded-lg bg-destructive/10 px-3 py-2 text-destructive text-xs">{error}</p>}

      <div className="grid gap-4 lg:h-[calc(100dvh-8rem)] lg:min-h-96 lg:grid-cols-[290px_minmax(0,1fr)] lg:grid-rows-[minmax(0,1fr)]">
        <div className="flex min-h-0 min-w-0 flex-col gap-3">
          <form
            onSubmit={handleCreate}
            className={cn("shrink-0 space-y-2 rounded-xl border p-3 shadow-xs", moduleToneClass("sky"))}
          >
            <div className="flex items-center justify-between">
              <label htmlFor="chat-agent" className="flex items-center gap-1.5 font-medium text-xs">
                <Bot className="size-4" />
                {cCopy.agentLabel}
              </label>
              {projectId && (
                <Button asChild size="sm" variant="ghost" className="h-7 px-1.5 text-xs">
                  <Link href={`/settings/?tab=agents&project=${projectId}`}>{cCopy.manageAgents}</Link>
                </Button>
              )}
            </div>
            <div className="flex items-center gap-1">
              <select
                id="chat-agent"
                value={agentKey}
                onChange={(e) => chooseAgent(e.target.value)}
                className="h-9 min-w-0 flex-1 rounded-md border border-input bg-background px-2 text-sm"
              >
                {custom && !chosenAgent && (
                  <option value={agentKey} disabled>
                    @{agentKey} · {locale === "zh" ? "暂不可用" : "Unavailable"}
                  </option>
                )}
                {projectId && <option value="auto">{cCopy.expert} · @auto</option>}
                {projectId && <option value="research_planner">{cCopy.researchPlanner} · @research_planner</option>}
                <option value="assistant">{cCopy.assistant} · @assistant</option>
                {agents.map((a) => (
                  <option key={a.key} value={a.key}>
                    {a.name} · @{a.key}
                  </option>
                ))}
              </select>
            </div>
            <p className="text-muted-foreground text-xs leading-relaxed">{projectId ? agentHint : cCopy.noDomain}</p>
            <div className="flex items-center justify-between gap-2 text-xs">
              <label htmlFor="chat-model" className="font-medium">
                {cCopy.model}
              </label>
              {models.length > 0 && !missingModel ? (
                <span className="text-muted-foreground">{cCopy.modelScope}</span>
              ) : (
                <Link href="/settings/?tab=llm" className="underline">
                  {cCopy.manageModels}
                </Link>
              )}
            </div>
            <select
              id="chat-model"
              title={selectedModel?.model ?? role?.model ?? defaultModel}
              value={modelKey}
              disabled={busy || !!role?.locked || (!models.length && !missingModel)}
              onChange={(e) => setModelOverride(e.target.value)}
              className="h-9 w-full min-w-0 truncate rounded-md border border-input bg-background px-2 text-sm"
            >
              <option value="">
                {role
                  ? `${role.model || cCopy.modelUnavailable} · ${role.locked ? (locale === "zh" ? "全局角色已锁定" : "Locked by global role") : cCopy.agentDefault}`
                  : defaultModel
                    ? `${defaultModel} · ${cCopy.modelDefaultOption}`
                    : cCopy.modelDefaultOption}
              </option>
              {missingModel && !!modelKey && (
                <option value={modelKey} disabled>
                  {cCopy.modelUnavailable}
                </option>
              )}
              {models.map((m) => (
                <option key={m.key} value={m.key}>
                  {m.key === agentModel ? `${cCopy.agentDefault} · ` : ""}
                  {m.model}
                  {m.name !== m.model ? ` (${m.name})` : ""}
                </option>
              ))}
            </select>
            <Input
              value={newTitle}
              onChange={(e) => setNewTitle(e.target.value)}
              placeholder={cCopy.newTitlePlaceholder}
              className="h-8 text-xs"
            />
            <Button type="submit" size="sm" className="w-full" disabled={!canCreate}>
              <MessageSquarePlus className="mr-1.5 size-3.5" />
              {cCopy.createBtn}
            </Button>
          </form>

          <div
            className={cn(
              "max-h-[36dvh] min-h-0 space-y-1.5 overflow-y-auto rounded-xl border p-2 shadow-xs lg:max-h-none lg:flex-1",
              moduleToneClass("indigo"),
            )}
          >
            <p className="px-1.5 pt-0.5 pb-1 font-medium text-muted-foreground text-xs">
              {locale === "zh" ? "会话列表" : "Conversations"}
              {items.length > 0 ? ` · ${items.length}` : ""}
            </p>
            {items.length === 0 ? (
              <p className="py-6 text-center text-muted-foreground text-xs">{copy.emptyState}</p>
            ) : (
              conversations.map((c) => (
                <div
                  key={c.id}
                  className={`flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-xs ${
                    c.id === selectedId ? "bg-background/85 font-medium shadow-xs" : "hover:bg-background/70"
                  }`}
                >
                  <button type="button" onClick={() => setSelectedId(c.id)} className="min-w-0 flex-1 text-left">
                    <div className="truncate">{c.title}</div>
                    <div className="truncate text-[11px] text-muted-foreground">{agentLabel(c)}</div>
                    <div className="truncate text-[11px] text-muted-foreground" title={c.modelLabel}>
                      {c.modelLabel}
                    </div>
                  </button>
                  <Button variant="ghost" size="icon" className="size-6" onClick={() => openRename(c)}>
                    <Pencil className="size-3" />
                  </Button>
                  <Button variant="ghost" size="icon" className="size-6" onClick={() => void handleDelete(c.id)}>
                    <Trash2 className="size-3" />
                  </Button>
                </div>
              ))
            )}
          </div>
        </div>

        <div
          className={cn(
            "flex h-[70dvh] min-h-96 min-w-0 flex-col overflow-hidden rounded-xl border p-4 shadow-xs lg:h-full lg:min-h-0",
            moduleToneClass("teal"),
          )}
        >
          {!current ? (
            <div className="flex flex-1 items-center justify-center">
              <p className="text-center text-muted-foreground text-sm">{cCopy.noChat}</p>
            </div>
          ) : (
            <>
              <div className="mb-3 flex shrink-0 flex-wrap items-center justify-between gap-2 border-teal-200/70 border-b pb-2.5 dark:border-teal-400/20">
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <h2 className="max-w-full truncate font-semibold text-sm">{current.title}</h2>
                  <Badge variant="outline" className="max-w-full">
                    <span className="truncate">{agentLabel(current)}</span>
                  </Badge>
                  <span className="wrap-anywhere text-muted-foreground text-xs">{current.modelLabel}</span>
                  {running && <Badge>{cCopy.running}</Badge>}
                </div>
                <div className="flex shrink-0 items-center gap-2">
                  <SessionTodosControl key={current.id} title={current.title} todos={todos} />
                  <Button variant="outline" size="sm" onClick={() => setShowFiles(true)}>
                    <Files className="mr-1.5 size-3.5" />
                    {cCopy.filesTitle}
                  </Button>
                  <Button variant="outline" size="sm" onClick={() => setShowSide(true)}>
                    {cCopy.sideTitle}
                  </Button>
                </div>
              </div>
              <div className="shrink-0">
                <ApprovalFocus conversation={current.id} />
              </div>
              <div
                ref={ref}
                onScroll={onScroll}
                className="wrap-anywhere min-h-0 flex-1 space-y-3 overflow-y-auto pr-1"
              >
                <TranscriptHistory
                  loading={loadingOlder}
                  hasMore={hasMore}
                  error={historyError}
                  onRetry={() => (activities.length ? void loadOlder(true) : setHistoryNonce((n) => n + 1))}
                />
                {bodyContent}
              </div>
              <form
                onSubmit={handleSend}
                className="mt-4 flex shrink-0 gap-2 border-teal-200/70 border-t pt-3 dark:border-teal-400/20"
              >
                <MessageInput
                  value={message}
                  onChange={(e) => setMessage(e.target.value)}
                  placeholder={cCopy.msgPlaceholder}
                  disabled={busy || running}
                />
                {running ? (
                  <Button type="button" variant="destructive" onClick={() => void handleStop()}>
                    <Square className="mr-1.5 size-3.5" />
                    {cCopy.stop}
                  </Button>
                ) : (
                  <Button type="submit" disabled={busy || !message.trim()}>
                    <Send className="mr-1.5 size-3.5" />
                    {cCopy.send}
                  </Button>
                )}
              </form>
            </>
          )}
        </div>
      </div>

      <Dialog
        open={!!renaming}
        onOpenChange={(open) => {
          if (!open && !renameBusy) {
            setRenaming(null);
            setRenameError("");
          }
        }}
      >
        <DialogContent className="sm:max-w-md" aria-describedby={undefined}>
          <DialogHeader>
            <DialogTitle>{cCopy.renamePrompt}</DialogTitle>
          </DialogHeader>
          <form onSubmit={submitRename} className="space-y-4">
            <Input
              value={renameTitle}
              onChange={(e) => setRenameTitle(e.target.value)}
              maxLength={120}
              required
              autoFocus
            />
            {renameError && (
              <p className="rounded-md bg-destructive/10 px-3 py-2 text-destructive text-xs">{renameError}</p>
            )}
            <DialogFooter>
              <Button
                type="button"
                variant="outline"
                disabled={renameBusy}
                onClick={() => {
                  setRenaming(null);
                  setRenameError("");
                }}
              >
                {copy.cancel}
              </Button>
              <Button type="submit" disabled={renameBusy || !renameTitle.trim()}>
                {copy.save}
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <Dialog open={showFiles && !!current} onOpenChange={setShowFiles}>
        <DialogContent
          className={cn(
            "flex h-[min(85dvh,54rem)] max-h-[90dvh] flex-col gap-0 overflow-hidden p-0 sm:max-w-4xl lg:max-w-5xl",
            moduleToneClass("sky"),
          )}
          aria-describedby={undefined}
        >
          <DialogHeader className="shrink-0 border-sky-200/70 border-b px-5 py-4 pr-12 dark:border-sky-400/20">
            <DialogTitle className="wrap-anywhere min-w-0 leading-snug">
              {cCopy.filesTitle}
              {current ? ` · ${current.title}` : ""}
            </DialogTitle>
          </DialogHeader>
          <div className="min-h-0 flex-1 overflow-auto px-5 py-4">
            {current && (
              <WorkspaceFileExplorer
                key={current.id}
                mode="conversation"
                project={current.project_id ? String(current.project_id) : ""}
                targetId={current.id}
              />
            )}
          </div>
          <DialogFooter className="mx-0 mb-0 shrink-0 border-sky-200/70 border-t px-5 py-3 dark:border-sky-400/20">
            <Button type="button" variant="outline" onClick={() => setShowFiles(false)}>
              {locale === "zh" ? "关闭" : "Close"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={showSide && !!current} onOpenChange={setShowSide}>
        <DialogContent className={SIDE_QUESTION_DIALOG_CLASS} aria-describedby={undefined}>
          <DialogHeader className="shrink-0 border-violet-200/70 border-b px-5 py-4 pr-12 dark:border-violet-400/20">
            <DialogTitle className="min-w-0 wrap-anywhere leading-snug">
              {cCopy.sideTitle}
              {current ? ` · ${current.title}` : ""}
            </DialogTitle>
          </DialogHeader>
          {current && <SideQuestionWorkspace key={current.id} mode="conversation" targetId={current.id} />}
          <DialogFooter className="mx-0 mb-0 shrink-0 border-violet-200/70 border-t px-5 py-3 dark:border-violet-400/20">
            <Button type="button" variant="outline" onClick={() => setShowSide(false)}>
              {locale === "zh" ? "关闭" : "Close"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
