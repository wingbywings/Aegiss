import { knowledgeLayout } from "./knowledge-layout.ts";
import assert from "node:assert/strict";
import test from "node:test";

const record = (id, subject_id, object_id) => ({
  id,
  subject_id,
  object_id,
  subject: "Store",
  kind: "store",
  predicate: "uses",
  object: object_id ? "Calendar" : undefined,
  body: `Statement ${id}`,
});

test("a shared subject fans out to separate statements, including attributes without an object", () => {
  const entries = [record(1, 10, 11), record(2, 12, 11), record(3, 10), record(4, 10, 11)];
  const { branches, entities } = knowledgeLayout(entries);
  assert.equal(entities, 3);
  assert.deepEqual(
    branches.map((b) => b.item.id),
    [1, 3, 4, 2],
  );
  const [first, attribute, last, other] = branches;
  assert.equal(first.hub, last.hub);
  assert.equal(first.hubY, attribute.y);
  assert.notEqual(first.hub, other.hub);
  assert.equal(attribute.item.object_id, undefined);
  assert.equal(last.item.body, "Statement 4");
});

test("dense pages retain every version with bounded fan-out and non-overlapping rows", () => {
  const entries = Array.from({ length: 40 }, (_, index) => record(index + 1, 10, 11));
  for (const compact of [false, true]) {
    const { branches, height, rowHeight } = knowledgeLayout(entries, compact);
    assert.deepEqual(
      branches.map((b) => b.item),
      entries,
    );
    assert.equal(branches.at(-1).y + rowHeight, height);
    const hubs = new Set();
    for (const [i, branch] of branches.entries()) {
      assert.equal(branch.first, !hubs.has(branch.hub));
      hubs.add(branch.hub);
      assert(Math.abs(branch.hubY - branch.y) <= (compact ? 0 : rowHeight * 2));
      if (i) assert(branch.y - branches[i - 1].y >= rowHeight);
    }
  }
  assert.deepEqual(knowledgeLayout([]).branches, []);
});
