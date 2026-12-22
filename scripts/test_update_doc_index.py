#!/usr/bin/env python3
"""Unit tests for scripts/update-doc-index.py doc-lint checks."""
from importlib.machinery import SourceFileLoader
from importlib.util import module_from_spec, spec_from_loader
from pathlib import Path
import tempfile
import unittest

SCRIPT_PATH = Path(__file__).resolve().parent / 'update-doc-index.py'
SPEC = spec_from_loader('update_doc_index', SourceFileLoader('update_doc_index', str(SCRIPT_PATH)))
MOD = module_from_spec(SPEC)
SPEC.loader.exec_module(MOD)


class DocIndexChecksTest(unittest.TestCase):
    def test_agents_file_accepts_valid_h1_within_limit(self):
        with tempfile.TemporaryDirectory() as tmp:
            agents = Path(tmp) / 'AGENTS.md'
            agents.write_text('# AGENTS.md\n\n- rule\n', encoding='utf-8')
            self.assertEqual(MOD.check_agents_file(agents, max_bytes=100), [])

    def test_agents_file_rejects_oversize_and_preamble_before_h1(self):
        with tempfile.TemporaryDirectory() as tmp:
            agents = Path(tmp) / 'AGENTS.md'
            agents.write_text('- unheaded bullet\n# AGENTS.md\n' + ('x' * 120), encoding='utf-8')
            errors = MOD.check_agents_file(agents, max_bytes=100)
            self.assertEqual(len(errors), 2)
            self.assertIn('exceeds 100 UTF-8 bytes', errors[0])
            self.assertIn('must start with a Markdown H1', errors[1])

    def test_adr_collisions_allow_frozen_legacy_but_reject_new_or_grown(self):
        paths = [
            Path('0147-a.md'), Path('0147-b.md'), Path('0147-c.md'), Path('0147-d.md'),
            Path('0671-first.md'),
        ]
        self.assertEqual(MOD.check_adr_collisions(paths), [])

        with_new_collision = paths + [Path('0671-second.md')]
        errors = MOD.check_adr_collisions(with_new_collision)
        self.assertEqual(len(errors), 1)
        self.assertIn('ADR number 0671 collision', errors[0])

        with_grown_legacy = paths + [Path('0147-fifth.md')]
        legacy_errors = MOD.check_adr_collisions(with_grown_legacy)
        self.assertEqual(len(legacy_errors), 1)
        self.assertIn('ADR number 0147 collision', legacy_errors[0])

    def test_h1_start_guard_rejects_pre_h1_changelog_preamble(self):
        with tempfile.TemporaryDirectory() as tmp:
            doc = Path(tmp) / 'README.md'
            doc.write_text('Unheaded changelog line\n\n# Title\n', encoding='utf-8')
            errs = MOD.check_h1_start(doc, 'README.md')
            self.assertEqual(len(errs), 1)
            self.assertIn('must start with a Markdown H1', errs[0])

    def test_repo_doc_check_passes_cleanly(self):
        self.assertEqual(MOD.run_checks(), [])


if __name__ == '__main__':
    unittest.main()
