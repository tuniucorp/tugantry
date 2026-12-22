#!/usr/bin/env python3
"""Executable invariant linter replacing prose-only rules in AGENTS.md.

Checks security, isolation, retirement, and skill hygiene invariants across the
repository so they are enforced by CI/Makefile instead of relying on prompts.
"""
from __future__ import annotations

import hashlib
import pathlib
import re
import struct
import sys


REPO_ROOT = pathlib.Path(__file__).resolve().parent.parent


def check_deploy_pod_security(root: pathlib.Path) -> list[str]:
    errors: list[str] = []
    forbidden_patterns = [
        (re.compile(r"\bprivileged\s*:\s*true\b"), "privileged: true"),
        (re.compile(r"\ballowPrivilegeEscalation\s*:\s*true\b"), "allowPrivilegeEscalation: true"),
        (re.compile(r"docker\.sock"), "docker.sock mount"),
        (re.compile(r"\bhostPath\s*:"), "hostPath volume"),
        (re.compile(r"\bSYS_ADMIN\b"), "SYS_ADMIN capability"),
        (re.compile(r"\bUnconfined\b"), "Unconfined seccomp profile"),
        (re.compile(r"\bhostUsers\s*:\s*false\b"), "hostUsers: false"),
        (re.compile(r"\bruntimeClassName\s*:"), "runtimeClassName"),
    ]
    yaml_files = (
        sorted((root / "deploy").rglob("*.yaml"))
        + sorted((root / "examples").rglob("*.yaml"))
        + sorted((root / "examples").rglob("docker-compose*.yml"))
        + sorted(root.glob("docker-compose*.yml"))
    )
    for path in yaml_files:
        rel = path.relative_to(root).as_posix()
        text = path.read_text(encoding="utf-8", errors="ignore")
        for pat, desc in forbidden_patterns:
            if pat.search(text):
                errors.append(f"{rel}: forbidden Pod/container setting ({desc})")
        # Every Kubernetes workload manifest with containers must explicitly drop privilege escalation
        # (match top-level column-0 `kind:` so Kustomize `patches.target.kind` isn't misclassified).
        if (rel.startswith(("deploy/k8s/", "deploy/vat/")) or re.match(r"^examples/[^/]+/deploy/k8s/", rel)) and re.search(
            r"^kind:\s*(Deployment|StatefulSet|DaemonSet|Job|Pod)\b", text, re.M
        ):
            if not re.search(r"\ballowPrivilegeEscalation\s*:\s*false\b", text):
                errors.append(f"{rel}: workload manifest must explicitly set allowPrivilegeEscalation: false")
    return errors


def check_rbac_secret_least_privilege(root: pathlib.Path) -> list[str]:
    errors: list[str] = []
    for rel_rbac in ("deploy/k8s/rbac.yaml", "deploy/vat/rbac.yaml"):
        rbac_path = root / rel_rbac
        if not rbac_path.exists():
            continue
        text = rbac_path.read_text(encoding="utf-8")
        # Split YAML documents and inspect runtime coordinator Role.
        for doc in re.split(r"(?m)^---\s*$", text):
            if not re.search(r"(?m)^kind:\s*Role\s*$", doc):
                continue
            if not re.search(r"(?m)^\s+name:\s*tugantry-runtime-coordinator\s*$", doc):
                continue
            # Inspect each rule block under rules:
            for rule in re.split(r"(?m)^  - apiGroups:", doc)[1:]:
                if re.search(r'resources:\s*\[[^\]]*"secrets"', rule):
                    for bad_verb in ("list", "watch"):
                        if re.search(rf'verbs:\s*\[[^\]]*"{bad_verb}"', rule):
                            errors.append(
                                f"{rel_rbac}: runtime-coordinator Role must not grant '{bad_verb}' on secrets"
                            )
    return errors


def check_runtime_dockerfiles(root: pathlib.Path) -> list[str]:
    errors: list[str] = []
    for name in ("runtime/Dockerfile", "runtime/Dockerfile.local"):
        path = root / name
        if not path.exists():
            continue
        text = path.read_text(encoding="utf-8")
        if re.search(r"\bchromium\b", text, re.I):
            errors.append(f"{name}: employee Runtime image must not install Chromium")
        if re.search(r"npm\s+install[^\n]*@latest\b", text):
            errors.append(f"{name}: Runtime image must not run unpinned npm install @latest")
        if (root / "runtime/skills/github-clone").exists() or re.search(r"\bgithub-clone\b", text):
            errors.append(f"{name}: github-clone skill must not exist or be referenced in Runtime images")
        # Ensure Go toolchain is only copied into runtime-codex, never runtime-pi.
        pi_stage = re.search(r"(?s)FROM\s+runtime-common\s+AS\s+runtime-pi\b.*?(?=\nFROM\s+)", text)
        if pi_stage and ("/usr/local/go" in pi_stage.group(0) or "go-toolchain" in pi_stage.group(0)):
            errors.append(f"{name}: runtime-pi stage must not include the Go compiler toolchain")
    return errors


def check_retired_models_and_engines(root: pathlib.Path) -> list[str]:
    errors: list[str] = []
    catalog_json = root / "backend/internal/modelcatalog/catalog.json"
    if catalog_json.exists() and "deepseek-v4-flash-vision-exp" in catalog_json.read_text(encoding="utf-8"):
        errors.append("backend/internal/modelcatalog/catalog.json: retired model deepseek-v4-flash-vision-exp must not be re-added")

    page_tsx = root / "frontend/app/page.tsx"
    if page_tsx.exists():
        text = page_tsx.read_text(encoding="utf-8")
        m = re.search(r"type\s+RuntimeEngine\s*=\s*([^;]+);", text)
        if not m or m.group(1).strip() != '"pi" | "codex"':
            errors.append(
                f"frontend/app/page.tsx: RuntimeEngine must remain strictly '\"pi\" | \"codex\"' (got {m.group(1).strip() if m else 'missing'})"
            )
    return errors


