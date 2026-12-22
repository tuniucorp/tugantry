import assert from "node:assert/strict";
import test from "node:test";
import { createRandomHexId, createRandomUUID } from "./random-id.mjs";

test("uses native crypto.randomUUID when available", () => {
  const mockCrypto = { randomUUID: () => "12345678-1234-4234-8234-123456789abc" };
  assert.equal(createRandomUUID(mockCrypto), "12345678-1234-4234-8234-123456789abc");
  assert.equal(createRandomHexId(mockCrypto), "12345678123442348234123456789abc");
});

test("falls back to RFC 4122 v4 UUIDs on insecure HTTP origins without crypto.randomUUID", () => {
  const httpOriginCrypto = {
    getRandomValues(target) {
      return globalThis.crypto.getRandomValues(target);
    },
  };
  const uuid = createRandomUUID(httpOriginCrypto);
  const hex = createRandomHexId(httpOriginCrypto);
  assert.match(uuid, /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
  assert.match(hex, /^[0-9a-f]{32}$/);
});

test("still produces valid 32-char hex IDs when crypto is absent", () => {
  assert.match(createRandomUUID(null), /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
  assert.match(createRandomHexId(null), /^[0-9a-f]{32}$/);
});
