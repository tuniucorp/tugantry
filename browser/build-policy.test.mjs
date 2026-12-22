import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

test('browser build keeps pinned internal packages and bounded fetch retries', () => {
 const dockerfile = readFileSync(new URL('./Dockerfile', import.meta.url), 'utf8');
 const lock = JSON.parse(readFileSync(new URL('./package-lock.json', import.meta.url)));
 assert.match(dockerfile, /npm ci --omit=dev --ignore-scripts --no-audit --no-fund/);
 for (const flag of ['--fetch-retries=4', '--fetch-retry-factor=2', '--fetch-retry-mintimeout=5000', '--fetch-retry-maxtimeout=30000', '--fetch-timeout=60000']) assert.ok(dockerfile.includes(flag));
 for (const entry of Object.values(lock.packages)) {
  if (!entry.resolved) continue;
  assert.ok(entry.resolved.startsWith('https://registry.npmjs.org/'));
  assert.ok(entry.integrity);
 }
 assert.equal(lock.packages['node_modules/playwright-core'].version, '1.62.0-alpha-1783623505000');
 assert.match(dockerfile, /node verify-browser\.mjs/);
 assert.doesNotMatch(dockerfile, /npm\.infra\.tuniu\.org|harbor\.infra\.tuniu\.org|npm ci.*\|\|/);
});
