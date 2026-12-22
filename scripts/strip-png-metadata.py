#!/usr/bin/env python3
"""Strip non-essential ancillary metadata chunks (e.g. eXIf, tEXt, zTXt, iTXt, tIME)
from PNG assets while keeping image pixel and ICC color chunks intact.
"""
from __future__ import annotations

import pathlib
import struct
import sys

PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"
TELEMETRY_CHUNKS = {b"eXIf", b"tEXt", b"zTXt", b"iTXt", b"tIME"}


def iter_png_chunks(data: bytes):
    if not data.startswith(PNG_SIGNATURE):
        raise ValueError("not a PNG file")
    pos = len(PNG_SIGNATURE)
    while pos + 12 <= len(data):
        length = struct.unpack(">I", data[pos : pos + 4])[0]
        ctype = data[pos + 4 : pos + 8]
        chunk_end = pos + 12 + length
        if chunk_end > len(data):
            raise ValueError("truncated PNG chunk")
        yield data[pos:chunk_end], ctype
        pos = chunk_end
    if pos != len(data):
        raise ValueError("trailing PNG bytes")


def strip_png_bytes(data: bytes) -> tuple[bytes, list[str]]:
    out = [PNG_SIGNATURE]
    removed: list[str] = []
    for raw_chunk, ctype in iter_png_chunks(data):
        if ctype in TELEMETRY_CHUNKS:
            removed.append(ctype.decode("ascii", errors="replace"))
            continue
        out.append(raw_chunk)
    return b"".join(out), removed


def main(argv: list[str]) -> int:
    if not argv:
        print("usage: strip-png-metadata.py [--check] <png-path>...", file=sys.stderr)
        return 2
    check_only = False
    paths = []
    for arg in argv:
        if arg == "--check":
            check_only = True
        else:
            paths.append(pathlib.Path(arg))
    if not paths:
        print("no PNG files provided", file=sys.stderr)
        return 2

    dirty = False
    for path in paths:
        original = path.read_bytes()
        cleaned, removed = strip_png_bytes(original)
        if removed:
            dirty = True
            if check_only:
                print(f"FAIL {path}: contains PNG metadata chunks {removed}")
            else:
                path.write_bytes(cleaned)
                print(f"STRIPPED {path}: removed {removed} ({len(original)} -> {len(cleaned)} bytes)")
    return 1 if (check_only and dirty) else 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
