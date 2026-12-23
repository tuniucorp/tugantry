# Browser Worker Font Policy

[简体中文](FONTS.md) | **English**

The browser PDF rendering worker installs only open-source distribution fonts via Debian/Ubuntu APT packages during Docker build:

- `fonts-wqy-microhei` (`WenQuanYi Micro Hei`, `WenQuanYi Micro Hei Mono`, Apache-2.0) — unpacked at build time by [prepare-oss-fonts.mjs](prepare-oss-fonts.mjs) into standalone Regular/Bold `.ttf` faces so Chromium/Skia embeds clean CID TrueType subsets instead of unnamed Type 3 outlines
- `fonts-dejavu-core` (`DejaVu Sans`, `DejaVu Serif`, `DejaVu Sans Mono`)

At image build time, `fc-scan` enumerates every approved `.ttf` under `/usr/local/share/fonts/tugantry-oss` and `/usr/share/fonts/truetype/dejavu` into `/opt/tugantry/browser/approved-fonts.txt`, and `browser/worker.mjs` audits rendered PDFs with `pdffonts` against that approved font manifest before returning artifacts. No proprietary font binaries are stored or redistributed in this repository.
