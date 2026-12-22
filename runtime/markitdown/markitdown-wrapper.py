#!/opt/tugantry/runtime/markitdown/.venv/bin/python
"""Workspace-scoped MarkItDown CLI for the TuGantry Pi Runtime."""

from __future__ import annotations

import argparse
import os
from pathlib import Path
import sys
import tempfile


VERSION = "0.1.6"
WORKSPACE_ROOT = Path(os.environ.get("TUGANTRY_MARKITDOWN_ROOT", "/workspace"))
MAX_INPUT_BYTES = 100 * 1024 * 1024


class UsageError(ValueError):
    """An input rejected by the TuGantry wrapper policy."""


def workspace_file(raw_path: str, *, root: Path = WORKSPACE_ROOT) -> Path:
    root = root.resolve(strict=True)
    candidate = Path(raw_path)
    if not candidate.is_absolute():
        candidate = Path.cwd() / candidate
    candidate = candidate.resolve(strict=True)
    if not candidate.is_relative_to(root):
        raise UsageError(f"input must be inside {root}")
    if not candidate.is_file():
        raise UsageError("input must be a regular file")
    if candidate.stat().st_size > MAX_INPUT_BYTES:
        raise UsageError("input exceeds the 100 MiB conversion limit")
    return candidate


def workspace_output(raw_path: str, *, root: Path = WORKSPACE_ROOT) -> Path:
    root = root.resolve(strict=True)
    candidate = Path(raw_path)
    if not candidate.is_absolute():
        candidate = Path.cwd() / candidate
    candidate = candidate.resolve(strict=False)
    if not candidate.is_relative_to(root):
        raise UsageError(f"output must be inside {root}")
    if not candidate.parent.is_dir():
        raise UsageError("output parent directory does not exist")
    if candidate.exists() and not candidate.is_file():
        raise UsageError("output must be a regular file")
    return candidate


def convert(input_path: Path) -> str:
    from markitdown import MarkItDown

    result = MarkItDown(enable_plugins=False).convert_local(str(input_path))
    markdown = getattr(result, "markdown", None)
    if markdown is None:
        markdown = result.text_content
    return markdown


def atomic_write(output_path: Path, content: str) -> None:
    fd, temporary = tempfile.mkstemp(prefix=f".{output_path.name}.", dir=output_path.parent)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            handle.write(content)
        os.replace(temporary, output_path)
    except BaseException:
        try:
            os.unlink(temporary)
        except FileNotFoundError:
            pass
        raise


def parser() -> argparse.ArgumentParser:
    result = argparse.ArgumentParser(
        prog="markitdown",
        description="Convert a local workspace file to Markdown.",
    )
    result.add_argument("input", nargs="?", help="input file under /workspace")
    result.add_argument("-o", "--output", help="optional output file under /workspace")
    result.add_argument("--version", action="version", version=f"markitdown {VERSION}")
    return result


def main(argv: list[str] | None = None) -> int:
    args = parser().parse_args(argv)
    if not args.input:
        parser().error("the following arguments are required: input")
    try:
        input_path = workspace_file(args.input)
        output_path = workspace_output(args.output) if args.output else None
        if output_path == input_path:
            raise UsageError("input and output must be different files")
        markdown = convert(input_path)
        if output_path is None:
            sys.stdout.write(markdown)
        else:
            atomic_write(output_path, markdown)
    except UsageError as exc:
        print(f"markitdown: {exc}", file=sys.stderr)
        return 2
    except Exception as exc:
        print(f"markitdown: conversion failed: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
