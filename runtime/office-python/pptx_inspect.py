"""Bounded, offline PPTX admission and PNG validation for the render command."""
import json
import re
from pathlib import Path, PurePosixPath
import stat
import sys
from urllib.parse import urlsplit
import xml.etree.ElementTree as ET
import zipfile

MAX_INPUT = 32 * 1024 * 1024
MAX_EXPANDED = 128 * 1024 * 1024
MAX_XML = 4 * 1024 * 1024
MAX_ENTRIES = 10000
OFFICE_REL = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
PRESENTATION = "http://schemas.openxmlformats.org/presentationml/2006/main"
PPTX_TYPE = "application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"


class InvalidPresentation(ValueError):
    pass


def xml(archive, name):
    info = archive.getinfo(name)
    if info.file_size > MAX_XML:
        raise InvalidPresentation()
    data = archive.read(info)
    if b"\x00" in data or b"<!DOCTYPE" in data.upper() or b"<!ENTITY" in data.upper():
        raise InvalidPresentation()
    return ET.fromstring(data)


def inspect_pptx(path):
    if not 0 < path.stat().st_size <= MAX_INPUT:
        raise InvalidPresentation()
    with zipfile.ZipFile(path) as archive:
        infos = archive.infolist()
        if len(infos) > MAX_ENTRIES or sum(i.file_size for i in infos) > MAX_EXPANDED:
            raise InvalidPresentation()
        names = set()
        for info in infos:
            name = info.filename
            if (name in names or name.startswith("/") or "\\" in name
                    or ".." in PurePosixPath(name).parts or info.flag_bits & 1
                    or stat.S_ISLNK(info.external_attr >> 16)):
                raise InvalidPresentation()
            names.add(name)
            lower = name.lower()
            if "vbaproject" in lower or lower.startswith("ppt/activex/"):
                raise InvalidPresentation()
        content_types = xml(archive, "[Content_Types].xml")
        main_type = None
        for item in content_types:
            content = item.get("ContentType", "")
            if any(s in content.lower() for s in ("macroenabled", "vbaproject", "activex", "oleobject")):
                raise InvalidPresentation()
            if item.get("PartName") == "/ppt/presentation.xml":
                main_type = content
        if main_type != PPTX_TYPE:
            raise InvalidPresentation()
        for name in names:
            lower = name.lower()
            if not lower.endswith((".xml", ".rels", ".svg", ".vml")):
                continue
            # Validate XML outside the presentation tree too (notes, charts,
            # custom XML and legacy drawings), without retaining all trees.
            root = xml(archive, name)
            if lower.endswith(".rels"):
                for item in root:
                    kind = item.get("Type", "")
                    if kind.endswith(("/oleObject", "/control", "/attachedTemplate")):
                        raise InvalidPresentation()
                    if item.get("TargetMode", "").lower() == "external":
                        # Ordinary web links can remain inert links in the PDF.
                        if not (kind.endswith("/hyperlink") and urlsplit(item.get("Target", "")).scheme.lower() in ("http", "https", "mailto")):
                            raise InvalidPresentation()
            elif lower.endswith(".svg"):
                for element in root.iter():
                    for key, value in element.attrib.items():
                        if key.rsplit("}", 1)[-1] == "href" and not value.startswith("#"):
                            raise InvalidPresentation()
                for element in root.iter():
                    css = (element.text or "") + " " + " ".join(element.attrib.values())
                    if any(not target.startswith("#") for target in re.findall(r"url\(\s*['\"]?([^'\")\s]+)", css, re.I)):
                        raise InvalidPresentation()
        relationships = {}
        for item in xml(archive, "ppt/_rels/presentation.xml.rels"):
            identifier = item.get("Id")
            if identifier in relationships:
                raise InvalidPresentation()
            relationships[identifier] = item
        count = 0
        used = set()
        for slide_id in xml(archive, "ppt/presentation.xml").findall(f"{{{PRESENTATION}}}sldIdLst/{{{PRESENTATION}}}sldId"):
            identifier = slide_id.get(f"{{{OFFICE_REL}}}id")
            relation = relationships[identifier]
            if identifier in used or not relation.get("Type", "").endswith("/slide"):
                raise InvalidPresentation()
            used.add(identifier)
            target = relation.get("Target", "")
            # OOXML package-absolute targets start with /; relative targets are
            # rooted at ppt/, not the archive root or the process cwd.
            if target.startswith("/"):
                member = target[1:]
            else:
                member = str(PurePosixPath("ppt") / target)
            if ".." in PurePosixPath(member).parts or member not in names:
                raise InvalidPresentation()
            slide = xml(archive, member)
            if slide.tag != f"{{{PRESENTATION}}}sld":
                raise InvalidPresentation()
            if slide.get("show", "true").lower() not in ("0", "false"):
                count += 1
        if count == 0:
            raise InvalidPresentation()
        return {"pages": count}


def verify_pngs(expected):
    from PIL import Image
    paths = sorted(Path(".").glob("page-*.png"))
    if len(paths) != expected:
        raise InvalidPresentation()
    for path in paths:
        if path.is_symlink() or not 0 < path.stat().st_size <= MAX_INPUT:
            raise InvalidPresentation()
        with Image.open(path) as image:
            if image.format != "PNG" or max(image.size) > 1600 or min(image.size) < 1:
                raise InvalidPresentation()
            image.verify()
    return {"pages": expected}


if __name__ == "__main__":
    try:
        if sys.argv[1:] == ["inspect"]:
            result = inspect_pptx(Path("source.pptx"))
        elif len(sys.argv) == 3 and sys.argv[1] == "verify-pngs":
            result = verify_pngs(int(sys.argv[2]))
        else:
            raise InvalidPresentation()
        print(json.dumps(result))
    except PermissionError:
        print('{"code":"office_render_sandbox_unavailable"}', file=sys.stderr)
        sys.exit(125)
    except (ValueError, KeyError, OSError, ET.ParseError, zipfile.BadZipFile, RuntimeError):
        print('{"code":"office_render_invalid_input"}', file=sys.stderr)
        sys.exit(2)
