import assert from 'node:assert/strict';
import test from 'node:test';
import {readFileSync} from 'node:fs';
import ts from 'typescript';
import {effectiveAttachmentPolicy, legacyAttachmentPolicy} from './composer-attachments.mjs';
import {startAttachmentPolicyQuery} from './attachment-policy-query.mjs';

// Exercise the actual page handlers with controlled update/status responses.
const source = ts.createSourceFile('page.tsx', readFileSync(new URL('./page.tsx', import.meta.url), 'utf8'), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
const handlers = [];
const policyEffects = [];
function visit(node) {
  if (ts.isFunctionDeclaration(node) && ['checkRuntimeUpdate', 'monitorRuntimeSwitch'].includes(node.name?.text)) handlers.push(node.getText(source));
  if (ts.isCallExpression(node) && node.expression.getText(source) === 'useEffect' && node.arguments[0]?.getText(source).includes('startAttachmentPolicyQuery')) policyEffects.push(node.arguments[0].getText(source));
  ts.forEachChild(node, visit);
}
visit(source);
assert.equal(handlers.length, 2);
const compiled = ts.transpileModule(handlers.join('\n'), {compilerOptions: {target: ts.ScriptTarget.ES2022}}).outputText;
assert.equal(policyEffects.length, 1);
const compiledPolicyEffect = ts.transpileModule(`const refreshPolicy = ${policyEffects[0]};`, {compilerOptions: {target: ts.ScriptTarget.ES2022}}).outputText;

function runPolicyEffect(checking, state, requests, capabilities, shared = false) {
  const scope = {
    selectedTask: {id: 'test-task', engine: 'pi', shared},
    runtimeStatus: {state}, runtimeUpdateChecking: checking,
    legacyAttachmentPolicy, effectiveAttachmentPolicy, startAttachmentPolicyQuery,
    attachmentPolicySequenceRef: capabilities.sequence ||= {current: {}},
    setAttachmentCapabilities: update => { capabilities.current = update(capabilities.current); },
    setName: () => {},
    fetch: (path, {signal}) => new Promise(resolve => { requests.push({path, signal, resolve}); }),
  };
  return new Function(...Object.keys(scope), compiledPolicyEffect + '\nreturn refreshPolicy();')(...Object.values(scope));
}

test('checking a runtime update does not start competing attachment discovery', () => {
  const requests = [], capabilities = {current: {}};
  runPolicyEffect(true, 'ready', requests, capabilities)?.();
  assert.equal(requests.length, 0, 'discovery registers activity while waiting for the update engine lock');
});

test('update cleanup cancels stale discovery and completion reads the actual old or new quota', async () => {
  const catalog = JSON.parse(readFileSync(new URL('../../backend/internal/attachmentpolicy/policy.json', import.meta.url), 'utf8'));
  for (const policy of [legacyAttachmentPolicy, ...catalog.versions.filter(item => item.version >= 2)]) {
    const requests = [], capabilities = {current: {}};
    const cleanup = runPolicyEffect(false, 'ready', requests, capabilities);
    assert.equal(requests.length, 1);
    cleanup(); // React cleans up the previous effect when checking changes.
    assert.equal(requests[0].signal.aborted, true);
    const duringUpdate = runPolicyEffect(true, 'ready', requests, capabilities);
    assert.equal(requests.length, 1);
    requests[0].resolve({ok: true, status: 200, json: async () => ({state: 'legacy', policy: legacyAttachmentPolicy})});
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(capabilities.current['test-task'].state, 'waiting-runtime', 'a cancelled response must not restore a stale quota');
    duringUpdate?.();
    const afterUpdate = runPolicyEffect(false, 'ready', requests, capabilities);
    assert.equal(requests.length, 2, 'success, no-op or rejection must refresh the real quota after checking ends');
    const state = policy.version >= 2 ? 'enhanced' : 'legacy';
    const reason = policy.version < catalog.releaseVersion ? 'runtime_update_required' : undefined;
    requests[1].resolve({ok: true, status: 200, json: async () => ({state, reason, policy})});
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(capabilities.current['test-task'].state, state);
    assert.deepEqual(capabilities.current['test-task'].policy, policy);
    assert.equal(capabilities.current['test-task'].reason, reason, 'old runtime update guidance must survive capability refresh');
    afterUpdate();
  }
});

test('attachment discovery still waits for runtime readiness after checking ends', () => {
  for (const state of ['switching', 'pulling', 'failed']) {
    const requests = [];
    runPolicyEffect(false, state, requests, {current: {}})?.();
    assert.equal(requests.length, 0);
  }
});

test('shared policy discovery is not gated on the viewing employee runtime', async () => {
  const requests = [], capabilities = {current: {}};
  const cancel = runPolicyEffect(false, 'idle', requests, capabilities, true);
  assert.equal(requests.length, 1);
  requests[0].resolve({ok: true, status: 200, json: async () => ({state: 'legacy'})});
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(capabilities.current['test-task'].state, 'legacy');
  cancel();
});

async function run({states = ['ready'], updated = false, error, delayed = false}) {
  let finish;
  const pending = new Promise(resolve => {finish = resolve;});
  let reads = 0, writes = 0, checking = false;
  let current = {state: 'ready', progress: 100};
  const progress = [], notices = [];
  const result = {ok: !error, json: async () => error ? {error} : {updated}};
  const scope = {
    agentSettingsSaving: false, runtimeUpdateChecking: false, runtimeEngine: 'pi',
    setRuntimeUpdateChecking: value => {checking = value;},
    setRuntimeUpdateNotice: value => notices.push(value),
    setRuntimeStatus: value => {current = typeof value === 'function' ? value(current) : value; progress.push(current.state);},
    setAgentRuntimeTransition: () => {}, runtimeSwitchStage: () => '',
    window: {setTimeout: callback => setTimeout(callback, 0)},
    authenticatedFetch: async path => {
      if (path.endsWith('/check-update')) {writes++; return delayed ? pending : result;}
      const state = states[Math.min(reads++, states.length - 1)];
      if (delayed && reads === states.length) {
        assert.ok(progress.includes('switching'), 'loading page must show before update POST completes');
        finish(result);
      }
      return {ok: true, json: async () => ({state, progress: state === 'ready' ? 100 : 40})};
    },
  };
  await new Function(...Object.keys(scope), compiled + '\nreturn checkRuntimeUpdate();')(...Object.values(scope));
  assert.equal(writes, 1, 'never retry update mutation');
  assert.equal(checking, false);
  return {progress, notices, current};
}

test('pending update displays existing loading page, ignores old ready, then completes', async () => {
  const r = await run({states: ['ready', 'switching', 'pulling', 'ready'], updated: true, delayed: true});
  assert.deepEqual(r.progress, ['switching', 'pulling', 'ready']);
  assert.match(r.notices.at(-1), /已加载最新/);
});
test('no update remains on settings without entering loading page', async () => {
  const r = await run({updated: false});
  assert.deepEqual(r.progress, []);
  assert.match(r.notices.at(-1), /无需更新/);
});
test('busy runtime reports error without starting initialization', async () => {
  const r = await run({error: 'runtime_busy'});
  assert.deepEqual(r.progress, []);
  assert.match(r.notices.at(-1), /正在工作/);
});
test('failed update leaves loading state and exposes failure', async () => {
  const r = await run({states: ['switching', 'failed'], error: 'runtime_update_failed', delayed: true});
  assert.equal(r.current.state, 'failed');
  assert.match(r.notices.at(-1), /更新未完成/);
});
