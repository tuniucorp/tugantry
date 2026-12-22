import assert from "node:assert/strict";
import test from "node:test";
import { createServer, request as httpRequest } from "node:http";
import { once } from "node:events";
import { Readable } from "node:stream";

import { isApprovedLiteLLMBaseURL, LiteLLMResponsesNormalizer, normalizeCodexReplayRequest, normalizeDuplicateToolCallIDs } from "../litellm-responses-normalizer.mjs";

test("replayed model-switch history gives duplicate tool call identifiers unique paired values", () => {
  const body = {
    model: "deepseek-flash",
    input: [
      { type: "function_call", id: "exec_command_0", call_id: "exec_command_0", name: "exec_command", arguments: '{"cmd":"pwd"}' },
      { type: "function_call_output", call_id: "exec_command_0", output: "/workspace" },
      { type: "message", role: "user", content: [{ type: "input_text", text: "continue" }] },
      { type: "function_call", id: "exec_command_0", call_id: "exec_command_0", name: "exec_command", arguments: '{"cmd":"git status"}' },
      { type: "function_call_output", call_id: "exec_command_0", output: "clean" },
    ],
  };
  const normalized = normalizeDuplicateToolCallIDs(body);
  const callIDs = normalized.input.map((item) => item.call_id).filter(Boolean);
  assert.deepEqual(callIDs.slice(0, 2), ["exec_command_0", "exec_command_0"]);
  assert.match(callIDs[2], /^call_tugantry_[a-f0-9]{32}$/);
  assert.equal(callIDs[3], callIDs[2]);
  assert.equal(normalized.input[3].id, callIDs[2]);
  assert.equal(normalized.input[2], body.input[2]);
});

test("router repairs duplicate replay identifiers before forwarding DeepSeek native Responses", async () => {
  let forwarded;
  const router = new LiteLLMResponsesNormalizer({
    apiKey: "upstream-secret",
    clientAPIKey: "ephemeral-client-key-long-enough",
    models: ["deepseek-flash"],
    upstreamBaseURL: "https://litellm.example/v1",
    fetchFn: async (_url, options) => {
      forwarded = JSON.parse(options.body);
      return new Response(JSON.stringify({ id: "response" }), { status: 200, headers: { "Content-Type": "application/json" } });
    },
  });
  const baseURL = await router.start();
  const round = (command, output) => [
    { type: "function_call", id: "exec_command_0", call_id: "exec_command_0", name: "exec_command", arguments: JSON.stringify({ cmd: command }) },
    { type: "function_call_output", call_id: "exec_command_0", output },
  ];
  try {
    const response = await fetch(`${baseURL}/responses`, {
      method: "POST",
      headers: { Authorization: "Bearer ephemeral-client-key-long-enough", "Content-Type": "application/json" },
      body: JSON.stringify({ model: "deepseek-flash", input: [...round("pwd", "/workspace"), ...round("git status", "clean")] }),
    });
    assert.equal(response.status, 200);
    assert.equal(forwarded.input[0].call_id, "exec_command_0");
    assert.equal(forwarded.input[1].call_id, "exec_command_0");
    assert.notEqual(forwarded.input[2].call_id, "exec_command_0");
    assert.equal(forwarded.input[3].call_id, forwarded.input[2].call_id);
  } finally { await router.stop(); }
});

test("duplicate tool call normalization is a no-op for native Responses history that is already valid", () => {
  const body = { model: "deepseek-flash", input: [
    { type: "function_call", call_id: "call-1", name: "exec_command", arguments: "{}" },
    { type: "function_call_output", call_id: "call-1", output: "ok" },
  ] };
  assert.equal(normalizeDuplicateToolCallIDs(body), body);
});

test("DeepSeek replay moves Kimi narration before a complete tool round", () => {
  const call = { type: "function_call", call_id: "exec_command_0", name: "exec_command", arguments: '{"cmd":"pwd"}' };
  const narration = { type: "message", role: "assistant", content: [{ type: "output_text", text: "先检查目录。" }] };
  const output = { type: "function_call_output", call_id: "exec_command_0", output: "/workspace" };
  const normalized = normalizeCodexReplayRequest({ model: "deepseek-flash", input: [call, narration, output] });
  assert.deepEqual(normalized.input, [narration, call, output]);
});

test("DeepSeek replay keeps incomplete tool rounds in their original order", () => {
  const call = { type: "function_call", call_id: "exec_command_0", name: "exec_command", arguments: "{}" };
  const narration = { type: "message", role: "assistant", content: [{ type: "output_text", text: "等待结果" }] };
  const body = { model: "deepseek-flash", input: [call, narration] };
  assert.equal(normalizeCodexReplayRequest(body), body);
});

