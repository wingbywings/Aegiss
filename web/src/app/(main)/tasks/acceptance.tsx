"use client";

import { useState } from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale } from "@/lib/locale";
import { type Acceptance, type ExplorationNode, type Receipt, runtimeFetch, runtimeMutate } from "@/lib/runtime-api";

export function acceptanceFrom(data: FormData): Acceptance | undefined {
  const text = (key: string) => String(data.get(key) ?? "").trim();
  const checks = {
    file: text("delivery"),
    command: text("command"),
    url: text("source"),
    artifact_id: Number(text("artifact")),
    review: data.has("review"),
    confirm: data.has("confirm"),
  };
  return Object.values(checks).some(Boolean) ? checks : undefined;
}

export function AcceptanceFields({ initial }: { initial?: Acceptance } = {}) {
  const zh = useLocale().locale === "zh";
  return (
    <details className="rounded-md border p-3 text-sm">
      <summary className="cursor-pointer font-medium">
        {zh ? "验收要求（可选）" : "Acceptance checks (optional)"}
      </summary>
      <div className="mt-3 grid gap-3">
        <p className="text-xs text-muted-foreground">
          {zh
            ? "填写的条件必须全部满足。命令和网址对 Agent 可见，请勿填写密钥。"
            : "All supplied checks are required. Commands and URLs are visible to agents. Omit secrets."}
        </p>
        <label htmlFor="check-delivery" className="grid gap-1">
          {zh ? "交付文件 · 相对任务根目录" : "Delivery · relative to task root"}
          <Input
            id="check-delivery"
            name="delivery"
            defaultValue={initial?.file}
            placeholder="report.md"
            maxLength={768}
          />
        </label>
        <label htmlFor="check-command" className="grid gap-1">
          {zh ? "必须成功执行的完整命令" : "Exact command that must succeed"}
          <Input
            id="check-command"
            name="command"
            defaultValue={initial?.command}
            placeholder="go test ./..."
            maxLength={2048}
          />
        </label>
        <label htmlFor="check-source" className="grid gap-1">
          {zh ? "最终来源网址 · 不含查询参数" : "Final source URL · no query parameters"}
          <Input
            id="check-source"
            name="source"
            defaultValue={initial?.url}
            type="url"
            placeholder="https://example.org/report"
            maxLength={2048}
          />
        </label>
        <label htmlFor="check-artifact" className="grid gap-1">
          {zh ? "成果版本 ID" : "Artifact version ID"}
          <Input id="check-artifact" name="artifact" defaultValue={initial?.artifact_id} type="number" min={1} />
        </label>
        <label>
          <input name="review" defaultChecked={initial?.review} type="checkbox" />{" "}
          {zh ? "必须通过独立复核" : "Require independent review"}
        </label>
        <label>
          <input name="confirm" defaultChecked={initial?.confirm} type="checkbox" />{" "}
          {zh ? "由我确认交付" : "Require my confirmation"}
        </label>
      </div>
    </details>
  );
}

export function EvidenceDetails({
  task,
  node,
  reload,
}: {
  task: number;
  node: ExplorationNode;
  reload: () => Promise<unknown>;
}) {
  const zh = useLocale().locale === "zh";
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const data = node.payload as {
    acceptance?: Acceptance;
    receipts?: Receipt[];
    pending_confirmation?: boolean;
    confirmed?: boolean;
  };
  const check = data?.acceptance;
  async function decide(approve: boolean) {
    setBusy(true);
    setError("");
    try {
      await runtimeMutate(`/api/v1/explorations/${task}/goals/${node.id}/decision`, {
        version: node.content_version,
        approve,
      });
      await reload();
    } catch {
      setError(
        zh
          ? "未能保存决定，请刷新并检查文件和证据是否发生变化。"
          : "Could not save the decision. Refresh and check for changes to the evidence.",
      );
    } finally {
      setBusy(false);
    }
  }
  return (
    <>
      {check && (
        <div className="space-y-1">
          <p className="font-medium">{zh ? "必须满足" : "Required checks"}</p>
          {check.file && (
            <p>
              {zh ? "文件" : "File"} · {check.file}
            </p>
          )}
          {check.command && (
            <p>
              {zh ? "命令" : "Command"} · <code>{check.command}</code>
            </p>
          )}
          {check.url && <p>WebFetch · {check.url}</p>}
          {Boolean(check.artifact_id) && (
            <p>
              {zh ? "成果版本" : "Artifact"} #{check.artifact_id}
            </p>
          )}
          {check.review && <p>{zh ? "独立复核" : "Independent review"}</p>}
          {check.confirm && (
            <p>
              {data.confirmed ? (zh ? "本人已确认" : "Confirmed") : zh ? "需本人确认" : "Your confirmation required"}
            </p>
          )}
        </div>
      )}
      {data?.confirmed === false && (
        <p className="text-amber-600">
          {zh ? "已要求返工，等待新证据" : "Rework requested. Waiting for new evidence."}
        </p>
      )}
      {data?.receipts?.map((r) => (
        <ReceiptCard key={r.id} r={r} />
      ))}
      {data?.pending_confirmation && (
        <div className="flex flex-wrap gap-2">
          <Button type="button" size="sm" disabled={busy} onClick={() => void decide(true)}>
            {zh ? "确认本版交付" : "Accept this version"}
          </Button>
          <Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => void decide(false)}>
            {zh ? "要求返工" : "Request rework"}
          </Button>
          {error && <p role="alert">{error}</p>}
        </div>
      )}
    </>
  );
}

