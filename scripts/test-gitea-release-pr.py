#!/usr/bin/env python3
import copy
import importlib.util
from pathlib import Path
from types import SimpleNamespace
import tempfile
import unittest

spec = importlib.util.spec_from_file_location('release', Path(__file__).with_name('gitea-release-pr.py'))
r = importlib.util.module_from_spec(spec)
spec.loader.exec_module(r)
SHA = 'a' * 40
PR = {'number': 1, 'state': 'open', 'merged': False, 'mergeable': True,
      'head': {'ref': 'feature/test', 'sha': SHA, 'repo': {'full_name': r.REPO}},
      'base': {'ref': 'develop', 'repo': {'full_name': r.REPO}}}

class Fake:
    def __init__(self):
        self.pr = copy.deepcopy(PR)
        self.writes = []
        self.confirm = True
    def request(self, method, path, body=None):
        if method == 'POST':
            self.writes.append((path, body))
            if path.endswith('/merge') and self.confirm:
                self.pr.update(merged=True, state='closed')
            return self.pr
        if '?state=open' in path: return [self.pr]
        return self.pr

class Tests(unittest.TestCase):
    def args(self, **kw):
        return SimpleNamespace(**({'action': 'merge', 'id': 1, 'head': SHA} | kw))
    def test_merge_bound_to_reviewed_head_without_review_comment(self):
        c = Fake()
        self.assertTrue(r.run(c, self.args())['merged'])
        self.assertEqual(len(c.writes), 1)
        self.assertEqual(c.writes[0][1]['head_commit_id'], SHA)
        self.assertFalse(c.writes[0][1]['force_merge'])
        self.assertFalse(c.writes[0][1]['delete_branch_after_merge'])
    def test_rejects_changed_head(self):
        c = Fake(); c.pr['head']['sha'] = 'b' * 40
        with self.assertRaises(ValueError): r.run(c, self.args())
        self.assertEqual(c.writes, [])
    def test_rejects_unmergeable_pr(self):
        c = Fake(); c.pr['mergeable'] = False
        with self.assertRaises(ValueError): r.run(c, self.args())
        self.assertEqual(c.writes, [])
    def test_rejects_wrong_repository_or_branch(self):
        for side, field, value in [('head', 'repo', {'full_name': 'fork/tugantry'}), ('base', 'ref', 'main'), ('head', 'ref', 'develop')]:
            c = Fake(); c.pr[side][field] = value
            with self.assertRaises(ValueError): r.run(c, self.args())
            self.assertEqual(c.writes, [])
    def test_unknown_merge_never_retries(self):
        c = Fake(); c.confirm = False
        with self.assertRaises(RuntimeError): r.run(c, self.args())
        self.assertEqual(len(c.writes), 1)
    def test_review_action_fails_closed_without_posting_comment(self):
        c = Fake()
        with tempfile.TemporaryDirectory() as d:
            f = Path(d) / 'review'; f.write_text('Tests passed')
            with self.assertRaisesRegex(ValueError, '2026-10-14 policy'):
                r.run(c, self.args(action='review', review_file=str(f)))
        self.assertEqual(c.writes, [])
    def test_create_reuses_open_pr(self):
        c = Fake()
        with tempfile.TemporaryDirectory() as d:
            f = Path(d) / 'text'; f.write_text('Description')
            r.run(c, self.args(action='create', source='feature/test', title_file=str(f), description_file=str(f)))
        self.assertEqual(c.writes, [])

if __name__ == '__main__': unittest.main()
