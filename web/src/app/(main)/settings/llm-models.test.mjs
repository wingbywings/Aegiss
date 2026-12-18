import { canReuseKey, draftRequest, linkedModelRequest, modelSettingKey } from "./llm-models.ts";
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
