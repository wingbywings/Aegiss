import {
  changeLabel,
  diffKindTone,
  filterResearchDiffItems,
  inferRecordTitle,
  isHttpUrl,
  issueLabel,
  researchStatusLabel,
} from "./research-diff.ts";
import assert from "node:assert/strict";
import { test } from "node:test";

test("generic diff helpers filter and classify items", () => {
  const items = [
    { key: "BTC|48000", title: "BTC 48k Hedge", kind: "added" },
    {
      key: "ETH|2000",
      title: "ETH 2k Hedge",
      kind: "changed",
      field_changes: [{ field: "net_profit", old_value: 0.01, new_value: 0.03 }],
    },
    { key: "SOL|100", title: "SOL 100 Hedge", kind: "removed" },
  ];
  assert.equal(filterResearchDiffItems(items, "net_profit", "").length, 1);
  assert.equal(filterResearchDiffItems(items, "", "added")[0].key, "BTC|48000");
  assert.equal(diffKindTone("added"), "positive");
  assert.equal(diffKindTone("removed"), "negative");
  assert.equal(diffKindTone("changed"), "changed");
  assert.equal(changeLabel("changed", true), "有变化");
  assert.equal(researchStatusLabel("confirmed", true), "已确认");
});

test("url, title, and issue helpers", () => {
  assert.equal(isHttpUrl("https://polymarket.com/event/btc"), true);
  assert.equal(isHttpUrl("not a url"), false);
  assert.equal(inferRecordTitle({ name: "Pair A" }, "fallback"), "Pair A");
  assert.equal(inferRecordTitle({ other: 123 }, "fallback"), "fallback");
  assert.ok(
    issueLabel({ code: "missing_report", message: "fallback", path: "report_markdown" }, true).includes("report_file"),
  );
});
