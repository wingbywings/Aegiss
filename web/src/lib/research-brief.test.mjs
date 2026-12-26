import { advancementModeLabel, briefError, continuityModeLabel, emptyBrief, normalizeBrief } from "./research-brief.ts";
import assert from "node:assert/strict";
import { test } from "node:test";

test("universal brief requires title and objective only", () => {
  const b = emptyBrief();
  assert.ok(briefError(normalizeBrief(b), true));

  const valid = normalizeBrief({
    ...b,
    title: "Polymarket × Kalshi 对冲套利研究",
    objective: "周期性找出双平台存在对冲套利的盘口组合",
    deliverable_spec: "输出盘口介绍、YES/NO 描述、双平台链接、价格、利润与风险",
    methodology: "仅使用只读工具",
    record_key: "pair_key",
    source_items: [
      { kind: "tool", tool: "polymarket_market", required: true },
      { kind: "tool", tool: "kalshi_market", required: true },
    ],
  });
  assert.equal(briefError(valid, true), "");
  assert.equal(valid.continuity_mode, "carryover");
  assert.equal(valid.advancement_mode, "auto");
  assert.equal(continuityModeLabel(valid.continuity_mode, true), "延续上期上下文");
  assert.equal(advancementModeLabel(valid.advancement_mode, true), "自动推进");
});

test("brief validates record_key and source conflicts", () => {
  const badKey = normalizeBrief({
    ...emptyBrief(),
    title: "Test",
    objective: "Obj",
    record_key: "123-bad key!",
  });
  assert.ok(briefError(badKey, false).includes("Record key"));

  const mixed = normalizeBrief({
    ...emptyBrief(),
    title: "Test",
    objective: "Obj",
    sources: ["https://example.com"],
    source_items: [{ kind: "tool", tool: "kalshi_market", required: true }],
  });
  assert.ok(briefError(mixed, false).includes("either sources or source_items"));
});
