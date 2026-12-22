"""验证固定库修复的缓存生命周期与 XLSX 正常编辑契约。"""

import csv
import gc
import hashlib
import importlib.util
from io import StringIO
import json
from pathlib import Path
import shutil
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch
import weakref

import openpyxl
from openpyxl.chart import BarChart, Reference
from openpyxl.pivot.cache import CacheDefinition, CacheField, CacheSource, WorksheetSource
from openpyxl.pivot.fields import Number, Text
from openpyxl.pivot.record import Record, RecordList
from openpyxl.pivot.table import DataField, Location, RowColField, TableDefinition
from openpyxl.reader import workbook as workbook_reader
from openpyxl.styles import PatternFill
from openpyxl.worksheet.datavalidation import DataValidation


patch_path = Path(__file__).resolve().parents[1] / "office-python/patch_openpyxl.py"
if not patch_path.is_file():
    patch_path = Path("/opt/tugantry/office-python/patch_openpyxl.py")
spec = importlib.util.spec_from_file_location("tugantry_openpyxl_patch", patch_path)
patcher = importlib.util.module_from_spec(spec)
spec.loader.exec_module(patcher)


def workbook_fixture(path):
    wb = openpyxl.Workbook()
    ws = wb.active
    ws.title = "Data"
    for row in [("Category", "Amount"), ("alpha", 10), ("beta", 20)]:
        ws.append(row)
    ws["C2"] = "=B2*2"
    ws.merge_cells("D1:E1")
    ws["D1"] = "merged title"
    ws["B2"].fill = PatternFill("solid", fgColor="00FF00")
    validation = DataValidation(type="whole", operator="between", formula1=0, formula2=100)
    ws.add_data_validation(validation)
    validation.add(ws["B2"])
    chart = BarChart()
    chart.add_data(Reference(ws, min_col=2, min_row=1, max_row=3), titles_from_data=True)
    ws.add_chart(chart, "F1")

    def cache(reference):
        result = CacheDefinition(cacheSource=CacheSource(type="worksheet", worksheetSource=WorksheetSource(sheet="Data", ref=reference)),
                                 cacheFields=[CacheField(name="Category"), CacheField(name="Amount")], recordCount=2)
        result.records = RecordList(r=[Record(_fields=[Text(v="alpha"), Number(v=10)]),
                                      Record(_fields=[Text(v="beta"), Number(v=20)])])
        return result

    first, second = cache("A1:B3"), cache("A1:B2")
    for name, definition, cache_id in [("ResultA", first, 1), ("ResultB", first, 1), ("ResultC", second, 2)]:
        table = TableDefinition(name=name, cacheId=cache_id, dataCaption="Values",
                                location=Location(ref="A1:B4", firstHeaderRow=1, firstDataRow=1, firstDataCol=1),
                                rowFields=[RowColField(x=0)], dataFields=[DataField(name="Total", fld=1)])
        table.cache = definition
        wb.create_sheet(name).add_pivot(table)
    wb.save(path)
    wb.close()


def relation_reads(mock):
    counts = {CacheDefinition: 0, RecordList: 0}
    for call in mock.call_args_list:
        cls = call.kwargs.get("cls") or (call.args[3] if len(call.args) > 3 else None)
        if cls in counts:
            counts[cls] += 1
    return counts


