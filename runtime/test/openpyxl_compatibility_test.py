"""采集修复前后的公开参数、编辑与错误快照，保留上游既有缺陷。"""

import argparse
from datetime import datetime
import hashlib
import importlib.util
from io import BytesIO
import itertools
import json
from pathlib import Path
import sys
from tempfile import TemporaryDirectory
import unittest
from xml.etree import ElementTree as ET
from zipfile import ZipFile, ZIP_DEFLATED

import openpyxl
from openpyxl.cell.rich_text import CellRichText, TextBlock
from openpyxl.cell.text import InlineFont
from openpyxl.chart import BarChart, Reference
from openpyxl.comments import Comment
from openpyxl.packaging.relationship import Relationship
from openpyxl.workbook.defined_name import DefinedName
from openpyxl.workbook.external_link.external import ExternalBook, ExternalLink, ExternalSheetNames


spec = importlib.util.spec_from_file_location("pivot_fixture", Path(__file__).with_name("openpyxl_pivot_cache_test.py"))
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)
MAIN = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"


def rewrite_archive(source, target, changes):
    with ZipFile(source) as original, ZipFile(target, "w", ZIP_DEFLATED) as output:
        for name in original.namelist():
            content = changes.pop(name, original.read(name))
            if content is not None:
                output.writestr(name, content)
        for name, content in changes.items():
            output.writestr(name, content)


def sources(directory):
    initial, enhanced, basic, macro = [directory / name for name in ("initial.xlsx", "enhanced.xlsx", "basic.xlsx", "macro.xlsm")]
    fixture.workbook_fixture(initial)
    wb = openpyxl.load_workbook(initial)
    try:
        ws = wb["Data"]
        ws["D2"] = .125
        ws["D2"].number_format = "0.00%"
        ws["E2"] = CellRichText([TextBlock(InlineFont(b=True), "hello"), " world"])
        ws["F2"] = datetime(2026, 10, 15, 12, 30)
        ws["G2"] = "link"
        ws["G2"].hyperlink = "https://example.invalid/fixture"
        ws["H2"] = "comment"
        ws["H2"].comment = Comment("fixture", "test")
        wb.defined_names.add(DefinedName("DataRegion", attr_text="'Data'!$A$1:$B$3"))
        external = ExternalLink(externalBook=ExternalBook(sheetNames=ExternalSheetNames(sheetName=["ExternalData"])))
        external.file_link = Relationship(Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/externalLinkPath",
                                          Target="https://example.invalid/source.xlsx", TargetMode="External")
        wb._external_links.append(external)
        chart = BarChart()
        chart.add_data(Reference(ws, min_col=2, min_row=1, max_row=3), titles_from_data=True)
        wb.create_chartsheet("Chart").add_chart(chart)
        wb.save(enhanced)
    finally:
        wb.close()
    with ZipFile(enhanced) as archive:
        sheet = ET.fromstring(archive.read("xl/worksheets/sheet1.xml"))
        records = ET.fromstring(archive.read("xl/pivotCache/pivotCacheRecords2.xml"))
        cache_relationships = ET.fromstring(archive.read("xl/pivotCache/_rels/pivotCacheDefinition2.xml.rels"))
    cell = sheet.find(f".//{{{MAIN}}}c[@r='C2']")
    cell.find(f"{{{MAIN}}}v").text = "42"
    # 独立构造有效关系及不同记录，避免两份相同缓存掩盖回存串用。
    cache_relationships[0].set("Target", "/xl/pivotCache/pivotCacheRecords2.xml")
    for index, record in enumerate(records.findall(f"{{{MAIN}}}r")):
        record.find(f"{{{MAIN}}}n").set("v", str((index + 1) * 101))
    rewrite_archive(enhanced, basic, {"xl/worksheets/sheet1.xml": ET.tostring(sheet),
                                     "xl/pivotCache/pivotCacheRecords2.xml": ET.tostring(records),
                                     "xl/pivotCache/_rels/pivotCacheDefinition2.xml.rels": ET.tostring(cache_relationships)})
    with ZipFile(basic) as archive:
        types = ET.fromstring(archive.read("[Content_Types].xml"))
        for node in types:
            if node.get("PartName") == "/xl/workbook.xml":
                node.set("ContentType", "application/vnd.ms-excel.sheet.macroEnabled.main+xml")
        ET.SubElement(types, "{http://schemas.openxmlformats.org/package/2006/content-types}Override",
                      PartName="/xl/vbaProject.bin", ContentType="application/vnd.ms-office.vbaProject")
        rels = ET.fromstring(archive.read("xl/_rels/workbook.xml.rels"))
        ET.SubElement(rels, "{http://schemas.openxmlformats.org/package/2006/relationships}Relationship",
                      Id="rIdMacroFixture", Type="http://schemas.microsoft.com/office/2006/relationships/vbaProject", Target="vbaProject.bin")
    rewrite_archive(basic, macro, {"[Content_Types].xml": ET.tostring(types), "xl/_rels/workbook.xml.rels": ET.tostring(rels),
                                   "xl/vbaProject.bin": b"inert fixture bytes; never executable"})
    return basic, macro


