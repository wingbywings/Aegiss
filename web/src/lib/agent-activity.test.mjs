import { activityAgent, groupAgentTools, pendingApprovalSessions, sessionModels } from "./agent-activity.ts";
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
  const models = sessionModels(events);
  assert.equal(models.get("mainagent").model, "main");
  assert.equal(models.get("planner").model, "plan");
  assert.equal(models.get("42").model, "backup");
  assert.equal(models.get("43").model, "primary");
  assert.equal(sessionModels([...events, selection(7, "work#2", "primary", 42)]).get("42").model, "primary");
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
  }
});

test("never combine agents or intents, or fold the main chat", () => {
  const main = calls(3, null, "mainagent");
  const rows = groupAgentTools([...calls(1), ...calls(2, 8), ...calls(3, 8, "work#2"), ...main]);
  assert.deepEqual(
    rows.slice(0, 3).map((row) => row.calls),
    [1, 2, 3],
  );
  assert.deepEqual(rows.slice(3), main);
});

test("standalone chats fold calls by conversation, including custom agent keys shared with tasks", () => {
  for (const worker of ["assistant", "auto", "editor_bot", "planner"]) {
    const chat = (id) => calls(1, null, worker).map((item) => ({ ...item, conversation_id: id }));
    const run = chat(42);
    run[2].is_error = true;
    const message = (kind) => ({ conversation_id: 42, worker, kind });
    const input = [
      ...chat(41),
      ...run,
      ...chat(42),
      message("text"),
      run[0],
      message("approval_request"),
      run[2],
      message("result"),
      message("user"),
    ];
    const rows = groupAgentTools(input);
    assert.deepEqual(
      rows.map((row) => row.calls ?? row.kind),
      [1, 2, "text", 1, "approval_request", "tool_result", "result", "user"],
    );
    assert.equal(rows[1].errors, 1);
    assert.equal(activityAgent(rows[2]), "chat");
    assert.equal(activityAgent(rows[6]), "chat");
    assert.deepEqual(
      rows.flatMap((row) => row.items ?? row),
      input,
    );
  }
});

test("approval waits belong to the current intent, not the reusable slot", () => {
  const request = (id, worker, node_id) => ({
    kind: "approval_request",
    worker,
    node_id,
    detail: JSON.stringify({ request_id: id, status: "pending" }),
  });
  const items = [
    request(1, "work#1", 10),
    request(2, "work#1", 11),
    request(3, "planner"),
    request(4, "mainagent"),
    { kind: "approval_request", detail: "legacy" },
  ];
  const states = { 1: "approved", 2: "pending", 3: "pending", 4: "denied" };
  assert.deepEqual([...pendingApprovalSessions(items, states)], ["11", "planner"]);
  assert.equal(pendingApprovalSessions(items, {}).size, 0);
});
