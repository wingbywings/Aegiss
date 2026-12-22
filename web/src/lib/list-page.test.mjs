import { DETAIL_LIST_PAGE_SIZE, paginateItems } from "./list-page.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("detail lists paginate with a clamped page and stable page size", () => {
  const items = Array.from({ length: 20 }, (_, i) => i + 1);
  const first = paginateItems(items, 0);
  assert.equal(DETAIL_LIST_PAGE_SIZE, 8);
  assert.deepEqual(first.items, [1, 2, 3, 4, 5, 6, 7, 8]);
  assert.equal(first.pages, 3);
  assert.equal(first.total, 20);

  const last = paginateItems(items, 9);
  assert.equal(last.page, 2);
  assert.deepEqual(last.items, [17, 18, 19, 20]);

  const empty = paginateItems([], -1);
  assert.equal(empty.page, 0);
  assert.equal(empty.pages, 1);
  assert.deepEqual(empty.items, []);
});