class WorkbookCacheTests(unittest.TestCase):
    def setUp(self):
        temporary = TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.source = self.root / "source.xlsx"
        workbook_fixture(self.source)

    def test_normal_load_parses_each_cache_once_and_shares_only_within_workbook(self):
        with patch.object(workbook_reader, "get_rel", wraps=workbook_reader.get_rel) as reads:
            first = openpyxl.load_workbook(self.source)
            self.assertEqual(relation_reads(reads), {CacheDefinition: 2, RecordList: 2})
            second = openpyxl.load_workbook(self.source)
            self.assertEqual(relation_reads(reads), {CacheDefinition: 4, RecordList: 4})
        self.addCleanup(first.close)
        self.addCleanup(second.close)
        a, b, c = [first[name]._pivots[0].cache for name in ("ResultA", "ResultB", "ResultC")]
        self.assertIs(a, b)
        self.assertIsNot(a, c)
        self.assertIsNot(a, second["ResultA"]._pivots[0].cache)
        a.records.r[0]._fields[1].v = 99
        self.assertEqual(second["ResultA"]._pivots[0].cache.records.r[0]._fields[1].v, 10)
        self.assertEqual(c.records.r[0]._fields[1].v, 10)

    def test_basic_edit_save_reopen_keeps_formula_merge_style_chart_and_identical_record_fixture(self):
        # 此夹具的两份记录相同；不同记录的回存行为另在公开参数矩阵中与原库对照。
        original_hash = hashlib.sha256(self.source.read_bytes()).hexdigest()
        wb = openpyxl.load_workbook(self.source)
        self.addCleanup(wb.close)
        self.assertFalse(wb.read_only)
        wb["Data"]["B2"] = 12
        wb["ResultA"]._pivots[0].cache.refreshOnLoad = True
        output = self.root / "edited.xlsx"
        wb.save(output)
        reopened = openpyxl.load_workbook(output)
        self.addCleanup(reopened.close)
        ws = reopened["Data"]
        self.assertEqual(ws["B2"].value, 12)
        self.assertEqual(ws["C2"].value, "=B2*2")
        self.assertEqual(ws["B2"].fill.fgColor.rgb, "0000FF00")
        self.assertEqual(str(ws.merged_cells), "D1:E1")
        self.assertEqual(len(ws._charts), 1)
        self.assertEqual(len(ws.data_validations.dataValidation), 1)
        self.assertEqual(reopened.sheetnames, ["Data", "ResultA", "ResultB", "ResultC"])
        for name in ("ResultA", "ResultB", "ResultC"):
            records = reopened[name]._pivots[0].cache.records
            self.assertEqual(records.count, 2)
            self.assertEqual([(row._fields[0].v, row._fields[1].v) for row in records.r], [("alpha", 10), ("beta", 20)])
        self.assertTrue(reopened["ResultB"]._pivots[0].cache.refreshOnLoad)
        self.assertEqual(hashlib.sha256(self.source.read_bytes()).hexdigest(), original_hash)

    def test_read_only_and_formula_cache_choices_are_unchanged(self):
        with patch.object(workbook_reader, "get_rel", wraps=workbook_reader.get_rel) as reads:
            wb = openpyxl.load_workbook(self.source, read_only=True, data_only=False)
            self.addCleanup(wb.close)
            self.assertTrue(wb.read_only)
            self.assertEqual(wb["Data"]["C2"].value, "=B2*2")
            self.assertEqual(relation_reads(reads), {CacheDefinition: 0, RecordList: 0})
        cached = openpyxl.load_workbook(self.source, data_only=True)
        self.addCleanup(cached.close)
        self.assertIsNone(cached["Data"]["C2"].value)

    def test_parser_reparse_invalidates_only_its_cached_objects(self):
        reader = openpyxl.reader.excel.ExcelReader(self.source)
        self.addCleanup(reader.archive.close)
        reader.read_manifest()
        reader.read_workbook()
        parser = reader.parser
        previous = parser.pivot_caches
        self.assertIs(parser.pivot_caches, previous)
        parser.parse()
        self.assertIsNot(parser.pivot_caches, previous)

    def test_failed_cache_read_does_not_leave_partial_success(self):
        reader = openpyxl.reader.excel.ExcelReader(self.source)
        self.addCleanup(reader.archive.close)
        reader.read_manifest()
        reader.read_workbook()
        parser = reader.parser
        with patch.object(workbook_reader, "get_rel", side_effect=ValueError("invalid cache")):
            with self.assertRaisesRegex(ValueError, "invalid cache"):
                _ = parser.pivot_caches
        self.assertEqual(len(parser.pivot_caches), 2)

    def test_later_cache_failure_retries_all_caches_instead_of_returning_partial_data(self):
        reader = openpyxl.reader.excel.ExcelReader(self.source)
        self.addCleanup(reader.archive.close)
        reader.read_manifest()
        reader.read_workbook()
        original = workbook_reader.get_rel
        definitions = 0

        def fail_second(*args, **kwargs):
            nonlocal definitions
            if kwargs.get("cls") is CacheDefinition:
                definitions += 1
                if definitions == 2:
                    raise ValueError("second cache invalid")
            return original(*args, **kwargs)

        with patch.object(workbook_reader, "get_rel", side_effect=fail_second):
            with self.assertRaisesRegex(ValueError, "second cache invalid"):
                _ = reader.parser.pivot_caches
        with patch.object(workbook_reader, "get_rel", wraps=original) as retry:
            self.assertEqual(len(reader.parser.pivot_caches), 2)
            self.assertEqual(relation_reads(retry), {CacheDefinition: 2, RecordList: 2})

    def test_workbook_and_caches_are_collectable_after_use(self):
        def references():
            wb = openpyxl.load_workbook(self.source)
            cache = wb["ResultA"]._pivots[0].cache
            refs = weakref.ref(wb), weakref.ref(cache), weakref.ref(cache.records)
            wb.close()
            return refs

        refs = references()
        gc.collect()
        self.assertTrue(all(reference() is None for reference in refs))


