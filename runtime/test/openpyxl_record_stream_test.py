"""验证透视记录流式读取、延迟字段展开及原有编辑/序列化语义。"""

from copy import copy, deepcopy
from concurrent.futures import ThreadPoolExecutor
from io import BytesIO
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from threading import Barrier, Event
from unittest.mock import patch
from zipfile import ZipFile

from openpyxl import LXML
from openpyxl.packaging.relationship import Relationship, RelationshipList, get_rel
from openpyxl.pivot.fields import Number, Text
from openpyxl.pivot.record import Record, RecordList
from openpyxl.pivot import record as record_module
from openpyxl.xml.functions import fromstring, tostring


NAMESPACE = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
PART = "xl/pivotCache/pivotCacheRecords1.xml"


def document(rows, attributes="", extra=""):
    return (f'<pivotCacheRecords xmlns="{NAMESPACE}" {attributes}>'
            f'{rows}{extra}</pivotCacheRecords>').encode()


def serialized(obj):
    return tostring(obj.to_tree())


class RecordStreamTests(unittest.TestCase):
    def test_all_field_types_precise_numbers_and_nested_metadata_match_eager_parser(self):
        xml = document(
            '<r><m/><n v="1.2345678901234567" u="1" c="caption"><x v="2"/></n>'
            '<x v="7"/><s v="中文 &amp; text" b="1"/><b v="1"/>'
            '<e v="#N/A"/><d v="2026-10-16T10:11:12.123"/></r>',
            'count="999"')
        expected = RecordList.from_tree(fromstring(xml))
        actual = RecordList.from_xml(BytesIO(xml))
        self.assertEqual(actual.count, 1)
        self.assertIn("_fields_xml", actual.r[0].__dict__)
        self.assertEqual(serialized(actual), serialized(expected))
        self.assertIn("_fields_xml", actual.r[0].__dict__)
        self.assertEqual(actual.r[0]._fields, expected.r[0]._fields)
        self.assertIs(type(actual.r[0]), Record)
        self.assertIs(type(actual.r[0]._fields), list)
        self.assertEqual(actual.r[0]._fields[1].v, 1.2345678901234567)
        self.assertNotIn("_fields_xml", actual.r[0].__dict__)

    def test_namespaces_comments_unknown_children_and_row_tail_keep_original_meaning(self):
        xml = document('<r xmlns:e="urn:fixture" e:ignored="value">'
                       '<!-- comment --><s v="a"/><unknown><r><n v="9"/></r></unknown>'
                       '</r>ignored mixed tail<r><n v="2"/></r>',
                       'xmlns:e="urn:fixture" e:ignored="root"',
                       '<unknown><r><n v="3"/></r></unknown>')
        expected = RecordList.from_tree(fromstring(xml))
        actual = RecordList.from_xml(BytesIO(xml))
        self.assertEqual(actual.count, 2)
        self.assertEqual(serialized(actual), serialized(expected))
        self.assertEqual(actual.r[0]._fields, expected.r[0]._fields)

    def test_root_extension_list_and_empty_records_are_retained(self):
        xml = document('<r/>', extra='<extLst><ext uri="urn:fixture"/></extLst>')
        expected = RecordList.from_tree(fromstring(xml))
        actual = RecordList.from_xml(BytesIO(xml))
        self.assertEqual(actual.extLst, expected.extLst)
        self.assertEqual(actual.r[0]._fields, [])
        self.assertEqual(serialized(actual), serialized(expected))
        self.assertEqual(RecordList.from_xml(BytesIO(document(''))).r, [])

    def test_edits_and_multi_sequence_assignment_are_independent_between_rows(self):
        result = RecordList.from_xml(BytesIO(document('<r><n v="1"/></r><r><n v="1"/></r>')))
        first, second = result.r
        first._fields[0].v = 99
        first.n = Number(v=4)
        self.assertEqual([field.v for field in first._fields], [99, 4])
        self.assertEqual([field.v for field in second._fields], [1])
        second._fields = [Text(v="replacement")]
        self.assertEqual(second._fields[0].v, "replacement")
        third = RecordList.from_xml(BytesIO(document('<r><n v="7"/></r>'))).r[0]
        third._fields = [Number(v=8)]
        self.assertEqual(third._fields[0].v, 8)
        result.r.append(third)
        del result.r[0]
        self.assertEqual(result.count, 2)
        self.assertEqual(RecordList.from_tree(fromstring(serialized(result))).r, result.r)

    def test_invalid_assignment_leaves_the_existing_deferred_record_intact(self):
        record = RecordList.from_xml(BytesIO(document('<r><n v="7"/></r>'))).r[0]
        with self.assertRaisesRegex(ValueError, "Value must be a sequence"):
            record._fields = 42
        self.assertIn("_fields_xml", record.__dict__)
        self.assertEqual(record._fields[0].v, 7)

    def test_concurrent_first_reads_return_the_same_mutable_fields(self):
        record = RecordList.from_xml(BytesIO(document('<r><n v="7"/></r>'))).r[0]
        barrier = Barrier(2)

        def concurrent_parse(raw):
            barrier.wait(timeout=5)
            return fromstring(raw)

        with patch.object(record_module, "fromstring", side_effect=concurrent_parse):
            with ThreadPoolExecutor(max_workers=2) as pool:
                first = pool.submit(lambda: record._fields)
                second = pool.submit(lambda: record._fields)
                self.assertIs(first.result(timeout=10), second.result(timeout=10))
        self.assertEqual(record._fields[0].v, 7)

    def test_assignment_during_first_read_is_not_overwritten_by_delayed_materialization(self):
        record = RecordList.from_xml(BytesIO(document('<r><n v="7"/></r>'))).r[0]
        entered, resume = Event(), Event()

        def delayed_parse(raw):
            entered.set()
            if not resume.wait(timeout=5):
                raise AssertionError("test did not resume parsing")
            return fromstring(raw)

        with patch.object(record_module, "fromstring", side_effect=delayed_parse):
            with ThreadPoolExecutor(max_workers=1) as pool:
                pending = pool.submit(lambda: record._fields)
                self.assertTrue(entered.wait(timeout=5))
                try:
                    record._fields = [Number(v=42)]
                finally:
                    resume.set()
                self.assertEqual(pending.result(timeout=10)[0].v, 42)

    def test_copy_equality_hash_and_custom_serialization_remain_compatible(self):
        expected = RecordList.from_tree(fromstring(document('<r><n v="1"/></r>'))).r[0]
        for operation in (copy, deepcopy):
            record = RecordList.from_xml(BytesIO(document('<r><n v="1"/></r>'))).r[0]
            duplicate = operation(record)
            self.assertEqual(duplicate, expected)
            self.assertEqual(hash(duplicate), hash(expected))
            duplicate._fields[0].v = 8
            self.assertEqual(record._fields[0].v, 1)
        record = RecordList.from_xml(BytesIO(document('<r><n v="1"/></r>'))).r[0]
        self.assertEqual(tostring(record.to_tree("custom", 7, "urn:fixture")),
                         tostring(expected.to_tree("custom", 7, "urn:fixture")))

    def test_invalid_fields_and_root_attributes_still_fail_during_loading(self):
        for xml in (document('<r><n v="not-a-number"/></r>'),
                    document('<r><x v="not-an-index"/></r>'),
                    document('<r/>', 'unsupported="value"'),
                    b'<pivotCacheRecords><r><n v="1"/></r>'):
            with self.subTest(xml=xml):
                try:
                    RecordList.from_tree(fromstring(xml))
                except Exception as expected:
                    with self.assertRaises(type(expected)):
                        RecordList.from_xml(BytesIO(xml))
                else:
                    self.fail("invalid fixture unexpectedly accepted by the eager parser")

    def test_dtd_entities_keep_eager_semantics_without_unsafe_row_reparse(self):
        xml = (b'<!DOCTYPE pivotCacheRecords [<!ENTITY fixture "expanded">]>'
               + document('<r><s v="&fixture;"/></r>'))
        expected = RecordList.from_tree(fromstring(xml))
        actual = RecordList.from_xml(BytesIO(xml))
        if LXML:
            self.assertNotIn("_fields_xml", actual.r[0].__dict__)
        self.assertEqual(actual.r[0]._fields, expected.r[0]._fields)
        self.assertEqual(serialized(actual), serialized(expected))

    def test_external_entities_are_not_resolved(self):
        with TemporaryDirectory() as directory:
            secret = Path(directory) / "fixture.txt"
            secret.write_text("must-not-be-resolved")
            xml = (f'<!DOCTYPE pivotCacheRecords [<!ENTITY fixture SYSTEM "{secret.as_uri()}">]>'
                   .encode() + document('<r><s v="safe">&fixture;</s></r>'))
            try:
                expected = RecordList.from_tree(fromstring(xml))
            except Exception as error:
                with self.assertRaises(type(error)):
                    RecordList.from_xml(BytesIO(xml))
            else:
                actual = RecordList.from_xml(BytesIO(xml))
                self.assertEqual(actual.r[0]._fields, expected.r[0]._fields)
                self.assertEqual(actual.r[0]._fields[0].v, "safe")
                self.assertNotIn(b"must-not-be-resolved", serialized(actual))

    def test_streaming_uses_bounded_reads_and_leaves_the_callers_stream_open(self):
        class BoundedStream(BytesIO):
            def read(self, size=-1):
                if size < 0 or size > 65536:
                    raise AssertionError("unbounded XML read")
                return super().read(size)

        source = BoundedStream(document('<r><n v="1"/></r>' * 5000))
        result = RecordList.from_xml(source)
        self.assertFalse(source.closed)
        self.assertEqual(result.count, 5000)
        self.assertTrue(all("_fields_xml" in record.__dict__ for record in result.r))


