import test from 'node:test';
import assert from 'node:assert/strict';
import { applyProcessEvent } from './process-records.mjs';
const initial = () => [{ id: 'a', role: 'assistant', text: '', process: [] }];
test('a replayed SCM terminal replaces tentative wording once and preserves tools and preceding turns', () => {
  const earlier = { id: 'prior', role: 'assistant', text: '前一轮答复' };
  const start = [earlier, { id: 'user', role: 'user', text: '给我预览' }, ...initial()];
  const tool = { type: 'tool_end', data: { id: 'read', name: 'bash', output: '普通工具正文', scmAnswer: '普通输出' } };
  const done = { type: 'done', data: { reason: 'complete', scmAnswer: '标题\n新标题\n\n说明\n本轮完整结果' } };
  const events = [{ type: 'text_delta', data: '先前的标题' }, tool, { type: 'text_delta', data: '重复的草稿' }];
  const pending = events.reduce(applyProcessEvent, start);
  assert.equal(pending.at(-1).text, '先前的标题重复的草稿');
  const complete = [done, done].reduce(applyProcessEvent, pending);
  assert.equal(complete[0], earlier);
  assert.equal(complete.at(-1).text, done.data.scmAnswer);
  assert.deepEqual(complete.at(-1).process.map(step => step.type), ['tool', 'answer']);
});
test('late ordered cards stay with their tool across guidance, duplicate delivery and reconnect', () => {
  const tool = id => ({ type: 'tool_end', data: { id, name: 'bash', state: 'completed' } });
  const card = (id, toolCallId, artifactIndex) => ({ type: 'artifact', data: {
    version: 1, kind: 'file', id, title: id, url: '/generated/' + id, toolCallId, artifactIndex,
  } });
  const prefix = [tool('first'), card('B', 'first', 0), { type: 'text_delta', id: '说明', data: '说明' },
    tool('second'), card('C', 'second', 0)];
  const first = prefix.reduce(applyProcessEvent, initial());
  assert.deepEqual(first[0].process.filter(s => s.type === 'artifact').map(s => s.id), ['B', 'C']);
  const messages = [...first, { id: 'g', role: 'user', guidance: true, text: '继续' }];
  const correction = [tool('first'), card('A', 'first', 0), card('B', 'first', 1)];
  const result = [...correction, ...correction].reduce(applyProcessEvent, messages);
  assert.equal(result.length, 2);
  assert.deepEqual(result[0].process.map(s => s.id || s.text), ['first', 'A', 'B', '说明', 'second', 'C']);
  const history = [tool('first'), card('A', 'first', 0), card('B', 'first', 1), ...prefix.slice(2)];
  assert.deepEqual(result[0].process, history.reduce(applyProcessEvent, initial())[0].process);
});

test('replayed publications preserve the original filename separately from their caption', () => {
  const data = { version: 1, kind: 'file', id: 'f', url: '/generated/report', title: '行程交付版', downloadName: '福建线路.docx' };
  const [message] = applyProcessEvent(initial(), { type: 'artifact', data });
  assert.equal(message.process[0].downloadName, data.downloadName);
  assert.equal(message.process[0].title, data.title);
});
test('live deltas and completed history preserve tool identity, output and message order', () => {
  let messages = initial();
  for (const event of [
    { type: 'text_delta', data: '先检查' },
    { type: 'tool_start', data: { id: 'cmd', name: 'bash', summary: 'test' } },
    { type: 'tool_update', data: { id: 'cmd', name: 'bash', output: 'part' } },
    { type: 'tool_end', data: { id: 'cmd', name: 'bash', output: 'complete', state: 'failed' } },
    { type: 'text_delta', data: '结果' }, { type: 'done' },
  ]) messages = applyProcessEvent(messages, event);
  assert.deepEqual(messages[0].process.map(s => s.type), ['answer', 'tool', 'answer']);
  assert.equal(messages[0].process[1].output, 'complete');
  assert.equal(messages[0].process[1].state, 'failed');
});
test('late tool completion updates the original segment after employee guidance', () => {
  const messages = [
    { id: 'a', role: 'assistant', text: '', process: [{ type: 'tool', id: 'cmd', name: 'bash', state: 'running' }] },
    { id: 'g', role: 'user', text: '补充', guidance: true },
  ];
  const completed = applyProcessEvent(messages, { type: 'tool_end', data: { id: 'cmd', name: 'bash', output: 'ok' } });
  assert.equal(completed.length, 2);
  assert.equal(completed[0].process[0].output, 'ok');
  assert.equal(messages[0].process[0].state, 'running');
  const next = applyProcessEvent(completed, { type: 'text_delta', data: '继续' });
  assert.equal(next.at(-1).id, 'g:assistant');
});
test('explicit message boundaries survive replay; employee deltas still concatenate', () => {
  let messages = applyProcessEvent(initial(), { type: 'text_delta', data: 'a', id: 'one' });
  messages = applyProcessEvent(messages, { type: 'text_delta', data: 'b', id: 'two' });
  assert.equal(messages[0].process.length, 2);
  messages = applyProcessEvent(messages, { type: 'text_delta', data: 'c' });
  assert.equal(messages[0].process[1].text, 'bc');
});

test('replaying a NiuFlux submission keeps a single card beside its originating tool', () => {
  const id = "a".repeat(32), task = "b".repeat(32);
  const end = {type:"tool_end",data:{id:"prepare",name:"bash",state:"completed"}};
  const data = {version:1,id,kind:"generated-media",title:"NiuFlux 生成作品",url:"/api/v1/tasks/"+task+"/generations/"+id,toolCallId:"prepare",artifactIndex:0};
  const card = {type:"artifact",data};
  const {process} = [end,card,card].reduce(applyProcessEvent,initial())[0];
  assert.deepEqual(process.map(step=>[step.type,step.id]),[["tool","prepare"],["artifact",id]]);
  assert.equal(process[1].url,data.url);
});