def value_snapshot(value):
    if isinstance(value, CellRichText):
        return ["rich", [[str(part), ET.tostring(part.font.to_tree()).decode() if isinstance(part, TextBlock) else None] for part in value]]
    if isinstance(value, datetime):
        return ["datetime", value.isoformat()]
    return [type(value).__name__, value]


def snapshot(wb):
    result = {"sheets": wb.sheetnames, "readOnly": wb.read_only, "dataOnly": wb.data_only,
              "definedNames": sorted((name, item.attr_text) for name, item in wb.defined_names.items()),
              "externalLinks": [ET.tostring(link.to_tree()).decode() for link in wb._external_links], "worksheets": []}
    result["macro"] = hashlib.sha256(wb.vba_archive.read("xl/vbaProject.bin")).hexdigest() if wb.vba_archive else None
    for ws in wb.worksheets:
        cells = []
        for row_index, row in enumerate(ws.iter_rows(), 1):
            for column_index, cell in enumerate(row, 1):
                if cell.value is not None:
                    cells.append([row_index, column_index, value_snapshot(cell.value), cell.data_type, cell.number_format])
        pivots = []
        for pivot in getattr(ws, "_pivots", []):
            records = pivot.cache.records
            pivots.append([pivot.cacheId, pivot.cache.cacheSource.worksheetSource.ref,
                           [[(field.tagname, str(getattr(field, "v", None))) for field in record._fields] for record in records.r]])
        result["worksheets"].append({"name": ws.title, "cells": cells, "merged": str(getattr(ws, "merged_cells", "")),
                                      "charts": len(getattr(ws, "_charts", [])), "pivots": pivots})
    result["chartSheets"] = [len(sheet._charts) for sheet in wb.chartsheets]
    return result


