import assert from "node:assert/strict";
import test from "node:test";

import { composerTextareaHeight } from "./composer-height.mjs";

test("composer stays at two lines for short input", () => {
  assert.deepEqual(composerTextareaHeight(24, 24), { height: 48, scrollable: false });
});

test("composer grows with wrapped input up to four lines", () => {
  assert.deepEqual(composerTextareaHeight(72, 24), { height: 72, scrollable: false });
  assert.deepEqual(composerTextareaHeight(96, 24), { height: 96, scrollable: false });
});

test("composer scrolls internally after four lines", () => {
  assert.deepEqual(composerTextareaHeight(144, 24), { height: 96, scrollable: true });
});
