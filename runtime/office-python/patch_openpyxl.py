"""在构建期修复固定 openpyxl 3.1.5 的透视缓存加载内存。"""

import argparse
import base64
import csv
import hashlib
from importlib import metadata
from io import StringIO
import json
from pathlib import Path


VERSION = "3.1.5"
PATCH_ID = "tugantry-pivot-record-stream-v2"
SOURCE = "openpyxl/reader/workbook.py"
ORIGINAL_SHA256 = "e30d0b455eea34d1870e761dd7dcd48169c93845fcb478e6def964c70965cefe"
PATCHED_SHA256 = "3ab1ad7e8a4d31f32c5a00e10597714d2ebee426f4adcd4bed39c91633541365"
RELATIONSHIP_SOURCE = "openpyxl/packaging/relationship.py"
RECORD_SOURCE = "openpyxl/pivot/record.py"
SOURCE_HASHES = {
    SOURCE: (ORIGINAL_SHA256, PATCHED_SHA256),
    RELATIONSHIP_SOURCE: ("8cb86f16f0d56414536535e8911aebb0488b23d0a6165ba5846cc0fce60a3344",
                          "2d886ce8c1aef4ecdad6939f12b71af0a2f1b3472a396add8af42e6a2b74fa39"),
    RECORD_SOURCE: ("738e5fb7562c3c05519de31587f5af510d6766df51250fe3a2c46ea252b1dea1",
                    "4acc3a3160ff4147e9cacb8901a86ce1591ea9002ea96940af0667f61b59ab38"),
}
DIST_INFO = f"openpyxl-{VERSION}.dist-info"
MARKER = f"{DIST_INFO}/tugantry-pivot-cache-patch.json"
PATCH_METADATA = {"patch": PATCH_ID, "upstreamVersion": VERSION,
                  "sources": {path: {"originalSHA256": before, "patchedSHA256": after}
                              for path, (before, after) in SOURCE_HASHES.items()}}

DEFERRED_FIELDS = '''class _DeferredRecordFields(MultiSequence):

    def __get__(self, instance, owner):
        if instance is None:
            return self
        state = instance.__dict__
        raw = state.get("_fields_xml")
        if raw is not None:
            parsed = Record.from_tree(fromstring(raw))
            state.setdefault(self.name, parsed._fields)
            state.pop("_fields_xml", None)
        return state[self.name]

    def __set__(self, instance, value):
        super().__set__(instance, value)
        instance.__dict__.pop("_fields_xml", None)


'''

RECORD_TO_TREE = '''

    def to_tree(self, tagname=None, idx=None, namespace=None):
        raw = self.__dict__.get("_fields_xml")
        if raw is not None:
            parsed = type(self).from_tree(fromstring(raw))
            return parsed.to_tree(tagname, idx, namespace)
        return super().to_tree(tagname, idx, namespace)
'''

RECORD_FROM_XML = '''    @classmethod
    def from_xml(cls, source):
        from openpyxl import LXML
        from openpyxl.xml.functions import iterparse, localname
        options = {}
        if LXML:
            from lxml.etree import iterparse
            options = {"resolve_entities": False, "no_network": True}
        parser = iterparse(source, events=("start", "end"), **options)
        root = None
        depth = 0
        records = []
        defer = True
        for event, node in parser:
            if event == "start":
                if root is None:
                    root = node
                    defer = not LXML or not root.getroottree().docinfo.doctype
                depth += 1
                continue
            if depth == 2 and localname(node) == "r":
                # 先沿用原转换器完整校验；保留原 XML，避免浮点数再次序列化损失精度。
                record = Record.from_tree(node)
                if defer:
                    node.tail = None
                    record.__dict__["_fields_xml"] = tostring(node)
                    del record.__dict__["_fields"]
                records.append(record)
                root.remove(node)
                node.clear()
            depth -= 1
        result = cls.from_tree(root)
        result.r = records
        return result


'''

