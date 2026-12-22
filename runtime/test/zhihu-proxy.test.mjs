import test from "node:test";
import assert from "node:assert/strict";
import { validateZhihuArgs } from "../zhihu-policy.mjs";

test("zhihu proxy exposes only reviewed operations and normalized bounds", () => {
  assert.deepEqual(validateZhihuArgs(["call", "hot", "{}"]).input, { limit: 30 });
  assert.equal(validateZhihuArgs(["call", "answer", '{"query":"为什么要旅行"}']).input.model, "zhida-fast-1p5");
  assert.throws(() => validateZhihuArgs(["call", "unknown", "{}"]), /allowlist/);
  assert.throws(() => validateZhihuArgs(["call", "hot", '{"endpoint":"https://evil"}']), /unknown field/);
});
