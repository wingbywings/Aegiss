import { newIdempotencyKey } from "./idempotency-key.ts";
import assert from "node:assert/strict";
import test from "node:test";

const uuidV4 = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

test("uses the browser UUID generator when available", (t) => {
  const native = t.mock.method(crypto, "randomUUID");
  assert.match(newIdempotencyKey(), uuidV4);
  assert.equal(native.mock.callCount(), 1);
});

test("generates distinct UUIDs on LAN HTTP pages without randomUUID", (t) => {
  Object.defineProperty(crypto, "randomUUID", { configurable: true, value: undefined });
  t.after(() => Reflect.deleteProperty(crypto, "randomUUID"));
  const keys = Array.from({ length: 32 }, () => newIdempotencyKey());
  for (const key of keys) assert.match(key, uuidV4);
  assert.equal(new Set(keys).size, keys.length);
});
