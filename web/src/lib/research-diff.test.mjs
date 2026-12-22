import {
  caliberFieldLabel,
  diffKindTone,
  filterResearchDiffItems,
  formatResearchDelta,
  formatResearchReceipts,
  formatResearchValue,
  hasResearchDiffDetails,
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

test("diffKindTone maps change kinds to semantic tones", () => {
  assert.equal(diffKindTone("added"), "positive");
  assert.equal(diffKindTone("increase"), "positive");
  assert.equal(diffKindTone("removed"), "negative");
  assert.equal(diffKindTone("decrease"), "negative");
  assert.equal(diffKindTone("changed"), "changed");
  assert.equal(diffKindTone("text_changed"), "changed");
  assert.equal(diffKindTone("scope"), "changed");
  assert.equal(diffKindTone("caliber"), "changed");
  assert.equal(diffKindTone("renamed"), "changed");
  assert.equal(diffKindTone("unverified"), "warning");
  assert.equal(diffKindTone("missing"), "warning");
  assert.equal(diffKindTone("inaccessible"), "warning");
  assert.equal(diffKindTone("not_returned"), "warning");
  assert.equal(diffKindTone("unchanged"), "neutral");
  assert.equal(diffKindTone("verified"), "neutral");
  assert.equal(diffKindTone("zero"), "neutral");
  assert.equal(diffKindTone("other"), "neutral");
});

test("formatResearchDelta handles absolute, percent, both, and empty values", () => {
  assert.equal(formatResearchDelta("+5", "+25"), "Δ +5 (+25%)");
  assert.equal(formatResearchDelta("-10", undefined), "Δ -10");
  assert.equal(formatResearchDelta(undefined, "-12.5"), "-12.5%");
  assert.equal(formatResearchDelta(undefined, undefined), "");
});

test("hasResearchDiffDetails detects secondary fields, distinct names, and long values", () => {
  assert.equal(hasResearchDiffDetails({ product_id: "p1", metric_id: "m1", kind: "unchanged" }), false);
  assert.equal(
    hasResearchDiffDetails({
      product_id: "p1",
      product_name: "p1",
      metric_id: "m1",
      metric_name: "m1",
      kind: "increase",
      old_value: 10,
      new_value: 20,
    }),
    false,
  );
  assert.equal(hasResearchDiffDetails({ product_id: "p1", kind: "changed", reason: "updated" }), true);
  assert.equal(hasResearchDiffDetails({ product_id: "p1", kind: "changed", new_receipts: [101] }), true);
  assert.equal(hasResearchDiffDetails({ product_id: "p1", product_name: "Cursor Pro", kind: "changed" }), true);
  assert.equal(hasResearchDiffDetails({ product_id: "p1", kind: "changed", new_value: "x".repeat(90) }), true);
});

test("researchValueLines splits Chinese and English semicolons into bullet lines", () => {
  assert.deepEqual(researchValueLines("第一项；第二项；第三项"), ["第一项", "第二项", "第三项"]);
  const longTwoParts = `${"a".repeat(50)}; ${"b".repeat(45)}`;
  assert.deepEqual(researchValueLines(longTwoParts), ["a".repeat(50), "b".repeat(45)]);
  const longChineseTwoParts = `${"甲".repeat(50)}；${"乙".repeat(45)}`;
  assert.deepEqual(researchValueLines(longChineseTwoParts), ["甲".repeat(50), "乙".repeat(45)]);
  assert.deepEqual(researchValueLines("- alpha; - beta; • gamma"), ["alpha", "beta", "gamma"]);
  assert.deepEqual(researchValueLines("短文本甲；短文本乙"), ["短文本甲；短文本乙"]);
});

test("caliberFieldLabel localizes caliber fields and details detection includes caliber_changes", () => {
  assert.equal(caliberFieldLabel("unit", true), "单位");
  assert.equal(caliberFieldLabel("currency", true), "币种");
  assert.equal(caliberFieldLabel("billing_period", false), "Billing period");
  assert.equal(caliberFieldLabel("conditions", true), "适用条件");
  assert.equal(caliberFieldLabel("compare_basis", false), "Compare basis");
  assert.equal(caliberFieldLabel("custom_field", true), "custom_field");
  assert.equal(
    hasResearchDiffDetails({
      product_id: "p1",
      metric_id: "m1",
      kind: "caliber",
      caliber_changes: [{ field: "currency", old: "USD", new: "EUR" }],
    }),
    true,
  );
});
