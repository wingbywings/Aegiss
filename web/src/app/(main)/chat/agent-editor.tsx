"use client";

import { type FormEvent, useState } from "react";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { consoleCopy } from "@/lib/console-i18n";
import { useLocale } from "@/lib/locale";
import { type ChatAgent, deleteChatAgent, type LLMProfile, RuntimeAPIError, saveChatAgent } from "@/lib/runtime-api";
import { useDraftGuard } from "@/lib/settings-navigation";

export function AgentEditor({
  project,
  agent,
  profiles,
  onClose,
  onChange,
}: {
  project: string;
  agent: ChatAgent | null;
  profiles: LLMProfile[];
  onClose: () => void;
  onChange: (value: ChatAgent | null) => void;
}) {
  const { locale } = useLocale();
  const copy = consoleCopy[locale];
  const c = copy.chat;
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [dirty, mark] = useState(false);
  useDraftGuard(dirty, true);

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const item: ChatAgent = {
      name: String(data.get("name")).trim(),
      key: agent?.key ?? String(data.get("key")).trim(),
      prompt: String(data.get("prompt")).trim(),
      llm_profile_id: data.has("profile") ? Number(data.get("profile")) || null : agent?.llm_profile_id,
    };
    setBusy(true);
    try {
      onChange(await saveChatAgent(project, item, !!agent));
    } catch (e) {
      const code = e instanceof RuntimeAPIError ? e.code : "";
      if (code === "agent_key_taken") setError(c.keyTaken);
      else if (code === "invalid_chat_agent") setError(c.invalidAgent);
      else setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  async function remove() {
    if (!agent || !window.confirm(c.deleteConfirm)) return;
    setBusy(true);
    try {
      await deleteChatAgent(project, agent.key);
      onChange(null);
    } catch (e) {
      setError(String(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) onClose();
      }}
    >
      <DialogContent className="sm:max-w-lg max-h-[90dvh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{agent ? c.editAgent : c.newAgent}</DialogTitle>
          <DialogDescription>{c.agentInfo}</DialogDescription>
        </DialogHeader>
        <form onChange={() => mark(true)} onSubmit={save} className="grid gap-4">
          <div className="grid grid-cols-2 gap-3">
            <div className="space-y-1">
              <label htmlFor="agent-name">{c.nameLabel}</label>
              <Input id="agent-name" name="name" required maxLength={64} defaultValue={agent?.name} />
            </div>
            <div className="space-y-1">
              <label htmlFor="agent-key">{c.keyLabel}</label>
              <Input
                id="agent-key"
                name="key"
                className="font-mono"
                required
                pattern="[a-z][a-z0-9_\-]{0,47}"
                title={c.keyHint}
                maxLength={48}
                disabled={!!agent}
                defaultValue={agent?.key}
                placeholder="reviewer"
              />
            </div>
            <p className="col-span-2 text-muted-foreground text-xs">{c.keyHint}</p>
          </div>
          <div className="space-y-1">
            <label htmlFor="agent-prompt">{c.promptLabel}</label>
            <Textarea
              id="agent-prompt"
              name="prompt"
              className="min-h-36"
              maxLength={12000}
              required
              defaultValue={agent?.prompt}
              placeholder={c.promptPlaceholder}
            />
          </div>
          {(profiles.length > 0 || agent?.llm_profile_id) && (
            <label className="grid gap-1.5">
              {c.defaultModel}
              <select
                name="profile"
                defaultValue={agent?.llm_profile_id ?? ""}
                className="h-9 w-full rounded-md border border-input bg-background px-3 text-sm"
              >
                <option value="">{c.modelDefaultOption}</option>
                {agent?.llm_profile_id && !profiles.some((p) => p.id === agent.llm_profile_id) && (
                  <option value={agent.llm_profile_id}>
                    #{agent.llm_profile_id} · {locale === "zh" ? "不可用" : "Unavailable"}
                  </option>
                )}
                {profiles.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name} ({p.model})
                  </option>
                ))}
              </select>
            </label>
          )}
          {error && (
            <p role="alert" className="text-destructive text-sm">
              {error}
            </p>
          )}
          <DialogFooter>
            {agent && (
              <Button
                type="button"
                variant="ghost"
                disabled={busy}
                className="mr-auto text-destructive"
                onClick={remove}
              >
                {c.deleteAgent}
              </Button>
            )}
            <Button type="button" variant="outline" onClick={onClose} disabled={busy}>
              {copy.cancel}
            </Button>
            <Button type="submit" disabled={busy}>
              {copy.save}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