test("router preserves valid native DeepSeek requests and upstream streams", async () => {
  let forwarded;
  const router = new LiteLLMResponsesNormalizer({
    apiKey: "upstream-secret",
    clientAPIKey: "ephemeral-client-key-long-enough",
    models: ["deepseek-flash"],
    upstreamBaseURL: "https://litellm.example/v1",
    fetchFn: async (url, options) => {
      forwarded = { url, options, body: JSON.parse(options.body) };
      return new Response('data: {"type":"response.completed"}\n\n', { status: 200, headers: { "Content-Type": "text/event-stream" } });
    },
  });
  const baseURL = await router.start();
  const body = { model: "deepseek-flash", reasoning: { effort: "high", summary: "auto" }, input: [{ type: "message", role: "user", content: [{ type: "input_text", text: "hi" }] }], tools: [{ type: "web_search" }], stream: true };
  try {
    const rejected = await fetch(`${baseURL}/responses`, { method: "POST", headers: { Authorization: "Bearer upstream-secret" }, body: JSON.stringify(body) });
    assert.equal(rejected.status, 401);
    const response = await fetch(`${baseURL}/responses`, { method: "POST", headers: { Authorization: "Bearer ephemeral-client-key-long-enough", "Content-Type": "application/json" }, body: JSON.stringify(body) });
    assert.equal(response.status, 200);
    assert.equal(await response.text(), 'data: {"type":"response.completed"}\n\n');
    assert.equal(forwarded.url, "https://litellm.example/v1/responses");
    assert.equal(forwarded.options.headers.Authorization, "Bearer upstream-secret");
    assert.deepEqual(forwarded.body, body);
  } finally { await router.stop(); }
});

test("router validates its upstream LiteLLM endpoint", () => {
  assert.equal(isApprovedLiteLLMBaseURL("https://litellm.example/v1"), true);
  assert.equal(isApprovedLiteLLMBaseURL("http://localhost:4000/v1"), true);
  assert.equal(isApprovedLiteLLMBaseURL("https://litellm.example/v1?target=other"), false);
  assert.throws(() => new LiteLLMResponsesNormalizer({ apiKey: "long-enough", clientAPIKey: "ephemeral-client-key-long-enough", models: [], upstreamBaseURL: "https://other.example/v1?x=1" }), /upstream_not_allowed/);
});

test("large image replay streams through real HTTP while preserving tool round repairs", async () => {
  let forwarded;
  const upstream = createServer(async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    forwarded = JSON.parse(Buffer.concat(chunks));
    res.writeHead(200, { "Content-Type": "text/event-stream" });
    res.end('data: {"type":"response.completed"}\n\n');
  }).listen(0, "127.0.0.1");
  await once(upstream, "listening");
  const router = new LiteLLMResponsesNormalizer({ apiKey: "upstream-secret", clientAPIKey: "ephemeral-client-key-long-enough", models: ["deepseek-flash"], upstreamBaseURL: "https://litellm.example/v1", fetchFn: (_url, options) => fetch(`http://127.0.0.1:${upstream.address().port}`, options) });
  const image = { type: "message", role: "user", content: [{ type: "input_image", image_url: "data:image/png;base64," + "QUJD".repeat(2 * 1024 * 1024) }] };
  const call = { type: "function_call", call_id: "same", name: "exec_command", arguments: "{}" };
  const output = { type: "function_call_output", call_id: "same", output: "unchanged output" };
  const narration = { type: "message", role: "assistant", content: [{ type: "output_text", text: "检查" }] };
  const body = { model: "deepseek-flash", input: [image, call, output, image, call, narration, output], stream: true };
  try {
    const response = await fetch(`${await router.start()}/responses`, { method: "POST", headers: { Authorization: "Bearer ephemeral-client-key-long-enough" }, body: JSON.stringify(body) });
    assert.equal(response.status, 200);
    assert.match(await response.text(), /response.completed/);
    assert.deepEqual(forwarded, normalizeCodexReplayRequest(body));
  } finally { await router.stop(); upstream.closeAllConnections(); await new Promise(resolve => upstream.close(resolve)); }
});

