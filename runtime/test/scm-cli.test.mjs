import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import test from 'node:test';

function runCLI(file, args, url) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [new URL(`../${file}`, import.meta.url).pathname, ...args], {
      env: { ...process.env, TUGANTRY_SCM_BROKER_URL: url },
    });
    let stdout = '', stderr = '';
    child.stdout.on('data', b => stdout += b);
    child.stderr.on('data', b => stderr += b);
    child.on('error', reject);
    child.on('close', code => resolve({ code, stdout, stderr }));
  });
}

test('SCM commands and legacy alias send bounded operations to the same broker', async () => {
  const requests = [];
  const server = createServer(async (req, res) => {
    let body = '';
    for await (const part of req) body += part;
    requests.push({ url: req.url, method: req.method, body: JSON.parse(body) });
    res.setHeader('content-type', 'application/json');
    res.end(JSON.stringify({ connected: true, sourceBranch: 'feature/employee', targetBranch: 'develop' }));
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  const url = `http://127.0.0.1:${server.address().port}/internal/v1/scm/agent`;
  try {
    for (const action of ['status', 'pull', 'pr-diff', 'prepare-pr', 'create-pr']) {
      const args = action === 'create-pr' ? [action, '--change-key', 'a'.repeat(64), '--title', 'Change', '--description', 'Reviewed change', '--confirm'] : [action];
      const result = await runCLI('scm-cli.mjs', args, url);
      assert.equal(result.code, 0, result.stderr);
      assert.equal(requests.at(-1).body.action, action);
      assert.equal(requests.at(-1).body.cwd, process.cwd());
      assert.equal(requests.at(-1).url, '/internal/v1/scm/agent');
      assert.equal(requests.at(-1).method, 'POST');
    }
    assert.equal((await runCLI('gitea-cli.mjs', ['status'], url)).code, 0);
    assert.equal((await runCLI('scm-cli.mjs', ['pr-diff', '--purpose', 'prepare-pr'], url)).code, 0);
    assert.equal(requests.at(-1).body.purpose, 'prepare-pr');
    assert.equal((await runCLI('scm-cli.mjs', ['pr-diff', '--purpose', 'inspect'], url)).code, 0);
    assert.equal(requests.at(-1).body.purpose, 'inspect');
    for (const file of ['scm-cli.mjs', 'gitea-cli.mjs']) {
      const continued = await runCLI(file, ['pr-diff', '--diff-key', 'f'.repeat(64), '--offset', '8192', '--purpose', 'prepare-pr'], url);
      assert.equal(continued.code, 0, continued.stderr);
      assert.equal(requests.at(-1).body.diffKey, 'f'.repeat(64));
      assert.equal(requests.at(-1).body.offset, 8192);
    }
    for (const action of ['pr', 'merge-pr']) {
      const args = [action, '--pr', '7'];
      if (action === 'merge-pr') args.push('--head', 'a'.repeat(40), '--confirm');
      assert.equal((await runCLI('scm-cli.mjs', args, url)).code, 0);
      assert.equal(requests.at(-1).body.prNumber, 7);
      assert.equal(requests.at(-1).body.action, action);
      if (action === 'merge-pr') assert.equal(requests.at(-1).body.headSHA, 'a'.repeat(40));
    }
    const draft = ['prepare-pr','--diff-key','f'.repeat(64),'--title','Fix preview binding','--description','Bind the confirmed text to the diff.'];
    assert.equal((await runCLI('scm-cli.mjs', draft, url)).code, 0);
    assert.equal(requests.at(-1).body.diffKey, 'f'.repeat(64));
    const count = requests.length;
    assert.equal((await runCLI('scm-cli.mjs', draft.slice(0,-2), url)).code, 2);
    assert.equal((await runCLI('scm-cli.mjs', ['create-pr'], url)).code, 2);
    assert.equal((await runCLI('scm-cli.mjs', ['merge-pr'], url)).code, 2);
    assert.equal(requests.length, count);
    assert.equal((await runCLI('scm-cli.mjs', ['history', 'fetch', '--full'], url)).code, 2);
    assert.equal((await runCLI('scm-cli.mjs', ['pull', '--full'], url)).code, 2);
    for (const invalid of [
      ['pr-diff', '--offset', '0'],
      ['pr-diff', '--diff-key', 'f'.repeat(64)],
      ['pr-diff', '--diff-key', 'f'.repeat(64), '--offset', '-1'],
      ['pr-diff', '--diff-key', 'f'.repeat(64), '--offset', '9007199254740992'],
      ['pr-diff', '--diff-key', 'invalid', '--offset', '0'],
      ['status', '--offset', '0'],
      ['status', '--purpose', 'prepare-pr'],
      ['pr-diff', '--purpose', 'create-pr'],
      ['pr-diff', '--purpose', 'prepare-pr', '--purpose', 'prepare-pr'],
      ['pr-diff', '--purpose', 'prepare-pr', '--offset', '0'],
    ]) assert.equal((await runCLI('scm-cli.mjs', invalid, url)).code, 2);
    assert.equal(requests.length, count);
  } finally { await new Promise(resolve => server.close(resolve)); }
});
