import importlib.util
from pathlib import Path
import tempfile
import unittest

MODULE_PATH = Path(__file__).resolve().parent / "verify-oss-bundle.py"
SPEC = importlib.util.spec_from_file_location("verify_oss_bundle", MODULE_PATH)
assert SPEC and SPEC.loader
MOD = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(MOD)


class VerifyOSSBundleTest(unittest.TestCase):
    def test_accepts_clean_static_and_server_assets(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            static = root / "frontend" / ".next" / "static"
            server_app = root / "frontend" / ".next" / "server" / "app"
            static.mkdir(parents=True)
            server_app.mkdir(parents=True)
            (static / "main.js").write_text('console.log("TuGantry");\n', encoding="utf-8")
            (server_app / "index.html").write_text("<html><title>TuGantry</title></html>", encoding="utf-8")
            self.assertEqual(MOD.scan_bundle_dir(static, server_app_dir=server_app, root=root), [])

    def test_rejects_secret_patterns(self):
        with tempfile.TemporaryDirectory() as tmp:
            static = Path(tmp) / "static"
            static.mkdir()
            (static / "leak.js").write_text(
                'const k = "-----BEGIN OPENSSH PRIVATE KEY-----";\n',
                encoding="utf-8",
            )
            errors = MOD.scan_bundle_dir(static)
            self.assertEqual(len(errors), 1)
            self.assertIn("private_key", errors[0])

    def test_rejects_missing_or_empty_bundle_dir(self):
        with tempfile.TemporaryDirectory() as tmp:
            missing = Path(tmp) / "missing"
            self.assertEqual(len(MOD.scan_bundle_dir(missing)), 1)
            empty = Path(tmp) / "empty"
            empty.mkdir()
            self.assertEqual(len(MOD.scan_bundle_dir(empty)), 1)


if __name__ == "__main__":
    unittest.main()
