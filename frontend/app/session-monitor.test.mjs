import assert from "node:assert/strict";
import test from "node:test";

import {
  authenticationRedirectPath,
  defaultSessionProbeIntervalMs,
  isTuGantryAPIRequest,
  minimumSessionProbeDelayMs,
  sessionProbeDelay,
} from "./session-monitor.mjs";

test("source credential expiry uses silent reauthentication without classifying authorization failures as login expiry", () => {
  assert.equal(authenticationRedirectPath("reauth_required"), "/api/v1/auth/reauth");
  assert.equal(authenticationRedirectPath("unauthenticated"), "/api/v1/auth/login");
  assert.equal(authenticationRedirectPath("skill_access_denied"), "");
});

test("session probes are bounded and run just after known expiry", () => {
  const now = Date.parse("2026-07-26T10:00:00Z");
  assert.equal(sessionProbeDelay("2026-07-26T10:10:00Z", now), defaultSessionProbeIntervalMs);
  assert.equal(sessionProbeDelay("2026-07-26T10:00:05Z", now), 5_250);
  assert.equal(sessionProbeDelay("2026-07-26T09:59:00Z", now), minimumSessionProbeDelayMs);
  assert.equal(sessionProbeDelay("invalid", now), defaultSessionProbeIntervalMs);
});

test("only same-origin TuGantry API requests participate in auth fallback", () => {
  const origin = "https://tugantry.example.test";
  assert.equal(isTuGantryAPIRequest("/api/v1/me", origin), true);
  assert.equal(isTuGantryAPIRequest(`${origin}/api/v1/tasks/1`, origin), true);
  assert.equal(isTuGantryAPIRequest("https://example.com/api/v1/tasks/1", origin), false);
  assert.equal(isTuGantryAPIRequest("/help", origin), false);
});
