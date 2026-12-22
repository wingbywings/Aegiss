import { toolResultPreview } from "./tool-error.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("failed tool results preview the first useful detail lines", () => {
  const preview = toolResultPreview({
    kind: "tool_result",
    is_error: true,
    summary: "research_submit rejected",
    detail:
      'research_submit rejected: invalid research request: json: unknown field "gaps". Use integer receipt_ids.\nsecond line\nthird line\nfourth line that should stay hidden',
  });
  assert.match(preview, /unknown field "gaps"/);
  assert.match(preview, /second line/);
  assert.match(preview, /third line/);
  assert.doesNotMatch(preview, /fourth line/);
  assert.ok(preview.length <= 240);
});

test("successful tool results keep the short summary", () => {
  assert.equal(
    toolResultPreview({
      kind: "tool_result",
      summary: "Created report.md (120 bytes)",
      detail: "Created report.md (120 bytes)\nfull body",
    }),
    "Created report.md (120 bytes)",
  );
});
