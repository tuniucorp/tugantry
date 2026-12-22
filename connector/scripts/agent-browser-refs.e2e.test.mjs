import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { chmod, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import test from 'node:test';
import { selectedPlatform } from './platforms.mjs';

const execute = promisify(execFile);
const chrome = process.env.TUGANTRY_AGENT_BROWSER_TEST_CHROME;
const platform = selectedPlatform();
const binary = process.env.TUGANTRY_AGENT_BROWSER_TEST_BINARY
  || fileURLToPath(new URL(`../vendor/agent-browser/${platform.key}/agent-browser${platform.extension}`, import.meta.url));
const escapeHTML = value => value.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;').replaceAll('"', '&quot;');

function targetRef(snapshot, label) {
  const stack = [];
  for (const line of snapshot.split('\n')) {
    const indent = line.length - line.trimStart().length;
    while (stack.length && stack.at(-1).indent >= indent) stack.pop();
    const match = line.match(/\[ref=(e\d+)\]/);
    if (match) stack.push({ indent, ref: `@${match[1]}` });
    if (line.includes(`StaticText "${label}"`)) return stack.at(-1)?.ref;
  }
  assert.fail(`未找到测试控件 ${label}`);
}

test('native refs preserve node identity across redraws without external writes', { skip: !chrome, timeout: 120000 }, async t => {
  // No employee profile, credentials or inherited browser configuration.
  // Keep the Unix socket path short enough for macOS.
  const scratch = await mkdtemp(process.platform === 'win32' ? join(tmpdir(), 'npr-') : '/tmp/npr-');
  await chmod(scratch, 0o700);
  const config = join(scratch, 'empty.json');
  await writeFile(config, '{}', { mode: 0o600 });
  const environment = Object.fromEntries(['HOME', 'PATH', 'TMPDIR'].filter(key => process.env[key]).map(key => [key, process.env[key]]));
  environment.AGENT_BROWSER_SOCKET_DIR = join(scratch, 's');
  environment.AGENT_BROWSER_IDLE_TIMEOUT_MS = '120000';
  // The fixed native launcher creates a UUID temporary profile when --profile
  // is absent; persistent profiles are incompatible with network containment.
  const prefix = ['--config', config, '--namespace', 'e', '--session', 'x', '--json', '--headed', 'false', '--executable-path', chrome, '--allowed-domains', '127.0.0.1'];
  async function cli(...args) {
    let output;
    try { output = await execute(binary, [...prefix, ...args], { cwd: scratch, env: environment, timeout: 35000, maxBuffer: 1024 * 1024 }); }
    catch (error) {
      if (!error.stdout) throw error;
      output = error;
    }
    return JSON.parse(output.stdout);
  }

  const comments = process.env.TUGANTRY_AGENT_BROWSER_TEST_COMMENTS_FILE
    ? JSON.parse(await readFile(process.env.TUGANTRY_AGENT_BROWSER_TEST_COMMENTS_FILE, 'utf8'))
    : ['已有评论', '已有回复'];
  assert.ok(Array.isArray(comments) && comments.length && comments.every(line => typeof line === 'string'));
  let events;
  let connected;
  const server = createServer((req, res) => {
    if (req.url === '/events') {
      res.writeHead(200, { 'content-type': 'text/event-stream' });
      res.write(': ready\n\n');
      events = res;
      connected();
      return;
    }
    res.writeHead(200, { 'content-type': 'text/html; charset=utf-8' });
    res.end(`<!doctype html><meta charset="utf-8"><title>引用身份隔离回归</title>
      <style>body{margin:0}#products{height:220px;overflow:auto}article{height:150px}.explain{width:72px;height:28px;cursor:pointer;background:pink}</style>
      <section id="comments">${comments.map(line => `<div>${escapeHTML(line)}</div>`).join('')}</section>
      <main id="products"><article>占位商品一</article><article>占位商品二</article>
      <article id="card6">商品6<div id="target6" class="explain" onclick="document.body.dataset.clicked6=String(Number(document.body.dataset.clicked6||0)+1)">讲解-6</div></article>
      <article id="card7">商品7<div id="target7" class="explain" onclick="document.body.dataset.clicked7=String(Number(document.body.dataset.clicked7||0)+1)">讲解-7</div></article></main>
      <script>new EventSource('/events').onmessage=event=>{
        const target=document.getElementById('target6');
        if(event.data==='stale') target.replaceWith(target.cloneNode(true));
        if(event.data==='stale'||event.data==='reorder') document.getElementById('products').prepend(document.getElementById('card7'));
        if(event.data==='hidden') target.style.display='none';
        if(event.data==='covered') {const mask=document.createElement('aside');mask.id='mask';mask.style='position:fixed;inset:0;z-index:9;background:#eee';document.body.append(mask)}
        document.body.dataset.generation=event.data;
      };</script>`);
  });
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(async () => {
    try { await cli('close'); }
    finally {
      server.closeAllConnections();
      await new Promise(resolve => server.close(resolve));
      await rm(scratch, { recursive: true, force: true });
    }
  });

  async function changePage(kind) {
    events.write(`data: ${kind}\n\n`);
    for (let attempt = 0; attempt < 20; attempt++) {
      const receipt = await cli('get', 'attr', 'body', 'data-generation');
      if (receipt.data?.value === kind) return;
      await new Promise(resolve => setTimeout(resolve, 25));
    }
    assert.fail('测试页面更新未完成');
  }
  async function clicks(expected6) {
    assert.equal((await cli('get', 'attr', 'body', 'data-clicked6')).data.value, expected6);
    assert.equal((await cli('get', 'attr', 'body', 'data-clicked7')).data.value, null);
  }
  for (const kind of ['normal', 'reorder', 'stale', 'hidden', 'covered', 'snapshot']) {
    await t.test(kind, async () => {
      const ready = new Promise(resolve => { connected = resolve; });
      const opened = await cli('open', `http://127.0.0.1:${server.address().port}/${kind}`);
      assert.equal(opened.success, true, opened.error);
      await ready;
      const snapshot = await cli('snapshot');
      const ref = targetRef(snapshot.data.snapshot, '讲解-6');
      assert.equal((await cli('get', 'text', '#comments')).data.text, comments.join('\n'));
      let refreshed;
      if (kind === 'snapshot') {
        refreshed = targetRef((await cli('snapshot')).data.snapshot, '讲解-6');
        assert.notEqual(refreshed, ref);
      } else if (kind !== 'normal') await changePage(kind);
      if (kind === 'stale') {
        const read = await cli('get', 'html', ref);
        assert.equal(read.success, false);
        assert.match(read.error, /^Element not found: stale reference/);
      }
      const result = await cli('click', ref);
      if (kind === 'normal' || kind === 'reorder') {
        assert.equal(result.success, true, result.error);
        await clicks('1');
      } else {
        assert.equal(result.success, false);
        assert.match(result.error, kind === 'stale' ? /^Element not found: stale reference/
          : kind === 'hidden' ? /^Element exists but is not visible\./ : kind === 'snapshot' ? /^Unknown ref:/
          : /^Element '.*' is covered by <aside#mask>/);
        await clicks(null);
      }
      if (kind === 'stale' || kind === 'snapshot') {
        const fresh = refreshed || targetRef((await cli('snapshot')).data.snapshot, '讲解-6');
        const recovered = await cli('click', fresh);
        assert.equal(recovered.success, true, recovered.error);
        await clicks('1');
      }
    });
  }
});
