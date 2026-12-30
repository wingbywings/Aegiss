import { sideCitations, sideLookup, sideQuery, sideTarget } from "./side-questions.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("scope history selection never supplies an arbitrary session key", () => {
  assert.equal(sideQuery(18, "18", "a9"), "intent_id=18&attempt_id=9");
  assert.equal(sideQuery(18, "18", "r0"), "intent_id=18&archive=0");
  assert.equal(sideQuery(0, "planner", "r3"), "role=planner&archive=3");
  assert.equal(sideQuery(0, "mainagent", "a7&intent_id=2"), "role=mainagent");
  assert.deepEqual(sideTarget(18, "18", { revision: 2, attempt_id: 9, historical: true }), {
    role: "worker",
    intent_id: 18,
    revision: 2,
    attempt_id: 9,
  });
});
test("record selection uses facts for excerpts and bounds search input", () => {
  assert.deepEqual(sideLookup("excerpt", "#32"), { kind: "excerpt", id: 32 });
  assert.equal(sideLookup("excerpt", "foo.txt"), undefined);
  assert.equal(sideLookup("node", ""), undefined);
  assert.equal(sideLookup("receipts", "-7"), undefined);
  assert.deepEqual(sideLookup("trace", " 未确认 "), { kind: "trace", query: "未确认" });
  assert.equal(sideLookup("trace", "x".repeat(81)), undefined);
  assert.deepEqual(sideLookup("artifacts", ""), { kind: "artifacts" });
});

test("citations stay role-scoped and deduplicate equivalent references", () => {
  const answer = "事实 #12 / fact #12, 回执 #20, step #3, 节点 #5";
  assert.deepEqual(sideCitations(answer, true), [
    { kind: "facts", id: 12 },
    { kind: "receipts", id: 20 },
    { kind: "trace", id: 3 },
  ]);
  assert.deepEqual(sideCitations(answer, false), [
    { kind: "node", id: 12 },
    { kind: "node", id: 5 },
  ]);
});
