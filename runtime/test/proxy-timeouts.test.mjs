import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import { proxyTimeoutSignal } from "../structured-log.mjs";

const runtimeRoot = fileURLToPath(new URL("..", import.meta.url));

test("proxyTimeoutSignal returns an AbortSignal with bounded environment override", () => {
  const defaultSignal = proxyTimeoutSignal(150_000, {});
  assert.equal(defaultSignal instanceof AbortSignal, true);
  assert.equal(defaultSignal.aborted, false);

  const customSignal = proxyTimeoutSignal(150_000, { TUGANTRY_PROXY_TIMEOUT_MS: "5000" });
  assert.equal(customSignal instanceof AbortSignal, true);
  assert.equal(customSignal.aborted, false);

  // Out-of-bounds or non-numeric overrides fall back safely to defaultMs.
  for (const invalid of ["0", "500", "99999999", "NaN", "invalid"]) {
    const fallback = proxyTimeoutSignal(150_000, { TUGANTRY_PROXY_TIMEOUT_MS: invalid });
    assert.equal(fallback instanceof AbortSignal, true);
    assert.equal(fallback.aborted, false);
  }
});

test("every runtime *-proxy.mjs enforces an explicit HTTP timeout on fetch", () => {
  const proxyFiles = readdirSync(runtimeRoot)
    .filter((name) => name.endsWith("-proxy.mjs"))
    .sort();
  assert.ok(proxyFiles.length >= 10, `expected >=10 proxy files, found ${proxyFiles.length}`);
  const missing = [];
  for (const name of proxyFiles) {
    const source = readFileSync(join(runtimeRoot, name), "utf8");
    const fetchCount = (source.match(/\bfetch\(/g) || []).length;
    if (fetchCount === 0) continue;
    const timeoutCount = (source.match(/\b(?:proxyTimeoutSignal|AbortSignal\.timeout)\(/g) || []).length
      + (source.match(/\bnew AbortController\(/g) || []).length;
    if (timeoutCount < fetchCount) {
      missing.push(`${name} (fetches=${fetchCount}, timeouts=${timeoutCount})`);
    }
  }
  assert.deepEqual(missing, [], `runtime proxies missing explicit HTTP timeouts: ${missing.join(", ")}`);
});
