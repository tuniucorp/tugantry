import assert from "node:assert/strict";
import test from "node:test";

import { consumeSubmittedAttachments, maxComposerFileBytes, composerFileSizeLabel } from "./composer-attachments.mjs";
import { readFile } from "node:fs/promises";

test("upload plus uses centered vector geometry instead of a font glyph", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  const css = await readFile(new URL("./globals.css", import.meta.url), "utf8");
  assert.match(page, /className="composer-upload-icon" viewBox="0 0 24 24"/u);
  assert.match(page, /d="M12 5v14M5 12h14"/u);
  assert.match(css, /\.composer-upload-icon \{ display: block; width: 24px; height: 24px;/u);
});

test("composer has an accessible multi-file upload entry and document rendering", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(page, /className="composer-upload-button" type="button" aria-label="上传文件"/u);
  assert.match(page, /type="file" multiple hidden accept="[^"]*\.docx[^"]*\.xlsx[^"]*\.pdf|type="file" multiple hidden accept="[^"]*\.pdf[^"]*\.docx[^"]*\.xlsx/u);
  assert.match(page, /event.target.value = ""; addComposerFiles\(files\)/u);
  assert.match(page, /composer-file-name/u);
  assert.match(page, /message-file/u);
  assert.equal(maxComposerFileBytes, 15 * 1024 * 1024);
  assert.equal(composerFileSizeLabel, "15 MiB");
  assert.match(page, /attachmentBudgetError/u);
  assert.match(page, /composerPolicy\.maxCount/u);
});

test("removes submitted attachments from the composer immediately", () => {
  const drafts = {
    task1: [{ id: "image-1" }, { id: "image-2" }],
    task2: [{ id: "other-task-image" }],
  };
  assert.deepEqual(consumeSubmittedAttachments(drafts, "task1", ["image-1", "image-2"]), {
    task1: [],
    task2: [{ id: "other-task-image" }],
  });
});

test("preserves a newer draft that was not part of the submitted Turn", () => {
  const drafts = { task1: [{ id: "submitted" }, { id: "newer" }] };
  assert.deepEqual(consumeSubmittedAttachments(drafts, "task1", ["submitted"]), {
    task1: [{ id: "newer" }],
  });
});

test("keeps state identity when no submitted attachment is present", () => {
  const drafts = { task1: [{ id: "newer" }] };
  assert.equal(consumeSubmittedAttachments(drafts, "task1", ["already-cleared"]), drafts);
  assert.equal(consumeSubmittedAttachments(drafts, "task1", []), drafts);
});

test("pasted image thumbnails open an accessible lightbox", async () => {
  const page = await readFile(new URL("./page.tsx", import.meta.url), "utf8");
  assert.match(page, /attachment-preview-button/u);
  assert.match(page, /setImagePreview/u);
  assert.match(page, /className="image-lightbox" role="dialog" aria-modal="true"/u);
  assert.match(page, /event\.key === "Escape"/u);
});

