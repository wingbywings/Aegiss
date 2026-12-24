import { briefError, cadenceLabel, emptyBrief, normalizeBrief, researchTemplates } from "./research-brief.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("manual starts blank and preserves punctuation and multi-language names", () => {
  const blank = emptyBrief();
  assert.ok(briefError(normalizeBrief(blank), true));
  const clean = normalizeBrief({
    ...blank,
    title: " 范围 ",
    subjects: [" 中文，产品:个人版 ", ""],
    metrics: ["Cost, USD", "   "],
  });
  assert.equal(briefError(clean, true), "");
  assert.deepEqual(clean.subjects, ["中文，产品:个人版"]);
  assert.deepEqual(clean.metrics, ["Cost, USD"]);
  assert.deepEqual(clean.sources, []);
});
test("all five research templates accept user subjects without placeholder sources", () => {
  for (const zh of [true, false]) {
    const templates = researchTemplates(zh);
    assert.equal(new Set(templates.map((t) => t.key)).size, 5);
    for (const t of templates) {
      const form = { ...emptyBrief(), title: t.title, metrics: t.metrics, instructions: t.instructions };
      assert.ok(briefError(normalizeBrief(form), zh));
      assert.equal(briefError({ ...form, subjects: ["项目 A"] }, zh), "");
    }
  }
});
test("invalid sources, duplicates, limits and invalid schedule suggestions stop preview", () => {
  const b = {
    ...emptyBrief(),
    title: "Tracking",
    subjects: ["A"],
    metrics: ["Price"],
    weekly: { weekday: 7, at: "23:59" },
  };
  for (const source of [
    "https://host/path?a=b",
    "https://host/#a",
    "https://user@host",
    "https://a b",
    "file:///tmp",
    "https://host/%zz",
    "example.org",
  ]) {
    assert.ok(briefError({ ...b, sources: [source] }, false), source);
  }
  assert.equal(briefError({ ...b, sources: ["https://example.org:8000/a,b"] }, false), "");
  assert.equal(
    briefError(
      { ...b, subjects: ["对".repeat(160)], metrics: ["字".repeat(160)], instructions: "说".repeat(6000) },
      true,
    ),
    "",
  );
  for (const patch of [
    { subjects: ["A", "a"] },
    { metrics: ["字".repeat(161)] },
    { instructions: "说".repeat(6001) },
    { metrics: Array.from({ length: 33 }, (_, i) => String(i)) },
    { weekly: { weekday: 0, at: "09:00" } },
    { weekly: { weekday: 7, at: "25:00" } },
  ]) {
    assert.ok(briefError({ ...b, ...patch }, true));
  }
});

test("research intervals survive review and reject ambiguous or fractional frequencies", () => {
  const b = { ...emptyBrief(), title: "Study", subjects: ["A"], metrics: ["Price"] };
  const days = { unit: "days", every: 3, at: "11:30" };
  const hours = { unit: "hours", every: 6 };
  for (const interval of [days, hours]) {
    const clean = normalizeBrief({ ...b, interval });
    assert.deepEqual(clean.interval, interval);
    assert.equal(briefError(clean, true), "");
    assert.ok(briefError({ ...clean, weekly: { weekday: 1, at: "09:00" } }, false));
  }
  assert.equal(cadenceLabel(days, true), "每隔 3 天 11:30");
  assert.equal(cadenceLabel(hours, false), "Every 6 hours");
  assert.equal(cadenceLabel({ weekday: 2, at: "15:00" }, true), "每周二 15:00");
  for (const interval of [
    { ...days, at: "" },
    { ...days, every: 3651 },
    { ...hours, every: 0 },
    { ...hours, every: 2.5 },
    { ...hours, at: "12:00" },
    { ...hours, every: 87601 },
  ]) {
    assert.ok(briefError({ ...b, interval }, true));
  }
});
