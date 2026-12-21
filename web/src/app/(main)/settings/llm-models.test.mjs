import {
  activeFallbackModelId,
  canReuseKey,
  draftRequest,
  linkedModelRequest,
  llmAdvancedMetricDefaults,
  llmAdvancedMetricValue,
  modelHealthAlertLevel,
  modelSettingKey,
} from "./llm-models.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("linked models separate connection changes from pool options and never echo stored secrets", () => {
  const saved = {
    id: 2,
    name: "primary",
    instance_model_id: "LLM_FALLBACK",
    model: "model",
    format: "openai",
    base_url: "https://example.test",
    from_environment: true,
    api_key_hint: "masked",
    streaming: true,
  };
  const request = linkedModelRequest(
    saved,
    { ...saved, rate_per_minute: 42, input_micros: 0, output_micros: 5 },
    "",
    8,
  );
  assert.equal(request.revision, 8);
  assert.deepEqual(request.changes, { AEGISS_LLM_FALLBACK_INPUT_MICROS: "0", AEGISS_LLM_FALLBACK_OUTPUT_MICROS: "5" });
  assert.equal(request.linked_model.rate_per_minute, 42);
  assert.equal(request.linked_model.instance_model_id, "LLM_FALLBACK");
  assert.doesNotMatch(JSON.stringify(request), /masked|example.test|api_key/i);
  assert.equal(modelSettingKey("LLM", "format"), "AEGISS_LLM_PROVIDER");
  assert.equal(modelSettingKey("LLM", "rate_per_second"), undefined);
  assert.equal(linkedModelRequest(saved, saved, "replacement", 9).changes.AEGISS_LLM_FALLBACK_API_KEY, "replacement");
});

test("saved keys stay bound to their original connection", () => {
  const saved = { id: 7, format: "openai", base_url: "https://example.test", proxy: "" };
  assert.ok(canReuseKey(saved, { ...saved, model: "other" }));
  for (const change of [{ id: 8 }, { format: "gemini" }, { base_url: "" }, { proxy: "https://proxy.test" }]) {
    assert.ok(!canReuseKey(saved, { ...saved, ...change }));
  }
  assert.ok(!canReuseKey({ ...saved, instance_model_id: "LLM" }, saved));
});

test("draft probes use advanced fields and omit routing and key hints", () => {
  const payload = draftRequest(
    { id: 7, model: "test", api_key_hint: "hint", priority: 9, streaming: false, max_tokens: 300 },
    "",
  );
  assert.equal(payload.api_key, "");
  assert.equal(payload.streaming, false);
  assert.equal(payload.max_tokens, 300);
  assert.ok(!("api_key_hint" in payload || "priority" in payload));
});

test("blank advanced metrics show runtime defaults without treating priced zero as empty", () => {
  assert.deepEqual(llmAdvancedMetricDefaults, {
    context_window_k: "200",
    max_tokens: "32768",
    rate_per_second: "0",
    rate_per_minute: "0",
  });
  assert.equal(llmAdvancedMetricValue("context_window_k", undefined), "");
  assert.equal(llmAdvancedMetricValue("context_window_k", 0), "");
  assert.equal(llmAdvancedMetricValue("max_tokens", 0), "");
  assert.equal(llmAdvancedMetricValue("rate_per_second", 0), "");
  assert.equal(llmAdvancedMetricValue("max_tokens", 8192), "8192");
  assert.equal(llmAdvancedMetricValue("input_micros", undefined), "");
  assert.equal(llmAdvancedMetricValue("input_micros", 0), 0);
  assert.equal(llmAdvancedMetricValue("output_micros", 12), 12);
});

test("modelHealthAlertLevel distinguishes healthy, fallback/tripped, and circuit-open states", () => {
  assert.equal(modelHealthAlertLevel(undefined), "none");
  assert.equal(modelHealthAlertLevel({ open: false, fails: 0, trips: 0 }), "none");
  assert.equal(modelHealthAlertLevel({ open: false, fails: 2, trips: 0 }), "fallback");
  assert.equal(modelHealthAlertLevel({ open: false, fails: 0, trips: 3 }), "fallback");
  assert.equal(modelHealthAlertLevel({ open: true, fails: 0, trips: 3 }), "open");
});

test("activeFallbackModelId selects first usable non-open chain model when primary is open", () => {
  const items = [
    { id: 1, is_default: true, pool_exclude: false },
    { id: 2, is_default: false, pool_exclude: true },
    { id: 3, is_default: false, pool_exclude: false },
    { id: 4, is_default: false, pool_exclude: false },
  ];
  assert.equal(activeFallbackModelId(items, [1, 2, 3, 4], [{ profile_id: 1, open: false }]), undefined);
  assert.equal(
    activeFallbackModelId(
      items,
      [1, 2, 3, 4],
      [
        { profile_id: 1, open: true },
        { profile_id: 3, open: true },
      ],
    ),
    4,
  );
  assert.equal(activeFallbackModelId(items, [1, 2], [{ profile_id: 1, open: true }]), undefined);
});
