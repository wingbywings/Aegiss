import { hrefAfterProjectDeleted, hrefAfterProjectSwitch } from "./project-switch.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("switching domain from a research series returns the new domain list", () => {
  assert.equal(
    hrefAfterProjectSwitch("http://local.invalid/research/?project=1&series=5&view=history", "2"),
    "/research/?project=2",
  );
  assert.equal(
    hrefAfterProjectSwitch("http://local.invalid/research/?project=1&series=5&view=config", "2"),
    "/research/?project=2",
  );
  assert.equal(
    hrefAfterProjectSwitch("http://local.invalid/research/?project=1&series=5&view=schedule", "2"),
    "/research/?project=2",
  );
  assert.equal(
    hrefAfterProjectSwitch("http://local.invalid/research/?project=1&series=5&from=8&to=9", "2"),
    "/research/?project=2",
  );
});

test("switching domain from a task detail returns the new domain task list", () => {
  assert.equal(
    hrefAfterProjectSwitch("http://local.invalid/tasks/?project=1&id=13&tab=session", "2"),
    "/tasks/?project=2",
  );
});

test("switching domain keeps unrelated query params and drops chat agent", () => {
  assert.equal(hrefAfterProjectSwitch("http://local.invalid/chat/?project=1&agent=auto", "2"), "/chat/?project=2");
  assert.equal(hrefAfterProjectSwitch("http://local.invalid/materials/?project=1", "2"), "/materials/?project=2");
});

test("deleting the current domain drops research detail params", () => {
  assert.equal(
    hrefAfterProjectDeleted("http://local.invalid/research/?project=1&series=5&view=results&from=8&to=9", "1"),
    "/research/",
  );
  assert.equal(
    hrefAfterProjectDeleted("http://local.invalid/research/?project=1&series=5&view=config", "1"),
    "/research/",
  );
  assert.equal(
    hrefAfterProjectDeleted("http://local.invalid/research/?project=1&series=5&view=schedule", "1"),
    "/research/",
  );
  assert.equal(hrefAfterProjectDeleted("http://local.invalid/research/?project=2&series=5", "1"), null);
});
