#!/usr/bin/env python3
"""Reviewed TuGantry source releases through the fixed Gitea repository."""
import argparse
import base64
import json
import os
from pathlib import Path
import re
import sys
import urllib.error
import urllib.request

API = os.environ.get('GITEA_API_URL', 'https://gitea.example.com/api/v1').rstrip('/')
REPO = os.environ.get('GITEA_REPO', 'org/tugantry')
MARKER = 'Codex release review: '


class Client:
    def __init__(self):
        user = os.environ['GITEA_RELEASE_USER']
        token = os.environ['GITEA_RELEASE_TOKEN']
        self.auth = 'Basic ' + base64.b64encode(f'{user}:{token}'.encode()).decode()

    def request(self, method, path, body=None):
        request = urllib.request.Request(API + path, method=method,
            data=None if body is None else json.dumps(body).encode(),
            headers={'Authorization': self.auth, 'Content-Type': 'application/json'})
        # Do not follow redirects with credentials or retry writes with unknown outcomes.
        class NoRedirect(urllib.request.HTTPRedirectHandler):
            def redirect_request(self, *args, **kwargs):
                return None
        try:
            with urllib.request.build_opener(NoRedirect).open(request, timeout=30) as response:
                data = response.read()
                return json.loads(data) if data else None
        except urllib.error.HTTPError as error:
            raise RuntimeError(f'Gitea {method} failed: HTTP {error.code}; read back before any retry') from None
        except (urllib.error.URLError, TimeoutError):
            raise RuntimeError(f'Gitea {method} outcome unknown; read back before any retry') from None


def validate(pr, head=None):
    for side in ['head', 'base']:
        if pr.get(side, {}).get('repo', {}).get('full_name') != REPO:
            raise ValueError('release PR must stay within the fixed repository')
    if not re.fullmatch(r'feature/[A-Za-z0-9._-]+', pr['head']['ref']):
        raise ValueError('release source must be feature/<domain-username>')
    if pr['base']['ref'] != 'develop':
        raise ValueError('release target must be develop')
    if head is not None and pr['head']['sha'] != head:
        raise ValueError('PR source changed; review the new head before merging')
    return pr


def text_file(path, limit):
    value = Path(path).read_text().strip()
    if not value or len(value) > limit:
        raise ValueError('invalid PR text length')
    return value


def pages(client, path):
    page = 1
    while True:
        data = client.request('GET', f'{path}{"&" if "?" in path else "?"}limit=50&page={page}')
        yield from data
        if len(data) < 50:
            return
        page += 1


def run(client, args):
    root = f'/repos/{REPO}'
    pulls = root + '/pulls'
    if args.action == 'create':
        if not re.fullmatch(r'feature/[A-Za-z0-9._-]+', args.source or ''):
            raise ValueError('release source must be feature/<domain-username>')
        title = text_file(args.title_file, 120)
        body = text_file(args.description_file, 8000)
        for pr in pages(client, pulls + '?state=open'):
            if pr.get('head', {}).get('ref') == args.source and pr.get('base', {}).get('ref') == 'develop':
                return validate(pr)
        return validate(client.request('POST', pulls, {'head': args.source, 'base': 'develop', 'title': title, 'body': body}))
    if not args.id or args.id < 1:
        raise ValueError('positive PR id required')
    path = f'{pulls}/{args.id}'
    if args.action != 'status' and not re.fullmatch(r'[0-9a-f]{40}', args.head or ''):
        raise ValueError('reviewed full --head SHA required')
    pr = validate(client.request('GET', path), args.head)
    if args.action == 'status':
        return pr
    if pr.get('merged') and args.action == 'merge':
        return pr
    if pr.get('state') != 'open':
        raise ValueError('PR is not open')
    if args.action == 'review':
        raise ValueError(
            'automated Gitea release review comments are disabled (2026-10-14 policy); '
            'record review checks locally and merge directly by exact --head SHA'
        )
    if pr.get('mergeable') is not True:
        raise ValueError('mergeable PR required')
    client.request('POST', path + '/merge', {'do': 'merge', 'head_commit_id': args.head,
        'force_merge': False, 'delete_branch_after_merge': False})
    result = validate(client.request('GET', path), args.head)
    if result.get('merged') is not True:
        raise RuntimeError('merge not confirmed; do not trigger Jenkins')
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action', choices=['create', 'status', 'review', 'merge'])
    for key in ['source', 'title-file', 'description-file', 'review-file', 'head']:
        parser.add_argument('--' + key)
    parser.add_argument('--id', type=int)
    result = run(Client(), parser.parse_args())
    print(json.dumps({k: result.get(k) for k in ['number', 'state', 'merged', 'merge_commit_sha', 'html_url']} |
                     {'head': result['head']['sha'], 'base': result['base']['ref']}, ensure_ascii=False))


if __name__ == '__main__':
    try:
        main()
    except (RuntimeError, ValueError, KeyError, OSError) as error:
        print(str(error), file=sys.stderr)
        sys.exit(1)
