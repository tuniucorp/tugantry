import assert from "node:assert/strict";
import test from "node:test";

import { minimaxVideoBrowserPath } from "../minimax-output.mjs";

test("builds the canonical protected MiniMax video path under the File Browser project root", () => {
  const path = minimaxVideoBrowserPath("2".repeat(32), "c".repeat(32), "minimax-video.mp4");
  assert.equal(path, `/api/v1/files/files/${"2".repeat(32)}/generated/minimax/${"c".repeat(32)}/minimax-video.mp4`);
  assert.match(path, /^\/api\/v1\/files\/files\/[a-f0-9]{32}\/generated\//u);
  assert.doesNotMatch(path, /\/files\/files\/files\//u);
  assert.doesNotMatch(path, /\/workspace\//u);
});

test("rejects unsafe MiniMax output identifiers and filenames", () => {
  assert.throws(() => minimaxVideoBrowserPath("../project", "c".repeat(32), "video.mp4"));
  assert.throws(() => minimaxVideoBrowserPath("2".repeat(32), "c".repeat(32), "../video.mp4"));
});
