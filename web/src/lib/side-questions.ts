export type SideLookup = {
  kind: "trace" | "facts" | "receipts" | "artifacts" | "excerpt" | "node";
  id?: number;
  query?: string;
  offset?: number;
  before?: number;
};

export type SideScope = {
  revision?: number;
  attempt_id?: number;
  historical?: boolean;
  intent_id?: number;
};

export type SideSnapshot = {
  scope: SideScope;
  attempts?: { id: number; state: string }[] | null;
  archives?: number[] | null;
  archived: boolean;
  default_model?: string;
};

export function sideTarget(intentId: number, role: string, scope?: SideScope) {
  return {
    role: intentId ? "worker" : role,
    intent_id: intentId,
    revision: scope?.revision,
    attempt_id: scope?.attempt_id,
  };
}

export function sideQuery(intentId: number, role: string, selection: string) {
  const qs = new URLSearchParams(intentId ? { intent_id: String(intentId) } : { role });
  if (/^a[1-9]\d*$/.test(selection)) qs.set("attempt_id", selection.slice(1));
  if (/^r\d+$/.test(selection)) qs.set("archive", selection.slice(1));
  return qs.toString();
}

export function sideLookup(kind: SideLookup["kind"], text: string): SideLookup | undefined {
  const value = text.trim();
  if (!value) return kind === "excerpt" || kind === "node" ? undefined : { kind };
  if (/^#?[1-9]\d*$/.test(value)) {
    const id = Number(value.replace("#", ""));
    return Number.isSafeInteger(id) ? { kind, id } : undefined;
  }
  return kind === "trace" && value.length <= 80 ? { kind, query: value } : undefined;
}

// A reference in generated prose is only a suggestion. The server validates
// it against the open scope when the user explicitly asks to inspect it.
export function sideCitations(text: string, worker: boolean) {
  const ids = new Map<string, SideLookup>();
  for (const match of text.matchAll(/(事实|回执|步骤|节点|意图|目标|fact|receipt|step|node|intent|goal)\s*#(\d+)/gi)) {
    const id = Number(match[2]);
    if (!Number.isSafeInteger(id) || id < 1) continue;
    const label = match[1].toLowerCase();
    let kind: SideLookup["kind"] = "node";
    if (worker) {
      if (label === "事实" || label === "fact") kind = "facts";
      else if (label === "回执" || label === "receipt") kind = "receipts";
      else if (label === "步骤" || label === "step") kind = "trace";
      else continue;
    } else if (["步骤", "step", "receipt", "回执"].includes(label)) continue;
    ids.set(kind + id, { kind, id });
    if (ids.size >= 6) break;
  }
  return [...ids.values()];
}
