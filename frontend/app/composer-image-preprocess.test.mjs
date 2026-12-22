import assert from "node:assert/strict";
import test from "node:test";

import {
  SLICE_OVERLAP_PX,
  buildResizedFileName,
  buildSliceFileName,
  parseImageDimensionsFromBytes,
  planImagePreprocess,
  preprocessComposerImage,
} from "./composer-image-preprocess.mjs";

function makePNGHeader(width, height) {
  const bytes = new Uint8Array(24);
  bytes.set([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a], 0);
  bytes.set([0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52], 8);
  const view = new DataView(bytes.buffer);
  view.setUint32(16, width, false);
  view.setUint32(20, height, false);
  return bytes;
}

function makeJPEGHeader(width, height, marker = 0xc0) {
  // SOI + APP0 (16 bytes) + SOF0/SOF2 (11 bytes)
  const bytes = new Uint8Array(2 + 2 + 16 + 2 + 11);
  const view = new DataView(bytes.buffer);
  bytes[0] = 0xff; bytes[1] = 0xd8;
  bytes[2] = 0xff; bytes[3] = 0xe0;
  view.setUint16(4, 16, false);
  const sofOffset = 20;
  bytes[sofOffset] = 0xff; bytes[sofOffset + 1] = marker;
  view.setUint16(sofOffset + 2, 11, false);
  bytes[sofOffset + 4] = 8; // precision
  view.setUint16(sofOffset + 5, height, false);
  view.setUint16(sofOffset + 7, width, false);
  return bytes;
}

test("parseImageDimensionsFromBytes reads PNG IHDR and JPEG SOF headers safely", () => {
  assert.deepEqual(parseImageDimensionsFromBytes(makePNGHeader(1080, 15631)), { width: 1080, height: 15631, format: "png" });
  assert.deepEqual(parseImageDimensionsFromBytes(makeJPEGHeader(1080, 15631, 0xc0)), { width: 1080, height: 15631, format: "jpeg" });
  assert.deepEqual(parseImageDimensionsFromBytes(makeJPEGHeader(6000, 4000, 0xc2)), { width: 6000, height: 4000, format: "jpeg" });
  assert.equal(parseImageDimensionsFromBytes(new Uint8Array([0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10])), null);
  assert.equal(parseImageDimensionsFromBytes(new Uint8Array([1, 2, 3, 4])), null);
});

test("planImagePreprocess passes through normal screenshots and small strips, and slices under-16M ultra-long strips like 960x13894", () => {
  assert.deepEqual(planImagePreprocess({ width: 1080, height: 6000, availableSlots: 10 }), {
    kind: "passthrough",
    width: 1080,
    height: 6000,
  });
  assert.deepEqual(planImagePreprocess({ width: 100, height: 1500, availableSlots: 10 }), {
    kind: "passthrough",
    width: 100,
    height: 1500,
  });
  const compressedLong = planImagePreprocess({ width: 960, height: 13894, availableSlots: 10 });
  assert.equal(compressedLong.kind, "slice");
  assert.equal(compressedLong.axis, "vertical");
  assert.equal(compressedLong.slices.length, 2);
  assert.deepEqual(compressedLong.slices[0], { sx: 0, sy: 0, sw: 960, sh: 7007 });
  assert.deepEqual(compressedLong.slices[1], { sx: 0, sy: 6887, sw: 960, sh: 7007 });
  for (const s of compressedLong.slices) {
    assert.ok(s.sh <= 8000);
    assert.ok(s.sh / s.sw <= 8);
  }
});

test("planImagePreprocess splits real 1080x15631 long screenshot into 2 balanced slices with 120px overlap", () => {
  const plan = planImagePreprocess({ width: 1080, height: 15631, availableSlots: 10 });
  assert.equal(plan.kind, "slice");
  assert.equal(plan.axis, "vertical");
  assert.equal(plan.overlap, SLICE_OVERLAP_PX);
  assert.equal(plan.slices.length, 2);
  assert.deepEqual(plan.slices[0], { sx: 0, sy: 0, sw: 1080, sh: 7876 });
  assert.deepEqual(plan.slices[1], { sx: 0, sy: 7756, sw: 1080, sh: 7875 });
  // Overlap between slice 0 bottom and slice 1 top is exact 120 px.
  assert.equal((plan.slices[0].sy + plan.slices[0].sh) - plan.slices[1].sy, 120);
  // Every slice stays well under 16M pixels and 16384 dimension.
  for (const s of plan.slices) {
    assert.ok(s.sw * s.sh <= 15_500_000);
    assert.ok(s.sw <= 16000 && s.sh <= 16000);
  }
});

test("planImagePreprocess handles taller vertical strips, horizontal strips and standard high-res photos", () => {
  const tall = planImagePreprocess({ width: 1080, height: 30000, availableSlots: 10 });
  assert.equal(tall.kind, "slice");
  assert.equal(tall.slices.length, 4);
  assert.equal(tall.slices[3].sy + tall.slices[3].sh, 30000);
  for (const s of tall.slices) {
    assert.ok(s.sh <= 8000);
    assert.ok(s.sh / s.sw <= 8);
  }

  const wide = planImagePreprocess({ width: 18000, height: 1000, availableSlots: 10 });
  assert.equal(wide.kind, "slice");
  assert.equal(wide.axis, "horizontal");
  assert.equal(wide.slices.length, 3);
  assert.equal(wide.slices[2].sx + wide.slices[2].sw, 18000);
  for (const s of wide.slices) {
    assert.ok(s.sw <= 8000);
    assert.ok(s.sw / s.sh <= 8);
  }

  const photo = planImagePreprocess({ width: 6000, height: 4000, availableSlots: 10 });
  assert.equal(photo.kind, "resize");
  assert.ok(photo.targetWidth * photo.targetHeight <= 15_500_000);
  assert.ok(photo.targetWidth > 4700 && photo.targetHeight > 3100);
});

