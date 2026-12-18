import { buildLLMRecordsQuery, dedupeServerLogs, GLOBAL_SSE_EVENTS } from "./runtime-contracts.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("listLLMRecords defaults to 0-based page=0", () => {
  assert.equal(buildLLMRecordsQuery(), "/api/v1/llm/records?page=0&page_size=40");
  assert.equal(buildLLMRecordsQuery(2, 20), "/api/v1/llm/records?page=2&page_size=20");
});

test("dedupeServerLogs deduplicates by seq and trims to maxKeep", () => {
  const l1 = { seq: 1, ts: "2026-12-15T00:00:00Z", level: "info", tag: "live", text: "a" };
  const l2 = { seq: 2, ts: "2026-12-15T00:00:01Z", level: "info", tag: "live", text: "b" };
  const l3 = { seq: 3, ts: "2026-12-15T00:00:02Z", level: "warn", tag: "live", text: "c" };
  let logs = dedupeServerLogs([], l1, 2);
  logs = dedupeServerLogs(logs, l1, 2);
  logs = dedupeServerLogs(logs, l2, 2);
  assert.deepEqual(
    logs.map((l) => l.seq),
    [1, 2],
  );
  logs = dedupeServerLogs(logs, l3, 2);
  assert.deepEqual(
    logs.map((l) => l.seq),
    [2, 3],
  );
});

test("GLOBAL_SSE_EVENTS matches backend broadcaster event names", () => {
  assert.ok(GLOBAL_SSE_EVENTS.includes("approval.pending"));
  assert.ok(GLOBAL_SSE_EVENTS.includes("approval.approved"));
  assert.ok(GLOBAL_SSE_EVENTS.includes("approval.denied"));
  assert.ok(GLOBAL_SSE_EVENTS.includes("exploration_status"));
  assert.ok(GLOBAL_SSE_EVENTS.includes("conversation_status"));
});
