import { cadenceLabel, weekdays } from "./cadence.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("cadenceLabel formats weekly, daily, and hourly cadences", () => {
  assert.equal(cadenceLabel({ weekday: 1, at: "09:00" }, true), "每周一 09:00");
  assert.equal(cadenceLabel({ weekday: 5, at: "18:30" }, false), "Every Friday 18:30");
  assert.equal(cadenceLabel({ unit: "days", every: 3, at: "08:00" }, true), "每隔 3 天 08:00");
  assert.equal(cadenceLabel({ unit: "days", every: 1, at: "08:00" }, false), "Daily at 08:00");
  assert.equal(cadenceLabel({ unit: "hours", every: 6 }, true), "每隔 6 小时");
  assert.equal(cadenceLabel({ unit: "hours", every: 1 }, false), "Every hour");
  assert.equal(weekdays(true).length, 7);
});
