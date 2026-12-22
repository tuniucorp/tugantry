#!/usr/bin/env python3
"""Verify compiled TuGantry OSS frontend static bundle health and generic secret hygiene.

Usage:
  python3 scripts/verify-oss-bundle.py [--dir frontend/.next/static]
"""
from __future__ import annotations

import argparse
import pathlib
import re
import sys

SCANNABLE_SUFFIXES = frozenset({
    ".js",
    ".mjs",
    ".cjs",
    ".css",
    ".html",
    ".rsc",
    ".json",
    ".map",
})

SECRET_PATTERNS: tuple[tuple[str, re.Pattern[str]], ...] = (
    ("private_key", re.compile(r"-----BEGIN [A-Z ]*PRIVATE KEY-----")),
    ("api_key_sk", re.compile(r"\bsk-(?:proj-)?[A-Za-z0-9_-]{24,}\b")),
    ("github_pat", re.compile(r"\b(?:ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})\b")),
    ("aws_access_key", re.compile(r"\bAKIA[0-9A-Z]{16}\b")),
)


def scan_bundle_dir(
    bundle_dir: pathlib.Path,
    *,
    server_app_dir: pathlib.Path | None = None,
    root: pathlib.Path | None = None,
) -> list[str]:
    if not bundle_dir.exists() or not bundle_dir.is_dir():
        return [f"{bundle_dir}: static bundle directory does not exist"]

    files = [p for p in bundle_dir.rglob("*") if p.is_file() and p.suffix.lower() in SCANNABLE_SUFFIXES]
    if not files:
        return [f"{bundle_dir}: no compiled static assets found"]

    if server_app_dir is not None and server_app_dir.exists() and server_app_dir.is_dir():
        for name in ("index.html", "index.rsc", "_not-found.html", "_not-found.rsc"):
            candidate = server_app_dir / name
            if candidate.is_file():
                files.append(candidate)

    errors: list[str] = []
    for path in sorted(files):
        text = path.read_text(encoding="utf-8", errors="ignore")
        rel = path.relative_to(root).as_posix() if root and path.is_relative_to(root) else path.as_posix()
        for label, pat in SECRET_PATTERNS:
            if pat.search(text):
                errors.append(f"{rel}: potential secret material ({label}) detected in frontend bundle")
    return errors


def main(argv: list[str] | None = None) -> int:
    repo_root = pathlib.Path(__file__).resolve().parent.parent
    parser = argparse.ArgumentParser(description="Verify compiled OSS frontend bundle hygiene.")
    parser.add_argument(
        "--dir",
        type=pathlib.Path,
        default=repo_root / "frontend/.next/static",
        help="Path to Next.js static output directory (default: frontend/.next/static).",
    )
    parser.add_argument(
        "--server-app-dir",
        type=pathlib.Path,
        default=None,
        help="Optional Next.js .next/server/app directory to inspect rendered HTML/RSC.",
    )
    args = parser.parse_args(argv)

    bundle_dir = args.dir.resolve()
    server_app_dir = args.server_app_dir
    if server_app_dir is None:
        sibling = bundle_dir.parent / "server" / "app"
        if sibling.is_dir():
            server_app_dir = sibling

    errors = scan_bundle_dir(bundle_dir, server_app_dir=server_app_dir, root=repo_root)
    if errors:
        for err in errors:
            print(f"oss-bundle FAIL: {err}", file=sys.stderr)
        return 1
    print(f"oss-bundle ok: frontend static bundle at {bundle_dir} passed hygiene checks")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
