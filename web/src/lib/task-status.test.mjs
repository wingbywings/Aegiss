import {
  DEFAULT_STATUS_BADGE,
  DEFAULT_STATUS_TEXT,
  graphStateTextClass,
  isBusyAgentState,
  statusBadgeClass,
  statusTextClass,
  statusTextColors,
} from "./task-status.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("statusBadgeClass assigns distinct styles across executor and session states", () => {
  const states = ["running", "done", "stopped", "paused", "blocked", "exhausted", "approval", "queued", "idle"];
  const badges = states.map((state) => statusBadgeClass(state));
  assert.equal(new Set(badges).size, states.length);
  for (const state of states) {
    assert.ok(statusBadgeClass(state).includes("text-"));
  }
});

test("statusTextClass assigns light and dark classes for semantic states and falls back for neutral states", () => {
  for (const [state, cls] of Object.entries(statusTextColors)) {
    assert.equal(statusTextClass(state), cls);
    assert.match(cls, /\btext-[a-z]+-700\b/);
    assert.match(cls, /\bdark:text-[a-z]+-400\b/);
  }
  for (const neutral of ["idle", "abandoned", "deleted", "unknown"]) {
    assert.equal(statusTextClass(neutral), DEFAULT_STATUS_TEXT);
    assert.equal(statusBadgeClass(neutral), DEFAULT_STATUS_BADGE);
  }
});

test("isBusyAgentState identifies active execution phases only", () => {
  for (const state of ["running", "decomposing", "planning", "verifying", "finalizing"]) {
    assert.equal(isBusyAgentState(state), true);
  }
  for (const state of ["done", "stopped", "paused", "blocked", "exhausted", "approval", "queued", "idle"]) {
    assert.equal(isBusyAgentState(state), false);
  }
});

test("graphStateTextClass distinguishes pending open nodes from running nodes", () => {
  assert.equal(graphStateTextClass("open"), statusTextClass("queued"));
  assert.notEqual(graphStateTextClass("open"), graphStateTextClass("running"));
  assert.notEqual(graphStateTextClass("done"), graphStateTextClass("stopped"));
  assert.notEqual(graphStateTextClass("blocked"), graphStateTextClass("exhausted"));
});
