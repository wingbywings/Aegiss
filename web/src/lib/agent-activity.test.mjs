import {
  applyConversationTodo,
  applySummaryActivity,
  emptySummary,
  groupAgentTools,
  matchesQuery,
  matchesSession,
  mergeActivities,
  parseTodoWriteInput,
  pauseReportContent,
  pendingApprovalSessions,
  summarizeTodoCounts,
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

test("parseTodoWriteInput handles valid, empty, malformed, and normalized entries", () => {
  assert.deepEqual(
    parseTodoWriteInput(
      JSON.stringify({
        todos: [
          { content: "  Analyze schema  ", status: "COMPLETED" },
          { content: "Build API", status: "in_progress" },
          { content: "Write docs", status: "" },
          { content: "   ", status: "pending" },
        ],
      }),
    ),
    [
      { content: "Analyze schema", status: "completed" },
      { content: "Build API", status: "in_progress" },
      { content: "Write docs", status: "pending" },
    ],
  );
  assert.deepEqual(parseTodoWriteInput(`{"todos":[]}`), []);
  assert.equal(parseTodoWriteInput(`{}`), null);
  assert.equal(parseTodoWriteInput(`{"todos":[`), null);
});

test("applySummaryActivity tracks latest TodoWrite per session and protects monotonic replay", () => {
  const todoAct = (id, worker, node_id, todos) => ({
    id,
    kind: "tool_use",
    tool: "TodoWrite",
    worker,
    node_id,
    detail: JSON.stringify({ todos }),
    created_at: `2026-12-18T00:00:0${id}Z`,
  });

  const events = [
    todoAct(1, "planner", null, [{ content: "Plan step", status: "in_progress" }]),
    todoAct(2, "work#1", 10, [
      { content: "Step 1", status: "completed" },
      { content: "Step 2", status: "in_progress" },
    ]),
    todoAct(3, "planner", null, [{ content: "Plan step", status: "completed" }]),
    // Older ID replay must not overwrite newer state
    todoAct(1, "planner", null, [{ content: "Stale", status: "pending" }]),
    // Malformed detail must be ignored
    { id: 4, kind: "tool_use", tool: "TodoWrite", worker: "work#1", node_id: 10, detail: "{bad" },
  ];

  const summary = events.reduce(applySummaryActivity, emptySummary);
  assert.deepEqual(summary.todos.planner.items, [{ content: "Plan step", status: "completed" }]);
  assert.equal(summary.todos["10"].items.length, 2);
  assert.deepEqual(summarizeTodoCounts(summary.todos["10"].items), {
    total: 2,
    completed: 1,
    inProgress: 1,
    pending: 0,
    percent: 50,
  });

  // Explicit empty list clears the session's todo list
  const cleared = applySummaryActivity(summary, todoAct(5, "work#1", 10, []));
  assert.deepEqual(cleared.todos["10"].items, []);
});

test("applyConversationTodo ignores non-TodoWrite and stale events", () => {
  const first = applyConversationTodo(null, {
    id: 10,
    kind: "tool_use",
    tool: "TodoWrite",
    detail: JSON.stringify({ todos: [{ content: "First", status: "in_progress" }] }),
    created_at: "2026-12-18T00:01:00Z",
  });
  assert.equal(first?.items[0].content, "First");

  const ignored = applyConversationTodo(first, {
    id: 9,
    kind: "tool_use",
    tool: "TodoWrite",
    detail: JSON.stringify({ todos: [{ content: "Older", status: "pending" }] }),
  });
  assert.equal(ignored, first);

  const otherTool = applyConversationTodo(first, {
    id: 11,
    kind: "tool_use",
    tool: "Bash",
    detail: `{"todos":[]}`,
  });
  assert.equal(otherTool, first);
});

test("one pause notice survives delayed and replayed worker updates", () => {
  const first = { id: 7, kind: "result", notice_version: 1, detail: "A" };
  const update = { ...first, notice_version: 2, detail: "A B" };
  const other = { id: 8, kind: "result" };
  assert.deepEqual(mergeActivities([first, other], [update, first]), [update, other]);
  assert.deepEqual(mergeActivities([update], [first]), [update]);
});

test("pause reports distinguish late evidence and a new incident from a reconnect", () => {
  const first = { as_of: "t1", incident: "one", items: [{ id: 42, state: "unknown" }] };
  const reconnect = { ...first, as_of: "t2" };
  const late = { ...reconnect, items: [{ ...first.items[0], returned_at: "t2", exit_code: -1 }] };
  assert.equal(pauseReportContent(first), pauseReportContent(reconnect));
  assert.notEqual(pauseReportContent(late), pauseReportContent(reconnect));
  assert.notEqual(pauseReportContent(first), pauseReportContent({ ...first, incident: "two" }));
});