class PatchInstallationTests(unittest.TestCase):
    def distribution(self):
        temporary = TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        current = Path(openpyxl.__file__).parent.parent
        dist = current / patcher.DIST_INFO
        target = root / patcher.DIST_INFO
        target.mkdir()
        for filename in ("METADATA", "RECORD"):
            shutil.copyfile(dist / filename, target / filename)
        originals = {}
        for path, (before, after) in patcher.SOURCE_HASHES.items():
            content = (current / path).read_bytes()
            if hashlib.sha256(content).hexdigest() == after:
                text = content.decode()
                for original, updated in reversed(patcher.REPLACEMENTS[path]):
                    text = text.replace(updated, original, 1)
                content = text.encode()
            self.assertEqual(hashlib.sha256(content).hexdigest(), before)
            source = root / path
            source.parent.mkdir(parents=True, exist_ok=True)
            source.write_bytes(content)
            originals[path] = content
        record = target / "RECORD"
        rows = list(csv.reader(StringIO(record.read_text())))
        rows = [row for row in rows if row[0] != patcher.MARKER]
        for row in rows:
            if row[0] in originals:
                content = originals[row[0]]
                row[1:] = [patcher.record_hash(content), str(len(content))]
        output = StringIO(newline="")
        csv.writer(output).writerows(rows)
        record.write_text(output.getvalue())
        return root

    def test_installation_is_idempotent_and_record_is_verifiable(self):
        root = self.distribution()
        self.assertEqual(patcher.apply_patch(root), "applied")
        self.assertEqual(patcher.apply_patch(root), "already_applied")
        for path, (_, digest) in patcher.SOURCE_HASHES.items():
            self.assertEqual(hashlib.sha256((root / path).read_bytes()).hexdigest(), digest)
        marker = json.loads((root / patcher.MARKER).read_text())
        self.assertEqual(marker, patcher.PATCH_METADATA)

    def test_unknown_source_and_record_mismatch_fail_without_mutation(self):
        for update_record in (False, True):
            with self.subTest(update_record=update_record):
                root = self.distribution()
                source = root / patcher.SOURCE
                content = source.read_bytes() + b"\n# changed upstream\n"
                source.write_bytes(content)
                record = root / patcher.DIST_INFO / "RECORD"
                if update_record:
                    rows = list(csv.reader(StringIO(record.read_text())))
                    for row in rows:
                        if row[0] == patcher.SOURCE:
                            row[1:] = [patcher.record_hash(content), str(len(content))]
                    output = StringIO(newline="")
                    csv.writer(output).writerows(rows)
                    record.write_text(output.getvalue())
                before = record.read_bytes()
                with self.assertRaises(RuntimeError):
                    patcher.apply_patch(root)
                self.assertEqual(source.read_bytes(), content)
                self.assertEqual(record.read_bytes(), before)
                self.assertFalse((root / patcher.MARKER).exists())

    def test_unrecognized_version_is_rejected(self):
        root = self.distribution()
        metadata_path = root / patcher.DIST_INFO / "METADATA"
        metadata_path.write_text(metadata_path.read_text().replace("Version: 3.1.5", "Version: 3.1.6"))
        with self.assertRaisesRegex(RuntimeError, "unsupported openpyxl version"):
            patcher.apply_patch(root)

    def test_reapply_rejects_incorrect_provenance_even_with_matching_record_hash(self):
        for field in ("sources", "upstreamVersion"):
            with self.subTest(field=field):
                root = self.distribution()
                patcher.apply_patch(root)
                marker = root / patcher.MARKER
                metadata = json.loads(marker.read_text())
                metadata[field] = "incorrect"
                content = (json.dumps(metadata) + "\n").encode()
                marker.write_bytes(content)
                record = root / patcher.DIST_INFO / "RECORD"
                rows = list(csv.reader(StringIO(record.read_text())))
                for row in rows:
                    if row[0] == patcher.MARKER:
                        row[1:] = [patcher.record_hash(content), str(len(content))]
                output = StringIO(newline="")
                csv.writer(output).writerows(rows)
                record.write_text(output.getvalue())
                before = {path: path.read_bytes() for path in (root / patcher.SOURCE, marker, record)}
                with self.assertRaisesRegex(RuntimeError, "incomplete openpyxl patch installation"):
                    patcher.apply_patch(root)
                self.assertEqual({path: path.read_bytes() for path in before}, before)

    def test_each_additional_source_is_verified_before_any_file_is_written(self):
        for path in (patcher.RELATIONSHIP_SOURCE, patcher.RECORD_SOURCE):
            with self.subTest(path=path):
                root = self.distribution()
                source = root / path
                content = source.read_bytes() + b"\n# unexpected upstream change\n"
                source.write_bytes(content)
                record = root / patcher.DIST_INFO / "RECORD"
                rows = list(csv.reader(StringIO(record.read_text())))
                for row in rows:
                    if row[0] == path:
                        row[1:] = [patcher.record_hash(content), str(len(content))]
                output = StringIO(newline="")
                csv.writer(output).writerows(rows)
                record.write_text(output.getvalue())
                files = [root / name for name in patcher.SOURCE_HASHES] + [record]
                before = {file: file.read_bytes() for file in files}
                with self.assertRaisesRegex(RuntimeError, "unsupported openpyxl source"):
                    patcher.apply_patch(root)
                self.assertEqual({file: file.read_bytes() for file in files}, before)
                self.assertFalse((root / patcher.MARKER).exists())

    def test_partial_v1_installation_requires_a_clean_locked_wheel(self):
        root = self.distribution()
        source = root / patcher.SOURCE
        content = patcher.patched_content(patcher.SOURCE, source.read_bytes())
        source.write_bytes(content)
        record = root / patcher.DIST_INFO / "RECORD"
        rows = list(csv.reader(StringIO(record.read_text())))
        for row in rows:
            if row[0] == patcher.SOURCE:
                row[1:] = [patcher.record_hash(content), str(len(content))]
        output = StringIO(newline="")
        csv.writer(output).writerows(rows)
        record.write_text(output.getvalue())
        with self.assertRaisesRegex(RuntimeError, "rebuild from the locked upstream wheel"):
            patcher.apply_patch(root)
        self.assertFalse((root / patcher.MARKER).exists())


if __name__ == "__main__":
    unittest.main()