test("oversized control bodies return 413 and rejected bodies never reach the upstream", async () => {
  let calls = 0;
  const router = new LiteLLMResponsesNormalizer({ apiKey: "upstream-secret", clientAPIKey: "ephemeral-client-key-long-enough", models: ["deepseek-flash"], upstreamBaseURL: "https://litellm.example/v1", fetchFn: async () => { calls++; return new Response("{}"); } });
  try {
    const url = `${await router.start()}/responses`;
    for (const body of [JSON.stringify({model: "deepseek-flash", input: "a".repeat(4 * 1024 * 1024)}), Readable.from([Buffer.from('{"input":"' + "a".repeat(4 * 1024 * 1024) + '"}')])]) {
      const response = await fetch(url, { method: "POST", headers: { Authorization: "Bearer ephemeral-client-key-long-enough" }, body, duplex: "half" });
      assert.equal(response.status, 413);
      assert.match(await response.text(), /model request too large/);
    }
    assert.equal(calls, 0);
  } finally { await router.stop(); }
});

test("shutdown cancels a partially uploaded image and releases its request slot", async () => {
  let calls = 0;
  const router = new LiteLLMResponsesNormalizer({ apiKey: "upstream-secret", clientAPIKey: "ephemeral-client-key-long-enough", models: ["deepseek-flash"], upstreamBaseURL: "https://litellm.example/v1", fetchFn: async () => { calls++; return new Response("{}"); } });
  const client = httpRequest(`${await router.start()}/responses`, { method: "POST", headers: { Authorization: "Bearer ephemeral-client-key-long-enough" } });
  const closed = new Promise(resolve => client.on("error", resolve));
  client.write('{"model":"deepseek-flash","image":"data:image/png;base64,' + "A".repeat(65536));
  for (let i = 0; i < 100 && !router.activeRequests.size; i++) await new Promise(resolve => setTimeout(resolve, 5));
  assert.equal(router.activeRequests.size, 1);
  await router.stop();
  await closed;
  for (let i = 0; i < 100 && router.activeRequests.size; i++) await new Promise(resolve => setTimeout(resolve, 5));
  assert.equal(router.activeRequests.size, 0);
  assert.equal(calls, 0);
});

test("three model streams remain concurrent and release admission after cancellation", async () => {
  const pending = [];
  const router = new LiteLLMResponsesNormalizer({
    apiKey: "upstream-secret", clientAPIKey: "ephemeral-client-key-long-enough", models: ["deepseek-flash"],
    upstreamBaseURL: "https://litellm.example/v1",
    fetchFn: async (_url, options) => new Response(new ReadableStream({
      start(controller) {
        pending.push(controller);
        controller.enqueue(new TextEncoder().encode("data: started\n\n"));
        options.signal.addEventListener("abort", () => controller.error(new Error("cancelled")), { once: true });
      },
    }), { headers: { "Content-Type": "text/event-stream" } }),
  });
  const controllers = Array.from({ length: 3 }, () => new AbortController());
  const body = JSON.stringify({ model: "deepseek-flash", input: [] });
  try {
    const url = `${await router.start()}/responses`;
    const headers = { Authorization: "Bearer ephemeral-client-key-long-enough" };
    const responses = await Promise.all(controllers.map(controller => fetch(url, { method: "POST", headers, body, signal: controller.signal })));
    assert.equal(pending.length, 3);
    assert.equal(router.activeRequests.size, 3);
    for (const response of responses) assert.equal(response.status, 200);
    const blocked = await fetch(url, { method: "POST", headers, body });
    assert.equal(blocked.status, 503);
    await blocked.text();
    controllers[0].abort();
    for (let i = 0; i < 100 && router.activeRequests.size === 3; i++) await new Promise(resolve => setTimeout(resolve, 5));
    assert.equal(router.activeRequests.size, 2);
    const recovered = await fetch(url, { method: "POST", headers, body });
    assert.equal(recovered.status, 200);
    assert.equal(pending.length, 4);
    await recovered.body.cancel();
  } finally { for (const controller of controllers) controller.abort(); await router.stop(); }
});

test('Kimi replay removes only empty assistant message placeholders', () => {
 const empty=[{type:'message',role:'assistant',content:[]},{type:'message',role:'assistant',content:''},{type:'message',role:'assistant',content:[{type:'output_text',text:''}]}];
 const keep=[{type:'message',role:'user',content:''},{type:'message',role:'assistant',content:[{type:'output_text',text:'result'}]},{type:'function_call_output',call_id:'x',output:''},{type:'message',role:'assistant',content:[{type:'refusal',refusal:''}]}];
 assert.deepEqual(normalizeCodexReplayRequest({model:'kimi-k3',input:[...empty,...keep]}).input,keep);
 assert.deepEqual(normalizeCodexReplayRequest({model:'deepseek-flash',input:[...empty,...keep]}).input,[...empty,...keep]);
});

