import { filterResearchDiffItems, issueLabel, researchStatusLabel } from "./research-diff.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("research diff filters by product, metric and change kind", () => {
  const items = [
    { product_id: "p1", metric_id: "price", kind: "increase" },
    { product_id: "p2", metric_id: "feature", kind: "unchanged" },
    { product_id: "p6", kind: "added" },
  ];
  assert.deepEqual(
    filterResearchDiffItems(items, "p1", "").map((item) => item.product_id),
    ["p1"],
  );
  assert.deepEqual(
    filterResearchDiffItems(items, "price", "increase").map((item) => item.metric_id),
    ["price"],
  );
  assert.equal(filterResearchDiffItems(items, "", "added").length, 1);
  assert.equal(filterResearchDiffItems(items, "missing", "").length, 0);
});

test("research status labels stay localized", () => {
  assert.equal(researchStatusLabel("draft", true), "待补证");
  assert.equal(researchStatusLabel("confirmed", false), "Official baseline");
  assert.equal(researchStatusLabel("custom", true), "custom");
});

test("research results support searching names as well as legacy identifiers", () => {
  const items = [
    { product_id: "p1", product_name: "编辑器 A", metric_id: "m2", metric_name: "Price (USD)", kind: "increase" },
  ];
  for (const query of ["编辑器", "price", "P1", "m2"])
    assert.deepEqual(filterResearchDiffItems(items, query, "increase"), items);
});

test("research errors retain paths and support legacy messages", () => {
  const issue = {
    path: "products[0].metrics[0].status",
    code: "invalid_status",
    message: "unknown observation status",
  };
  assert.equal(issueLabel(issue, true), "检查观测状态 · products[0].metrics[0].status");
  assert.equal(issueLabel(issue, false), "unknown observation status · products[0].metrics[0].status");
  assert.equal(issueLabel({ message: "custom issue" }, true), "custom issue");
});
