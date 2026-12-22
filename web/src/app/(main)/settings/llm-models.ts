import type { LLMHealthItem, LLMProfile } from "@/lib/runtime-api";

// Only connection fields go through encrypted settings. Never post saved
// credentials, an unchanged provider default, or a masked URL back to the server.
const connectionKeys = {
  format: "PROVIDER",
  model: "MODEL",
  base_url: "BASE_URL",
  proxy: "PROXY",
  api_key: "API_KEY",
  thinking_type: "THINKING_TYPE",
  reasoning_effort: "REASONING_EFFORT",
  max_tokens_field: "MAX_TOKENS_FIELD",
  input_micros: "INPUT_MICROS",
  output_micros: "OUTPUT_MICROS",
} as const;

export function modelSettingKey(id: string | undefined, field: string) {
  const suffix = connectionKeys[field as keyof typeof connectionKeys];
  return id && suffix ? `AEGISS_${id}_${suffix}` : undefined;
}

export function linkedModelRequest(saved: LLMProfile, draft: LLMProfile, key: string, revision: number) {
  const changes: Record<string, string> = {};
  for (const field of Object.keys(connectionKeys) as (keyof typeof connectionKeys)[]) {
    const setting = modelSettingKey(saved.instance_model_id, field);
    if (!setting) continue;
    if (field === "api_key") {
      if (key.trim()) changes[setting] = key.trim();
    } else {
      const value = String(draft[field] ?? "").trim();
      if (value !== String(saved[field] ?? "")) changes[setting] = value;
    }
  }
  const {
    id,
    instance_model_id,
    name,
    pool_exclude,
    streaming,
    rate_per_second,
    rate_per_minute,
    context_window_k,
    max_tokens,
  } = draft;
  return {
    revision,
    changes,
    linked_model: {
      id,
      instance_model_id,
      name,
      pool_exclude,
      streaming,
      rate_per_second,
      rate_per_minute,
      context_window_k,
      max_tokens,
    },
  };
}

// A saved key belongs only to its original connection. Instance links
// must resolve the whole connection server-side, even for a test.
export function canReuseKey(saved: LLMProfile | undefined, draft: LLMProfile | undefined) {
  return (
    !!saved &&
    !!draft &&
    !saved.instance_model_id &&
    saved.id === draft.id &&
    saved.format === draft.format &&
    (saved.base_url ?? "") === (draft.base_url ?? "").trim() &&
    (saved.proxy ?? "") === (draft.proxy ?? "").trim()
  );
}

export function draftRequest(draft: LLMProfile, key: string) {
  const {
    id,
    format,
    base_url,
    proxy,
    model,
    thinking_type,
    reasoning_effort,
    streaming,
    max_tokens,
    max_tokens_field,
    context_window_k,
    session_header_key,
  } = draft;
  return {
    id,
    format,
    base_url: base_url?.trim() ?? "",
    proxy: proxy?.trim(),
    api_key: key.trim(),
    model,
    thinking_type,
    reasoning_effort,
    streaming,
    max_tokens,
    max_tokens_field,
    context_window_k,
    session_header_key,
  };
}

// Empty advanced metrics keep these runtime defaults. Zero is stored for an
// unset window, output cap, or rate limit, so the form shows the default instead.
export const llmAdvancedMetricDefaults = {
  context_window_k: "200",
  max_tokens: "32768",
  rate_per_second: "0",
  rate_per_minute: "0",
} as const;

export function llmAdvancedMetricValue(
  field: keyof typeof llmAdvancedMetricDefaults | "input_micros" | "output_micros",
  value: number | undefined,
) {
  if (field === "input_micros" || field === "output_micros") return value ?? "";
  return value ? String(value) : "";
}

export type ModelHealthAlertLevel = "none" | "fallback" | "open";

export function modelHealthAlertLevel(
  state: Pick<LLMHealthItem, "open" | "fails" | "trips"> | undefined,
): ModelHealthAlertLevel {
  if (!state) return "none";
  if (state.open) return "open";
  if (state.fails > 0 || state.trips > 0) return "fallback";
  return "none";
}

export function activeFallbackModelId(
  items: Pick<LLMProfile, "id" | "is_default" | "pool_exclude">[],
  usable: number[],
  health: Pick<LLMHealthItem, "profile_id" | "open">[],
): number | undefined {
  const chain = items.filter((p) => p.is_default || !p.pool_exclude);
  const primary = chain.find((p) => usable.includes(p.id));
  if (!primary) return undefined;
  const openIds = new Set(health.filter((h) => h.open).map((h) => h.profile_id));
  if (!openIds.has(primary.id)) return undefined;
  return chain.find((p) => p.id !== primary.id && usable.includes(p.id) && !openIds.has(p.id))?.id;
}
