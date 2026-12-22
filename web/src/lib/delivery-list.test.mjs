import { formatDeliverySize, groupDeliveriesByRevision } from "./delivery-list.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("groupDeliveriesByRevision merges identical name and sha256 across goals", () => {
  const groups = groupDeliveriesByRevision(
    [
      {
        revision: 1,
        goal_id: 12,
        goal_summary: "收集数据",
        fact_id: 101,
        name: "report.md",
        sha256: "same-hash",
        size_bytes: 4096,
        created_at: "2026-12-22T09:00:00Z",
      },
      {
        revision: 1,
        goal_id: 14,
        goal_summary: "汇总结论",
        fact_id: 103,
        name: "report.md",
        sha256: "same-hash",
        size_bytes: 4096,
        created_at: "2026-12-22T11:00:00Z",
      },
      {
        revision: 1,
        goal_id: 12,
        goal_summary: "收集数据",
        fact_id: 102,
        name: "report.md",
        sha256: "same-hash",
        size_bytes: 4096,
        created_at: "2026-12-22T10:00:00Z",
      },
    ],
    1,
  );

  assert.equal(groups.length, 1);
  assert.equal(groups[0].items.length, 1);
  const item = groups[0].items[0];
  assert.equal(item.fact_id, 103);
  assert.equal(item.created_at, "2026-12-22T11:00:00Z");
  assert.equal(item.versionIndex, undefined);
  assert.deepEqual(item.olderVersions, []);
  assert.deepEqual(item.goals, [
    { id: 12, summary: "收集数据" },
    { id: 14, summary: "汇总结论" },
  ]);
});

test("groupDeliveriesByRevision folds older distinct sha256 versions under the same filename", () => {
  const groups = groupDeliveriesByRevision(
    [
      {
        revision: 1,
        goal_id: 1,
        fact_id: 10,
        name: "report.md",
        sha256: "old-rev-hash",
        created_at: "2026-12-20T08:00:00Z",
      },
      {
        revision: 2,
        goal_id: 2,
        goal_summary: "初稿",
        fact_id: 21,
        name: "report.md",
        sha256: "v1-hash",
        size_bytes: 2048,
        created_at: "2026-12-22T10:00:00Z",
      },
      {
        revision: 2,
        goal_id: 3,
        goal_summary: "终稿",
        fact_id: 22,
        name: "report.md",
        sha256: "v2-hash",
        size_bytes: 3072,
        created_at: "2026-12-22T12:00:00Z",
      },
    ],
    2,
  );

  assert.equal(groups.length, 2);
  assert.equal(groups[0].revision, 2);
  assert.equal(groups[0].isLatest, true);
  assert.equal(groups[0].latestAt, "2026-12-22T12:00:00Z");
  assert.equal(groups[0].items.length, 1);

  const latest = groups[0].items[0];
  assert.equal(latest.fact_id, 22);
  assert.equal(latest.versionIndex, 2);
  assert.equal(latest.olderVersions.length, 1);
  assert.equal(latest.olderVersions[0].fact_id, 21);
  assert.equal(latest.olderVersions[0].versionIndex, 1);

  assert.equal(groups[1].revision, 1);
  assert.equal(groups[1].isLatest, false);
  assert.equal(groups[1].items.length, 1);
  assert.equal(groups[1].items[0].olderVersions.length, 0);
});

test("groupDeliveriesByRevision handles empty input", () => {
  assert.deepEqual(groupDeliveriesByRevision([], 1), []);
  assert.deepEqual(groupDeliveriesByRevision(undefined, 1), []);
});

test("formatDeliverySize formats bytes, KB, and MB", () => {
  assert.equal(formatDeliverySize(undefined), "");
  assert.equal(formatDeliverySize(0), "0 B");
  assert.equal(formatDeliverySize(512), "512 B");
  assert.equal(formatDeliverySize(2048), "2.0 KB");
  assert.equal(formatDeliverySize(20480), "20 KB");
  assert.equal(formatDeliverySize(1048576 * 1.5), "1.5 MB");
});
