import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdtemp, readdir, rm, stat } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { randomBytes } from 'node:crypto';
import { readSupervisorPort } from './helpers/supervisor-port.mjs';

const principal = 'a'.repeat(32), token = 'personal-skill-test-token-no-secrets';
const document = Buffer.from('---\nname: demo\ndescription: Demo\nmetadata:\n  output: PNG\n---\n');
const file = (path, data) => ({ path, data: data.toString('base64') });
async function start(t, engine, modelId = 'deepseek-flash', provider = 'litellm') {
  const workspace = await mkdtemp(join(tmpdir(), 'skill-http-'));
  const child = spawn(process.execPath, [new URL('../bridge.mjs', import.meta.url).pathname], {
    env: { PATH: process.env.PATH, HOME: workspace, TMPDIR: workspace, PORT: '0', BRIDGE_TOKEN: token, RESOURCE_KEY: principal, PI_WORKSPACE: workspace, PI_SESSION_DIR: join(workspace, 'sessions'), TUGANTRY_RUNTIME_ENGINE: engine, TUGANTRY_MODEL_PROVIDER: provider, TUGANTRY_MODEL_ID: modelId, TUGANTRY_DEEPSEEK_API_KEY: 'test-only-model-key', TUGANTRY_LITELLM_BASE_URL: 'https://litellm.example/v1', TUGANTRY_LITELLM_MODELS: 'deepseek-flash', TUGANTRY_LITELLM_API_KEY: 'test-only-model-key', TUGANTRY_LITELLM_CODEX_API_KEY: 'test-only-model-key', OTEL_SDK_DISABLED: 'true' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let output = '', listening;
  const ready = new Promise(resolve => { listening = resolve; });
  const capture = chunk => {
    output = (output + chunk).slice(-32768);
    const port = readSupervisorPort(output);
    if (port !== undefined) listening(port);
  };
  child.stdout.on('data', capture); child.stderr.on('data', capture);
  const closed = new Promise(resolve => child.once('close', resolve));
  t.after(async () => { child.kill('SIGTERM'); await Promise.race([closed, delay(3000, null, { ref: false })]); if (child.exitCode === null) { child.kill('SIGKILL'); await closed; } await rm(workspace, { recursive: true, force: true }); });
  const port = await Promise.race([ready, closed.then(() => { throw new Error(output); }), delay(10000, null, { ref: false }).then(() => { throw new Error('startup timeout: ' + output); })]);
  async function request(path, body, headers = {}) {
    const response = await fetch(`http://127.0.0.1:${port}${path}`, { method: body === undefined ? 'GET' : 'POST', headers: { authorization: `Bearer ${token}`, 'x-tugantry-principal': principal, 'x-tugantry-domain-username': 'skill-test', ...headers }, ...(body === undefined ? {} : { body: typeof body === 'string' ? body : JSON.stringify(body) }), signal: AbortSignal.timeout(10000) });
    return { status: response.status, body: await response.json() };
  }
  return { request, workspace, output: () => output };
}

for (const engine of ['pi', 'codex']) test(`${engine}: authenticated policy and complete large package transfer`, { timeout: 30000 }, async t => {
  const runtime = await start(t, engine), request = runtime.request;
  assert.deepEqual((await request('/v1/skills/transfer-policy')).body, { supportedVersions: [1, 2] });
  assert.equal((await request('/v1/skills/transfer-policy', undefined, { authorization: '' })).status, 401);
  assert.equal((await request('/v1/skills/transfer-policy', undefined, { 'x-tugantry-principal': 'b'.repeat(32) })).status, 403);
  assert.equal((await request('/v1/skills/transfer-policy', undefined, { 'x-tugantry-owner-username': 'another' })).status, 403);
  const invalidVersion = (await request('/v1/skills/transfer', { action: 'export', name: 'demo', policyVersion: { untrusted: 'private-policy-payload' } })).body;
  assert.equal(invalidVersion.error, 'skill_policy_unsupported');
  assert.equal(invalidVersion.policyVersion, 2);
  const bytes = randomBytes(5242880 - document.length), files = [file('SKILL.md', document), file('assets/font.bin', bytes)];
  // Old Backend never opts in to the new size or fields.
  assert.equal((await request('/v1/skills/transfer', { action: 'import', files })).body.error, 'skill_package_too_large');
  const imported = await request('/v1/skills/transfer', { action: 'import', files, policyVersion: 2 });
  assert.deepEqual(imported.body, { name: 'demo', fileCount: 2, contentBytes: 5242880, policyVersion: 2 });
  const exported = (await request('/v1/skills/transfer', { action: 'export', name: 'demo', policyVersion: 2 })).body;
  assert.deepEqual(exported.files.map(({ modifiedAt, ...f }) => f), files);
  assert.equal((await request('/v1/skills?modelId=deepseek-flash')).body.skills.find(s => s.origin === 'personal').name, 'demo');
  assert.equal((await request('/v1/skills/transfer', { action: 'import', files, policyVersion: 2 })).body.error, 'skill_already_exists');
  assert.equal((await request('/v1/skills/transfer', '{} {}')).body.reason, 'invalid_json');
  assert.equal((await request('/healthz')).status, 200);
  assert.equal((await request('/v1/skills/transfer', { action: 'delete', name: 'demo', policyVersion: 2 })).body.name, 'demo');
  const oldDoc = Buffer.from('---\nname: demo\ndescription: null\n---\nOriginal legacy workflow\n');
  const invalidTurn = await request('/v1/prompt', { message: 'test', principal, actor: 'short', runId: 'a'.repeat(32) });
  assert.equal(invalidTurn.body.error, 'invalid_actor');
  assert.equal((await request('/v1/skills/transfer', { action: 'import', files: [file('SKILL.md', oldDoc)] })).body.policyVersion, 1);
  const oldList = (await request('/v1/skills?modelId=deepseek-flash')).body.skills.find(s => s.origin === 'personal');
  assert.equal(oldList.name, 'demo');
  assert.equal(oldList.description, 'null');
  const oldExport = (await request('/v1/skills/transfer', { action: 'export', name: 'demo', policyVersion: 2 })).body;
  assert.deepEqual(oldExport.files.map(({ modifiedAt, ...f }) => f), [file('SKILL.md', oldDoc)]);
  assert.doesNotMatch(runtime.output(), /metadata:|font\.bin|test-only-model-key|private-policy-payload/);
});

test('maintenance blocks another write and delays task admission until installation finishes', { timeout: 30000 }, async t => {
  const runtime = await start(t, 'pi'), request = runtime.request;
  const files = [file('SKILL.md', document), ...Array.from({ length: 127 }, (_, i) => file(`assets/f${i}`, randomBytes(30000)))];
  let finished = false;
  const installation = request('/v1/skills/transfer', { action: 'import', files, policyVersion: 2 }).finally(() => { finished = true; });
  while (!finished && !(await readdir(runtime.workspace)).some(p => p.startsWith('.skill-import-'))) await delay(1);
  assert.equal(finished, false, 'must observe asynchronous staging before testing admission');
  const concurrent = request('/v1/skills/transfer', { action: 'delete', name: 'demo', policyVersion: 2 });
  const turn = request('/v1/prompt', { message: 'test', principal, actor: 'short', runId: 'a'.repeat(32) });
  assert.equal((await concurrent).body.error, 'runtime_busy');
  assert.equal((await turn).body.error, 'invalid_actor');
  assert.ok((await stat(join(runtime.workspace, '.agents/skills/demo/SKILL.md'))).isFile());
  assert.equal((await installation).body.fileCount, 128);
  assert.equal((await request('/v1/skills/transfer', { action: 'delete', name: 'demo', policyVersion: 2 })).body.name, 'demo');
});

for (const engine of ['pi', 'codex']) test(`${engine}: /v1/skills falls back from unlisted default modelId when omitted and rejects explicit invalid modelId`, { timeout: 30000 }, async t => {
  const runtime = await start(t, engine, 'deepseek-chat', 'deepseek');
  const defaultCatalog = await runtime.request('/v1/skills');
  assert.equal(defaultCatalog.status, 200);
  assert.ok(Array.isArray(defaultCatalog.body.skills) && defaultCatalog.body.skills.some(s => s.id === 'markitdown'));
  assert.equal(defaultCatalog.body.skills.some(s => ['readonly-subagent', 'background-task', 'scheduled-task', 'oceanengine'].includes(s.id)), false);

  const emptyParam = await runtime.request('/v1/skills?modelId=');
  assert.equal(emptyParam.status, 200);

  const openAI = await runtime.request('/v1/skills?modelId=gpt-6.2-astra');
  assert.equal(openAI.status, 200);

  const bogus = await runtime.request('/v1/skills?modelId=bogus-model');
  assert.equal(bogus.status, 400);
  assert.equal(bogus.body.error, 'invalid_model_id');

  const whitespace = await runtime.request('/v1/skills?modelId=%20');
  assert.equal(whitespace.status, 400);
  assert.equal(whitespace.body.error, 'invalid_model_id');
});