def check_skill_hygiene(root: pathlib.Path) -> list[str]:
    errors: list[str] = []
    authored_roots = [
        root / "runtime/skills",
        root / "runtime/automation-skills",
        *sorted((root / "examples").glob("*/skills")),
    ]
    private_key_re = re.compile(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----")
    frontmatter_re = re.compile(r"\A---\n(.*?)\n---\n", re.S)

    for base in authored_roots:
        if not base.exists():
            continue
        for skill_md in sorted(base.rglob("SKILL.md")):
            rel = skill_md.relative_to(root).as_posix()
            text = skill_md.read_text(encoding="utf-8")
            fm = frontmatter_re.match(text)
            if not fm:
                errors.append(f"{rel}: missing YAML frontmatter (--- ... ---)")
            else:
                body = fm.group(1)
                if not re.search(r"(?m)^name:\s*\S+", body):
                    errors.append(f"{rel}: frontmatter missing 'name'")
                if not re.search(r"(?m)^description:\s*\S+", body):
                    errors.append(f"{rel}: frontmatter missing 'description'")
            if private_key_re.search(text):
                errors.append(f"{rel}: contains private key material")
            if re.search(r"npm\s+install[^\n]*@latest\b", text):
                errors.append(f"{rel}: must not instruct unpinned 'npm install @latest'")
            if re.search(r"force_merge\s*=\s*true", text, re.I):
                errors.append(f"{rel}: must not instruct force_merge=true")
    return errors


def check_open_source_hygiene(root: pathlib.Path) -> list[str]:
    errors: list[str] = []
    fonts_dir = root / "browser/fonts"
    if fonts_dir.exists():
        for p in sorted(fonts_dir.rglob("*")):
            if p.is_file() and p.suffix.lower() in {".ttf", ".otf"}:
                errors.append(f"{p.relative_to(root).as_posix()}: proprietary font binaries are forbidden")
    if (root / "browser/fonts.sha256").exists():
        errors.append("browser/fonts.sha256: proprietary font manifest must remain removed")

    internal_re = re.compile(
        r"(?:harbor|npm|pypi|maven|apisix|mihomo)\.infra\.tuniu\.org|bbt2\.tuniu\.org|(?:niupilot|tugantry)\.(?:vat|app)\.tuniu\.org"
    )
    candidates = (
        list(root.glob("Dockerfile*"))
        + list(root.glob("*/Dockerfile*"))
        + list(root.glob("workers/*/Dockerfile*"))
        + list(root.glob("docker-compose*.yml"))
        + ([root / ".env.example"] if (root / ".env.example").exists() else [])
        + (sorted((root / "deploy").rglob("*.yaml")) if (root / "deploy").exists() else [])
        + (sorted((root / "examples").rglob("Dockerfile*")) if (root / "examples").exists() else [])
        + (sorted((root / "examples").rglob("*.yaml")) if (root / "examples").exists() else [])
        + (sorted((root / "examples").rglob("*.yml")) if (root / "examples").exists() else [])
        + (sorted((root / "examples").rglob(".env.example")) if (root / "examples").exists() else [])
    )
    for path in candidates:
        if not path.is_file():
            continue
        text = path.read_text(encoding="utf-8", errors="ignore")
        m = internal_re.search(text)
        if m:
            errors.append(f"{path.relative_to(root).as_posix()}: forbidden internal host reference {m.group(0)!r}")
    return errors


_PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"
_PNG_METADATA_CHUNKS = {b"eXIf", b"tEXt", b"zTXt", b"iTXt", b"tIME"}


def check_png_metadata_hygiene(root: pathlib.Path) -> list[str]:
    errors: list[str] = []
    for base_name in ("frontend", "deploy", "docs", "examples"):
        base = root / base_name
        if not base.exists():
            continue
        for path in sorted(base.rglob("*.png")):
            if not path.is_file() or any(part in {"node_modules", ".next", "dist", ".git", "target"} for part in path.parts):
                continue
            data = path.read_bytes()
            if not data.startswith(_PNG_SIGNATURE):
                continue
            pos = len(_PNG_SIGNATURE)
            found: list[str] = []
            while pos + 12 <= len(data):
                length = struct.unpack(">I", data[pos : pos + 4])[0]
                ctype = data[pos + 4 : pos + 8]
                chunk_end = pos + 12 + length
                if chunk_end > len(data):
                    found.append("truncated")
                    break
                if ctype in _PNG_METADATA_CHUNKS:
                    found.append(ctype.decode("ascii", errors="replace"))
                pos = chunk_end
            if found:
                errors.append(
                    f"{path.relative_to(root).as_posix()}: PNG contains ancillary metadata chunks {sorted(set(found))}"
                )
    return errors


def run_all(root: pathlib.Path = REPO_ROOT) -> list[str]:
    errors: list[str] = []
    errors.extend(check_deploy_pod_security(root))
    errors.extend(check_rbac_secret_least_privilege(root))
    errors.extend(check_runtime_dockerfiles(root))
    errors.extend(check_retired_models_and_engines(root))
    errors.extend(check_skill_hygiene(root))
    errors.extend(check_open_source_hygiene(root))
    errors.extend(check_png_metadata_hygiene(root))
    return errors


def main() -> int:
    errors = run_all(REPO_ROOT)
    if errors:
        for err in errors:
            print(f"agent-invariant FAIL: {err}", file=sys.stderr)
        return 1
    print("agent-invariants ok: deploy pod security, RBAC secret scope, runtime Dockerfiles, model/engine retirement, and SKILL.md hygiene verified")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
