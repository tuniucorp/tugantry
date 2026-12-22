import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp, readFile, writeFile, rm } from 'node:fs/promises';
import { pathToFileURL } from 'node:url';
import { join } from 'node:path';
import ts from 'typescript';
import React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';

test('shared timeline renders answer and grouped tools; output is escaped and lazily mounted', async () => {
  const directory = await mkdtemp(new URL('../.transcript-test-', import.meta.url).pathname);
  try {
    const source = (await readFile(new URL('./process-timeline.tsx', import.meta.url),'utf8')).replace(/"\.\/(process-batch|history-client|process-records|context-usage)\.mjs"/g, (_, name) => JSON.stringify(new URL(`./${name}.mjs`,import.meta.url).href));
    const code=ts.transpileModule(source,{compilerOptions:{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.ESNext,jsx:ts.JsxEmit.ReactJSX}}).outputText;
    const path=join(directory,'timeline.mjs'); await writeFile(path,code);
    const {SharedProcessTimeline,HistoryContinuation}=await import(pathToFileURL(path).href);
    const props={taskId:'t',messageId:'t',running:false,onExpandedChange(){},renderAnswer:step=>step.text,renderThinking:text=>text,renderArtifact:()=>null,
      steps:[{type:'answer',id:'a',text:'进度'},{type:'tool',id:'c',name:'bash',summary:'命令输出',state:'failed',output:'<script>bad()</script>'},{type:'answer',id:'b',text:'结果'}]};
    const closed=renderToStaticMarkup(React.createElement(SharedProcessTimeline,{...props,expandedItems:new Set()}));
    assert.match(closed,/执行了命令/); assert.match(closed,/进度/); assert.match(closed,/结果/);
    assert.doesNotMatch(closed,/bad\(\)/);
    const open=renderToStaticMarkup(React.createElement(SharedProcessTimeline,{...props,expandedItems:new Set(['t:process-c','t:process-c:tool:c'])}));
    assert.match(open,/失败/); assert.match(open,/&lt;script&gt;bad\(\)&lt;\/script&gt;/);
    assert.doesNotMatch(open,/<script>/);
    const deferred = renderToStaticMarkup(React.createElement(SharedProcessTimeline, {...props, expandedItems: new Set(), steps: [
      {type:'history-process',id:'p1',names:['read'],preview:'核对文件',cursor:'cursor'},
      {type:'answer',id:'reply',text:'默认显示完整回复'},
    ]}));
    assert.match(deferred,/读取了文件/); assert.match(deferred,/默认显示完整回复/);
    assert.doesNotMatch(deferred,/正在读取执行记录|继续展开历史|展开完整历史/);
    const deferredOpen = renderToStaticMarkup(React.createElement(SharedProcessTimeline, {...props, expandedItems: new Set(['t:process-p1']), steps: [
      {type:'history-process',id:'p1',names:['read'],preview:'核对文件',cursor:'cursor'},
      {type:'answer',id:'reply',text:'默认显示完整回复'},
    ]}));
    assert.match(deferredOpen, /process-batch-body/);
    assert.doesNotMatch(deferredOpen, /正在读取|重新读取|history-continuation/);
    const continuation = renderToStaticMarkup(React.createElement(HistoryContinuation, {
      taskId:'t',cursor:'cursor',fetcher:fetch,onPage(){},
    }));
    assert.equal(continuation, '<div aria-hidden="true"></div>');
    const compactedHtml = renderToStaticMarkup(React.createElement(SharedProcessTimeline, {
      ...props,
      expandedItems: new Set(),
      steps: [
        { type: 'answer', id: 'a1', text: '较早回复' },
        { type: 'compaction', id: 'c1', reason: 'auto', tokensBefore: 225000, timestamp: '2026-12-21T08:00:00Z' },
        { type: 'answer', id: 'a2', text: '后续回复' },
      ],
    }));
    assert.match(compactedHtml, /compaction-divider/);
    assert.match(compactedHtml, /已自动整理早期对话/);
    assert.match(compactedHtml, /整理前约 225K/);

  } finally { await rm(directory,{recursive:true,force:true}); }
});
