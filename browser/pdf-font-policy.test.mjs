import assert from "node:assert/strict";
import test from "node:test";
import { assertApprovedPDFFonts, canonicalFontName, parseApprovedFontNames, parsePDFFontNames } from "./pdf-font-policy.mjs";

const header = `name                                 type              encoding         emb sub uni object ID
------------------------------------ ----------------- ---------------- --- --- --- ---------`;

test("canonical font names ignore PDF subset prefixes and presentation separators", () => {
  assert.equal(canonicalFontName("AAAAAA+NotoSansCJKsc"), "notosanscjksc");
  assert.equal(canonicalFontName("Noto Sans CJK SC"), "notosanscjksc");
});

test("approved PDF fonts accept subset names emitted by Chromium", () => {
  const approved = parseApprovedFontNames("WenQuanYi Micro Hei\nDejaVu Sans\nNoto Sans CJK SC\n");
  const output = `${header}\nAAAAAA+WenQuanYiMicroHei CID TrueType Identity-H yes yes yes 11 0\nBAAAAA+DejaVuSans CID TrueType Identity-H yes yes yes 12 0\n`;
  assert.deepEqual(parsePDFFontNames(output), ["AAAAAA+WenQuanYiMicroHei", "BAAAAA+DejaVuSans"]);
  assert.doesNotThrow(() => assertApprovedPDFFonts(output, approved));
});

test("unapproved PDF fonts fail closed", () => {
  const approved = parseApprovedFontNames("Noto Sans CJK SC\n");
  const output = `${header}\nAAAAAA+UnapprovedFont CID TrueType Identity-H yes yes yes 11 0\n`;
  assert.throws(() => assertApprovedPDFFonts(output, approved), /outside the approved set: AAAAAA\+UnapprovedFont/);
  // A renderer's anonymous synthesized font is not evidence of an approved
  // family. Fix the document's font selection rather than accepting [none].
  assert.throws(() => assertApprovedPDFFonts(`${header}\n[none] Type 3 Custom yes no yes 11 0\n`, approved), /outside the approved set/);
});

test("malformed audit output fails closed", () => {
  assert.throws(() => parsePDFFontNames("not pdffonts output"), /invalid pdffonts output/);
});
