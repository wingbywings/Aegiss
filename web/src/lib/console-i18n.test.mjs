import { consoleCopy, constraintModeLabel, taskAgentLabel, taskRoundTitle } from "./console-i18n.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("task constraints localize known modes and preserve other labels", () => {
  assert.equal(constraintModeLabel("zh", "allow"), "允许");
  assert.equal(constraintModeLabel("zh", "deny"), "禁止");
  assert.equal(constraintModeLabel("zh", "custom"), "custom");
  assert.equal(constraintModeLabel("en", "allow"), "allow");
  assert.equal(constraintModeLabel("en", "deny"), "deny");
});

test("task role labels preserve slot numbers and custom names", () => {
  assert.equal(taskAgentLabel("zh"), "执行者");
  assert.equal(taskAgentLabel("zh", "worker"), "执行者");
  assert.equal(taskAgentLabel("zh", "work#12"), "执行者 #12");
  assert.equal(taskAgentLabel("en", "work#12"), "Worker #12");
  assert.equal(taskAgentLabel("zh", "planner"), "规划者");
  assert.equal(taskAgentLabel("zh", "custom-worker"), "custom-worker");
});

test("round titles localize planner triggers without changing English or custom summaries", () => {
  assert.equal(taskRoundTitle("zh", "Round 1 · start"), "第 1 轮 · 任务启动");
  assert.equal(taskRoundTitle("zh", "Round 2 · blocked"), "第 2 轮 · 子任务受阻");
  assert.equal(taskRoundTitle("zh", "Round 3 · done"), "第 3 轮 · 子任务完成");
  for (const trigger of [
    "resume",
    "restart",
    "goal",
    "attachments",
    "hint",
    "heartbeat",
    "timeout",
    "exhausted",
    "cancelled",
  ]) {
    const title = `Round 12 · ${trigger}`;
    assert.match(taskRoundTitle("zh", title), /^第 12 轮 · \p{Script=Han}+$/u);
    assert.equal(taskRoundTitle("en", title), title);
  }
  assert.equal(taskRoundTitle("zh", "Round 20 · custom"), "第 20 轮 · custom");
  assert.equal(taskRoundTitle("zh", "历史记录"), "历史记录");
});

test("modular console i18n covers identical zh and en keys without cross-language leakage", () => {
  const compare = (zhNode, enNode, prefix = "") => {
    assert.deepEqual(Object.keys(zhNode).sort(), Object.keys(enNode).sort(), `key mismatch at ${prefix}`);
    for (const key of Object.keys(enNode)) {
      const zhVal = zhNode[key];
      const enVal = enNode[key];
      const path = prefix ? `${prefix}.${key}` : key;
      if (typeof enVal === "object" && enVal !== null) {
        compare(zhVal, enVal, path);
        continue;
      }
      assert.equal(typeof zhVal, "string", path);
      assert.ok(zhVal.trim().length > 0, `${path} zh empty`);
      assert.ok(enVal.trim().length > 0, `${path} en empty`);
      assert.doesNotMatch(enVal, /\p{Script=Han}/u, `${path} en contains Han characters`);
    }
  };
  compare(consoleCopy.zh, consoleCopy.en);
});
