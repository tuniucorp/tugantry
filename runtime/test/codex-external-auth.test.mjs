import test from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { PassThrough } from 'node:stream';
import { mkdtemp, readFile, access, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { CodexAppServer } from '../codex-runtime.mjs';
import { externalAuthTokens } from '../codex-external-auth.mjs';

const auth = { accessToken: 'access-only-test-token-xxxxxxxx', chatgptAccountId: 'account', chatgptPlanType: 'pro' };
test('external auth is access-only and rejects account switches', () => {
  assert.deepEqual(externalAuthTokens({ ...auth, refresh_token: 'never-pass' }), auth);
  assert.throws(() => externalAuthTokens(auth, 'other'));
  assert.throws(() => externalAuthTokens({ ...auth, accessToken: 'bad\ntoken' }));
});
test('app-server external login refresh coalesces and never writes auth.json', async () => {
  const root = await mkdtemp(join(tmpdir(), 'external-auth-'));
  let child; let refreshes = 0; let finish; const messages = []; const replies = new Map();
  const spawnFn = () => {
    child = new EventEmitter(); child.stdin = new PassThrough(); child.stdout = new PassThrough(); child.stderr = new PassThrough(); child.kill = () => child.emit('close', 0);
    let input = '';
    child.stdin.on('data', b => { input += b; while (input.includes('\n')) {
      const pos = input.indexOf('\n'); const m = JSON.parse(input.slice(0,pos)); input=input.slice(pos+1); messages.push(m);
      if (m.method) child.stdout.write(JSON.stringify({ id: m.id, result: {} })+'\n');
      if (replies.has(m.id)) { replies.get(m.id)(m); replies.delete(m.id); }
    } }); return child;
  };
  const host = new CodexAppServer({ stateRoot: join(root,'state'), homeRoot: join(root,'home'), provider: 'openai', modelId: 'gpt-6-astra', spawnFn,
    externalAuth: ({ refresh }) => { if (!refresh) return auth; refreshes++; return new Promise(resolve => { finish = () => resolve(auth); }); } });
  const rpc = (id, account = 'account') => new Promise(resolve => { replies.set(id,resolve); child.stdout.write(JSON.stringify({ id, method: 'account/chatgptAuthTokens/refresh', params: { reason: 'unauthorized', previousAccountId: account } })+'\n'); });
  try {
    await host.start();
    assert.equal(messages[0].params.capabilities.experimentalApi,true);
    assert.deepEqual(messages.find(m=>m.method==='account/login/start').params,{type:'chatgptAuthTokens',...auth});
    assert.match(await readFile(join(root,'home','.codex-tugantry','config.toml'),'utf8'), /cli_auth_credentials_store="ephemeral"/);
    await assert.rejects(access(join(root,'home','.codex-tugantry','auth.json')));
    const a=rpc('a'),b=rpc('b'); await new Promise(resolve=>setImmediate(resolve));assert.equal(refreshes,1);finish();
    assert.deepEqual((await a).result,auth);assert.deepEqual((await b).result,auth);
    assert.ok((await rpc('wrong','other')).error);assert.equal(refreshes,1);
    await assert.rejects(host.snapshotAuth());
  } finally { await host.stop(); await rm(root,{recursive:true,force:true}); }
});

test('managed authority reuses current access token and refreshes only near expiry', async () => {
  const root = await mkdtemp(join(tmpdir(), 'managed-auth-'));
  const host = new CodexAppServer({ stateRoot: root, homeRoot: root, provider: 'openai', modelId: 'gpt-6-astra' });
  host.codeHome = root; host.start = async () => {};
  const refreshFlags = [];
  host.request = async (method, params) => { assert.equal(method,'account/read'); refreshFlags.push(params.refreshToken); return { account: { email: 'test@example.invalid', planType: 'pro' } }; };
  const save = async seconds => {
    const jwt = `e30.${Buffer.from(JSON.stringify({ exp: Math.floor(Date.now()/1000)+seconds })).toString('base64url')}.test`;
    await writeFile(join(root,'auth.json'), JSON.stringify({tokens:{access_token:jwt,account_id:'account',refresh_token:'managed-only'}}));
  };
  try {
    await save(3600); const current = await host.snapshotAuth(false); assert.equal(current.state,'authorized');
    await save(30); await host.snapshotAuth(false);
    await save(3600); await host.snapshotAuth(true);
    assert.deepEqual(refreshFlags,[false,true,true]);
  } finally { await rm(root,{recursive:true,force:true}); }
});
