import type { Activity } from "@/lib/runtime-api";

const previewLimit = 240;

function clipPreview(text: string, limit = previewLimit) {
  const compact = text.replace(/\s+/g, " ").trim();
  if (compact.length <= limit) return compact;
  return `${compact.slice(0, Math.max(1, limit - 1))}…`;
}

export function toolResultPreview(item: Pick<Activity, "kind" | "is_error" | "summary" | "detail">) {
  const summary = item.summary?.trim() ?? "";
  const detail = item.detail?.trim() ?? "";
  if (item.kind !== "tool_result" || !item.is_error) {
    return summary || detail;
  }
  const source = detail || summary;
  const lines = source
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean)
    .slice(0, 3);
  return clipPreview(lines.join(" · ") || summary);
}
