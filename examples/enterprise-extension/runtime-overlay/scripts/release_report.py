#!/usr/bin/env python3
"""Example helper baked into the optional enterprise Runtime overlay image."""
import json
import sys


def main() -> int:
    service = sys.argv[1] if len(sys.argv) > 1 else "sample-service"
    print(json.dumps({"service": service, "readiness": "ok", "source": "runtime-overlay"}, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