def compatibility_report(directory):
    basic, macro = sources(directory)
    cases = {}
    options = [(f"basic-{ro}-{data}-{memory}", basic, memory, {"read_only": ro, "data_only": data})
               for ro, data, memory in itertools.product((False, True), repeat=3)]
    options += [(f"links-{ro}", basic, False, {"read_only": ro, "keep_links": False}) for ro in (False, True)]
    options += [(f"rich-{ro}-{data}", basic, False, {"read_only": ro, "data_only": data, "rich_text": True})
                for ro, data in itertools.product((False, True), repeat=2)]
    options += [(f"macro-{ro}-{keep}", macro, False, {"read_only": ro, "keep_vba": keep})
                for ro, keep in itertools.product((False, True), repeat=2)]
    for name, source, memory, kwargs in options:
        wb = openpyxl.load_workbook(BytesIO(source.read_bytes()) if memory else source, **kwargs)
        try:
            report = {"before": snapshot(wb)}
            if not wb.read_only:
                wb["Data"]["B2"] = 12
                output = directory / (name + (".xlsm" if wb.vba_archive else ".xlsx"))
                wb.save(output)
                reopened = openpyxl.load_workbook(output, **kwargs)
                try:
                    report["after"] = snapshot(reopened)
                finally:
                    reopened.close()
            cases[name] = report
        finally:
            wb.close()
    wb = openpyxl.Workbook(write_only=True)
    wb.create_sheet("Written").append(["0012", datetime(2026, 10, 15), "=1+2"])
    written = directory / "write-only.xlsx"
    wb.save(written)
    wb.close()
    reopened = openpyxl.load_workbook(written)
    try:
        cases["write-only"] = snapshot(reopened)
    finally:
        reopened.close()

    with ZipFile(basic) as archive:
        pivot = ET.fromstring(archive.read("xl/pivotTables/pivotTable1.xml"))
    pivot.set("cacheId", "999")
    wrong = directory / "wrong-cache.xlsx"
    rewrite_archive(basic, wrong, {"xl/pivotTables/pivotTable1.xml": ET.tostring(pivot)})
    missing = directory / "missing-records.xlsx"
    rewrite_archive(basic, missing, {"xl/pivotCache/pivotCacheRecords2.xml": None})
    legacy, invalid = directory / "legacy.xls", directory / "invalid.xlsx"
    legacy.write_bytes(basic.read_bytes())
    invalid.write_bytes(b"not a zip file")
    for name, path in [("wrong-cache", wrong), ("missing-records", missing), ("legacy", legacy), ("invalid", invalid)]:
        try:
            wb = openpyxl.load_workbook(path)
        except Exception as error:
            cases[name] = {"error": type(error).__name__, "message": str(error).replace(str(directory), "<fixture>")}
        else:
            wb.close()
            raise AssertionError(f"invalid fixture unexpectedly accepted: {name}")
    return cases


class PublicCompatibilityTests(unittest.TestCase):
    def test_public_argument_matrix_and_writeback(self):
        with TemporaryDirectory() as temporary:
            cases = compatibility_report(Path(temporary))
        self.assertEqual(len(cases), 23)
        for name, report in cases.items():
            if "before" not in report:
                continue
            with self.subTest(case=name):
                before = report["before"]
                self.assertEqual(before["sheets"], ["Data", "ResultA", "ResultB", "ResultC", "Chart"])
                self.assertEqual(before["chartSheets"], [1])
                if not before["readOnly"]:
                    self.assertEqual(before["worksheets"][3]["pivots"][0][2][0][1][1], "101.0")
                formula = next(cell for cell in before["worksheets"][0]["cells"] if cell[:2] == [2, 3])
                self.assertEqual(formula[2][1], 42 if before["dataOnly"] else "=B2*2")
                self.assertEqual(len(before["externalLinks"]), 0 if name.startswith("links-") else 1)
                if "after" in report:
                    # 不把上游不同缓存回存串用写成正确断言；完整快照另与未修改库对照。
                    amount = next(cell for cell in report["after"]["worksheets"][0]["cells"] if cell[:2] == [2, 2])
                    self.assertEqual(amount[2][1], 12)
        self.assertEqual(cases["wrong-cache"]["error"], "KeyError")
        self.assertEqual(cases["missing-records"]["error"], "KeyError")
        self.assertEqual(cases["legacy"]["error"], "InvalidFileException")
        self.assertEqual(cases["invalid"]["error"], "BadZipFile")


if __name__ == "__main__":
    if "--report" in sys.argv:
        parser = argparse.ArgumentParser(description=__doc__)
        parser.add_argument("--report", type=Path, required=True)
        args = parser.parse_args()
        with TemporaryDirectory() as temporary:
            result = compatibility_report(Path(temporary))
        args.report.write_text(json.dumps(result, ensure_ascii=False, sort_keys=True, indent=2) + "\n", encoding="utf-8")
    else:
        unittest.main()