REPLACEMENTS = {
    SOURCE: (
        ("        self.sheets = []\n", "        self.sheets = []\n        self._pivot_caches = None\n"),
        ("    def parse(self):\n", "    def parse(self):\n        self._pivot_caches = None\n"),
        ('        Get PivotCache objects\n        """\n        d = {}\n',
         '        Get PivotCache objects\n        """\n        if self._pivot_caches is not None:\n            return self._pivot_caches\n        d = {}\n'),
        ("            d[c.cacheId] = cache\n        return d\n",
         "            d[c.cacheId] = cache\n        self._pivot_caches = d\n        return d\n"),
    ),
    RELATIONSHIP_SOURCE: (
        ("    src = archive.read(path)\n    tree = fromstring(src)\n    obj = cls.from_tree(tree)\n",
         "    from openpyxl.pivot.record import RecordList\n"
         "    if cls is RecordList:\n"
         "        with archive.open(path) as source:\n"
         "            obj = cls.from_xml(source)\n"
         "    else:\n"
         "        src = archive.read(path)\n"
         "        tree = fromstring(src)\n"
         "        obj = cls.from_tree(tree)\n"),
    ),
    RECORD_SOURCE: (
        ("from openpyxl.xml.functions import tostring\n", "from openpyxl.xml.functions import tostring, fromstring\n"),
        ("class Record(Serialisable):", DEFERRED_FIELDS + "class Record(Serialisable):"),
        ("    _fields = MultiSequence()\n", "    _fields = _DeferredRecordFields()\n"),
        ("\n\nclass RecordList(Serialisable):", RECORD_TO_TREE + "\n\nclass RecordList(Serialisable):"),
        ("    def to_tree(self):\n", RECORD_FROM_XML + "    def to_tree(self):\n"),
    ),
}


def patched_content(path, content):
    updated = content.decode("utf-8")
    for before, after in REPLACEMENTS[path]:
        if updated.count(before) != 1:
            raise RuntimeError(f"unexpected openpyxl patch context: {path}")
        updated = updated.replace(before, after, 1)
    return updated.encode("utf-8")


def record_hash(content):
    digest = hashlib.sha256(content).digest()
    return "sha256=" + base64.urlsafe_b64encode(digest).rstrip(b"=").decode("ascii")


def apply_patch(site_packages=None):
    distribution = (metadata.PathDistribution(Path(site_packages) / DIST_INFO)
                    if site_packages is not None else metadata.distribution("openpyxl"))
    if distribution.version != VERSION:
        raise RuntimeError(f"unsupported openpyxl version: {distribution.version}")
    record_path = Path(distribution.locate_file(f"{DIST_INFO}/RECORD"))
    marker_path = Path(distribution.locate_file(MARKER))
    rows = list(csv.reader(StringIO(record_path.read_text(encoding="utf-8"))))
    contents = {path: Path(distribution.locate_file(path)).read_bytes() for path in SOURCE_HASHES}
    source_rows = {}
    for path, content in contents.items():
        matching = [row for row in rows if row[0] == path]
        if len(matching) != 1 or matching[0][1:] != [record_hash(content), str(len(content))]:
            raise RuntimeError(f"openpyxl source does not match its installed RECORD: {path}")
        source_rows[path] = matching[0]
    hashes = {path: hashlib.sha256(content).hexdigest() for path, content in contents.items()}
    if all(hashes[path] == after for path, (_, after) in SOURCE_HASHES.items()):
        marker = json.loads(marker_path.read_text(encoding="utf-8"))
        marker_rows = [row for row in rows if row[0] == MARKER]
        if (marker != PATCH_METADATA
                or marker_rows != [[MARKER, record_hash(marker_path.read_bytes()), str(marker_path.stat().st_size)]]):
            raise RuntimeError("incomplete openpyxl patch installation")
        return "already_applied"
    if not all(hashes[path] == before for path, (before, _) in SOURCE_HASHES.items()):
        raise RuntimeError("unsupported openpyxl source; rebuild from the locked upstream wheel")
    if marker_path.exists() or any(row[0] == MARKER for row in rows):
        raise RuntimeError("unexpected openpyxl patch marker on original sources")

    updated = {path: patched_content(path, content) for path, content in contents.items()}
    for path, content in updated.items():
        if hashlib.sha256(content).hexdigest() != SOURCE_HASHES[path][1]:
            raise RuntimeError(f"unexpected openpyxl patch output: {path}")
        source_rows[path][1:] = [record_hash(content), str(len(content))]
    marker = (json.dumps(PATCH_METADATA, indent=2) + "\n").encode("utf-8")
    rows = [row for row in rows if row[0] != MARKER]
    rows.append([MARKER, record_hash(marker), str(len(marker))])
    output = StringIO(newline="")
    csv.writer(output, lineterminator="\n").writerows(rows)

    # 构建失败不会产出镜像；不在 Pod 启动后修改依赖或使用 import hook。
    for path, content in updated.items():
        Path(distribution.locate_file(path)).write_bytes(content)
    marker_path.write_bytes(marker)
    record_path.write_text(output.getvalue(), encoding="utf-8")
    return "applied"


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--site-packages", type=Path)
    args = parser.parse_args()
    print(f"{PATCH_ID}: {apply_patch(args.site_packages)}")
