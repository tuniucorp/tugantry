#!/usr/bin/env node
/**
 * Extract standalone TrueType (.ttf) faces from Debian's Apache-2.0
 * wqy-microhei.ttc collection (Regular + Bold-flagged faces for Sans & Mono)
 * so Chromium/Skia embeds clean CID TrueType subsets instead of unnamed Type 3
 * outlines during strict `pdffonts` PDF compliance auditing.
 */
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const srcPath = process.argv[2] || "/usr/share/fonts/truetype/wqy/wqy-microhei.ttc";
const outDir = process.argv[3] || "/usr/local/share/fonts/tugantry-oss";

function recalcChecksum(buf, off, len) {
  let sum = 0;
  const n = (len + 3) >> 2;
  for (let i = 0; i < n; i++) {
    const pos = off + i * 4;
    const v = pos + 4 <= buf.length ? buf.readUInt32BE(pos) : 0;
    sum = (sum + v) >>> 0;
  }
  return sum;
}

function extractFace(ttc, faceIndex) {
  if (ttc.toString("ascii", 0, 4) !== "ttcf") {
    throw new Error("Input file is not a TrueType Collection (.ttc)");
  }
  const numFonts = ttc.readUInt32BE(8);
  if (faceIndex >= numFonts) {
    throw new Error(`TTC face index ${faceIndex} out of range (${numFonts})`);
  }
  const fontOffset = ttc.readUInt32BE(12 + faceIndex * 4);
  const numTables = ttc.readUInt16BE(fontOffset + 4);
  const headerSize = 12 + numTables * 16;
  const records = [];
  let curOffset = headerSize;
  for (let i = 0; i < numTables; i++) {
    const recOff = fontOffset + 12 + i * 16;
    const tag = ttc.subarray(recOff, recOff + 4);
    const checksum = ttc.readUInt32BE(recOff + 4);
    const offset = ttc.readUInt32BE(recOff + 8);
    const length = ttc.readUInt32BE(recOff + 12);
    const padded = (length + 3) & ~3;
    records.push({ tag, checksum, oldOffset: offset, newOffset: curOffset, length, padded });
    curOffset += padded;
  }
  const out = Buffer.alloc(curOffset);
  ttc.copy(out, 0, fontOffset, fontOffset + 12);
  records.forEach((r, i) => {
    const dirOff = 12 + i * 16;
    r.tag.copy(out, dirOff);
    out.writeUInt32BE(r.checksum, dirOff + 4);
    out.writeUInt32BE(r.newOffset, dirOff + 8);
    out.writeUInt32BE(r.length, dirOff + 12);
    ttc.copy(out, r.newOffset, r.oldOffset, r.oldOffset + r.length);
  });
  return out;
}

function makeBoldFace(ttf) {
  const buf = Buffer.from(ttf);
  const numTables = buf.readUInt16BE(4);
  let headOff = -1;
  for (let i = 0; i < numTables; i++) {
    const rec = 12 + i * 16;
    const tag = buf.toString("ascii", rec, rec + 4);
    const off = buf.readUInt32BE(rec + 8);
    const len = buf.readUInt32BE(rec + 12);
    if (tag === "OS/2" && len >= 64) {
      buf.writeUInt16BE(700, off + 4); // usWeightClass = Bold
      const fsSel = buf.readUInt16BE(off + 62);
      buf.writeUInt16BE((fsSel & ~0x40) | 0x20, off + 62); // BOLD
      buf.writeUInt32BE(recalcChecksum(buf, off, len), rec + 4);
    } else if (tag === "head" && len >= 48) {
      headOff = off;
      const mac = buf.readUInt16BE(off + 44);
      buf.writeUInt16BE(mac | 0x01, off + 44); // Bold
      buf.writeUInt32BE(0, off + 8); // clear checkSumAdjustment
      buf.writeUInt32BE(recalcChecksum(buf, off, len), rec + 4);
    }
  }
  if (headOff >= 0) {
    const whole = recalcChecksum(buf, 0, buf.length);
    buf.writeUInt32BE((0xb1b0afba - whole) >>> 0, headOff + 8);
  }
  return buf;
}

mkdirSync(outDir, { recursive: true });
const ttc = readFileSync(srcPath);
const faces = [
  { index: 0, base: "WenQuanYiMicroHei" },
  { index: 1, base: "WenQuanYiMicroHeiMono" },
];
for (const face of faces) {
  const regular = extractFace(ttc, face.index);
  writeFileSync(join(outDir, `${face.base}.ttf`), regular);
  writeFileSync(join(outDir, `${face.base}-Bold.ttf`), makeBoldFace(regular));
}
console.log(`Prepared ${faces.length * 2} standalone OSS CJK TTF files in ${outDir}`);