test("planImagePreprocess avoids futile resize on ultra-long strips when slots are insufficient and rejects extreme strips", () => {
  const tightOverLimit = planImagePreprocess({ width: 1080, height: 15631, availableSlots: 1 });
  assert.equal(tightOverLimit.kind, "reject");
  assert.equal(tightOverLimit.reason, "invalid_attachment_dimensions");
  assert.equal(tightOverLimit.requiredSlots, 2);

  const tightModelLong = planImagePreprocess({ width: 960, height: 13894, availableSlots: 1 });
  assert.equal(tightModelLong.kind, "reject");
  assert.equal(tightModelLong.reason, "long_strip_slice_required");
  assert.equal(tightModelLong.requiredSlots, 2);

  // Moderate long strip (ratio 3.5 <= 8, height after resize <= 8000) still resizes cleanly into 1 slot.
  const moderateLong = planImagePreprocess({ width: 2200, height: 7700, availableSlots: 1 });
  assert.equal(moderateLong.kind, "resize");
  assert.ok(moderateLong.targetWidth * moderateLong.targetHeight <= 15_500_000);
  assert.ok(moderateLong.targetHeight <= 8000);

  const extreme = planImagePreprocess({ width: 1080, height: 120000, availableSlots: 10 });
  assert.equal(extreme.kind, "reject");
  assert.equal(extreme.reason, "invalid_attachment_dimensions");
  assert.equal(extreme.details.width, 1080);
  assert.equal(extreme.details.height, 120000);
  assert.equal(extreme.details.subReason, "dimension_exceeded");
});

test("preprocessComposerImage executes serial slicing, header fallback on decode failure, canvas error fallback and abort", async () => {
  const renderedRegions = [];
  const fakeFile = { name: "dbe4db26c27562e5b67e9424b41dc2de.jpg", type: "image/jpeg", size: 3_300_560 };

  const sliced = await preprocessComposerImage(fakeFile, { availableSlots: 10 }, undefined, {
    decodeImage: async () => ({ image: { fake: true }, width: 1080, height: 15631 }),
    renderRegion: async (req) => {
      renderedRegions.push({ sx: req.sx, sy: req.sy, sw: req.sw, sh: req.sh });
      return { blob: { size: 1_200_000 }, mimeType: "image/jpeg" };
    },
    createFile: (blob, name, mimeType) => ({ size: blob.size, name, type: mimeType }),
  });
  assert.equal(sliced.outcome, "processed");
  assert.equal(sliced.kind, "slice");
  assert.equal(sliced.files.length, 2);
  assert.equal(renderedRegions.length, 2);
  assert.match(sliced.files[0].name, /_第1段共2段\.jpg$/);
  assert.match(sliced.files[1].name, /_第2段共2段\.jpg$/);
  assert.match(sliced.notice, /1080×15631/);
  assert.match(sliced.notice, /2 段/);

  // Old browser decode failure -> falls back to binary header parser and rejects with exact dimensions.
  const headRejected = await preprocessComposerImage(fakeFile, { availableSlots: 10 }, undefined, {
    decodeImage: async () => { throw new Error("image_decode_failed"); },
    readFileHead: async () => makeJPEGHeader(1080, 15631),
  });
  assert.equal(headRejected.outcome, "rejected");
  assert.equal(headRejected.reason, "invalid_attachment_dimensions");
  assert.equal(headRejected.details.width, 1080);
  assert.equal(headRejected.details.height, 15631);
  assert.equal(headRejected.details.pixels, 16_881_480);

  // Canvas failure -> safely degrades to rejected for over-limit images, and
  // passthrough for under-16M model-compat images so old browsers are not over-blocked.
  const canvasFailed = await preprocessComposerImage(fakeFile, { availableSlots: 10 }, undefined, {
    decodeImage: async () => ({ image: { fake: true }, width: 1080, height: 15631 }),
    renderRegion: async () => { throw new Error("canvas_context_unavailable"); },
  });
  assert.equal(canvasFailed.outcome, "rejected");
  assert.equal(canvasFailed.details.width, 1080);
  assert.equal(canvasFailed.details.height, 15631);

  const underLimitCanvasFailed = await preprocessComposerImage(fakeFile, { availableSlots: 10 }, undefined, {
    decodeImage: async () => ({ image: { fake: true }, width: 960, height: 13894 }),
    renderRegion: async () => { throw new Error("canvas_context_unavailable"); },
  });
  assert.equal(underLimitCanvasFailed.outcome, "passthrough");

  // AbortSignal cancels preprocessing cleanly.
  const controller = new AbortController();
  controller.abort();
  await assert.rejects(
    preprocessComposerImage(fakeFile, { availableSlots: 10 }, controller.signal, {
      decodeImage: async () => ({ image: { fake: true }, width: 1080, height: 15631 }),
    }),
    /AbortError|Aborted/i,
  );
});

test("slice and resized filenames bound length and strip unsafe characters", () => {
  const longName = `${"很长的文件名".repeat(30)}.png`;
  const sliced = buildSliceFileName(longName, 1, 2, ".jpg");
  assert.ok(Array.from(sliced).length <= 120);
  assert.ok(sliced.endsWith("_第1段共2段.jpg"));
  assert.equal(buildResizedFileName("a/b\\c.png", ".jpg"), "a_b_c.jpg");
});
