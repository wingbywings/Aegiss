import {
  filterResearchDiffItems,
  formatResearchReceipts,
  formatResearchValue,
  issueLabel,
  paginateResearchDiffItems,
  researchStatusLabel,
  researchValueLines,
} from "./research-diff.ts";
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

test("research values, receipts and pagination stay readable", () => {
  const top = "3215013 Fed+25bp 2518008.75 mid=0.845; 678416 Doomsday 2243969.18; 3215012 no change 1749171.81";
  assert.equal(formatResearchValue(null), "—");
  assert.equal(formatResearchValue(12.5), "12.5");
  assert.deepEqual(researchValueLines(top), [
    "3215013 Fed+25bp 2518008.75 mid=0.845",
    "678416 Doomsday 2243969.18",
    "3215012 no change 1749171.81",
  ]);
  assert.deepEqual(researchValueLines("p1 Top20 1.98%-3.03%; 174 腿中位 0.1c"), [
    "p1 Top20 1.98%-3.03%; 174 腿中位 0.1c",
  ]);
  assert.equal(formatResearchReceipts([2586]), "#2586");
  assert.equal(formatResearchReceipts([2586, 2587]), "#2586, #2587");
  const page = paginateResearchDiffItems(
    Array.from({ length: 23 }, (_, i) => i + 1),
    2,
  );
  assert.equal(page.pages, 3);
  assert.deepEqual(page.items, [21, 22, 23]);
  assert.equal(paginateResearchDiffItems([1, 2], 9).page, 0);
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
