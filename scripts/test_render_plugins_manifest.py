#!/usr/bin/env python3
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location(
    "render_plugins_manifest",
    Path(__file__).with_name("render-plugins-manifest.py"),
)
renderer = importlib.util.module_from_spec(spec)
spec.loader.exec_module(renderer)


class RenderPluginsManifestTest(unittest.TestCase):
    def test_inlines_relative_skill_dir_and_preserves_container_path(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            skill_dir = root / "skills" / "demo-skill"
            refs_dir = skill_dir / "references"
            refs_dir.mkdir(parents=True)
            (skill_dir / "SKILL.md").write_text(
                "---\nname: demo-skill\ndescription: Demo skill\n---\n\n# Demo\n",
                encoding="utf-8",
            )
            (refs_dir / "guide.md").write_text("# Guide\n", encoding="utf-8")

            deploy_dir = root / "deploy"
            deploy_dir.mkdir()
            src = deploy_dir / "plugins.json"
            src.write_text(
                json.dumps(
                    [
                        {
                            "id": "demo-skill",
                            "kind": "skill",
                            "name": "Demo Skill",
                            "cli": "demo-skill",
                            "description": "Demo instruction bundle",
                            "skillDir": "../skills/demo-skill",
                        },
                        {
                            "id": "heavy-skill",
                            "name": "Heavy Skill",
                            "cli": "heavy",
                            "description": "Overlay image backed skill",
                            "workerUrl": "http://heavy-worker:8890",
                            "workerTokenEnv": "HEAVY_TOKEN",
                            "skillDir": "/opt/acme/skills/heavy-skill",
                        },
                    ]
                ),
                encoding="utf-8",
            )
            out = deploy_dir / "k8s" / "plugins.json"
            self.assertEqual(renderer.main(["--src", str(src), "--out", str(out)]), 0)
            rendered = json.loads(out.read_text(encoding="utf-8"))
            self.assertNotIn("skillDir", rendered[0])
            self.assertIn("name: demo-skill", rendered[0]["skillMarkdown"])
            self.assertEqual(rendered[0]["skillFiles"]["references/guide.md"], "# Guide\n")
            self.assertEqual(rendered[1]["skillDir"], "/opt/acme/skills/heavy-skill")
            self.assertEqual(renderer.main(["--src", str(src), "--out", str(out), "--check"]), 0)

    def test_rejects_missing_frontmatter(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            skill_dir = root / "skills" / "bad"
            skill_dir.mkdir(parents=True)
            (skill_dir / "SKILL.md").write_text("# No Frontmatter\n", encoding="utf-8")
            src = root / "plugins.json"
            src.write_text(
                json.dumps([{"id": "bad", "kind": "skill", "name": "Bad", "cli": "bad", "description": "Bad", "skillDir": "./skills/bad"}]),
                encoding="utf-8",
            )
            with self.assertRaises(ValueError):
                renderer.render_manifest(src)


if __name__ == "__main__":
    unittest.main()