import { effectiveAttachmentPolicy, legacyAttachmentPolicy, attachmentBudgetError, createAttachmentUploadQueue, isAttachmentFailureReason, attachmentFailureMessage, unsupportedAttachmentExtensionError, imageModelPayloadWarning, hasDraggedFiles, uploadAttachmentWithProgress } from "./composer-attachments.mjs";
const policyCatalog = JSON.parse(await readFile(new URL("../../backend/internal/attachmentpolicy/policy.json", import.meta.url), "utf8"));
const expandedPolicy = policyCatalog.versions.find(policy => policy.version === policyCatalog.releaseVersion);
test("input recovery recognizes historical file/model error names without treating arbitrary failures as safe rejections", () => {
  for (const code of ["attachment_policy_unconfirmed", "invalid_attachment", "invalid_attachments", "unsupported_attachment_type", "attachments_unavailable", "model_image_input_unsupported"]) {
    assert.equal(isAttachmentFailureReason(code), true);
    assert.notEqual(attachmentFailureMessage(code), "上传失败，请检查连接后点击重试");
  }
  for (const code of [undefined, "pi_rejected", "codex_rejected", "runtime_restarted"]) assert.equal(isAttachmentFailureReason(code), false);
});
test("unknown, old and malformed policies preserve original 4 x 15 MiB rules", () => {
  for (const value of [null, {}, { state: "legacy" }, { state: "unconfirmed" }, { state: "enhanced", policy: { version: 2 } }, { state: "enhanced", policy: { version: 3 } }, { state: "enhanced", policy: { version: 4 } }, { state: "enhanced", policy: { ...expandedPolicy, version: 5 } }]) {
    assert.deepEqual(effectiveAttachmentPolicy(value), legacyAttachmentPolicy);
    assert.equal(attachmentBudgetError([{ name: "old.txt", size: 8 * 1024 * 1024 }], effectiveAttachmentPolicy(value)), "");
  }
});
test("previous expanded environments keep their actual limits until updated", () => {
  const v2 = policyCatalog.versions.find(policy => policy.version === 2);
  const policyV2 = effectiveAttachmentPolicy({ state: "enhanced", reason: "runtime_update_required", policy: v2 });
  assert.equal(policyV2, v2);
  assert.equal(attachmentBudgetError([{ name: "old.txt", size: 50 * 1024 * 1024 }], policyV2), "");
  assert.equal(attachmentBudgetError(Array.from({ length: 20 }, () => ({ name: "old.txt", size: 1 })), policyV2), "");
  assert.match(attachmentBudgetError(Array.from({ length: 5 }, () => ({ name: "old.png", size: 15 * 1024 * 1024 })), policyV2), /60 MiB/);

  const v3 = policyCatalog.versions.find(policy => policy.version === 3);
  const policyV3 = effectiveAttachmentPolicy({ state: "enhanced", reason: "runtime_update_required", policy: v3 });
  assert.equal(policyV3, v3);
  assert.equal(attachmentBudgetError([{ name: "report.xlsx", size: 30 * 1024 * 1024 }], policyV3), "");
  assert.match(attachmentBudgetError([{ name: "report.xlsx", size: 30 * 1024 * 1024 + 1 }], policyV3), /30 MiB/);
});
test("ten pending files accept every document/image mix at the 50 MiB / 15 MiB limits", () => {
  const policy = effectiveAttachmentPolicy({ state: "enhanced", policy: expandedPolicy });
  assert.equal(policy.version, 4);
  for (let imageCount = 0; imageCount <= 10; imageCount++) {
    const files = Array.from({ length: 10 }, (_, i) => i < imageCount
      ? { name: "image.png", size: 15 * 1024 * 1024 }
      : { name: "report.xlsx", size: 50 * 1024 * 1024 });
    assert.equal(attachmentBudgetError(files, policy), "", `image count ${imageCount}`);
    assert.match(attachmentBudgetError([...files, { name: "extra.csv", size: 1 }], policy), /10/);
  }
  assert.match(attachmentBudgetError([{ name: "report.xlsx", size: 50 * 1024 * 1024 + 1 }], policy), /50 MiB/);
  assert.match(attachmentBudgetError([{ name: "image.png", size: 15 * 1024 * 1024 + 1 }], policy), /15 MiB/);
});
test("extension precheck blocks unsupported files immediately while allowing clipboard images", () => {
  assert.equal(unsupportedAttachmentExtensionError({ name: "", type: "image/png" }), "");
  assert.equal(unsupportedAttachmentExtensionError({ name: "screenshot", type: "image/jpeg" }), "");
  assert.equal(unsupportedAttachmentExtensionError({ name: "月度汇总.XLSX", type: "" }), "");
  assert.match(unsupportedAttachmentExtensionError({ name: "archive.rar", type: "" }), /\.rar/);
  assert.match(unsupportedAttachmentExtensionError({ name: "doc.wps", type: "" }), /\.wps/);
  assert.match(unsupportedAttachmentExtensionError({ name: "noext", type: "application/octet-stream" }), /暂不支持/);
});
test("image model payload warning stays silent for documents and small images, warns gently above 32 MiB", () => {
  assert.equal(imageModelPayloadWarning([{ name: "big.xlsx", size: 50 * 1024 * 1024 }]), "");
  assert.equal(imageModelPayloadWarning([{ name: "a.png", size: 15 * 1024 * 1024 }, { name: "b.jpg", size: 15 * 1024 * 1024 }]), "");
  assert.match(imageModelPayloadWarning([
    { name: "a.png", size: 15 * 1024 * 1024 },
    { name: "b.png", size: 15 * 1024 * 1024 },
    { name: "c.png", size: 5 * 1024 * 1024 },
  ]), /48 MiB/);
});
test("hasDraggedFiles distinguishes OS file drops from queue reorder drags", () => {
  assert.equal(hasDraggedFiles({ types: ["Files"] }), true);
  assert.equal(hasDraggedFiles({ types: ["text/plain"] }), false);
  assert.equal(hasDraggedFiles(null), false);
});
test("uploadAttachmentWithProgress deduplicates integer percents, guards lengthComputable, enters verifying and honors abort", async () => {
  const percents = [];
  let verifying = 0;
  const fakeXHR = {
    upload: {},
    headers: {},
    open(method, url) { this.method = method; this.url = url; },
    setRequestHeader(k, v) { this.headers[k] = v; },
    getResponseHeader(k) { return k === "X-TuGantry-Attachment-Policy" ? "2" : null; },
    send() {
      this.upload.onprogress({ lengthComputable: false, loaded: 10, total: 0 });
      this.upload.onprogress({ lengthComputable: true, loaded: 10, total: 100 });
      this.upload.onprogress({ lengthComputable: true, loaded: 10.4, total: 100 });
      this.upload.onprogress({ lengthComputable: true, loaded: 100, total: 100 });
      this.upload.onload();
      this.status = 201;
      this.responseText = JSON.stringify({ id: "abc", size: 100 });
      this.onload();
    },
    abort() {},
  };
  const result = await uploadAttachmentWithProgress({
    url: "/api/v1/tasks/t1/attachments",
    formData: {},
    headers: { "X-TuGantry-Attachment-Policy": "2" },
    onProgress: p => percents.push(p),
    onVerifying: () => { verifying++; },
    createXHR: () => fakeXHR,
  });
  assert.equal(result.ok, true);
  assert.equal(result.status, 201);
  assert.equal(result.policyHeader, "2");
  assert.deepEqual(percents, [10, 100]);
  assert.equal(verifying, 1);

  const controller = new AbortController();
  let aborted = false;
  const pending = uploadAttachmentWithProgress({
    url: "/api/v1/tasks/t1/attachments",
    formData: {},
    signal: controller.signal,
    createXHR: () => ({ upload: {}, open() {}, setRequestHeader() {}, send() {}, abort() { aborted = true; } }),
  });
  controller.abort();
  await assert.rejects(pending, /AbortError|aborted/i);
  assert.equal(aborted, true);
});
test("legacy environment still allows four original-size attachments", () => {
  const files = Array.from({ length: 4 }, () => ({ name: "old.csv", size: 15 * 1024 * 1024 }));
  assert.equal(attachmentBudgetError(files, legacyAttachmentPolicy), "");
  assert.match(attachmentBudgetError([...files, files[0]], legacyAttachmentPolicy), /4/);
  assert.match(attachmentBudgetError([{ name: "old.csv", size: 15 * 1024 * 1024 + 1 }], legacyAttachmentPolicy), /15 MiB/);
});
test("upload queue has two active jobs, preserves selection order and cancels pending work", async () => {
  const queue = createAttachmentUploadQueue(2), order = [], releases = [];
  let active = 0, peak = 0;
  for (let id = 0; id < 6; id++) queue.add(String(id), async () => {
    order.push(id); active++; peak = Math.max(peak, active);
    await new Promise(resolve => releases.push(resolve)); active--;
  });
  queue.cancel("3");
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(order, [0, 1]);
  for (let pass = 0; pass < 4; pass++) { releases.splice(0).forEach(resolve => resolve()); await new Promise(resolve => setImmediate(resolve)); }
  assert.equal(order.length, 5);
  assert.deepEqual(order, [0, 1, 2, 4, 5]); assert.equal(peak, 2);
  queue.close();
});

test("attachmentFailureMessage formats exact image dimensions when details are provided", () => {
  assert.equal(
    attachmentFailureMessage("invalid_attachment_dimensions"),
    "图片最多 1600 万像素，宽高各不超过 16384，请缩小后重试",
  );
  assert.match(
    attachmentFailureMessage("invalid_attachment_dimensions", {
      width: 1080,
      height: 15631,
      pixels: 16881480,
      maxPixels: 16000000,
      maxDimension: 16384,
      subReason: "pixels_exceeded",
    }),
    /1080×15631.*1688 万像素.*1600 万像素/,
  );
  assert.match(
    attachmentFailureMessage("invalid_attachment_dimensions", {
      width: 100,
      height: 16500,
      pixels: 1650000,
      maxPixels: 16000000,
      maxDimension: 16384,
      subReason: "dimension_exceeded",
    }),
    /100×16500.*16384/,
  );
  assert.match(
    attachmentFailureMessage("long_strip_slice_required", {
      width: 960,
      height: 13894,
    }),
    /960×13894.*模型拒收/,
  );
});
