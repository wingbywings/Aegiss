import {
  applySummaryActivity,
  emptySummary,
  groupAgentTools,
  matchesQuery,
  matchesSession,
  mergeActivities,
  pendingApprovalSessions,
} from "./agent-activity.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("model changes survive replay, slot reuse and a return to the primary", () => {
  const selection = (id, worker, summary, node_id) => ({ id, kind: "model", worker, summary, node_id });
  const primary = selection(1, "work#1", "primary", 42);
  const events = [
    primary,
    selection(2, "mainagent", "main"),
    selection(3, "planner", "plan"),
    selection(4, "work#1", "backup", 42),
    selection(5, "work#1", "primary", 43),
    primary,
    { id: 6, kind: "result", summary: "done", node_id: 42 },
  ];
  const models = events.reduce(applySummaryActivity, emptySummary).models;
  assert.equal(models.mainagent.model, "main");
  assert.equal(models.planner.model, "plan");
  assert.equal(models["42"].model, "backup");
  assert.equal(models["43"].model, "primary");
  const next = applySummaryActivity({ ...emptySummary, models }, selection(7, "work#2", "primary", 42));
  assert.equal(next.models["42"].model, "primary");
});

function calls(n, node = 7, worker = "work#1") {
  return Array.from({ length: n }, (_, i) =>
    ["tool_use", "usage", "tool_result", "thinking"].map((kind) => ({
      node_id: node,
      worker,
      kind,
      tool: kind.startsWith("tool_") ? `tool${i}` : undefined,
    })),
  ).flat();
}

test("fold every run before progress and conclusions, including single calls and live requests", () => {
  for (const [node, worker] of [
    [7, "work#1"],
    [null, "planner"],
  ]) {
    const single = calls(1, node, worker);
    const multiple = calls(2, node, worker);
    const progress = { node_id: node, worker, kind: "text" };
    const result = { node_id: node, worker, kind: "result" };
    const input = [...single, progress, ...multiple, result, single[0]];
    const rows = groupAgentTools(input);
    assert.deepEqual(
      rows.map((row) => row.calls ?? row.kind),
      [1, "text", 2, "result", 1],
    );
    assert.deepEqual(rows[2].tools, ["tool0", "tool1"]);
    assert.deepEqual(
      rows.flatMap((row) => row.items ?? row),
      input,
    );
  }
});

test("report failed tool results on the group and keep terminal errors visible", () => {
  const run = calls(1);
  run[2].is_error = true;
  const error = { node_id: 7, worker: "work#1", kind: "result", is_error: true };
  const rows = groupAgentTools([...run, ...calls(1), error]);
  assert.equal(rows[0].calls, 2);
  assert.equal(rows[0].errors, 1);
  assert.deepEqual(rows[0].tools, ["tool0"]);
  assert.equal(rows[1], error);
});

test("keep approvals, round boundaries and unmatched outputs visible", () => {
  const run = calls(1, null, "planner");
  for (const kind of ["approval_request", "round"]) {
    const boundary = { worker: "planner", node_id: null, kind };
    const rows = groupAgentTools([run[0], boundary, run[2], ...run]);
    assert.deepEqual(
      rows.map((row) => row.calls ?? row.kind),
      [1, kind, "tool_result", 1],
    );
    assert.equal(rows[1], boundary);
    assert.equal(rows[2], run[2]);
    assert.deepEqual(
      rows.flatMap((row) => row.items ?? row),
      [run[0], boundary, run[2], ...run],
    );
  }
});

test("approval waits belong to the current intent, not the reusable slot", () => {
  const request = (id, worker, node_id, actId) => ({
    id: actId,
    kind: "approval_request",
    worker,
    node_id,
    detail: JSON.stringify({ request_id: id, status: "pending" }),
  });
  const items = [
    request(1, "work#1", 10, 1),
    request(2, "work#1", 11, 2),
    request(3, "planner", null, 3),
    request(4, "mainagent", null, 4),
    { id: 5, kind: "approval_request", detail: "legacy" },
  ];
  const summary = items.reduce(applySummaryActivity, emptySummary);
  const states = { 1: "approved", 2: "pending", 3: "pending", 4: "denied" };
  assert.deepEqual([...pendingApprovalSessions(summary.approvals, states)], ["11", "planner"]);
  assert.equal(pendingApprovalSessions(summary.approvals, {}).size, 0);
});

test("applySummaryActivity accumulates tokens from result activities", () => {
  const summary = [
    { id: 1, kind: "usage", input_tokens: 999, output_tokens: 999 },
    { id: 2, kind: "result", input_tokens: 120, output_tokens: 30 },
    { id: 3, kind: "result", input_tokens: 40 },
  ].reduce(applySummaryActivity, emptySummary);
  assert.equal(summary.last_id, 3);
  assert.equal(summary.tokens, 190);
});

test("mergeActivities deduplicates by id and sorts ascending", () => {
  const merged = mergeActivities(
    [
      { id: 3, summary: "old-3" },
      { id: 1, summary: "one" },
    ],
    [
      { id: 3, summary: "new-3" },
      { id: 2, summary: "two" },
    ],
  );
  assert.deepEqual(
    merged.map((a) => [a.id, a.summary]),
    [
      [1, "one"],
      [2, "two"],
      [3, "new-3"],
    ],
  );
});

test("matchesSession and matchesQuery mirror server filtering", () => {
  const model = { id: 1, kind: "model", worker: "planner", summary: "gpt" };
  const usage = { id: 2, kind: "usage", worker: "planner", summary: "u" };
  const human = { id: 3, kind: "user", worker: "human", summary: "Hi" };
  const planner = { id: 4, kind: "text", worker: "planner", detail: "Search Plan" };
  const worker = { id: 5, kind: "tool_use", worker: "work#1", node_id: 9, tool: "Bash", summary: "ls" };

  assert.equal(matchesSession(model, "all"), false);
  assert.equal(matchesSession(usage, "all"), true);
  assert.equal(matchesSession(usage, "planner"), false);
  assert.equal(matchesSession(human, "mainagent"), true);
  assert.equal(matchesSession(planner, "planner"), true);
  assert.equal(matchesSession(worker, "9"), true);
  assert.equal(matchesSession(worker, "10"), false);

  assert.equal(matchesQuery(planner, ""), true);
  assert.equal(matchesQuery(planner, "plan"), true);
  assert.equal(matchesQuery(worker, "BASH"), true);
  assert.equal(matchesQuery(worker, "missing"), false);
});