function ReceiptCard({ r }: { r: Receipt }) {
  const zh = useLocale().locale === "zh";
  return (
    <details className="mt-2 rounded border p-2 wrap-anywhere">
      <summary className="cursor-pointer">
        {zh ? "系统回执" : "System receipt"} #{r.id} · {r.tool} · {r.state} · {new Date(r.started_at).toLocaleString()}
      </summary>
      <p>
        {zh ? "修订" : "Revision"} {r.revision} · {zh ? "执行尝试" : "Attempt"} #{r.attempt_id}
      </p>
      <p>{r.target}</p>
      {r.exit_code != null && (
        <p>
          {zh ? "退出码" : "Exit code"} {r.exit_code}
        </p>
      )}
      {r.http_status != null && <p>HTTP {r.http_status}</p>}
      <p>
        {r.size_bytes} B ·{" "}
        {r.sha256 && (
          <>
            SHA-256 <code>{r.sha256}</code>
          </>
        )}
      </p>
    </details>
  );
}

type Archive = {
  revision: number;
  goal: string;
  description: string;
  nodes: {
    id: number;
    kind: string;
    state: string;
    payload: { summary?: string; evidence?: string; resolution?: string };
  }[];
};
type Attempt = {
  id: number;
  intent_id: number;
  revision: number;
  owner: string;
  state: string;
  started_at: string;
  finished_at?: string;
};
type Entry = Receipt | Archive | Attempt;
type Section = "revisions" | "receipts" | "attempts";

export function ExecutionHistory({ task }: { task: number }) {
  const zh = useLocale().locale === "zh";
  const [section, setSection] = useState<Section>();
  const [entries, setEntries] = useState<Entry[]>([]);
  const [busy, setBusy] = useState(false);
  const [more, setMore] = useState(false);
  const [error, setError] = useState(false);
  async function load(next: Section, before = 0) {
    setError(false);
    setBusy(true);
    if (!before) {
      setSection(next);
      setEntries([]);
      setMore(false);
    }
    try {
      const page = await runtimeFetch<{ items: Entry[] }>(`/api/v1/explorations/${task}/${next}?before=${before}`);
      setEntries((prev) => (before ? [...prev, ...page.items] : page.items));
      setMore(page.items.length === (next === "revisions" ? 10 : 100));
    } catch {
      setError(true);
    } finally {
      setBusy(false);
    }
  }
  const last = entries.at(-1);
  return (
    <details className="text-xs">
      <summary className="cursor-pointer font-medium">
        {zh ? "修订历史与执行记录" : "Revision and execution history"}
      </summary>
      <div className="my-2 flex flex-wrap gap-2">
        {(["revisions", "attempts", "receipts"] as const).map((s, i) => (
          <Button
            key={s}
            type="button"
            size="sm"
            variant={section === s ? "secondary" : "outline"}
            disabled={busy}
            onClick={() => void load(s)}
          >
            {(zh ? ["历史修订", "执行尝试", "工具回执"] : ["Past revisions", "Attempts", "Receipts"])[i]}
          </Button>
        ))}
      </div>
      <div className="max-h-80 overflow-y-auto wrap-anywhere">
        {error && <p role="alert">{zh ? "加载失败，请重试" : "Could not load history. Retry."}</p>}
        {section && !busy && !error && !entries.length && <p>{zh ? "暂无记录" : "No records yet"}</p>}
        {entries.map((r) =>
          "tool" in r ? (
            <ReceiptCard key={r.id} r={r} />
          ) : "goal" in r ? (
            <details key={r.revision} className="my-2 border-t pt-2">
              <summary className="cursor-pointer">
                R{r.revision} · {r.goal}
              </summary>
              <p>{r.description}</p>
              {r.nodes
                ?.filter((n) => n.kind === "goal" || n.kind === "fact")
                .map((n) => (
                  <p key={n.id} className="mt-2">
                    #{n.id} · {n.state} · {n.payload.summary} {n.payload.resolution || n.payload.evidence}
                  </p>
                ))}
            </details>
          ) : (
            <p key={r.id} className="border-t py-2">
              #{r.id} · R{r.revision} · {zh ? "工作项" : "Intent"} #{r.intent_id} · {r.owner} · {r.state} ·{" "}
              {new Date(r.started_at).toLocaleString()}{" "}
              {r.finished_at && "– " + new Date(r.finished_at).toLocaleString()}
            </p>
          ),
        )}
        {section && more && last && (
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => void load(section, "id" in last ? last.id : last.revision)}
          >
            {zh ? "更早记录" : "Older records"}
          </Button>
        )}
      </div>
    </details>
  );
}

const goalLabels: Record<string, [string, string]> = {
  pending_confirmation: ["待本人确认", "Awaiting your confirmation"],
  rework: ["已要求返工", "Rework requested"],
  stale_proof: ["证明失效，请重新核验", "Evidence expired. Verify again."],
  review_required: ["需发起独立复核", "Independent review required"],
  review_pending: ["复核中", "Review pending"],
  review_failed: ["复核未通过", "Review unsuccessful"],
  review_passed: ["复核通过，待提交证明", "Review passed. Proof required."],
  receipts_required: ["待提交系统回执", "Receipt evidence required"],
};
export function GoalCheckLabel({ state }: { state?: string }) {
  const zh = useLocale().locale === "zh";
  const text = state && goalLabels[state];
  return text ? <strong className="text-amber-600">{text[zh ? 0 : 1]}</strong> : null;
}
