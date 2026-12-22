import test from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { PassThrough } from 'node:stream';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { CodexAppServer } from '../codex-runtime.mjs';

test('dynamic tools opt in, bind threads, sanitize failures and revoke in-flight work', async t => {
  const root = await mkdtemp(join(tmpdir(), 'tugantry-dynamic-'));
  let child; const messages = []; const waiters = new Map();
  const spawnFn = () => {
    child = new EventEmitter();
    child.stdin = new PassThrough(); child.stdout = new PassThrough(); child.stderr = new PassThrough(); child.kill = () => child.emit('close', 0);
    let buffer = '';
    child.stdin.on('data', bytes => {
      buffer += bytes;
      while (buffer.includes('\n')) {
        const end = buffer.indexOf('\n'); const m = JSON.parse(buffer.slice(0, end)); buffer = buffer.slice(end + 1); messages.push(m);
        if (m.method === 'initialize') child.stdout.write(JSON.stringify({ id: m.id, result: {} }) + '\n');
        if (waiters.has(m.id)) { waiters.get(m.id)(m); waiters.delete(m.id); }
      }
    });
    return child;
  };
  const options = { stateRoot: join(root, 'state'), homeRoot: join(root, 'home'), modelId: 'deepseek-flash', baseURL: 'http://127.0.0.1:4000/v1', spawnFn };
  let host = new CodexAppServer(options);
  const call = (id, threadId = 'thread', method = 'item/tool/call', tool = 'read_source') => new Promise(resolve => {
    waiters.set(id, resolve);
    child.stdout.write(JSON.stringify({ id, method, params: { threadId, turnId: 'turn', callId: id, tool, arguments: {} } }) + '\n');
  });
  try {
    await host.start();
    assert.equal(messages[0].params.capabilities, undefined);
    assert.throws(() => host.registerDynamicTools('thread', () => 'text'));
    assert.ok((await call('default')).error);
    await host.stop();
    messages.length = 0;
    host = new CodexAppServer({ ...options, enableDynamicTools: true });
    await host.start();
    assert.equal(messages[0].params.capabilities.experimentalApi, true);
    let calls = 0;
    const unregister = host.registerDynamicTools('thread', async params => { calls++; assert.equal(params.turnId, 'turn'); return 'source text'; });
    assert.equal((await call('valid')).result.contentItems[0].text, 'source text');
    assert.equal((await call('wrong', 'other')).result.success, false);
    assert.ok((await call('approval', 'thread', 'item/commandExecution/requestApproval')).error);
    assert.equal(calls, 1);
    unregister();
    let release = host.registerDynamicTools('thread', () => { throw new Error('private-token'); });
    assert.equal((await call('failure')).result.contentItems[0].text, 'dynamic_tool_unavailable');
    release();
    let entered;
    const began = new Promise(resolve => { entered = resolve; });
    release = host.registerDynamicTools('thread', (_, { signal }) => new Promise(() => { entered(); assert.equal(signal.aborted, false); }));
    const pending = call('revoked'); await began; release();
    assert.equal((await pending).result.success, false);
    assert.equal(host.dynamicRequests.size, 0);
    release();
    // Exercise the shared RPC dispatcher independently of profile startup/catalog IO.
    t.mock.timers.enable({ apis: ['setTimeout'] });
    host.executionProfile = 'default';
    let signal;
    let enter;
    const started = new Promise(resolve => { enter = resolve; });
    release = host.registerDynamicTools('thread', (_, options) => new Promise(() => {
      signal = options.signal; enter();
    }));
    const result = call('slow-default'); await started;
    t.mock.timers.tick(15_001);
    assert.equal(signal.aborted, true);
    assert.equal((await result).result.success, false);
    release();
    t.mock.timers.reset();
  } finally { await host.stop(); await rm(root, { recursive: true, force: true }); }
});

test('stdio preserves Unicode line separators across UTF-8 chunks and terminates malformed frames', async () => {
  const root = await mkdtemp(join(tmpdir(), 'tugantry-rpc-framing-'));
  let child; const replies = []; const kills = []; const errors = [];
  const host = new CodexAppServer({ stateRoot: root, homeRoot: root, modelId: 'deepseek-flash', baseURL: 'http://127.0.0.1:4000/v1', enableDynamicTools: true, spawnFn() {
    child = new EventEmitter(); child.stdin = new PassThrough(); child.stdout = new PassThrough(); child.stderr = new PassThrough();
    child.kill = signal => { kills.push(signal); };
    child.stdin.on('data', data => {
      const message = JSON.parse(data.toString()); replies.push(message);
      if (message.method === 'initialize') child.stdout.write(JSON.stringify({ id: message.id, result: {} }) + '\n');
    });
    return child;
  } });
  try {
    await host.start(); host.subscribeAll((method, params) => { if (method === 'error') errors.push(params); });
    const content = 'before\u2028middle\u2029after\r\n中文'; const seen = [];
    host.registerDynamicTools('thread', async params => { seen.push(params.arguments.text); return params.arguments.text; });
    const bytes = Buffer.from([1,2,3].map(id => JSON.stringify({ id, method:'item/tool/call', params:{ threadId:'thread',turnId:'turn',callId:`call-${id}`,tool:'probe',arguments:{text:content} } }) + '\r\n').join(''));
    // Split every UTF-8 code point, plus batch multiple frames in the last chunk.
    for (let i = 0; i < 200; i++) child.stdout.write(bytes.subarray(i,i+1));
    child.stdout.write(bytes.subarray(200));
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(seen, [content,content,content]);
    assert.deepEqual(replies.filter(x => x.result?.success).map(x => x.result.contentItems[0].text), [content,content,content]);
    assert.equal(errors.length,0); assert.equal(host.dynamicRequests.size,0);
    const pending = host.request('account/read',{}); const rejected = assert.rejects(pending,/invalid_json/);
    child.stdout.write('{broken}\n'); await rejected;
    assert.deepEqual(kills,['SIGKILL']); assert.equal(errors.length,1); assert.equal(errors[0].fatal,true); assert.equal(host.child,null);
    child.stdout.write(bytes); await new Promise(resolve=>setImmediate(resolve));
    assert.equal(seen.length,3); // discarded transport cannot dispatch new work
  } finally { await host.stop(); await rm(root,{recursive:true,force:true}); }
});
