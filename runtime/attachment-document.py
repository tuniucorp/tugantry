#!/usr/bin/env python3
"""严格校验上传的表格；读取时保留文本、前导零与稀疏单元格。"""
import argparse
import json
from html.parser import HTMLParser
from pathlib import Path
from xml.parsers import expat

NS = 'urn:schemas-microsoft-com:office:spreadsheet'
class UnsupportedLayout(ValueError):
    pass

class ReaderLimit(ValueError):
    pass

class ReadBudget:
    def __init__(self):
        self.bytes = self.cells = self.rows = 0
    def add(self, text='', cells=0, rows=0):
        self.bytes += len(text.encode('utf-8'))
        self.cells += cells
        self.rows += rows
        if self.bytes > 16 * 1024 * 1024 or self.cells > 200000 or self.rows > 100000:
            raise ReaderLimit()

class Tables(HTMLParser):
    def __init__(self, collect=False):
        super().__init__(convert_charrefs=True)
        self.table = self.row = self.cell = self.ignore = 0
        self.found = False
        self.collect = collect
        self.table_count = 0
        self.budget = ReadBudget()
        self.rows, self.values, self.text = [], [], []
    def handle_starttag(self, tag, attrs):
        if tag in ('script', 'style'): self.ignore += 1
        if tag == 'table':
            self.table_count += 1
            if self.collect and self.table_count > 1: raise UnsupportedLayout()
            self.table += 1
        if tag == 'tr' and self.table:
            if self.row: self.handle_endtag('tr')
            self.row = 1; self.values = []
        if tag in ('td', 'th') and self.row:
            if self.collect and any(key in ('rowspan', 'colspan') and value != '1' for key, value in attrs):
                raise UnsupportedLayout()
            if self.cell: self.handle_endtag('td')
            if self.collect: self.budget.add(cells=1)
            self.cell = 1; self.text = []; self.found = True
        if tag == 'br' and self.cell and self.collect: self.text.append('\n')
    def handle_endtag(self, tag):
        if tag in ('script', 'style'): self.ignore = max(0, self.ignore - 1)
        if tag in ('td', 'th') and self.cell:
            if self.collect: self.values.append(''.join(self.text))
            self.cell = 0
        if tag in ('tr', 'table') and self.row:
            self.handle_endtag('td')
            if self.collect:
                self.budget.add(rows=1)
                self.rows.append(self.values)
            self.row = 0
        if tag == 'table': self.table = max(0, self.table - 1)
    def handle_data(self, data):
        if self.cell and not self.ignore and self.collect:
            self.budget.add(text=data)
            self.text.append(data)

def parse_table(path, fmt, enc, collect=False):
    if fmt == 'html-table':
        parser = Tables(collect)
        with open(path, encoding=enc, errors='strict') as source:
            while chunk := source.read(32768):
                parser.feed(chunk)
                if len(parser.rawdata) > 1048576: raise ValueError('table token too large')
        parser.close()
        if not parser.found or parser.table or parser.row or parser.cell: raise ValueError('invalid table')
        return parser.rows
    if fmt != 'spreadsheetml': raise ValueError('unknown format')
    parser = expat.ParserCreate(namespace_separator='|')
    stack, rows, values, text = [], [], [], []
    found = False
    tables = 0
    budget = ReadBudget()
    def deny(*_): raise ValueError('XML declarations are not supported')
    def start(name, attrs):
        nonlocal found, values, text, tables
        if not stack and name != NS + '|Workbook': raise ValueError('invalid workbook')
        if len(stack) > 64: raise ValueError('XML depth')
        if name == NS + '|Table':
            tables += 1
            if collect and tables > 1: raise UnsupportedLayout()
        if name == NS + '|Row' and collect:
            index = int(attrs.get(NS + '|Index', len(rows) + 1))
            if index <= len(rows): raise UnsupportedLayout()
            budget.add(rows=index - len(rows))
            rows.extend([[] for _ in range(index - 1 - len(rows))])
            values = []
        if name == NS + '|Cell' and collect:
            if any(attrs.get(NS + '|' + key, '0') != '0' for key in ('MergeAcross', 'MergeDown')):
                raise UnsupportedLayout()
            index = int(attrs.get(NS + '|Index', len(values) + 1))
            if not 1 <= index <= 16384 or index <= len(values): raise ValueError('invalid cell index')
            budget.add(cells=index - len(values))
            values.extend([''] * (index - 1 - len(values)))
            text = []
        if name == NS + '|Data' and stack == [NS+'|'+v for v in ['Workbook','Worksheet','Table','Row','Cell']]: found = True
        stack.append(name)
    def end(name):
        if name == NS + '|Cell' and collect: values.append(''.join(text))
        if name == NS + '|Row' and collect: rows.append(values[:])
        stack.pop()
    def data(value):
        if collect and NS + '|Data' in stack:
            budget.add(text=value)
            text.append(value)
    parser.StartElementHandler, parser.EndElementHandler, parser.CharacterDataHandler = start, end, data
    parser.StartDoctypeDeclHandler = deny
    parser.ExternalEntityRefHandler = deny
    fed = 0
    with open(path, encoding=enc, errors='strict') as source:
        while chunk := source.read(32768):
            fed += len(chunk.encode('utf-8'))
            parser.Parse(chunk, False)
            if fed - parser.CurrentByteIndex > 1048576: raise ValueError('XML token too large')
    parser.Parse('', True)
    if not found or stack: raise ValueError('invalid spreadsheet')
    return rows

def max_document_bytes():
    here = Path(__file__).resolve().parent
    for candidate in (here / 'attachment-policy.json', here.parent / 'backend/internal/attachmentpolicy/policy.json'):
        if candidate.is_file():
            catalog = json.loads(candidate.read_text(encoding='utf-8'))
            return max(item['documentBytes'] for item in catalog['versions'])
    return 50 * 1024 * 1024

def main():
    args = argparse.ArgumentParser(description=__doc__)
    args.add_argument('action', choices=['validate', 'read'])
    args.add_argument('file')
    args.add_argument('format', choices=['html-table','spreadsheetml'])
    args.add_argument('encoding')
    opts = args.parse_args()
    if opts.action == 'read':
        path = Path(opts.file).resolve()
        if not path.is_relative_to(Path.cwd().resolve()): raise ValueError('先将附件复制到当前任务目录')
        if path.stat().st_size > max_document_bytes(): raise ValueError('file too large')
    rows = parse_table(opts.file, opts.format, opts.encoding, opts.action == 'read')
    if opts.action == 'read':
        result = json.dumps(rows, ensure_ascii=False)
        if len(result.encode()) > 16*1024*1024: raise ValueError('result too large; use a task script to select rows')
        print(result)

if __name__ == '__main__':
    try: main()
    except UnsupportedLayout:
        raise SystemExit('attachment_reader_layout_unsupported: 多表或合并单元格请在任务目录使用保留工作表与行列结构的解析脚本读取')
    except ReaderLimit:
        raise SystemExit('attachment_reader_limit: 请在任务目录编写脚本按需读取行列，原文件保持不变')
    except Exception:
        raise SystemExit('attachment_content_mismatch')