test('serialTools overrides parallel requests without changing default behavior', async () => {
 for (const serialTools of [false, true]) {
  let forwarded;
  const router = new LiteLLMResponsesNormalizer({ apiKey:'upstream-secret',clientAPIKey:'ephemeral-client-key-long-enough',models:['deepseek-flash'],upstreamBaseURL:'https://litellm.example/v1',normalizeReplay:false,serialTools,
   fetchFn:async (_url, options)=>{forwarded=JSON.parse(options.body);return new Response('{}',{headers:{'content-type':'application/json'}});} });
  const url=await router.start();
  const body={model:'deepseek-flash',parallel_tool_calls:true,input:[],tools:[{type:'function',name:'development_command',parameters:{type:'object'}}]};
  try { const response=await fetch(url+'/responses',{method:'POST',headers:{Authorization:'Bearer ephemeral-client-key-long-enough','content-type':'application/json'},body:JSON.stringify(body)});assert.equal(response.status,200);await response.text();assert.deepEqual(forwarded,{...body,parallel_tool_calls:!serialTools}); }
  finally { await router.stop(); }
 }
});

test("normalizer maps registered Codex thread IDs to stable TuGantry task IDs in LiteLLM routing headers", async () => {
  const seenHeaders = [];
  const router = new LiteLLMResponsesNormalizer({
    apiKey: "upstream-secret",
    clientAPIKey: "ephemeral-client-key-long-enough",
    models: ["deepseek-flash"],
    upstreamBaseURL: "https://litellm.example/v1",
    normalizeReplay: false,
    fetchFn: async (_url, options) => {
      seenHeaders.push(options.headers);
      return new Response("{}", { headers: { "content-type": "application/json" } });
    },
  });
  router.registerThreadTask("thread-alpha", "f3cc6f555f42966708839cb620be4a08");
  router.registerThreadTask("thread-beta-forked", "f3cc6f555f42966708839cb620be4a08");
  const url = await router.start();
  try {
    const auth = { Authorization: "Bearer ephemeral-client-key-long-enough", "content-type": "application/json" };
    await fetch(`${url}/responses`, {
      method: "POST",
      headers: { ...auth, session_id: "thread-alpha" },
      body: JSON.stringify({ model: "deepseek-flash", input: [] }),
    });
    await fetch(`${url}/responses`, {
      method: "POST",
      headers: auth,
      body: JSON.stringify({ model: "deepseek-flash", prompt_cache_key: "thread-beta-forked", input: [] }),
    });
    await fetch(`${url}/responses`, {
      method: "POST",
      headers: auth,
      body: JSON.stringify({ model: "deepseek-flash", prompt_cache_key: "unmapped-job-1", input: [] }),
    });
    await fetch(`${url}/responses`, {
      method: "POST",
      headers: { ...auth, session_id: "invalid session\tvalue" },
      body: JSON.stringify({ model: "deepseek-flash", input: [] }),
    });
    assert.equal(seenHeaders[0]["X-Litellm-Session-Id"], "f3cc6f555f42966708839cb620be4a08");
    assert.equal(seenHeaders[0]["X-TuGantry-Call-Source"], "agent");
    assert.equal(seenHeaders[1]["X-Litellm-Session-Id"], "f3cc6f555f42966708839cb620be4a08");
    assert.equal(seenHeaders[2]["X-Litellm-Session-Id"], "unmapped-job-1");
    assert.equal(seenHeaders[3]["X-Litellm-Session-Id"], undefined);
    assert.equal(seenHeaders[3]["X-TuGantry-Call-Source"], "agent");
  } finally {
    await router.stop();
  }
});

test("registerThreadTask enforces a bounded 512-entry FIFO map", () => {
  const router = new LiteLLMResponsesNormalizer({
    apiKey: "upstream-secret",
    clientAPIKey: "ephemeral-client-key-long-enough",
    models: ["deepseek-flash"],
    upstreamBaseURL: "https://litellm.example/v1",
  });
  for (let i = 0; i < 600; i++) router.registerThreadTask(`thread-${i}`, `task-${i}`);
  assert.equal(router.threadTasks.size, 512);
  assert.equal(router.threadTasks.has("thread-0"), false);
  assert.equal(router.threadTasks.get("thread-599"), "task-599");
});
