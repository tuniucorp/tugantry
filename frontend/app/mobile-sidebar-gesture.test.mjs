import assert from "node:assert/strict";
import test from "node:test";
import { readFile } from "node:fs/promises";

import {
  isMobileSidebarOpenSwipe,
  mobileSidebarEdgeWidth,
  mobileSidebarMinimumDistance,
  mobileSidebarOpenEvent,
} from "./mobile-sidebar-gesture.mjs";

test("opens mobile navigation after a deliberate swipe from the left screen edge", () => {
  assert.equal(isMobileSidebarOpenSwipe({
    startX: mobileSidebarEdgeWidth,
    startY: 240,
    endX: mobileSidebarEdgeWidth + mobileSidebarMinimumDistance,
    endY: 250,
    viewportWidth: 390,
  }), true);
});

test("does not open navigation for vertical scrolling, short movement, or non-edge gestures", () => {
  assert.equal(isMobileSidebarOpenSwipe({ startX: 12, startY: 100, endX: 40, endY: 240, viewportWidth: 390 }), false);
  assert.equal(isMobileSidebarOpenSwipe({ startX: 12, startY: 100, endX: 70, endY: 104, viewportWidth: 390 }), false);
  assert.equal(isMobileSidebarOpenSwipe({ startX: 40, startY: 100, endX: 180, endY: 104, viewportWidth: 390 }), false);
});

test("keeps the gesture disabled at desktop widths and rejects malformed coordinates", () => {
  assert.equal(isMobileSidebarOpenSwipe({ startX: 8, startY: 100, endX: 160, endY: 100, viewportWidth: 701 }), false);
  assert.equal(isMobileSidebarOpenSwipe({ startX: Number.NaN, startY: 100, endX: 160, endY: 100, viewportWidth: 390 }), false);
});

test("workspace wires the mobile swipe lifecycle to the existing navigation drawer", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(page, /onTouchStart=\{beginSidebarSwipe\}/u);
  assert.match(page, /onTouchEnd=\{finishSidebarSwipe\}/u);
  assert.match(page, /onTouchCancel=\{\(\) => \{ sidebarSwipeStartRef\.current = null; \}\}/u);
  assert.match(page, /if \(sidebarOpen \|\| !taskWorkspaceVisible/u);
  assert.equal(mobileSidebarOpenEvent, "tugantry:open-sidebar");
  assert.match(page, /window\.addEventListener\(mobileSidebarOpenEvent, openSidebarFromNativeGesture\)/u);
  assert.match(page, /window\.removeEventListener\(mobileSidebarOpenEvent, openSidebarFromNativeGesture\)/u);
});