class RelationshipStreamTests(unittest.TestCase):
    def archive(self, content):
        target = BytesIO()
        with ZipFile(target, "w") as archive:
            archive.writestr(PART, content)
        archive = ZipFile(target)
        self.addCleanup(archive.close)
        return archive

    def test_only_record_list_uses_the_streaming_path_and_dependencies_are_preserved(self):
        archive = self.archive(document('<r><n v="1"/></r>'))
        relations = RelationshipList([Relationship(Id="rId1", Type=RecordList.rel_type, Target=PART)])
        original = archive.read

        def reject_whole_record_read(path, *args, **kwargs):
            if path == PART:
                raise AssertionError("record member read in full")
            return original(path, *args, **kwargs)

        with patch.object(archive, "read", side_effect=reject_whole_record_read):
            result = get_rel(archive, relations, "rId1", RecordList)
        self.assertEqual(result.deps, [])
        self.assertEqual(result.r[0]._fields[0].v, 1)
        with patch.object(archive, "read", wraps=original) as reads:
            result = get_rel(archive, relations, "rId1", type("OtherRecordList", (RecordList,), {}))
        self.assertEqual(result.count, 1)
        self.assertIn(PART, [call.args[0] for call in reads.call_args_list])

    def test_corrupt_record_member_is_closed_before_error_propagates(self):
        archive = self.archive(b'<pivotCacheRecords><r>')
        relations = RelationshipList([Relationship(Id="rId1", Type=RecordList.rel_type, Target=PART)])
        streams = []
        original = archive.open

        def track(*args, **kwargs):
            result = original(*args, **kwargs)
            streams.append(result)
            return result

        with patch.object(archive, "open", side_effect=track):
            with self.assertRaises(Exception):
                get_rel(archive, relations, "rId1", RecordList)
        self.assertTrue(streams)
        self.assertTrue(all(stream.closed for stream in streams))


if __name__ == "__main__":
    unittest.main()
