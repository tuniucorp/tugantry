import importlib.util
from pathlib import Path
import tempfile
import unittest


MODULE_PATH = Path(__file__).parents[1] / "markitdown" / "markitdown-wrapper.py"
MODULE_AVAILABLE = MODULE_PATH.is_file()
if MODULE_AVAILABLE:
    SPEC = importlib.util.spec_from_file_location("tugantry_markitdown_wrapper", MODULE_PATH)
    WRAPPER = importlib.util.module_from_spec(SPEC)
    SPEC.loader.exec_module(WRAPPER)
else:
    WRAPPER = None


@unittest.skipUnless(
    MODULE_AVAILABLE,
    "MarkItDown implementation belongs to the dedicated worker image",
)
class WorkspacePathTest(unittest.TestCase):
    def test_accepts_regular_file_inside_workspace(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "report.pdf"
            source.write_bytes(b"pdf")
            self.assertEqual(WRAPPER.workspace_file(str(source), root=root), source.resolve())

    def test_rejects_input_outside_workspace(self):
        with tempfile.TemporaryDirectory() as directory, tempfile.NamedTemporaryFile() as source:
            with self.assertRaisesRegex(WRAPPER.UsageError, "inside"):
                WRAPPER.workspace_file(source.name, root=Path(directory))

    def test_rejects_symlink_escaping_workspace(self):
        with tempfile.TemporaryDirectory() as directory, tempfile.NamedTemporaryFile() as source:
            root = Path(directory)
            link = root / "outside.pdf"
            link.symlink_to(source.name)
            with self.assertRaisesRegex(WRAPPER.UsageError, "inside"):
                WRAPPER.workspace_file(str(link), root=root)

    def test_rejects_oversized_input(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "oversized.pdf"
            with source.open("wb") as handle:
                handle.truncate(WRAPPER.MAX_INPUT_BYTES + 1)
            with self.assertRaisesRegex(WRAPPER.UsageError, "100 MiB"):
                WRAPPER.workspace_file(str(source), root=root)

    def test_rejects_output_outside_workspace(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            with self.assertRaisesRegex(WRAPPER.UsageError, "inside"):
                WRAPPER.workspace_output("/tmp/report.md", root=root)

    def test_rejects_output_symlink_escaping_workspace(self):
        with tempfile.TemporaryDirectory() as directory, tempfile.NamedTemporaryFile() as output:
            root = Path(directory)
            link = root / "report.md"
            link.symlink_to(output.name)
            with self.assertRaisesRegex(WRAPPER.UsageError, "inside"):
                WRAPPER.workspace_output(str(link), root=root)


if __name__ == "__main__":
    unittest.main()
