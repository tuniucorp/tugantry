#!/usr/bin/env python3
"""Render a self-contained plugins.json for Kubernetes ConfigMap deployment.

Reads a canonical extension plugins.json (with local relative `skillDir` paths),
hydrates `SKILL.md` and bounded `references/` / `agents/` files into inline
`skillMarkdown` + `skillFiles`, preserves container-baked `/opt/...` `skillDir`
paths for heavy Runtime overlays, and checks single-ConfigMap size limits.
"""
from __future__ import annotations

import argparse
import json
import pathlib
import re
import sys

ALLOWED_SUBDIRS = ("references", "agents")
ALLOWED_EXTS = {".md", ".txt", ".yaml", ".yml", ".json"}
MAX_SKILL_MARKDOWN_BYTES = 128 * 1024
MAX_SKILL_FILE_BYTES = 64 * 1024
MAX_SKILL_FILES_COUNT = 16
MAX_TOTAL_SKILL_FILES_BYTES = 192 * 1024
MAX_CONFIGMAP_BYTES = 950 * 1024
FRONTMATTER_RE = re.compile(r"\A---\n(.*?)\n---\n", re.S)


def _validate_skill_frontmatter(skill_md: pathlib.Path, content: str) -> None:
    fm = FRONTMATTER_RE.match(content)
    if not fm:
        raise ValueError(f"{skill_md}: missing YAML frontmatter (--- ... ---)")
    body = fm.group(1)
    if not re.search(r"(?m)^name\s*:\s*\S+", body):
        raise ValueError(f"{skill_md}: frontmatter missing 'name'")
    if not re.search(r"(?m)^description\s*:\s*\S+", body):
        raise ValueError(f"{skill_md}: frontmatter missing 'description'")


def render_manifest(src: pathlib.Path, max_bytes: int = MAX_CONFIGMAP_BYTES) -> bytes:
    """Render src plugins.json into a Kubernetes ConfigMap-ready JSON payload."""
    src = src.resolve()
    plugins = json.loads(src.read_text(encoding="utf-8"))
    if isinstance(plugins, dict) and isinstance(plugins.get("plugins"), list):
        plugins = plugins["plugins"]
    if not isinstance(plugins, list):
        raise ValueError(f"{src}: top-level JSON must be an array or {{\"plugins\": [...]}}")

    out = []
    for entry in plugins:
        if not isinstance(entry, dict):
            raise ValueError(f"{src}: each plugin entry must be an object")
        item = dict(entry)
        raw_dir = str(item.get("skillDir") or "").strip()
        if raw_dir and not raw_dir.startswith("/"):
            skill_path = (src.parent / raw_dir).resolve()
            skill_md = skill_path / "SKILL.md"
            if skill_md.is_file() and not item.get("skillMarkdown"):
                md_text = skill_md.read_text(encoding="utf-8").strip()
                _validate_skill_frontmatter(skill_md, md_text + "\n")
                if len(md_text.encode("utf-8")) > MAX_SKILL_MARKDOWN_BYTES:
                    raise ValueError(f"{skill_md}: exceeds {MAX_SKILL_MARKDOWN_BYTES} bytes")
                item["skillMarkdown"] = md_text
            skill_files = dict(item.get("skillFiles") or {})
            total = sum(len(v.encode("utf-8")) for v in skill_files.values())
            for sub in ALLOWED_SUBDIRS:
                sub_dir = skill_path / sub
                if not sub_dir.is_dir():
                    continue
                for candidate in sorted(sub_dir.rglob("*")):
                    if not candidate.is_file() or candidate.is_symlink():
                        continue
                    if candidate.suffix.lower() not in ALLOWED_EXTS:
                        continue
                    raw = candidate.read_bytes()
                    if len(raw) > MAX_SKILL_FILE_BYTES:
                        raise ValueError(f"{candidate}: exceeds {MAX_SKILL_FILE_BYTES} bytes")
                    if len(skill_files) >= MAX_SKILL_FILES_COUNT:
                        raise ValueError(f"{skill_path}: exceeds {MAX_SKILL_FILES_COUNT} inlined skillFiles")
                    if total + len(raw) > MAX_TOTAL_SKILL_FILES_BYTES:
                        raise ValueError(f"{skill_path}: total skillFiles exceeds {MAX_TOTAL_SKILL_FILES_BYTES} bytes")
                    rel = candidate.relative_to(skill_path).as_posix()
                    if rel not in skill_files:
                        skill_files[rel] = raw.decode("utf-8")
                        total += len(raw)
            if skill_files:
                item["skillFiles"] = skill_files
            item.pop("skillDir", None)
        out.append(item)

    encoded = (json.dumps(out, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
    if len(encoded) > max_bytes:
        raise ValueError(f"rendered K8s plugins.json too large for single ConfigMap: {len(encoded)} bytes")
    return encoded


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Render Kubernetes ConfigMap-ready plugins.json manifest.")
    parser.add_argument("--src", default="deploy/plugins.json", help="Source plugins.json path")
    parser.add_argument("--out", default="deploy/k8s/plugins.json", help="Destination rendered plugins.json path")
    parser.add_argument("--max-bytes", type=int, default=MAX_CONFIGMAP_BYTES, help="Max rendered output byte size")
    parser.add_argument("--check", action="store_true", help="Exit non-zero if destination differs from rendered output")
    args = parser.parse_args(argv)

    src = pathlib.Path(args.src)
    dst = pathlib.Path(args.out)
    encoded = render_manifest(src, max_bytes=args.max_bytes)

    if args.check:
        existing = dst.read_bytes() if dst.exists() else b""
        if existing != encoded:
            print(f"{dst} is out of date; run render-plugins-manifest.py --src {src} --out {dst}", file=sys.stderr)
            return 1
        print(f"render-plugins-manifest check ok ({len(encoded)} bytes)")
        return 0

    dst.parent.mkdir(parents=True, exist_ok=True)
    dst.write_bytes(encoded)
    print(f"wrote {dst} ({len(encoded)} bytes)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
