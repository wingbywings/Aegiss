import { DEFAULT_MEMORY_PAGE_SIZE, describeMemoryDetails, MEMORY_PAGE_SIZES, memoryPageState } from "./memory-list.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("memory page sizes and default stay stable", () => {
  assert.deepEqual(MEMORY_PAGE_SIZES, [10, 20, 40]);
  assert.equal(DEFAULT_MEMORY_PAGE_SIZE, 10);
});

test("memoryPageState handles first batch with multiple pages", () => {
  const first = memoryPageState({ itemCount: 40, localPage: 0, pageSize: 10, batchIndex: 0, batchLimit: 40 });
  assert.equal(first.effectivePageSize, 10);
  assert.equal(first.pagesPerBatch, 4);
  assert.equal(first.batchPages, 4);
  assert.equal(first.clampedPage, 0);
  assert.equal(first.globalPage, 1);
  assert.equal(first.globalStart, 1);
  assert.equal(first.globalEnd, 10);
  assert.equal(first.knownTotal, 40);
  assert.equal(first.knownTotalPages, 4);
  assert.equal(first.hasMoreServer, true);
  assert.equal(first.hasPrev, false);
  assert.equal(first.hasNext, true);
  assert.deepEqual(
    first.pageNumbers.map((p) => p.global),
    [1, 2, 3, 4],
  );
});

test("memoryPageState handles cross-batch page numbers and final partial batch", () => {
  const second = memoryPageState({ itemCount: 25, localPage: 2, pageSize: 10, batchIndex: 1, batchLimit: 40 });
  assert.equal(second.globalPage, 7);
  assert.equal(second.globalStart, 61);
  assert.equal(second.globalEnd, 65);
  assert.equal(second.knownTotal, 65);
  assert.equal(second.knownTotalPages, 7);
  assert.equal(second.hasMoreServer, false);
  assert.equal(second.hasPrev, true);
  assert.equal(second.hasNext, false);
  assert.deepEqual(
    second.pageNumbers.map((p) => p.global),
    [5, 6, 7],
  );

  const clamped = memoryPageState({ itemCount: 40, localPage: 99, pageSize: 10, batchIndex: 1, batchLimit: 40 });
  assert.equal(clamped.clampedPage, 3);
  assert.equal(clamped.globalPage, 8);
  assert.equal(clamped.globalStart, 71);
  assert.equal(clamped.globalEnd, 80);
  assert.equal(clamped.hasMoreServer, true);
  assert.equal(clamped.hasNext, true);
});

test("memoryPageState clamps page size in summary mode and handles empty list", () => {
  const summary = memoryPageState({ itemCount: 10, localPage: 0, pageSize: 20, batchIndex: 0, batchLimit: 10 });
  assert.equal(summary.effectivePageSize, 10);
  assert.equal(summary.pagesPerBatch, 1);
  assert.equal(summary.batchPages, 1);
  assert.equal(summary.hasMoreServer, true);
  assert.equal(summary.hasNext, true);

  const empty = memoryPageState({ itemCount: 0, localPage: 3, pageSize: 10, batchIndex: 0, batchLimit: 40 });
  assert.equal(empty.clampedPage, 0);
  assert.equal(empty.globalPage, 1);
  assert.equal(empty.globalStart, 0);
  assert.equal(empty.globalEnd, 0);
  assert.equal(empty.knownTotal, 0);
  assert.equal(empty.hasMoreServer, false);
  assert.equal(empty.hasPrev, false);
  assert.equal(empty.hasNext, false);
});

test("describeMemoryDetails counts optional secondary sections accurately", () => {
  const none = describeMemoryDetails({ evidence: "   " }, false);
  assert.equal(none.hasAny, false);
  assert.equal(none.hasEvidence, false);
  assert.equal(none.conditionCount, 0);
  assert.equal(none.aliasCount, 0);
  assert.equal(none.sourceCount, 0);

  const evidenceOnly = describeMemoryDetails({ evidence: "verified by curl" }, false);
  assert.equal(evidenceOnly.hasAny, true);
  assert.equal(evidenceOnly.hasEvidence, true);

  const summaryHidesEvidence = describeMemoryDetails({ evidence: "verified by curl" }, true);
  assert.equal(summaryHidesEvidence.hasAny, false);
  assert.equal(summaryHidesEvidence.hasEvidence, false);

  const full = describeMemoryDetails(
    {
      evidence: "cli check",
      scope: {
        task_types: ["research"],
        scenarios: [],
        operations: ["verify"],
      },
      distinct_names: ["Other Corp"],
      object_distinct_names: ["Other API"],
      starts_at: "2026-01-01T00:00:00Z",
      applies: "prod",
      expires_at: "2099-01-01T00:00:00Z",
      aliases: ["Atlas", "Map"],
      object_aliases: ["Ledger"],
      sources: [{ id: 1 }, { id: 2 }],
    },
    false,
  );
  assert.equal(full.hasAny, true);
  assert.equal(full.hasEvidence, true);
  assert.equal(full.conditionCount, 7);
  assert.equal(full.aliasCount, 3);
  assert.equal(full.sourceCount, 2);
});
