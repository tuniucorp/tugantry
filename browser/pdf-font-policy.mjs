const subsetPrefix = /^[A-Z]{6}\+/;

export function canonicalFontName(value) {
  return String(value || "")
    .replace(subsetPrefix, "")
    .normalize("NFKC")
    .toLocaleLowerCase("en-US")
    .replace(/[^\p{L}\p{N}]+/gu, "");
}

export function parseApprovedFontNames(value) {
  const names = new Set();
  for (const line of String(value || "").split(/\r?\n/)) {
    for (const candidate of line.split(",")) {
      const normalized = canonicalFontName(candidate.trim());
      if (normalized) names.add(normalized);
    }
  }
  if (names.size === 0) throw new Error("approved PDF font allowlist is empty");
  return names;
}

export function parsePDFFontNames(value) {
  const lines = String(value || "").split(/\r?\n/);
  const separator = lines.findIndex((line) => /^-+(?:\s+-+)+\s*$/.test(line));
  if (separator < 0) throw new Error("invalid pdffonts output");
  return lines
    .slice(separator + 1)
    .map((line) => line.trim())
    .filter(Boolean)
    .map((line) => line.split(/\s+/, 1)[0]);
}

export function assertApprovedPDFFonts(pdffontsOutput, approvedNames) {
  const rejected = [];
  for (const name of parsePDFFontNames(pdffontsOutput)) {
    const normalized = canonicalFontName(name);
    if (!normalized || !approvedNames.has(normalized)) rejected.push(name);
  }
  if (rejected.length > 0) {
    throw new Error(`PDF contains fonts outside the approved set: ${[...new Set(rejected)].join(", ")}`);
  }
}
