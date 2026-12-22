"""Exercise real OOXML admission without requiring a local Office installation."""
import importlib.util
import io
from pathlib import Path
import tempfile
import unittest
import warnings
import zipfile

script = Path(__file__).resolve().parents[1] / "office-python/pptx_inspect.py"
if not script.exists():
    script = Path("/opt/tugantry/office-python/pptx_inspect.py")
spec = importlib.util.spec_from_file_location("pptx_inspect", script)
inspect = importlib.util.module_from_spec(spec)
spec.loader.exec_module(inspect)


def presentation(extra=None, hidden=False):
    p = inspect.PRESENTATION
    r = inspect.OFFICE_REL
    files = {
        "[Content_Types].xml": f'<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Override PartName="/ppt/presentation.xml" ContentType="{inspect.PPTX_TYPE}"/></Types>',
        "ppt/presentation.xml": f'<p:presentation xmlns:p="{p}" xmlns:r="{r}"><p:sldIdLst><p:sldId id="256" r:id="r1"/><p:sldId id="257" r:id="r2"/></p:sldIdLst></p:presentation>',
        "ppt/_rels/presentation.xml.rels": f'<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="{r}/slide" Target="slides/slide1.xml"/><Relationship Id="r2" Type="{r}/slide" Target="/ppt/slides/slide2.xml"/></Relationships>',
        "ppt/slides/slide1.xml": f'<p:sld xmlns:p="{p}"/>',
        "ppt/slides/slide2.xml": f'<p:sld xmlns:p="{p}" show="{0 if hidden else 1}"/>',
    }
    files.update(extra or {})
    output = io.BytesIO()
    with zipfile.ZipFile(output, "w", zipfile.ZIP_DEFLATED) as archive:
        for name, data in files.items():
            archive.writestr(name, data)
    return output.getvalue()


class PptxAdmissionTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.path = Path(self.temporary.name) / "source.pptx"

    def check(self, data):
        self.path.write_bytes(data)
        return inspect.inspect_pptx(self.path)

    def test_visible_slides_and_package_absolute_targets(self):
        self.assertEqual(self.check(presentation()), {"pages": 2})
        self.assertEqual(self.check(presentation(hidden=True)), {"pages": 1})

    def test_empty_or_non_pptx_archive_is_rejected(self):
        for data in (b"", b"not a pptx", presentation({"[Content_Types].xml": '<Types/>'})):
            with self.subTest(data=data[:16]), self.assertRaises((ValueError, zipfile.BadZipFile)):
                self.check(data)

    def test_macros_ole_and_path_escape_are_rejected(self):
        r = inspect.OFFICE_REL
        extra_rel = f'<Relationships><Relationship Id="x" Type="{r}/oleObject" Target="../embeddings/object.bin"/></Relationships>'
        for extra in ({"ppt/vbaProject.bin": b"fake macro"}, {"../outside": b"escape"}, {"ppt/activeX/control.xml": "<x/>"}, {"ppt/slides/_rels/slide1.xml.rels": extra_rel}):
            with self.subTest(names=list(extra)), self.assertRaises(ValueError):
                self.check(presentation(extra))

    def test_external_resource_refused_but_passive_link_kept(self):
        r = inspect.OFFICE_REL
        name = "ppt/slides/_rels/slide1.xml.rels"
        for kind, target, allowed in (("image", "https://example.invalid/private.png", False), ("hyperlink", "file:///var/run/secrets/key", False), ("hyperlink", "https://example.invalid/", True)):
            relation = f'<Relationships><Relationship Id="x" Type="{r}/{kind}" Target="{target}" TargetMode="External"/></Relationships>'
            if allowed:
                self.assertEqual(self.check(presentation({name: relation})), {"pages": 2})
            else:
                with self.assertRaises(ValueError):
                    self.check(presentation({name: relation}))

    def test_entity_definition_rejected_in_utf8_and_utf16(self):
        payload = '<?xml version="1.0"?><!DOCTYPE x [<!ENTITY a "expanded">]><x>&a;</x>'
        for name in ("ppt/_rels/presentation.xml.rels", "ppt/notesSlides/notesSlide1.xml", "customXml/item1.xml", "ppt/drawings/drawing1.vml"):
            for encoding in ("utf-8", "utf-16", "utf-16-le"):
                with self.subTest(name=name, encoding=encoding), self.assertRaises(ValueError):
                    self.check(presentation({name: payload.encode(encoding)}))

    def test_expansion_and_xml_limits_checked_before_parse(self):
        with self.assertRaises(ValueError):
            self.check(presentation({"ppt/_rels/large.rels": " " * (inspect.MAX_XML + 1)}))
        old = inspect.MAX_EXPANDED
        try:
            inspect.MAX_EXPANDED = 50
            with self.assertRaises(ValueError):
                self.check(presentation())
        finally:
            inspect.MAX_EXPANDED = old

    def test_duplicate_and_symlink_entries_rejected(self):
        duplicate = io.BytesIO(presentation())
        with zipfile.ZipFile(duplicate, "a") as archive, warnings.catch_warnings():
            warnings.simplefilter("ignore", UserWarning)
            archive.writestr("ppt/slides/slide1.xml", "<x/>")
        with self.assertRaises(ValueError):
            self.check(duplicate.getvalue())
        data = io.BytesIO(presentation())
        with zipfile.ZipFile(data, "a") as archive:
            link = zipfile.ZipInfo("ppt/link")
            link.create_system = 3
            link.external_attr = 0o120777 << 16
            archive.writestr(link, "../../outside")
        with self.assertRaises(ValueError):
            self.check(data.getvalue())

    def test_external_svg_refused_local_gradient_allowed(self):
        for svg, allowed in (('<svg><image href="https://example.invalid/a.png"/></svg>', False), ('<svg><rect fill="url(#gradient)"/></svg>', True), ('<svg><style>rect {fill:url(https://example.invalid/a)}</style></svg>', False)):
            if allowed:
                self.assertEqual(self.check(presentation({"ppt/media/a.svg": svg})), {"pages": 2})
            else:
                with self.assertRaises(ValueError):
                    self.check(presentation({"ppt/media/a.svg": svg}))


if __name__ == "__main__":
    unittest.main()
