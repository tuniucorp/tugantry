#!/usr/bin/env python3
import importlib.util
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location(
    "lint_agent_invariants",
    Path(__file__).with_name("lint-agent-invariants.py"),
)
linter = importlib.util.module_from_spec(spec)
spec.loader.exec_module(linter)


class LintAgentInvariantsTest(unittest.TestCase):
    def test_current_repository_passes_all_invariants(self):
        self.assertEqual(linter.run_all(linter.REPO_ROOT), [])

    def test_rejects_privileged_and_missing_escalation_drop(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            p = root / "deploy/vat/bad.yaml"
            p.parent.mkdir(parents=True)
            p.write_text("kind: Deployment\nspec:\n  containers:\n    - securityContext:\n        privileged: true\n", encoding="utf-8")
            errs = linter.check_deploy_pod_security(root)
            self.assertTrue(any("privileged: true" in e for e in errs))
            self.assertTrue(any("allowPrivilegeEscalation: false" in e for e in errs))

    def test_rejects_secret_watch_on_runtime_coordinator(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            p = root / "deploy/vat/rbac.yaml"
            p.parent.mkdir(parents=True)
            p.write_text(
                'kind: Role\nmetadata:\n  name: tugantry-runtime-coordinator\nrules:\n'
                '  - apiGroups: [""]\n    resources: ["secrets"]\n    verbs: ["get", "watch"]\n',
                encoding="utf-8",
            )
            errs = linter.check_rbac_secret_least_privilege(root)
            self.assertTrue(any("watch" in e for e in errs))

    def test_rejects_retired_engine_and_bad_skill_frontmatter(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            page = root / "frontend/app/page.tsx"
            page.parent.mkdir(parents=True)
            page.write_text('type RuntimeEngine = "pi" | "codex" | "open-design";\n', encoding="utf-8")
            self.assertTrue(linter.check_retired_models_and_engines(root))

            skill = root / "runtime/skills/demo/SKILL.md"
            skill.parent.mkdir(parents=True)
            skill.write_text("# missing frontmatter\nnpm install foo@latest\n", encoding="utf-8")
            errs = linter.check_skill_hygiene(root)
            self.assertTrue(any("frontmatter" in e for e in errs))
            self.assertTrue(any("@latest" in e for e in errs))

    def test_rejects_proprietary_fonts_and_internal_registries(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            font = root / "browser/fonts/sample.ttf"
            font.parent.mkdir(parents=True)
            font.write_bytes(b"font")
            df = root / "backend/Dockerfile"
            df.parent.mkdir(parents=True)
            df.write_text("FROM harbor.infra.tuniu.org/app/base:latest\n", encoding="utf-8")
            errs = linter.check_open_source_hygiene(root)
            self.assertTrue(any("proprietary font" in e for e in errs))
            self.assertTrue(any("harbor.infra.tuniu.org" in e for e in errs))

    def test_validates_examples_workloads_and_skills(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            dep = root / "examples/demo/deploy/k8s/workers.yaml"
            dep.parent.mkdir(parents=True)
            dep.write_text("kind: Deployment\nspec:\n  template:\n    spec:\n      containers: []\n", encoding="utf-8")
            kustom = root / "examples/demo/deploy/k8s/kustomization.yaml"
            kustom.write_text("kind: Kustomization\npatches:\n  - target:\n      kind: Deployment\n      name: demo\n", encoding="utf-8")
            errs = linter.check_deploy_pod_security(root)
            self.assertTrue(any("workers.yaml" in e and "allowPrivilegeEscalation: false" in e for e in errs))
            self.assertFalse(any("kustomization.yaml" in e for e in errs))

            skill = root / "examples/demo/skills/bad-skill/SKILL.md"
            skill.parent.mkdir(parents=True)
            skill.write_text("# missing frontmatter\n", encoding="utf-8")
            skill_errs = linter.check_skill_hygiene(root)
            self.assertTrue(any("frontmatter" in e for e in skill_errs))

    def test_rejects_png_exif_metadata_until_stripped(self):
        import struct
        import zlib
        strip_mod_spec = importlib.util.spec_from_file_location(
            "strip_png_metadata",
            Path(__file__).with_name("strip-png-metadata.py"),
        )
        stripper = importlib.util.module_from_spec(strip_mod_spec)
        strip_mod_spec.loader.exec_module(stripper)

        def chunk(ctype: bytes, payload: bytes) -> bytes:
            crc = zlib.crc32(ctype + payload) & 0xFFFFFFFF
            return struct.pack(">I", len(payload)) + ctype + payload + struct.pack(">I", crc)

        tiny_png = (
            b"\x89PNG\r\n\x1a\n"
            + chunk(b"IHDR", struct.pack(">IIBBBBB", 1, 1, 8, 2, 0, 0, 0))
            + chunk(b"eXIf", b"Exif\x00\x00secret")
            + chunk(b"IDAT", zlib.compress(b"\x00\xff\x00\x00"))
            + chunk(b"IEND", b"")
        )
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            img = root / "frontend/public/logo.png"
            img.parent.mkdir(parents=True)
            img.write_bytes(tiny_png)
            errs = linter.check_png_metadata_hygiene(root)
            self.assertEqual(len(errs), 1)
            self.assertIn("eXIf", errs[0])
            cleaned, removed = stripper.strip_png_bytes(tiny_png)
            self.assertEqual(removed, ["eXIf"])
            img.write_bytes(cleaned)
            self.assertEqual(linter.check_png_metadata_hygiene(root), [])


if __name__ == "__main__":
    unittest.main()
